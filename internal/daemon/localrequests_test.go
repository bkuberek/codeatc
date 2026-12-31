package daemon_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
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

// upload is one file atcd uploaded: its name and the bytes it sent.
type upload struct {
	name string
	data []byte
}

// reqLink is atcd's link to a console that answers requests and uploads as the test says. It keeps what atcd
// forwarded and uploaded.
type reqLink struct {
	link.Link

	mu        sync.Mutex
	asks      []protocol.AskRequest
	answers   map[string]protocol.AnswerRequestRequest
	escalates map[string]protocol.EscalateRequestRequest
	cancels   map[string]protocol.CancelRequestRequest
	uploads   [][]upload
	uploaders []protocol.SendFrom
	sends     []protocol.SendRequest
	// duringUpload runs once the daemon has read its files and before the bodies are read for the upload.
	duringUpload func()
	askErr       error
	// The schedule reads (localschedules_test.go).
	schedules scheduleReads
	// progress is what atc_progress forwarded (localwork_test.go).
	progress []protocol.ProgressRequest
}

func (l *reqLink) Progress(_ context.Context, req protocol.ProgressRequest) (protocol.ProgressReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.progress = append(l.progress, req)
	return protocol.ProgressReply{LaneID: req.From.LaneID, Item: req.Item, State: req.State, Note: req.Note, Changed: true}, nil
}

func (l *reqLink) AskRequest(_ context.Context, req protocol.AskRequest) (protocol.AskReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asks = append(l.asks, req)
	if l.askErr != nil {
		return protocol.AskReply{}, l.askErr
	}
	return protocol.AskReply{
		RequestID: req.ID, ThreadID: req.ID, State: protocol.RequestStateAtOwner, To: "owner", ExpiresAt: time.Now().Add(req.Expiry()).UnixMilli(),
		Duplicate: len(l.asks) > 1 && l.asks[0].ID == req.ID,
	}, nil
}

func (l *reqLink) AnswerRequest(_ context.Context, id string, req protocol.AnswerRequestRequest) (protocol.RequestActionReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.answers == nil {
		l.answers = map[string]protocol.AnswerRequestRequest{}
	}
	l.answers[id] = req
	return protocol.RequestActionReply{RequestID: id, State: protocol.RequestStateAnswered, Option: req.Option}, nil
}

func (l *reqLink) EscalateRequest(_ context.Context, id string, req protocol.EscalateRequestRequest) (protocol.RequestActionReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.escalates == nil {
		l.escalates = map[string]protocol.EscalateRequestRequest{}
	}
	l.escalates[id] = req
	return protocol.RequestActionReply{RequestID: id, State: protocol.RequestStateAtOwner}, nil
}

func (l *reqLink) CancelRequest(_ context.Context, id string, req protocol.CancelRequestRequest) (protocol.RequestActionReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancels == nil {
		l.cancels = map[string]protocol.CancelRequestRequest{}
	}
	l.cancels[id] = req
	return protocol.RequestActionReply{RequestID: id, State: protocol.RequestStateCanceled}, nil
}

func (l *reqLink) SendMessage(_ context.Context, req protocol.SendRequest) (protocol.SendReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sends = append(l.sends, req)
	return protocol.SendReply{ThreadID: req.ID, Messages: []protocol.SentMessage{{ID: req.ID, To: req.To, State: protocol.MessageQueued}}}, nil
}

func (l *reqLink) UploadAttachments(_ context.Context, _ int64, from protocol.SendFrom, files []link.Upload) (protocol.Attachments, error) {
	l.mu.Lock()
	during := l.duringUpload
	l.mu.Unlock()
	if during != nil {
		during()
	}
	var got []upload
	var out protocol.Attachments
	for _, f := range files {
		data, err := io.ReadAll(f.Body)
		if err != nil {
			return protocol.Attachments{}, err
		}
		got = append(got, upload{name: f.Name, data: data})
		out.Attachments = append(out.Attachments, protocol.Attachment{ID: protocol.NewULID(), Filename: f.Name})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.uploads = append(l.uploads, got)
	l.uploaders = append(l.uploaders, from)
	return out, nil
}

func (l *reqLink) forwardedAsks() []protocol.AskRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]protocol.AskRequest(nil), l.asks...)
}

