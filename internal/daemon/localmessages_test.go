package daemon_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/localsock"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// msgLink is atcd's link to a console that answers sends and directories as the test says. It keeps what atcd
// forwarded.
type msgLink struct {
	link.Link

	mu        sync.Mutex
	sends     []protocol.SendRequest
	directory protocol.Directory
	answer    func(protocol.SendRequest) (protocol.SendReply, error)
	reads     int
}

func (m *msgLink) SendMessage(_ context.Context, req protocol.SendRequest) (protocol.SendReply, error) {
	m.mu.Lock()
	m.sends = append(m.sends, req)
	answer := m.answer
	m.mu.Unlock()
	if answer == nil {
		return protocol.SendReply{ThreadID: req.ID, Messages: []protocol.SentMessage{{ID: req.ID, To: req.To, State: protocol.MessageQueued}}}, nil
	}
	return answer(req)
}

func (m *msgLink) Directory(_ context.Context, epoch int64) (protocol.Directory, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	if epoch < 1 {
		return protocol.Directory{}, errors.New("no epoch")
	}
	return m.directory, nil
}

func (m *msgLink) forwarded() []protocol.SendRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]protocol.SendRequest(nil), m.sends...)
}

func (m *msgLink) setAnswer(f func(protocol.SendRequest) (protocol.SendReply, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answer = f
}

// startWithMessaging runs atcd with a link that answers messaging as the test says, and waits for its session.
func startWithMessaging(t *testing.T, r *rig) (*msgLink, *localapi.Client) {
	t.Helper()
	stub := &msgLink{}
	r.start(func(c *daemon.Config) {
		c.Dial = func(id daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: id.ConsoleURL, CASHA256: id.CASHA256})
			if err != nil {
				return nil, err
			}
			stub.Link = client.WithIdentity(id.MachineID, credential)
			return stub, nil
		}
	})
	client := localapi.NewClient(r.paths.Socket)
	eventually(t, "an open session", func() bool {
		status, err := client.Status(context.Background())
		return err == nil && status.Console.Epoch > 0
	})
	return stub, client
}

// thisProcessIsASession makes this test process the session of a lane, which is how an agent that runs `atc send`
// is found: the process at the other end of the socket descends from it.
func thisProcessIsASession(t *testing.T, r *rig, lane string, generation int) {
	t.Helper()
	info, err := localsock.SystemProcs().Read(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	row := protocol.SessionRow{
		Generation: generation, Provider: protocol.ProviderCodex, Kind: protocol.KindObserved, PID: os.Getpid(),
		ProcessStartedAt: info.StartedAtMs, State: protocol.StateWorking, StateAt: 1,
	}
	if lane != "" {
		row.LaneID = protocol.NullString(lane)
	}
	r.source.setRows(true, row)
}

func send(to, body string) protocol.SendBody {
	return protocol.SendBody{ID: protocol.NewULID(), To: to, Body: body}
}

// A send from a session is forwarded as that session, in the epoch of the open session, with the sender's own ID.
func TestLocalSendForwardsAsTheSessionOfTheCaller(t *testing.T) {
	r := newRig(t)
	lane := protocol.NewULID()
	thisProcessIsASession(t, r, lane, 2)
	stub, client := startWithMessaging(t, r)

	body := send("name:infra-setup@gamma", "please review")
	body.ReplyTo, body.Kind, body.ExpiresInMs = protocol.NewULID(), protocol.MessageAnswer, 90_000
	got, err := client.Send(context.Background(), localapi.SendRequest{SendBody: body})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || got.Messages[0].ID != body.ID || got.Messages[0].State != protocol.MessageQueued {
		t.Fatalf("answer = %+v", got)
	}
	sent := stub.forwarded()
	if len(sent) != 1 {
		t.Fatalf("forwarded %d sends", len(sent))
	}
	if sent[0].Epoch != 1 || sent[0].From != (protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 2}) || !reflect.DeepEqual(sent[0].SendBody, body) {
		t.Fatalf("forwarded = %+v", sent[0])
	}
	if strings.Contains(r.logs.String(), "please review") {
		t.Error("the log holds the body")
	}
}

// What the console refuses a sender for reaches the sender as it was said, and what is wrong with the link does not.
func TestLocalSendPassesOnWhatTheSenderCanActOnAndHidesTheRest(t *testing.T) {
	r := newRig(t)
	thisProcessIsASession(t, r, protocol.NewULID(), 1)
	stub, client := startWithMessaging(t, r)

	refusal := func(code string) *protocol.Error { return protocol.NewError(code, "the console says %s", code) }
	for _, tc := range []struct {
		name       string
		err        error
		wantCode   string
		wantStatus int
		wantWait   time.Duration
	}{
		{"an address that names nothing", refusal(protocol.CodeNotFound), protocol.CodeNotFound, http.StatusNotFound, 0},
		{"a name that is ambiguous", refusal(protocol.CodeAmbiguous), protocol.CodeAmbiguous, http.StatusConflict, 0},
		{"a recipient that cannot receive", refusal(protocol.CodeUndeliverable), protocol.CodeUndeliverable, http.StatusConflict, 0},
		{"a recipient that ended", refusal(protocol.CodeLaneEnded), protocol.CodeLaneEnded, http.StatusConflict, 0},
		{"a guard", protocol.NewError(protocol.CodeLimitReached, "slow down").WaitFor(42 * time.Second), protocol.CodeLimitReached, http.StatusTooManyRequests, 42 * time.Second},
		{"a sender the console does not know", refusal(protocol.CodeForbidden), protocol.CodeForbidden, http.StatusForbidden, 0},
		{"a refused credential", refusal(protocol.CodeBadCredential), protocol.CodeUnavailable, http.StatusServiceUnavailable, 0},
		{"a stale epoch", refusal(protocol.CodeStaleEpoch), protocol.CodeUnavailable, http.StatusServiceUnavailable, 5 * time.Second},
		{"a console that fails", refusal(protocol.CodeInternal), protocol.CodeUnavailable, http.StatusServiceUnavailable, 5 * time.Second},
		{"a console that cannot be reached", fmt.Errorf("%w: dial tcp 10.0.0.1:443: i/o timeout", link.ErrUnreachable), protocol.CodeUnavailable, http.StatusServiceUnavailable, 5 * time.Second},
		{"anything else", errors.New("something with a secret-credential in it"), protocol.CodeUnavailable, http.StatusServiceUnavailable, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub.setAnswer(func(protocol.SendRequest) (protocol.SendReply, error) { return protocol.SendReply{}, tc.err })
			_, err := client.Send(context.Background(), localapi.SendRequest{SendBody: send("lane:"+protocol.NewULID(), "hello")})
			var refused *protocol.Error
			if !errors.As(err, &refused) {
				t.Fatalf("error = %v", err)
			}
			if refused.Detail.Code != tc.wantCode || refused.Status != tc.wantStatus || refused.RetryAfter != tc.wantWait {
				t.Errorf("refusal = %d %s wait %s, want %d %s wait %s", refused.Status, refused.Detail.Code, refused.RetryAfter, tc.wantStatus, tc.wantCode, tc.wantWait)
			}
			if strings.Contains(refused.Error(), "secret-credential") || strings.Contains(refused.Error(), "10.0.0.1") {
				t.Errorf("the refusal tells the caller what the link did: %v", refused)
			}
		})
	}
}

// A body that cannot be sent never leaves atcd, and says why.
func TestLocalSendRefusesWhatIsWrongWithTheRequest(t *testing.T) {
	r := newRig(t)
	thisProcessIsASession(t, r, protocol.NewULID(), 1)
	stub, client := startWithMessaging(t, r)

	for _, tc := range []struct {
		name string
		body protocol.SendBody
		code string
	}{
		{"a body over 8 KiB", send("owner", strings.Repeat("x", protocol.MaxMessageBody+1)), protocol.CodeTooLarge},
		{"no body", send("owner", "   "), protocol.CodeInvalid},
		{"no address", protocol.SendBody{Body: "hi"}, protocol.CodeInvalid},
		{"an address of no form", send("Some Body", "hi"), protocol.CodeInvalid},
		{"an ID that is none", protocol.SendBody{ID: "not-a-ulid", To: "owner", Body: "hi"}, protocol.CodeInvalid},
		{"a kind that is none", protocol.SendBody{To: "owner", Body: "hi", Kind: "shout"}, protocol.CodeInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.Send(context.Background(), localapi.SendRequest{SendBody: tc.body})
			if !protocol.IsCode(err, tc.code) {
				t.Fatalf("error = %v, want %s", err, tc.code)
			}
		})
	}
	if n := len(stub.forwarded()); n != 0 {
		t.Fatalf("%d refused sends were forwarded", n)
	}
}