func (l *reqLink) uploaded() [][]upload {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]upload(nil), l.uploads...)
}

// ownerProcs reads the real process table, and says this test process has a terminal and leads its terminal session,
// as a command with a terminal of its own does: so atcd takes it for the owner at a shell when no session is above it.
type ownerProcs struct{ localsock.ProcReader }

func (p ownerProcs) Read(pid int) (localsock.ProcInfo, error) {
	info, err := p.ProcReader.Read(pid)
	if pid == os.Getpid() {
		info.HasTTY = true
		info.SID = pid
	}
	return info, err
}

// requestRig is atcd with a link that answers requests, a disposable home that atcd refuses places of, and a
// session at the other end of the socket whose working directory is home/work.
type requestRig struct {
	*rig
	stub   *reqLink
	client *localapi.Client
	home   string
	work   string
	lane   string
}

// startRequests runs atcd for requests. withSession makes this process a session (with the lane and the working
// directory set, unless lane is empty); without it the process has a terminal and no session: the owner.
func startRequests(t *testing.T, withSession bool, lane, cwd string) *requestRig {
	t.Helper()
	r := newRig(t)
	home := t.TempDir()
	work := filepath.Join(home, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if cwd == "work" {
		cwd = work
	}
	rr := &requestRig{rig: r, stub: &reqLink{}, home: home, work: work, lane: lane}
	if withSession {
		info, err := localsock.SystemProcs().Read(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		row := protocol.SessionRow{
			Generation: 3, Provider: protocol.ProviderClaude, Kind: protocol.KindManaged, PID: os.Getpid(), CWD: cwd,
			ProcessStartedAt: info.StartedAtMs, State: protocol.StateWorking, StateAt: 1,
		}
		if lane != "" {
			row.LaneID = protocol.NullString(lane)
		}
		r.source.setRows(true, row)
	}
	r.start(func(c *daemon.Config) {
		c.Home = home
		if !withSession {
			c.Procs = ownerProcs{localsock.SystemProcs()}
		}
		c.Dial = func(id daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: id.ConsoleURL, CASHA256: id.CASHA256})
			if err != nil {
				return nil, err
			}
			rr.stub.Link = client.WithIdentity(id.MachineID, credential)
			return rr.stub, nil
		}
	})
	rr.client = localapi.NewClient(r.paths.Socket)
	eventually(t, "an open session", func() bool {
		status, err := rr.client.Status(context.Background())
		return err == nil && status.Console.Epoch > 0
	})
	return rr
}

func askOf(question string) protocol.RequestAsk {
	return protocol.RequestAsk{ID: protocol.NewULID(), Question: question, Options: []string{"Postgres", "SQLite"}, Kind: protocol.RequestDecision}
}

func (rr *requestRig) file(t *testing.T, rel string, data []byte) string {
	t.Helper()
	path := filepath.Join(rr.home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (rr *requestRig) askWith(files ...string) (protocol.AskReply, error) {
	return rr.client.Ask(context.Background(), localapi.AskRequest{RequestAsk: askOf("Which store?"), Files: files})
}

func refusalOf(t *testing.T, err error) *protocol.Error {
	t.Helper()
	var refused *protocol.Error
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want a refusal", err)
	}
	return refused
}

// An ask is forwarded as the session of the caller, in the epoch of the open session, with the asker's own ID; a
// repeat of the ID answers 200 with the console's duplicate.
func TestLocalAskForwardsAsTheSessionOfTheCaller(t *testing.T) {
	lane := protocol.NewULID()
	rr := startRequests(t, true, lane, "work")
	ask := askOf("Which store should the cache use?")
	ask.Detail, ask.ExpiresInMs = "SQLite is simpler.\n", 90_000
	got, err := rr.client.Ask(context.Background(), localapi.AskRequest{RequestAsk: ask})
	if err != nil {
		t.Fatal(err)
	}
	if got.RequestID != ask.ID || got.To != "owner" || got.Duplicate {
		t.Fatalf("reply = %+v", got)
	}
	asks := rr.stub.forwardedAsks()
	if len(asks) != 1 || asks[0].Epoch != 1 || asks[0].From != (protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 3}) ||
		!reflect.DeepEqual(asks[0].RequestAsk, ask) {
		t.Fatalf("forwarded = %+v", asks)
	}
	if n := len(rr.stub.uploaded()); n != 0 {
		t.Fatalf("%d uploads for an ask with no file", n)
	}
	again, err := rr.client.Ask(context.Background(), localapi.AskRequest{RequestAsk: ask})
	if err != nil || !again.Duplicate {
		t.Fatalf("a repeat: %+v, %v", again, err)
	}
	if strings.Contains(rr.logs.String(), "cache use") {
		t.Error("the log holds the question")
	}
}

// Answer, escalate and cancel forward as the session, with the ID of the path and the body they were given.
func TestLocalRequestActionsForwardAsTheSession(t *testing.T) {
	lane := protocol.NewULID()
	rr := startRequests(t, true, lane, "work")
	from := protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 3}
	ctx := context.Background()

	id := protocol.NewULID()
	answered, err := rr.client.AnswerRequest(ctx, id, protocol.RequestAnswerBody{Option: "sqlite", Comment: "fewer moving parts"})
	if err != nil || answered.State != protocol.RequestStateAnswered || answered.Option != "sqlite" {
		t.Fatalf("answer: %+v, %v", answered, err)
	}
	if got := rr.stub.answers[id]; got.Epoch != 1 || got.From != from || got.Option != "sqlite" || got.Comment != "fewer moving parts" {
		t.Fatalf("forwarded answer = %+v", got)
	}
	id = protocol.NewULID()
	if _, err := rr.client.EscalateRequest(ctx, id, protocol.RequestEscalateBody{Note: "needs a person"}); err != nil {
		t.Fatal(err)
	}
	if got := rr.stub.escalates[id]; got.Epoch != 1 || got.From != from || got.Note != "needs a person" {
		t.Fatalf("forwarded escalation = %+v", got)
	}
	id = protocol.NewULID()
	canceled, err := rr.client.CancelRequest(ctx, id)
	if err != nil || canceled.State != protocol.RequestStateCanceled {
		t.Fatalf("cancel: %+v, %v", canceled, err)
	}
	if got := rr.stub.cancels[id]; got.Epoch != 1 || got.From != from {
		t.Fatalf("forwarded cancel = %+v", got)
	}
}