// A bare handle and a handle: address have the shape of an address, so atcd forwards them as they are and leaves
// it to the console to say which session they name (messaging.md, "Addressing").
func TestLocalSendForwardsAHandleAddressAsItIs(t *testing.T) {
	r := newRig(t)
	thisProcessIsASession(t, r, protocol.NewULID(), 1)
	stub, client := startWithMessaging(t, r)

	for _, to := range []string{"somebody", "handle:somebody"} {
		if _, err := client.Send(context.Background(), localapi.SendRequest{SendBody: send(to, "hi")}); err != nil {
			t.Fatalf("send to %q: %v", to, err)
		}
	}
	sent := stub.forwarded()
	if len(sent) != 2 || sent[0].To != "somebody" || sent[1].To != "handle:somebody" {
		t.Fatalf("forwarded %+v", sent)
	}
}

// A session that has no lane yet cannot send, and is not taken for the owner.
func TestLocalSendOfASessionWithNoLaneIsRefusedAsUnavailable(t *testing.T) {
	r := newRig(t)
	thisProcessIsASession(t, r, "", 1)
	stub, client := startWithMessaging(t, r)
	_, err := client.Send(context.Background(), localapi.SendRequest{SendBody: send("owner", "hello")})
	var refused *protocol.Error
	if !errors.As(err, &refused) || refused.Detail.Code != protocol.CodeUnavailable || refused.RetryAfter <= 0 || !strings.Contains(refused.Detail.Message, "no lane") {
		t.Fatalf("error = %v", err)
	}
	if n := len(stub.forwarded()); n != 0 {
		t.Fatalf("%d sends were forwarded for a session with no lane", n)
	}
}

// Before atcd has a session with the console there is nothing to forward to.
func TestLocalSendBeforeTheSessionOpensIsUnavailable(t *testing.T) {
	r := newRig(t)
	thisProcessIsASession(t, r, protocol.NewULID(), 1)
	r.console.SetDown(true)
	stub := &msgLink{}
	r.start(func(c *daemon.Config) {
		c.Dial = func(id daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: id.ConsoleURL})
			if err != nil {
				return nil, err
			}
			stub.Link = client.WithIdentity(id.MachineID, credential)
			return stub, nil
		}
	})
	client := localapi.NewClient(r.paths.Socket)
	var err error
	eventually(t, "the socket", func() bool {
		_, err = client.Send(context.Background(), localapi.SendRequest{SendBody: send("owner", "hello")})
		return !errors.Is(err, localapi.ErrNotRunning)
	})
	if !protocol.IsCode(err, protocol.CodeUnavailable) || len(stub.forwarded()) != 0 {
		t.Fatalf("error = %v, forwarded %d", err, len(stub.forwarded()))
	}
	if _, err := client.Sessions(context.Background()); !protocol.IsCode(err, protocol.CodeUnavailable) {
		t.Fatalf("sessions before the session opens: %v", err)
	}
}

// A process that is no session and has no terminal, such as `ssh host atc send ...`, is refused.
func TestLocalSendOfAProcessWithNoSessionAndNoTerminalIsRefused(t *testing.T) {
	if os.Getenv(helperSocket) != "" {
		return
	}
	r := newRig(t)
	stub, _ := startWithMessaging(t, r)

	// The helper is this test binary in a session of its own, which has no controlling terminal.
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSend$")
	cmd.Env = append(os.Environ(), helperSocket+"="+r.paths.Socket)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the helper: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "refused: forbidden") {
		t.Fatalf("the helper says:\n%s", out)
	}
	if n := len(stub.forwarded()); n != 0 {
		t.Fatalf("%d sends were forwarded for a caller that is no one", n)
	}
}

const helperSocket = "ATCD_TEST_SEND_SOCKET"