// A request of no shape never leaves atcd.
func TestLocalRequestsOfNoShapeAreRefusedBeforeForwarding(t *testing.T) {
	rr := startRequests(t, true, protocol.NewULID(), "work")
	ctx := context.Background()
	with := func(f func(*protocol.RequestAsk)) localapi.AskRequest {
		ask := askOf("Which store?")
		f(&ask)
		return localapi.AskRequest{RequestAsk: ask}
	}
	for _, tc := range []struct {
		name string
		req  localapi.AskRequest
		code string
	}{
		{"no question", with(func(a *protocol.RequestAsk) { a.Question = " " }), protocol.CodeInvalid},
		{"a question over 500 bytes", with(func(a *protocol.RequestAsk) { a.Question = strings.Repeat("q", 501) }), protocol.CodeTooLarge},
		{"a question on two lines", with(func(a *protocol.RequestAsk) { a.Question = "a\nb" }), protocol.CodeInvalid},
		{"one option", with(func(a *protocol.RequestAsk) { a.Options = []string{"Yes"} }), protocol.CodeInvalid},
		{"seven options", with(func(a *protocol.RequestAsk) { a.Options = []string{"1", "2", "3", "4", "5", "6", "7"} }), protocol.CodeInvalid},
		{"options equal ignoring case", with(func(a *protocol.RequestAsk) { a.Options = []string{"Yes", "yes"} }), protocol.CodeInvalid},
		{"an unknown kind", with(func(a *protocol.RequestAsk) { a.Kind = "wish" }), protocol.CodeInvalid},
		{"a detail over 6000 bytes", with(func(a *protocol.RequestAsk) { a.Detail = strings.Repeat("d", 6001) }), protocol.CodeTooLarge},
		{"an ID that is none", with(func(a *protocol.RequestAsk) { a.ID = "not-a-ulid" }), protocol.CodeInvalid},
		{"an expiry of a second", with(func(a *protocol.RequestAsk) { a.ExpiresInMs = 1000 }), protocol.CodeInvalid},
		{"an expiry of eight days", with(func(a *protocol.RequestAsk) { a.ExpiresInMs = 8 * 24 * 3600 * 1000 }), protocol.CodeInvalid},
		{"attachment IDs", with(func(a *protocol.RequestAsk) { a.Attachments = []string{protocol.NewULID()} }), protocol.CodeInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rr.client.Ask(ctx, tc.req)
			if !protocol.IsCode(err, tc.code) {
				t.Fatalf("error = %v, want %s", err, tc.code)
			}
		})
	}
	id := protocol.NewULID()
	if _, err := rr.client.AnswerRequest(ctx, id, protocol.RequestAnswerBody{Option: "  "}); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("an answer with no option: %v", err)
	}
	if _, err := rr.client.AnswerRequest(ctx, id, protocol.RequestAnswerBody{Option: "a", Comment: strings.Repeat("c", 2001)}); !protocol.IsCode(err, protocol.CodeTooLarge) {
		t.Errorf("a comment over 2000 bytes: %v", err)
	}
	if _, err := rr.client.EscalateRequest(ctx, id, protocol.RequestEscalateBody{Note: strings.Repeat("n", 801)}); !protocol.IsCode(err, protocol.CodeTooLarge) {
		t.Errorf("a note over 800 bytes: %v", err)
	}
	for _, bad := range []string{"xyz", "01"} {
		if _, err := rr.client.CancelRequest(ctx, bad); !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("a cancel of %q: %v", bad, err)
		}
	}
	if n := len(rr.stub.forwardedAsks()) + len(rr.stub.answers) + len(rr.stub.escalates) + len(rr.stub.cancels); n != 0 {
		t.Fatalf("%d refused requests were forwarded", n)
	}
}

// The owner at a shell is not refused by atcd: the ask goes to the console as the owner, which answers its 403. No
// file is read for it.
func TestLocalRequestsOfTheOwnerAtAShellReachTheConsole(t *testing.T) {
	rr := startRequests(t, false, "", "")
	rr.stub.askErr = protocol.OwnerAsksNone()
	secret := rr.file(t, ".ssh/id_rsa", []byte("not a key\n"))
	_, err := rr.askWith(secret, "missing.txt")
	refused := refusalOf(t, err)
	if refused.Detail.Code != protocol.CodeForbidden || !strings.Contains(refused.Detail.Message, "asks none") {
		t.Fatalf("refusal = %v", refused)
	}
	asks := rr.stub.forwardedAsks()
	if len(asks) != 1 || asks[0].From != (protocol.SendFrom{Kind: protocol.FromOwner}) || len(asks[0].Attachments) != 0 {
		t.Fatalf("forwarded = %+v", asks)
	}
	if len(rr.stub.uploaded()) != 0 {
		t.Fatal("a file of the owner was uploaded")
	}
	id := protocol.NewULID()
	if _, err := rr.client.AnswerRequest(context.Background(), id, protocol.RequestAnswerBody{Option: "SQLite"}); err != nil {
		t.Fatal(err)
	}
	if got := rr.stub.answers[id]; got.From != (protocol.SendFrom{Kind: protocol.FromOwner}) {
		t.Fatalf("the answer was forwarded as %+v", got.From)
	}
	if _, err := rr.client.EscalateRequest(context.Background(), id, protocol.RequestEscalateBody{}); err != nil {
		t.Fatal(err)
	}
	if _, err := rr.client.CancelRequest(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if rr.stub.escalates[id].From.Kind != protocol.FromOwner || rr.stub.cancels[id].From.Kind != protocol.FromOwner {
		t.Fatal("an escalation or a cancel of the owner was not forwarded as the owner")
	}
}

// A session with no lane yet cannot ask, and is not taken for the owner.
func TestLocalAskOfASessionWithNoLaneIsUnavailable(t *testing.T) {
	rr := startRequests(t, true, "", "work")
	f := rr.file(t, "work/note.txt", []byte("hi\n"))
	_, err := rr.askWith(f)
	refused := refusalOf(t, err)
	if refused.Detail.Code != protocol.CodeUnavailable || refused.RetryAfter != 5*time.Second || !strings.Contains(refused.Detail.Message, "no lane") {
		t.Fatalf("refusal = %v (wait %s)", refused, refused.RetryAfter)
	}
	if len(rr.stub.forwardedAsks()) != 0 || len(rr.stub.uploaded()) != 0 {
		t.Fatal("something was forwarded for a session with no lane")
	}
}

// What the console refuses an ask for reaches the asker as it was said.
func TestLocalAskPassesOnTheConsolesRefusals(t *testing.T) {
	rr := startRequests(t, true, protocol.NewULID(), "work")
	for _, tc := range []struct {
		err    error
		status int
		code   string
		wait   time.Duration
	}{
		{protocol.NewError(protocol.CodeLimitReached, "10 requests in the last hour").WaitFor(90 * time.Second), http.StatusTooManyRequests, protocol.CodeLimitReached, 90 * time.Second},
		{protocol.NewError(protocol.CodeLaneEnded, "this lane ended"), http.StatusConflict, protocol.CodeLaneEnded, 0},
		{protocol.NewError(protocol.CodeStaleEpoch, "stale"), http.StatusServiceUnavailable, protocol.CodeUnavailable, 5 * time.Second},
	} {
		rr.stub.askErr = tc.err
		_, err := rr.askWith()
		refused := refusalOf(t, err)
		if refused.Status != tc.status || refused.Detail.Code != tc.code || refused.RetryAfter != tc.wait {
			t.Errorf("refusal = %d %s wait %s, want %d %s wait %s", refused.Status, refused.Detail.Code, refused.RetryAfter, tc.status, tc.code, tc.wait)
		}
	}
}

// A relative path is read against the working directory of the asking session, not the one of the process that
// calls atcd; the snapshots are uploaded as the asker, and the ask names the IDs the console gave.
func TestLocalAskReadsARelativePathAgainstTheSessionsDirectory(t *testing.T) {
	lane := protocol.NewULID()
	rr := startRequests(t, true, lane, "work")
	note := []byte("# Design\n\nUse SQLite.\n")
	rr.file(t, "work/notes.md", note)
	rr.file(t, "work/sub/page.html", []byte("<html><body>hi</body></html>"))
	absolute := rr.file(t, "elsewhere/plan.txt", []byte("the plan\n"))
	if _, err := os.Stat("notes.md"); err == nil {
		t.Fatal("the test's own directory holds notes.md")
	}

	got, err := rr.askWith("notes.md", "sub/page.html", absolute)
	if err != nil {
		t.Fatal(err)
	}
	uploads := rr.stub.uploaded()
	if len(uploads) != 1 || len(uploads[0]) != 3 {
		t.Fatalf("uploads = %+v", uploads)
	}
	if u := uploads[0]; u[0].name != "notes.md" || !bytes.Equal(u[0].data, note) || u[1].name != "page.html" || u[2].name != "plan.txt" {
		t.Fatalf("uploaded %q %q %q", u[0].name, u[1].name, u[2].name)
	}
	if rr.stub.uploaders[0] != (protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 3}) {
		t.Fatalf("uploaded as %+v", rr.stub.uploaders[0])
	}
	asks := rr.stub.forwardedAsks()
	if len(asks) != 1 || len(asks[0].Attachments) != 3 || got.RequestID != asks[0].ID {
		t.Fatalf("asks = %+v", asks)
	}
}