// TestHelperSend is the process of the test above. Run on its own it does nothing.
func TestHelperSend(t *testing.T) {
	socket := os.Getenv(helperSocket)
	if socket == "" {
		t.Skip("a helper of another test")
	}
	_, err := localapi.NewClient(socket).Send(context.Background(), localapi.SendRequest{SendBody: send("owner", "hello")})
	fmt.Printf("refused: %s\n", protocol.CodeOf(err))
}

// The directory is the console's, and the session that asks is marked.
func TestLocalSessionsMarksTheCaller(t *testing.T) {
	r := newRig(t)
	lane, other := protocol.NewULID(), protocol.NewULID()
	thisProcessIsASession(t, r, lane, 1)
	stub, client := startWithMessaging(t, r)
	stub.mu.Lock()
	stub.directory = protocol.Directory{
		Owner: "owner", Projects: []protocol.DirectoryProject{{Slug: "ropeshift", Broadcast: "project:ropeshift", Live: 2}},
		Sessions: []protocol.DirectorySession{
			{LaneID: lane, Provider: "codex", Machine: "gamma", Role: "driven", Kind: "observed", State: "working", CanReceive: true, Addresses: []string{"lane:" + lane}},
			{LaneID: other, Provider: "claude", Machine: "alpha", Role: "worker", Kind: "managed", State: "idle", Addresses: []string{"lane:" + other}},
		},
	}
	stub.mu.Unlock()

	got, err := client.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sessions) != 2 || !got.Sessions[0].Self || got.Sessions[1].Self || got.Owner != "owner" || len(got.Projects) != 1 {
		t.Fatalf("directory = %+v", got)
	}
}

// waitingDelivery is a delivery that answers what waits for a session, and records who asked.
type waitingDelivery struct {
	*fakeDelivery
	mu    sync.Mutex
	asked []string
}

func (w *waitingDelivery) Waiting(lane string, generation int, notice bool) []localapi.WaitingMessage {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, fmt.Sprintf("%s/%d/%t", lane, generation, notice))
	return []localapi.WaitingMessage{{ID: "01JF4", From: "owner", Kind: protocol.MessageInstruction, HandedOff: true}}
}

// The waiting messages of the calling session come from the delivery, for the caller's own lane and generation,
// with notice on POST; the console is not asked.
func TestLocalWaitingAnswersFromTheDeliveryForTheCaller(t *testing.T) {
	r := newRig(t)
	lane := protocol.NewULID()
	thisProcessIsASession(t, r, lane, 3)
	delivery := &waitingDelivery{fakeDelivery: newFakeDelivery()}
	stub := &msgLink{}
	r.start(func(c *daemon.Config) {
		c.Delivery = delivery
		c.Dial = func(id daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: id.ConsoleURL, CASHA256: id.CASHA256})
			if err != nil {
				return nil, err
			}
			stub.Link = client.WithIdentity(id.MachineID, credential)
			return stub, nil
		}
	})
	client := localapi.NewClient(r.paths.Socket)
	eventually(t, "atcd answers", func() bool { _, err := client.Status(context.Background()); return err == nil })

	for _, notice := range []bool{false, true} {
		got, err := client.Waiting(context.Background(), notice)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Messages) != 1 || got.Messages[0].ID != "01JF4" || !got.Messages[0].HandedOff {
			t.Fatalf("waiting = %+v", got)
		}
	}
	delivery.mu.Lock()
	asked := append([]string(nil), delivery.asked...)
	delivery.mu.Unlock()
	if want := []string{lane + "/3/false", lane + "/3/true"}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("the delivery was asked %q, want %q", asked, want)
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.sends) != 0 || stub.reads != 0 {
		t.Error("the console was asked")
	}
}

// A process that is no session with a lane has no messages waiting, and is told so.
func TestLocalWaitingRefusesACallerThatIsNoSession(t *testing.T) {
	r := newRig(t)
	thisProcessIsASession(t, r, "", 1)
	r.start(func(c *daemon.Config) { c.Delivery = &waitingDelivery{fakeDelivery: newFakeDelivery()} })
	client := localapi.NewClient(r.paths.Socket)
	eventually(t, "atcd answers", func() bool { _, err := client.Status(context.Background()); return err == nil })
	if _, err := client.Waiting(context.Background(), true); protocol.CodeOf(err) != protocol.CodeForbidden {
		t.Fatalf("a session with no lane: %v", err)
	}
}