// A relative path of a session whose directory discovery does not know is refused, and nothing is guessed.
func TestLocalAskRefusesARelativePathWhenTheDirectoryIsUnknown(t *testing.T) {
	rr := startRequests(t, true, protocol.NewULID(), "")
	rr.file(t, "work/notes.md", []byte("x\n"))
	_, err := rr.askWith("notes.md")
	if !protocol.IsCode(err, protocol.CodeInvalid) || !strings.Contains(err.Error(), "working directory") {
		t.Fatalf("error = %v", err)
	}
	if len(rr.stub.forwardedAsks()) != 0 {
		t.Fatal("the ask was forwarded")
	}
}

// A refused file refuses the whole ask, names the path, and nothing is uploaded or forwarded.
func TestLocalAskRefusesWhatMayNotBeAttachedAndSendsNothing(t *testing.T) {
	rr := startRequests(t, true, protocol.NewULID(), "work")
	fine := rr.file(t, "work/fine.txt", []byte("fine\n"))
	elsewhere := t.TempDir()

	type refusal struct {
		name, path string
		code       string
	}
	var cases []refusal
	for _, name := range []string{".env", ".env.local", "x.key", "cert.pem", "auth.json", "id_ed25519", "id_rsa.pub"} {
		cases = append(cases, refusal{"name " + name, rr.file(t, filepath.Join("work", name), []byte("secret\n")), protocol.CodeForbidden})
	}
	for _, dir := range protocol.RefusedDirectories {
		target := rr.file(t, filepath.Join(dir, "notes.txt"), []byte("inside\n"))
		cases = append(cases, refusal{"under " + dir, target, protocol.CodeForbidden})
		link := filepath.Join(elsewhere, "link-"+strings.ReplaceAll(dir, "/", "_"))
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, refusal{"a link to a file under " + dir, link, protocol.CodeForbidden})
		dirLink := filepath.Join(elsewhere, "dir-"+strings.ReplaceAll(dir, "/", "_"))
		if err := os.Symlink(filepath.Dir(target), dirLink); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, refusal{"a link to " + dir, filepath.Join(dirLink, "notes.txt"), protocol.CodeForbidden})
	}
	cases = append(cases, refusal{"a link to a secret name", func() string {
		link := filepath.Join(elsewhere, "innocent.txt")
		if err := os.Symlink(rr.file(t, "work/id_rsa", []byte("k\n")), link); err != nil {
			t.Fatal(err)
		}
		return link
	}(), protocol.CodeForbidden})
	fifo := filepath.Join(rr.work, "pipe.txt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	cases = append(cases,
		refusal{"a directory", rr.work, protocol.CodeInvalid},
		refusal{"a FIFO", fifo, protocol.CodeInvalid},
		refusal{"an empty file", rr.file(t, "work/empty.txt", nil), protocol.CodeInvalid},
		refusal{"a missing file", filepath.Join(rr.work, "missing.txt"), protocol.CodeInvalid},
		refusal{"a type off the list", rr.file(t, "work/blob.txt", []byte("\x00\x01\x02binary\xff")), protocol.CodeInvalid},
		refusal{"an 11 MiB file", rr.file(t, "work/big.txt", bytes.Repeat([]byte("a"), 11<<20)), protocol.CodeTooLarge},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := rr.askWith(fine, tc.path)
			refused := refusalOf(t, err)
			if refused.Detail.Code != tc.code {
				t.Fatalf("refusal = %v, want %s", refused, tc.code)
			}
			if !strings.Contains(refused.Detail.Message, tc.path) {
				t.Errorf("the refusal does not name the path %s: %s", tc.path, refused.Detail.Message)
			}
		})
	}
	if n := len(rr.stub.uploaded()); n != 0 {
		t.Fatalf("%d uploads although a file of every ask was refused", n)
	}
	if n := len(rr.stub.forwardedAsks()); n != 0 {
		t.Fatalf("%d asks were forwarded although a file of every ask was refused", n)
	}
}

// A request carries at most 5 files and 25 MiB together, counted before anything is uploaded.
func TestLocalAskRefusesASixthFileAndMoreThan25MiB(t *testing.T) {
	rr := startRequests(t, true, protocol.NewULID(), "work")
	var six []string
	for i := 0; i < 6; i++ {
		six = append(six, rr.file(t, filepath.Join("work", "f"+string(rune('a'+i))+".txt"), []byte("x\n")))
	}
	if _, err := rr.askWith(six...); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatalf("six files: %v", err)
	}
	big := bytes.Repeat([]byte("a"), 10<<20)
	files := []string{
		rr.file(t, "work/one.txt", big), rr.file(t, "work/two.txt", big), rr.file(t, "work/three.txt", bytes.Repeat([]byte("a"), 6<<20)),
	}
	_, err := rr.askWith(files...)
	if !protocol.IsCode(err, protocol.CodeTooLarge) || !strings.Contains(err.Error(), "25 MiB") {
		t.Fatalf("26 MiB: %v", err)
	}
	if len(rr.stub.uploaded()) != 0 || len(rr.stub.forwardedAsks()) != 0 {
		t.Fatal("something left the machine")
	}
	// Five files and 25 MiB exactly are fine.
	files[2] = rr.file(t, "work/three.txt", bytes.Repeat([]byte("a"), 5<<20))
	if _, err := rr.askWith(files...); err != nil {
		t.Fatalf("25 MiB: %v", err)
	}
}

// What is uploaded is the file as atcd read it; a file changed after the ask changes nothing the owner sees.
func TestLocalAskUploadsTheSnapshotOfAFileChangedAfterwards(t *testing.T) {
	rr := startRequests(t, true, protocol.NewULID(), "work")
	original := []byte("the file as it was asked about\n")
	path := rr.file(t, "work/state.txt", original)
	rr.stub.mu.Lock()
	rr.stub.duringUpload = func() {
		if err := os.WriteFile(path, []byte("rewritten after the ask\n"), 0o600); err != nil {
			t.Error(err)
		}
	}
	rr.stub.mu.Unlock()
	if _, err := rr.askWith(path); err != nil {
		t.Fatal(err)
	}
	uploads := rr.stub.uploaded()
	if len(uploads) != 1 || !bytes.Equal(uploads[0][0].data, original) {
		t.Fatalf("uploaded %q", uploads)
	}
}

// Sends use the same check: the wider list refuses what a send never refused, and markdown and HTML go.
func TestLocalSendUsesTheSharedAttachmentCheck(t *testing.T) {
	rr := startRequests(t, true, protocol.NewULID(), "work")
	ctx := context.Background()
	for _, name := range []string{"work/.env", "work/cert.pem", "work/id_ed25519", ".config/app/settings.txt", ".ssh/notes.txt"} {
		path := rr.file(t, name, []byte("x\n"))
		_, err := rr.client.Send(ctx, localapi.SendRequest{SendBody: send("owner", "hi"), Attach: []string{path}})
		if !protocol.IsCode(err, protocol.CodeForbidden) {
			t.Errorf("a send of %s: %v", name, err)
		}
	}
	md := rr.file(t, "work/notes.md", []byte("# hi\n"))
	html := rr.file(t, "work/page.html", []byte("<html><body>hi</body></html>"))
	if _, err := rr.client.Send(ctx, localapi.SendRequest{SendBody: send("owner", "hi"), Attach: []string{md, html}}); err != nil {
		t.Fatalf("a send of markdown and HTML: %v", err)
	}
	uploads := rr.stub.uploaded()
	if len(uploads) != 1 || len(uploads[0]) != 2 {
		t.Fatalf("uploads = %+v", uploads)
	}
	// A send still takes a relative path to be a mistake.
	if _, err := rr.client.Send(ctx, localapi.SendRequest{SendBody: send("owner", "hi"), Attach: []string{"notes.md"}}); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("a relative path of a send: %v", err)
	}
	// A file atcd delivered is attached again by a send, and refused by an ask.
	delivered := filepath.Join(rr.paths.Dir, "attachments", protocol.NewULID(), "shot.txt")
	if err := os.MkdirAll(filepath.Dir(delivered), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(delivered, []byte("delivered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rr.client.Send(ctx, localapi.SendRequest{SendBody: send("owner", "hi"), Attach: []string{delivered}}); err != nil {
		t.Fatalf("a send of a delivered file: %v", err)
	}
	if _, err := rr.askWith(delivered); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Fatalf("an ask of a delivered file: %v", err)
	}
}
