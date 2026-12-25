package messaging_test

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Every address form of messaging.md reaches the sessions it names, and the stored message says who sent it, to
// whom, and how the sender wrote the address.
func TestEveryAddressFormReachesItsRecipients(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	p := r.project("ropeshift")
	coord := r.session(alpha, seat{provider: store.ProviderCodex, name: "ropeshift-coord", role: store.RoleCoordinator, project: p.ID})
	workerA := r.session(alpha, seat{name: "worker-a", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/a.sock"})
	workerB := r.session(alpha, seat{name: "worker-b", role: store.RoleWorker, project: p.ID, tmux: true})
	setup := r.codex(gamma, "infra-setup")
	sender := r.claude(alpha, "sender")

	cases := []struct {
		name    string
		from    string
		address string
		want    []string // recipient lanes
	}{
		{"a lane", sender.LaneID, "lane:" + setup.LaneID, []string{setup.LaneID}},
		{"a name on any machine", sender.LaneID, "name:infra-setup", []string{setup.LaneID}},
		{"a name on a machine", sender.LaneID, "name:infra-setup@gamma", []string{setup.LaneID}},
		{"the coordinator of a project", sender.LaneID, "coordinator:ropeshift", []string{coord.LaneID}},
		{"a project, from outside it", sender.LaneID, "project:ropeshift", []string{coord.LaneID, workerA.LaneID, workerB.LaneID}},
		{"a project, from inside it, excludes the sender", workerA.LaneID, "project:ropeshift", []string{coord.LaneID, workerB.LaneID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := alpha.as(tc.from, to(tc.address, "hello "+tc.name))
			if err != nil {
				t.Fatal(err)
			}
			var lanes []string
			for _, sent := range got.Messages {
				lanes = append(lanes, sent.LaneID)
				if sent.State != store.MsgQueued || sent.To != "lane:"+sent.LaneID || sent.ExpiresAt == 0 {
					t.Errorf("sent = %+v", sent)
				}
				m := r.stored(sent.ID)
				if m.Address != tc.address || m.FromKind != store.FromSession || m.FromID != tc.from || m.Kind != store.MsgInstruction ||
					m.ThreadID != sent.ID || m.SenderSeq < 1 || *m.ToGeneration != 1 {
					t.Errorf("stored = %+v", m)
				}
			}
			slices.Sort(lanes)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if !slices.Equal(lanes, want) {
				t.Errorf("recipients = %v, want %v", lanes, want)
			}
			if strings.HasPrefix(tc.address, "project:") != (got.BroadcastID != "") {
				t.Errorf("broadcast ID = %q", got.BroadcastID)
			}
		})
	}

	t.Run("the owner's inbox", func(t *testing.T) {
		got, err := alpha.as(workerA.LaneID, to("owner", "done"))
		if err != nil {
			t.Fatal(err)
		}
		m := r.stored(got.Messages[0].ID)
		if got.Messages[0].To != "owner" || m.State != store.MsgAdmitted || m.ToLaneID != nil || m.Address != "owner" {
			t.Fatalf("message = %+v, reply = %+v", m, got)
		}
	})
}

// A name that two live sessions answer to is refused, and the refusal says how to be exact.
func TestAmbiguousNamesAreRefusedAndMachinesDisambiguate(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	sender := r.claude(alpha, "sender")
	onMS := r.claude(alpha, "reviewer")
	onGamma := r.claude(gamma, "reviewer")
	twinA := r.claude(alpha, "twin")
	r.claude(alpha, "twin")

	_, err := alpha.as(sender.LaneID, to("name:reviewer", "hi"))
	refused := refusedWith(t, err, protocol.CodeAmbiguous)
	if refused.Status != http.StatusConflict || !strings.Contains(refused.Message, "name:reviewer@alpha") ||
		!strings.Contains(refused.Message, "name:reviewer@gamma") || !strings.Contains(refused.Message, "lane:"+onMS.LaneID) {
		t.Errorf("refusal = %+v", refused)
	}
	if got, err := alpha.as(sender.LaneID, to("name:reviewer@gamma", "hi")); err != nil || got.Messages[0].LaneID != onGamma.LaneID {
		t.Errorf("name@gamma = %+v, %v", got, err)
	}
	if got, err := alpha.as(sender.LaneID, to("name:reviewer@alpha", "hi")); err != nil || got.Messages[0].LaneID != onMS.LaneID {
		t.Errorf("name@alpha = %+v, %v", got, err)
	}
	// Two sessions of one machine with one name stay ambiguous with the machine, and the lane is the way out.
	_, err = alpha.as(sender.LaneID, to("name:twin@alpha", "hi"))
	refusedWith(t, err, protocol.CodeAmbiguous)
	if got, err := alpha.as(sender.LaneID, to("lane:"+twinA.LaneID, "hi")); err != nil || got.Messages[0].LaneID != twinA.LaneID {
		t.Errorf("lane = %+v, %v", got, err)
	}
	// The sender's own name does not count against it: a session that asks for its own name reaches the other.
	r.claude(gamma, "sender")
	if got, err := alpha.as(sender.LaneID, to("name:sender", "hi")); err != nil || got.Messages[0].LaneID == sender.LaneID {
		t.Errorf("name of the sender = %+v, %v", got, err)
	}
	// A name with a different case is found when nothing matches exactly.
	if got, err := alpha.as(sender.LaneID, to("name:REVIEWER@gamma", "hi")); err != nil || got.Messages[0].LaneID != onGamma.LaneID {
		t.Errorf("case-insensitive name = %+v, %v", got, err)
	}
}

// An address that names nothing, or a recipient that cannot take a message, is refused with the code that says why.
func TestRefusalsOfAddressesAndRecipients(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	sender := r.claude(alpha, "sender")
	lonely := r.session(alpha, seat{name: "lonely", role: store.RoleWorker, project: p.ID})
	r.project("empty")
	ended := r.claude(alpha, "gone")
	if _, _, err := r.st.EndSession(r.ctx(), ended.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	mute := r.session(alpha, seat{name: "mute"}) // Claude with no socket and no pane
	hollow := r.session(alpha, seat{provider: store.ProviderCodex, name: "hollow", noThread: true})
	starting := r.session(alpha, seat{provider: store.ProviderCodex, name: "newcomer", noThread: true, state: store.StateStarting})

	for _, tc := range []struct {
		name, address, code string
	}{
		{"an unknown lane", "lane:" + protocol.NewULID(), protocol.CodeNotFound},
		{"a lane that is no ID", "lane:nonsense", protocol.CodeNotFound},
		{"an unknown name", "name:nobody", protocol.CodeNotFound},
		{"an unknown project", "project:nothing", protocol.CodeNotFound},
		{"a project with no other live session", "project:ropeshift", protocol.CodeNotFound},
		{"a project with no coordinator", "coordinator:ropeshift", protocol.CodeNotFound},
		{"an empty project", "project:empty", protocol.CodeNotFound},
		{"a session that ended", "lane:" + ended.LaneID, protocol.CodeLaneEnded},
		{"a session itself", "lane:" + sender.LaneID, protocol.CodeInvalid},
		{"a Claude session with no socket and no pane", "lane:" + mute.LaneID, protocol.CodeUndeliverable},
		{"a Codex session with no thread", "lane:" + hollow.LaneID, protocol.CodeUndeliverable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := alpha.as(sender.LaneID, to(tc.address, "hi"))
			refusedWith(t, err, tc.code)
		})
	}
	// A session that is starting has no thread yet and is not refused: the message waits for it.
	if _, err := alpha.as(sender.LaneID, to("lane:"+starting.LaneID, "hi")); err != nil {
		t.Errorf("a starting session: %v", err)
	}
	// A coordinator cannot message itself by its project.
	coord := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	_, err := alpha.as(coord.LaneID, to("coordinator:ropeshift", "hi"))
	refusedWith(t, err, protocol.CodeInvalid)
	_ = lonely
}

// A daemon speaks only for a live session of its own machine, and only in its current epoch.
func TestSenderIdentityIsCheckedAgainstTheConsole(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	mine := r.claude(alpha, "mine")
	theirs := r.claude(gamma, "theirs")
	gone := r.claude(alpha, "gone")
	if _, _, err := r.st.EndSession(r.ctx(), gone.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}

	_, err := alpha.as(theirs.LaneID, to("lane:"+mine.LaneID, "hi"))
	refusedWith(t, err, protocol.CodeForbidden)
	_, err = alpha.as(protocol.NewULID(), to("lane:"+mine.LaneID, "hi"))
	refusedWith(t, err, protocol.CodeForbidden)
	_, err = alpha.as(gone.LaneID, to("lane:"+mine.LaneID, "hi"))
	refusedWith(t, err, protocol.CodeLaneEnded)

	stale := *alpha
	stale.epoch++
	_, err = stale.as(mine.LaneID, to("lane:"+theirs.LaneID, "hi"))
	refusedWith(t, err, protocol.CodeStaleEpoch)

	// The owner speaks through a daemon too, and is stored under the configured login, whatever it looked like.
	got, err := alpha.asOwner(to("lane:"+mine.LaneID, "from the shell"))
	if err != nil {
		t.Fatal(err)
	}
	if m := r.stored(got.Messages[0].ID); m.FromKind != store.FromOwner || m.FromID != ownerLogin {
		t.Errorf("message = %+v", m)
	}
}

// A project broadcast reaches the sessions that can receive, and names the ones that cannot.
func TestBroadcastSkipsSessionsThatCannotReceive(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	coord := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	good := r.session(alpha, seat{name: "good", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/good.sock"})
	deaf := r.session(alpha, seat{name: "deaf", role: store.RoleWorker, project: p.ID})
	r.pending(alpha, p.ID)

	got, err := alpha.as(coord.LaneID, to("project:ropeshift", "stand by"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || got.Messages[0].LaneID != good.LaneID {
		t.Fatalf("messages = %+v", got.Messages)
	}
	if len(got.Skipped) != 1 || got.Skipped[0].LaneID != deaf.LaneID || !strings.Contains(got.Skipped[0].Reason, "no messaging socket") {
		t.Fatalf("skipped = %+v", got.Skipped)
	}
	// Every recipient has a message of its own, and they share the broadcast.
	if m := r.stored(got.Messages[0].ID); m.BroadcastID == nil || *m.BroadcastID != got.BroadcastID {
		t.Errorf("message = %+v", m)
	}
}

// A reply goes to the sender of the message it answers, joins its thread, and settles it; only the recipient may
// reply.
func TestRepliesJoinThreadsAndSettleTheirParent(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	coord := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/worker.sock"})
	bystander := r.claude(alpha, "bystander")

	first, err := alpha.as(coord.LaneID, to("lane:"+worker.LaneID, "please review"))
	if err != nil {
		t.Fatal(err)
	}
	parent := first.Messages[0].ID
	// atcd took it, as a delivery would have.
	if _, _, err := r.st.TransitionMessage(r.ctx(), parent, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}

	_, err = alpha.as(bystander.LaneID, protocol.SendBody{ReplyTo: parent, Body: "I know best"})
	refusedWith(t, err, protocol.CodeForbidden)
	_, err = alpha.as(coord.LaneID, protocol.SendBody{ReplyTo: parent, Body: "the sender cannot answer itself"})
	refusedWith(t, err, protocol.CodeForbidden)
	_, err = alpha.as(worker.LaneID, protocol.SendBody{ReplyTo: protocol.NewULID(), Body: "to nothing"})
	refusedWith(t, err, protocol.CodeNotFound)

	answer, err := alpha.as(worker.LaneID, protocol.SendBody{ID: protocol.NewULID(), ReplyTo: parent, Body: "approved"})
	if err != nil {
		t.Fatal(err)
	}
	reply := r.stored(answer.Messages[0].ID)
	if reply.ToLaneID == nil || *reply.ToLaneID != coord.LaneID || reply.Kind != store.MsgAnswer || reply.ThreadID != first.ThreadID ||
		reply.ReplyTo == nil || *reply.ReplyTo != parent {
		t.Errorf("reply = %+v", reply)
	}
	if answer.ThreadID != first.ThreadID {
		t.Errorf("thread = %s, want %s", answer.ThreadID, first.ThreadID)
	}
	if settled := r.stored(parent); settled.State != store.MsgReplied || settled.Reply == nil || *settled.Reply != "approved" {
		t.Errorf("the message answered = %+v", settled)
	}

	// A reply to a message to the owner is the owner's, and goes back to the session that wrote.
	ask, err := alpha.as(coord.LaneID, protocol.SendBody{To: "owner", Body: "may I merge?"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = alpha.as(worker.LaneID, protocol.SendBody{ReplyTo: ask.Messages[0].ID, Body: "I am not the owner"})
	refusedWith(t, err, protocol.CodeForbidden)
	ownerReply := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: ask.Messages[0].ID, Body: "yes"})
	if ownerReply.StatusCode != http.StatusCreated {
		t.Fatalf("owner reply = %d %s", ownerReply.StatusCode, ownerReply.Body)
	}
	var sent protocol.SendReply
	ownerReply.json(t, &sent)
	if m := r.stored(sent.Messages[0].ID); *m.ToLaneID != coord.LaneID || m.FromKind != store.FromOwner || m.ThreadID != ask.ThreadID {
		t.Errorf("the owner's reply = %+v", m)
	}
	if settled := r.stored(ask.Messages[0].ID); settled.State != store.MsgReplied {
		t.Errorf("the owner's message answered = %+v", settled)
	}
}

// A message from the console cannot be answered, and a project reply is no reply.
func TestRepliesToTheConsoleAndToProjectsAreRefused(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	other := r.session(alpha, seat{name: "other", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/o.sock"})

	notice, _, err := r.st.CreateMessage(r.ctx(), store.NewMessage{
		Address: "lane:" + worker.LaneID, ToLaneID: worker.LaneID, FromKind: store.FromSystem, FromID: "console", SenderSeq: 1,
		Kind: store.MsgNotice, Body: "stop at a clean point",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = alpha.as(worker.LaneID, protocol.SendBody{ReplyTo: notice.ID, Body: "ok"})
	refusedWith(t, err, protocol.CodeInvalid)
	_, err = alpha.as(worker.LaneID, protocol.SendBody{ReplyTo: notice.ID, To: "project:ropeshift", Body: "ok"})
	refusedWith(t, err, protocol.CodeInvalid)
	_ = other
}

// A retry with the ID of a stored message sends once.
func TestRetriesSendOnce(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	sender := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/b.sock"})
	a := r.session(alpha, seat{name: "a", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/a.sock"})
	r.session(alpha, seat{name: "b", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/b2.sock"})
	intruder := r.claude(alpha, "intruder")

	one := to("lane:"+a.LaneID, "once")
	first, err := alpha.as(sender.LaneID, one)
	if err != nil || first.Duplicate {
		t.Fatalf("first = %+v, %v", first, err)
	}
	again, err := alpha.as(sender.LaneID, one)
	if err != nil || !again.Duplicate || again.Messages[0].ID != first.Messages[0].ID {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	if open, _ := r.st.ListOpenMessages(r.ctx(), a.LaneID); len(open) != 1 {
		t.Errorf("open messages = %d, want 1", len(open))
	}
	_, err = alpha.as(intruder.LaneID, one)
	refusedWith(t, err, protocol.CodeInvalid)

	cast := to("project:ropeshift", "everyone")
	b1, err := alpha.as(sender.LaneID, cast)
	if err != nil || len(b1.Messages) != 2 {
		t.Fatalf("broadcast = %+v, %v", b1, err)
	}
	b2, err := alpha.as(sender.LaneID, cast)
	if err != nil || !b2.Duplicate || len(b2.Messages) != 2 || b2.BroadcastID != b1.BroadcastID {
		t.Fatalf("broadcast retry = %+v, %v", b2, err)
	}
	if n, _ := r.st.CountBroadcasts(r.ctx(), sender.LaneID, 0); n != 1 {
		t.Errorf("broadcasts = %d, want 1", n)
	}

	// Without an ID the console makes one, and every send is its own.
	x, err := alpha.as(sender.LaneID, protocol.SendBody{To: "lane:" + a.LaneID, Body: "no id"})
	y, err2 := alpha.as(sender.LaneID, protocol.SendBody{To: "lane:" + a.LaneID, Body: "no id"})
	if err != nil || err2 != nil || x.Messages[0].ID == y.Messages[0].ID {
		t.Fatalf("without an id: %+v %+v %v %v", x, y, err, err2)
	}
	// The sequence of a sender only grows.
	if a, b := r.stored(x.Messages[0].ID), r.stored(y.Messages[0].ID); b.SenderSeq <= a.SenderSeq {
		t.Errorf("sender sequence %d then %d", a.SenderSeq, b.SenderSeq)
	}
}

// Twenty messages from one sender to one session in ten minutes, and no more: the next is refused, with the time to
// wait, and the owner is told once. The owner's own sends are not counted against it.
func TestSenderToTargetGuard(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "chatty")
	target := r.claude(alpha, "target")
	other := r.claude(alpha, "other")

	for i := range store.SenderTargetLimit {
		if _, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, fmt.Sprintf("message %d", i))); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		r.clock.Advance(time.Second)
	}
	_, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "one too many"))
	refused := refusedWith(t, err, protocol.CodeLimitReached)
	if refused.Status != http.StatusTooManyRequests || refused.RetryAfter <= 0 || refused.RetryAfter > store.SenderTargetWindow {
		t.Errorf("refusal = %+v", refused)
	}
	// A refusal stores nothing.
	if n, _ := r.st.CountMessagesToLane(r.ctx(), sender.LaneID, target.LaneID, 0); n != store.SenderTargetLimit {
		t.Errorf("messages = %d", n)
	}
	// Another target is another count, and the owner is not a sender that loops.
	if _, err := alpha.as(sender.LaneID, to("lane:"+other.LaneID, "still free")); err != nil {
		t.Errorf("another target: %v", err)
	}
	for i := range store.SenderTargetLimit + 3 {
		if _, err := alpha.asOwner(to("lane:"+target.LaneID, fmt.Sprintf("owner %d", i))); err != nil {
			t.Fatalf("owner message %d: %v", i, err)
		}
	}

	// The owner was told, once, though the sender tried again.
	_, err = alpha.as(sender.LaneID, to("lane:"+target.LaneID, "and again"))
	refusedWith(t, err, protocol.CodeLimitReached)
	notices := r.notices()
	if len(notices) != 1 || notices[0].Kind != store.MsgNotice || !strings.Contains(notices[0].Body, "chatty") ||
		!strings.Contains(notices[0].Body, "target") {
		t.Fatalf("notices = %+v", notices)
	}

	// The window moves on.
	r.clock.Advance(store.SenderTargetWindow + time.Second)
	if _, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "the window has room")); err != nil {
		t.Errorf("after the window: %v", err)
	}
}

// Sends that arrive together are counted together: of thirty at once to one session, twenty are stored, ten are
// refused, and the sender's sequence numbers are all different. Retries of one message that arrive together store it
// once.
func TestConcurrentSendsAreCountedByTheGuardAndGetDistinctSequences(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "busy")
	target := r.claude(alpha, "target")

	const sends = 30
	var wg sync.WaitGroup
	errs := make([]error, sends)
	for i := range sends {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = alpha.as(sender.LaneID, to("lane:"+target.LaneID, fmt.Sprintf("message %d", i)))
		}()
	}
	wg.Wait()
	stored, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			stored++
		case protocol.IsCode(err, protocol.CodeLimitReached):
			refused++
		default:
			t.Fatalf("a concurrent send failed in a way that is no limit: %v", err)
		}
	}
	if stored != store.SenderTargetLimit || refused != sends-store.SenderTargetLimit {
		t.Fatalf("stored %d and refused %d of %d concurrent sends, want %d and %d", stored, refused, sends, store.SenderTargetLimit, sends-store.SenderTargetLimit)
	}
	open, err := r.st.ListOpenMessages(r.ctx(), target.LaneID)
	if err != nil || len(open) != store.SenderTargetLimit {
		t.Fatalf("open messages = %d, %v", len(open), err)
	}
	seqs := map[int64]bool{}
	for _, m := range open {
		seqs[m.SenderSeq] = true
	}
	if len(seqs) != store.SenderTargetLimit {
		t.Errorf("%d different sequence numbers among %d messages", len(seqs), len(open))
	}

	// The same message sent by several at once is stored once.
	same := to("lane:"+r.claude(alpha, "other").LaneID, "once")
	var created atomic.Int32
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got, err := alpha.as(sender.LaneID, same); err == nil && !got.Duplicate {
				created.Add(1)
			}
		}()
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Errorf("%d of 8 concurrent retries created the message", created.Load())
	}
}

// notices lists the console's own messages in the owner's inbox.
func (r *rig) notices() []store.Message {
	r.t.Helper()
	inbox, err := r.st.ListInbox(r.ctx(), 100)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []store.Message
	for _, m := range inbox {
		if m.FromKind == store.FromSystem {
			out = append(out, m)
		}
	}
	return out
}

// Five project broadcasts per sender per hour.
func TestBroadcastGuard(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	boss := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	r.session(alpha, seat{name: "w", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})

	for i := range store.BroadcastLimit {
		if _, err := alpha.as(boss.LaneID, to("project:ropeshift", fmt.Sprintf("broadcast %d", i))); err != nil {
			t.Fatalf("broadcast %d: %v", i, err)
		}
	}
	_, err := alpha.as(boss.LaneID, to("project:ropeshift", "one too many"))
	refused := refusedWith(t, err, protocol.CodeLimitReached)
	if refused.RetryAfter <= 0 {
		t.Errorf("refusal = %+v", refused)
	}
	if _, err := alpha.as(boss.LaneID, to("coordinator:nothing", "not a broadcast")); protocol.IsCode(err, protocol.CodeLimitReached) {
		t.Errorf("a direct message was held to the broadcast limit")
	}
	if got, err := alpha.asOwner(to("project:ropeshift", "the owner may")); err != nil || len(got.Messages) != 2 {
		t.Errorf("owner broadcast = %+v, %v", got, err)
	}
	r.clock.Advance(store.BroadcastWindow + time.Second)
	if _, err := alpha.as(boss.LaneID, to("project:ropeshift", "an hour later")); err != nil {
		t.Errorf("after the hour: %v", err)
	}
}

// A body is 1 to 8192 bytes, counted after credentials are taken out, and no message is stored for one that is not.
func TestBodySize(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	target := r.claude(alpha, "target")
	address := "lane:" + target.LaneID

	if _, err := alpha.as(sender.LaneID, to(address, strings.Repeat("x", protocol.MaxMessageBody))); err != nil {
		t.Errorf("a body of 8 KiB: %v", err)
	}
	over := strings.Repeat("x", protocol.MaxMessageBody+1)
	// The link client refuses a body it knows is too large before the console sees it; the console does too.
	_, err := alpha.as(sender.LaneID, to(address, over))
	refusedWith(t, err, protocol.CodeInvalid)
	posted := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: address, Body: over})
	if posted.StatusCode != http.StatusRequestEntityTooLarge || posted.code() != protocol.CodeTooLarge {
		t.Errorf("owner post of 8193 bytes = %d %s", posted.StatusCode, posted.Body)
	}
	if posted := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: address, Body: "  \n"}); posted.StatusCode != http.StatusBadRequest {
		t.Errorf("owner post of nothing = %d %s", posted.StatusCode, posted.Body)
	}
	// The placeholder that replaces a credential is longer than a short one, so a body that fits when it is sent
	// may not fit when it is stored: it is refused for its size, and nothing is stored.
	snug := strings.Repeat("x", protocol.MaxMessageBody-21) + " AKIA" + "ABCDEFGHIJKLMNOP"
	posted = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: address, Body: snug})
	if posted.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("a body that outgrows the limit after redaction = %d %s", posted.StatusCode, posted.Body)
	}
}

// Text that has the shape of a credential never reaches the store, in the message or in an event.
// The fake credentials are written in two parts so that secret scanners do not flag them.
func TestCredentialsAreRedactedBeforeStoring(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	target := r.claude(alpha, "target")
	secrets := []string{
		"sk-ant-api03-" + strings.Repeat("a1B2", 12),
		"ghp_" + strings.Repeat("Z9y8", 10),
		"AKIA" + "ABCDEFGHIJKLMNOP",
		"xoxb" + "-1234567890-abcdefghijklmnop",
		strings.Repeat("0123456789abcdef", 4),
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
		"lab-join-1." + strings.Repeat("Ab3_", 20),
		"hunter2hunter2hunter2",
	}
	body := fmt.Sprintf("keys: %s %s %s %s\nowner token %s\njwt %s\njoin %s\nAPI_KEY=%s\nBearer %s end\n-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaA==\n-----END OPENSSH PRIVATE KEY-----\nplain text stays",
		secrets[0], secrets[1], secrets[2], secrets[3], secrets[4], secrets[5], secrets[6], secrets[7], strings.Repeat("tok", 10))
	got, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, body))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Redacted {
		t.Error("the answer does not say the body was redacted")
	}
	m := r.stored(got.Messages[0].ID)
	for _, secret := range append(secrets, strings.Repeat("tok", 10), "b3BlbnNzaA==") {
		if strings.Contains(m.Body, secret) {
			t.Errorf("the stored body still holds %q:\n%s", secret, m.Body)
		}
	}
	for _, want := range []string{"[redacted:anthropic_key]", "[redacted:github_token]", "[redacted:aws_access_key]", "[redacted:slack_token]",
		"[redacted:hex_secret]", "[redacted:jwt]", "[redacted:join_string]", "[redacted:private_key]", "plain text stays"} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("the stored body lacks %q:\n%s", want, m.Body)
		}
	}
	// Desired state carries the redacted text, and the log holds no body at all.
	for _, item := range alpha.desired().Messages {
		for _, secret := range secrets {
			if strings.Contains(item.Body, secret) {
				t.Errorf("desired state holds %q", secret)
			}
		}
	}
	events := r.owner.get("/v1/events?limit=1000")
	if events.StatusCode != http.StatusOK || strings.Contains(string(events.Body), "plain text stays") || strings.Contains(string(events.Body), "AKIA") {
		t.Errorf("the event log holds the body: %d", events.StatusCode)
	}

	clean, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "nothing secret here, token_count: 12345678901234"))
	if err != nil || clean.Redacted {
		t.Errorf("a clean body = %+v, %v", clean, err)
	}
}

func TestRedact(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
		changed        bool
	}{
		{"plain text", "please review the diff of PR 12", "please review the diff of PR 12", false},
		{"a git commit", "see 5e1ea3a and 9fceb02d6e1c3c4ca4bf7f2a0c9e5a2c1d3b4a5f", "see 5e1ea3a and 9fceb02d6e1c3c4ca4bf7f2a0c9e5a2c1d3b4a5f", false},
		{"a number set to a token name", "max_tokens=1000000 and token_count: 123456789012", "max_tokens=1000000 and token_count: 123456789012", false},
		{"an anthropic key", "use sk-ant" + "-api03-abcdefghijklmnopqrstuvwxyz0123 now", "use [redacted:anthropic_key] now", true},
		{"a github token", "ghp" + "_abcdefghijklmnopqrstuvwxyz0123456789 pushed", "[redacted:github_token] pushed", true},
		{"a fine-grained github token", "github_pat_" + strings.Repeat("a1", 25), "[redacted:github_token]", true},
		{"an aws key", "AKIA" + "ABCDEFGHIJKLMNOP", "[redacted:aws_access_key]", true},
		{"a bearer header", "Authorization: Bearer abcdefghijklmnopqrstuvwxyz", "Authorization: Bearer [redacted:bearer_token]", true},
		{"an assignment", "export OPENAI_API_KEY=verylongsecretvalue123", "export OPENAI_API_KEY=[redacted:assignment]", true},
		{"a quoted password", `password: "correcthorsebatterystaple"`, `password: "[redacted:assignment]"`, true},
		{"a pem block that never ends", "-----BEGIN PRIVATE KEY-----\nMIIB", "[redacted:private_key]", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := messaging.Redact(tc.in)
			if got != tc.want || changed != tc.changed {
				t.Errorf("Redact(%q) = %q, %v; want %q, %v", tc.in, got, changed, tc.want, tc.changed)
			}
		})
	}
}

// A message that nobody admits expires at its time, and the owner's messages never do.
func TestMessagesExpire(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	target := r.claude(alpha, "target")

	short := to("lane:"+target.LaneID, "soon")
	short.ExpiresInMs = time.Minute.Milliseconds()
	quick, err := alpha.as(sender.LaneID, short)
	if err != nil {
		t.Fatal(err)
	}
	slow, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "later"))
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := alpha.as(sender.LaneID, to("owner", "for you"))
	if err != nil {
		t.Fatal(err)
	}
	if m := r.stored(quick.Messages[0].ID); m.ExpiresAt-m.CreatedAt != time.Minute.Milliseconds() || m.StaleAt-m.CreatedAt != time.Minute.Milliseconds() {
		t.Errorf("stale %d and expiry %d after creation", m.StaleAt-m.CreatedAt, m.ExpiresAt-m.CreatedAt)
	}
	if m := r.stored(slow.Messages[0].ID); m.ExpiresAt-m.CreatedAt != protocol.DefaultMessageExpiry.Milliseconds() ||
		m.StaleAt-m.CreatedAt != protocol.MessageStaleAfter.Milliseconds() {
		t.Errorf("stale %d and expiry %d after creation", m.StaleAt-m.CreatedAt, m.ExpiresAt-m.CreatedAt)
	}

	r.clock.Advance(time.Minute + time.Second)
	r.sweep()
	if m := r.stored(quick.Messages[0].ID); m.State != store.MsgExpired || *m.Reason != store.ReasonTimedOut {
		t.Errorf("the short message = %+v", m)
	}
	if m := r.stored(slow.Messages[0].ID); m.State != store.MsgQueued {
		t.Errorf("the default message = %s", m.State)
	}
	r.clock.Advance(protocol.DefaultMessageExpiry)
	r.sweep()
	if m := r.stored(slow.Messages[0].ID); m.State != store.MsgExpired {
		t.Errorf("the default message after a day = %s", m.State)
	}
	if m := r.stored(inbox.Messages[0].ID); m.State != store.MsgAdmitted {
		t.Errorf("the owner's message after a day = %s", m.State)
	}
	// An expiry outside the bounds is refused.
	for _, ms2 := range []int64{1000, protocol.MaxMessageExpiry.Milliseconds() + 1} {
		bad := to("lane:"+target.LaneID, "x")
		bad.ExpiresInMs = ms2
		if _, err := alpha.as(sender.LaneID, bad); !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("expires_in_ms %d: %v", ms2, err)
		}
	}
}

// A session that ends settles the messages it had open.
func TestMessagesAreSettledWhenTheirSessionEnds(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	target := r.claude(alpha, "target")
	waiting, _ := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "queued"))
	handed, _ := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "handed off"))
	for _, step := range []string{store.MsgAtWorker, store.MsgHandedOff} {
		if _, _, err := r.st.TransitionMessage(r.ctx(), handed.Messages[0].ID, step, store.Transition{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.st.EndSession(r.ctx(), target.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if m := r.stored(waiting.Messages[0].ID); m.State != store.MsgExpired || *m.Reason != store.ReasonGenerationEnded {
		t.Errorf("the queued message = %+v", m)
	}
	if m := r.stored(handed.Messages[0].ID); m.State != store.MsgRefused || *m.Reason != store.ReasonGenerationEnded {
		t.Errorf("the handed-off message = %+v", m)
	}
	// And the ended session is no recipient any more.
	_, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "too late"))
	refusedWith(t, err, protocol.CodeLaneEnded)
}

// Desired state offers a machine the messages its atcd has to deliver, each with its sender's address.
func TestDesiredStateCarriesMessagesWithTheirSenders(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	p := r.project("ropeshift")
	coord := r.session(alpha, seat{provider: store.ProviderCodex, name: "boss", role: store.RoleCoordinator, project: p.ID})
	worker := r.session(gamma, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	driven := r.claude(alpha, "driven")

	fromBoss, err := alpha.as(coord.LaneID, to("lane:"+worker.LaneID, "from the coordinator"))
	if err != nil {
		t.Fatal(err)
	}
	fromDriven, err := alpha.as(driven.LaneID, to("lane:"+worker.LaneID, "from a session with a name"))
	if err != nil {
		t.Fatal(err)
	}
	fromOwner, err := alpha.asOwner(to("lane:"+worker.LaneID, "from the owner"))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]protocol.MessageItem{}
	for _, item := range gamma.desired().Messages {
		byID[item.ID] = item
	}
	boss := byID[fromBoss.Messages[0].ID]
	if boss.From.Address != "coordinator:ropeshift" || boss.From.Provider != "codex" || boss.From.Machine != "alpha" || boss.From.Kind != protocol.FromSession ||
		boss.ThreadID != fromBoss.ThreadID || boss.LaneID != worker.LaneID || boss.Generation != 1 || boss.Body != "from the coordinator" {
		t.Errorf("the coordinator's message = %+v", boss)
	}
	if got := byID[fromDriven.Messages[0].ID].From; got.Address != "name:driven" || got.Provider != "claude" {
		t.Errorf("the driven session's sender = %+v", got)
	}
	if got := byID[fromOwner.Messages[0].ID].From; got.Kind != protocol.FromOwner || got.Name != "the owner" {
		t.Errorf("the owner's sender = %+v", got)
	}
	// A sender that ended is still named, by its lane.
	if _, _, err := r.st.EndSession(r.ctx(), driven.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	for _, item := range gamma.desired().Messages {
		if item.ID == fromDriven.Messages[0].ID && item.From.Address != "lane:"+driven.LaneID {
			t.Errorf("the ended sender = %+v", item.From)
		}
	}

	// A message atcd took is offered again, and one it handed off is not.
	for _, step := range []string{store.MsgAtWorker} {
		if _, _, err := r.st.TransitionMessage(r.ctx(), fromBoss.Messages[0].ID, step, store.Transition{}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Contains(gamma.messageIDs(), fromBoss.Messages[0].ID) {
		t.Error("a message at the worker is not offered again")
	}
	if _, _, err := r.st.TransitionMessage(r.ctx(), fromBoss.Messages[0].ID, store.MsgHandedOff, store.Transition{DeliveredVia: "claude_socket"}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(gamma.messageIDs(), fromBoss.Messages[0].ID) {
		t.Error("a message handed off is still offered")
	}
	// The machine that did not receive any has none.
	if ids := alpha.messageIDs(); len(ids) != 0 {
		t.Errorf("alpha is offered %v", ids)
	}
}

// Messages beyond 300 in an hour for a project wait, queued and out of desired state, until the hour has room.
func TestProjectLimitHoldsMessages(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	p := r.project("ropeshift")
	busy := r.session(gamma, seat{name: "busy", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/busy.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	err := r.st.InTx(r.ctx(), func(tx *store.Tx) error {
		for seq := range int64(store.ProjectMessageLimit) {
			if _, _, err := tx.CreateMessage(r.ctx(), store.NewMessage{
				Address: "lane:" + busy.LaneID, ToLaneID: busy.LaneID, FromKind: store.FromOwner, FromID: ownerLogin, SenderSeq: seq + 1,
				Kind: store.MsgNotice, Body: "chatter",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	held, err := alpha.asOwner(to("lane:"+worker.LaneID, "one past the limit"))
	if err != nil {
		t.Fatal(err)
	}
	if held.Messages[0].State != store.MsgQueued {
		t.Errorf("a held message is %s, want queued", held.Messages[0].State)
	}
	if ids := alpha.messageIDs(); slices.Contains(ids, held.Messages[0].ID) {
		t.Fatal("a message past the project's limit was offered to its machine")
	}
	notices := r.notices()
	if len(notices) != 1 || !strings.Contains(notices[0].Body, "ropeshift") || !strings.Contains(notices[0].Body, "300") {
		t.Fatalf("notices = %+v", notices)
	}

	// While the project is at its limit its machines are told to read desired state again, which shows that the
	// module has seen it saturated.
	waitForRev := func(m *machine, above int64, why string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			if got, _ := r.st.GetMachine(r.ctx(), m.id); got.DesiredRev > above {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal(why)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	other, _ := r.st.GetMachine(r.ctx(), gamma.id)
	waitForRev(gamma, other.DesiredRev, "the module never looked at the saturated project")

	// The hour passes: the earlier messages leave the window, and the machine is told to read desired state again.
	before, _ := r.st.GetMachine(r.ctx(), alpha.id)
	r.clock.Advance(time.Hour + time.Second)
	waitForRev(alpha, before.DesiredRev, "the machine was never told that the held message may go")
	if ids := alpha.messageIDs(); !slices.Contains(ids, held.Messages[0].ID) {
		t.Error("the held message is not offered once the hour has room")
	}
}

// The kill switches of a project hold the messages of its sessions, and a resume lets them go.
func TestKillSwitchesHoldMessagesOfTheirSessions(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	boss := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	free := r.claude(alpha, "free")

	if _, err := r.st.SetPaused(r.ctx(), p.ID, true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	fromBoss, _ := alpha.as(boss.LaneID, to("lane:"+free.LaneID, "from the paused coordinator"))
	fromWorker, _ := alpha.as(worker.LaneID, to("lane:"+free.LaneID, "from the paused worker"))
	fromOwner, _ := alpha.asOwner(to("lane:"+free.LaneID, "the owner is not paused"))
	toWorker, _ := alpha.asOwner(to("lane:"+worker.LaneID, "to a paused project is fine"))
	got := alpha.messageIDs()
	if slices.Contains(got, fromBoss.Messages[0].ID) || slices.Contains(got, fromWorker.Messages[0].ID) {
		t.Fatalf("a paused project's messages were offered: %v", got)
	}
	if !slices.Contains(got, fromOwner.Messages[0].ID) || !slices.Contains(got, toWorker.Messages[0].ID) {
		t.Fatalf("messages that no switch holds were not offered: %v", got)
	}
	before, _ := r.st.GetMachine(r.ctx(), alpha.id)
	if _, err := r.st.SetPaused(r.ctx(), p.ID, false, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if after, _ := r.st.GetMachine(r.ctx(), alpha.id); after.DesiredRev <= before.DesiredRev {
		t.Error("the machine was not told when the project resumed")
	}
	if got := alpha.messageIDs(); !slices.Contains(got, fromBoss.Messages[0].ID) || !slices.Contains(got, fromWorker.Messages[0].ID) {
		t.Errorf("a resumed project's messages were not offered: %v", got)
	}

	// Hands-off holds coordinators and nobody else.
	if err := r.st.SetHandsOff(r.ctx(), true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	cut, _ := alpha.as(boss.LaneID, to("lane:"+free.LaneID, "from a coordinator while hands-off"))
	passes, _ := alpha.as(worker.LaneID, to("lane:"+free.LaneID, "from a worker while hands-off"))
	got = alpha.messageIDs()
	if slices.Contains(got, cut.Messages[0].ID) || !slices.Contains(got, passes.Messages[0].ID) {
		t.Errorf("hands-off held the wrong messages: %v", got)
	}
	if err := r.st.SetHandsOff(r.ctx(), false, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if got := alpha.messageIDs(); !slices.Contains(got, cut.Messages[0].ID) {
		t.Errorf("hands-off off did not release the coordinator's message: %v", got)
	}
}

// The directory lists every address a sender can use, and who can take a message.
func TestDirectory(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	p := r.project("ropeshift")
	r.project("quiet")
	boss := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	twinA := r.claude(alpha, "twin")
	twinB := r.claude(gamma, "twin")
	mute := r.session(alpha, seat{name: "mute"})
	gone := r.claude(alpha, "gone")
	if _, _, err := r.st.EndSession(r.ctx(), gone.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}

	dir, err := alpha.client.Directory(r.ctx(), alpha.epoch)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]protocol.DirectorySession{}
	for _, s := range dir.Sessions {
		by[s.LaneID] = s
	}
	if _, ok := by[gone.LaneID]; ok || len(dir.Sessions) != 4 || dir.Owner != "owner" {
		t.Fatalf("directory = %+v", dir)
	}
	if got := by[boss.LaneID]; !got.CanReceive || got.Route != "claude_socket" || got.Project != "ropeshift" || got.Machine != "alpha" ||
		!slices.Equal(got.Addresses, []string{"coordinator:ropeshift", "handle:" + boss.Handle, "name:boss", "name:boss@alpha", "lane:" + boss.LaneID}) ||
		got.Handle != boss.Handle {
		t.Errorf("coordinator = %+v", got)
	}
	// A name two sessions share is reached through its machine.
	if got := by[twinA.LaneID]; !slices.Equal(got.Addresses, []string{"handle:" + twinA.Handle, "name:twin@alpha", "lane:" + twinA.LaneID}) {
		t.Errorf("twin on alpha = %+v", got.Addresses)
	}
	if got := by[twinB.LaneID]; !slices.Equal(got.Addresses, []string{"handle:" + twinB.Handle, "name:twin@gamma", "lane:" + twinB.LaneID}) {
		t.Errorf("twin on gamma = %+v", got.Addresses)
	}
	if got := by[mute.LaneID]; got.CanReceive || got.Route != "" {
		t.Errorf("mute = %+v", got)
	}
	want := []protocol.DirectoryProject{
		{Slug: "quiet", Broadcast: "project:quiet"},
		{Slug: "ropeshift", Broadcast: "project:ropeshift", Coordinator: "coordinator:ropeshift", Live: 1},
	}
	if !reflect.DeepEqual(dir.Projects, want) {
		t.Errorf("projects = %+v, want %+v", dir.Projects, want)
	}
	stale := *alpha
	stale.epoch++
	if _, err := stale.client.Directory(r.ctx(), stale.epoch); !protocol.IsCode(err, protocol.CodeStaleEpoch) {
		t.Errorf("directory of a stale epoch: %v", err)
	}
	if owner := r.owner.get(protocol.PathOwnerDirectory); owner.StatusCode != http.StatusOK || !strings.Contains(string(owner.Body), "coordinator:ropeshift") {
		t.Errorf("owner directory = %d %s", owner.StatusCode, owner.Body)
	}
}

// The owner's inbox, the threads and the message routes, behind the owner's gate.
func TestOwnerInboxAndThreads(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	boss := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})

	ask, err := alpha.as(boss.LaneID, protocol.SendBody{To: "owner", Body: "may I launch a worker on beta?", Kind: protocol.MessageInstruction})
	if err != nil {
		t.Fatal(err)
	}
	fyi, err := alpha.as(worker.LaneID, protocol.SendBody{To: "owner", Body: "pull request is ready", Kind: protocol.MessageNotice})
	if err != nil {
		t.Fatal(err)
	}
	workerAsk, err := alpha.as(worker.LaneID, protocol.SendBody{To: "owner", Body: "a worker's instruction is no approval request"})
	if err != nil {
		t.Fatal(err)
	}

	var inbox struct {
		Messages []messaging.MessageView `json:"messages"`
		Awaiting int                     `json:"awaiting"`
	}
	got := r.owner.get(protocol.PathInbox)
	if got.StatusCode != http.StatusOK {
		t.Fatalf("inbox = %d %s", got.StatusCode, got.Body)
	}
	got.json(t, &inbox)
	if len(inbox.Messages) != 3 || inbox.Awaiting != 1 {
		t.Fatalf("inbox = %+v", inbox)
	}
	views := map[string]messaging.MessageView{}
	for _, v := range inbox.Messages {
		views[v.ID] = v
	}
	if v := views[ask.Messages[0].ID]; !v.NeedsAnswer || v.From.Name != "boss" || v.From.Address != "coordinator:ropeshift" || v.From.Machine != "alpha" ||
		v.To.Kind != "owner" || v.State != store.MsgAdmitted || v.Body != "may I launch a worker on beta?" || v.ExpiresAt != 0 {
		t.Errorf("the coordinator's request = %+v", v)
	}
	if views[fyi.Messages[0].ID].NeedsAnswer || views[workerAsk.Messages[0].ID].NeedsAnswer {
		t.Error("a notice or a worker's instruction was marked as needing an answer")
	}

	r.clock.Advance(time.Second)
	answer := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: ask.Messages[0].ID, Body: "approved"})
	if answer.StatusCode != http.StatusCreated {
		t.Fatalf("answer = %d %s", answer.StatusCode, answer.Body)
	}
	r.owner.get(protocol.PathInbox).json(t, &inbox)
	if inbox.Awaiting != 0 {
		t.Errorf("awaiting after the answer = %d", inbox.Awaiting)
	}

	var thread struct {
		ThreadID string                  `json:"thread_id"`
		Messages []messaging.MessageView `json:"messages"`
	}
	got = r.owner.get(protocol.PathThreads + "/" + ask.ThreadID)
	got.json(t, &thread)
	if got.StatusCode != http.StatusOK || len(thread.Messages) != 2 || thread.Messages[0].ID != ask.Messages[0].ID ||
		thread.Messages[0].State != store.MsgReplied || thread.Messages[0].Reply != "approved" ||
		thread.Messages[1].ReplyTo != ask.Messages[0].ID || thread.Messages[1].From.Kind != "owner" || thread.Messages[1].To.Name != "boss" {
		t.Errorf("thread = %d %+v", got.StatusCode, thread)
	}
	if missing := r.owner.get(protocol.PathThreads + "/" + protocol.NewULID()); missing.StatusCode != http.StatusNotFound {
		t.Errorf("a thread that is not there = %d", missing.StatusCode)
	}

	var threads struct {
		Threads []messaging.ThreadView `json:"threads"`
	}
	r.owner.get(protocol.PathThreads+"?limit=10").json(t, &threads)
	if len(threads.Threads) != 3 {
		t.Fatalf("threads = %+v", threads.Threads)
	}
	first := threads.Threads[0] // the one that moved last
	if first.ThreadID != ask.ThreadID || first.Messages != 2 || first.Root == nil || first.Root.ID != ask.Messages[0].ID || first.Awaiting != 0 {
		t.Errorf("first thread = %+v", first)
	}
	r.owner.get(protocol.PathThreads+fmt.Sprintf("?limit=10&before=%d", first.LastAt)).json(t, &threads)
	if len(threads.Threads) != 2 {
		t.Errorf("threads before the newest = %d", len(threads.Threads))
	}

	var one messaging.MessageView
	r.owner.get(protocol.PathOwnerMessages+"/"+fyi.Messages[0].ID).json(t, &one)
	if one.ID != fyi.Messages[0].ID || one.Kind != protocol.MessageNotice {
		t.Errorf("message = %+v", one)
	}
	if r.owner.get(protocol.PathOwnerMessages+"/"+protocol.NewULID()).StatusCode != http.StatusNotFound {
		t.Error("a message that is not there did not answer 404")
	}

	// A queued message to a session is stale when it has waited past its time.
	queued, _ := alpha.asOwner(to("lane:"+worker.LaneID, "wait for it"))
	r.clock.Advance(protocol.MessageStaleAfter + time.Second)
	r.owner.get(protocol.PathOwnerMessages+"/"+queued.Messages[0].ID).json(t, &one)
	if !one.Stale || one.ExpiresAt == 0 {
		t.Errorf("a message that waited = %+v", one)
	}
}

// The owner's routes are the owner's: no identity header, no session and no origin each stop a request.
func TestOwnerRoutesAreGated(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	target := r.claude(alpha, "target")
	body := protocol.SendBody{To: "lane:" + target.LaneID, Body: "hello"}

	anonymous := r.newBrowser()
	for _, path := range []string{protocol.PathInbox, protocol.PathThreads, protocol.PathOwnerDirectory, protocol.PathOwnerMessages + "/x"} {
		if got := anonymous.get(path); got.StatusCode != http.StatusUnauthorized || got.code() != protocol.CodeSessionRequired {
			t.Errorf("GET %s without a session = %d %s", path, got.StatusCode, got.Body)
		}
	}
	if got := anonymous.send(http.MethodPost, protocol.PathOwnerMessages, body); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST without a session = %d", got.StatusCode)
	}
	// A daemon's route does not take the owner's cookie, and the owner's does not take a daemon's credential.
	forged, err := http.NewRequestWithContext(r.ctx(), http.MethodPost, r.srv.URL+protocol.MachinePath(alpha.id, "messages"), nil)
	if err != nil {
		t.Fatal(err)
	}
	forged.AddCookie(r.owner.cookie)
	resp, err := http.DefaultClient.Do(forged)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a daemon route with the owner's cookie = %d", resp.StatusCode)
	}
}

// Every change of a message is an event, and no event holds the text.
func TestMessageEventsCarryNoBody(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	target := r.claude(alpha, "target")
	const secretBody = "the quick brown fox is not for the log"
	got, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, secretBody))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.st.TransitionMessage(r.ctx(), got.Messages[0].ID, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Events []protocol.EventRecord `json:"events"`
	}
	r.owner.get("/v1/events?type=message.changed&limit=100").json(t, &list)
	if len(list.Events) != 2 {
		t.Fatalf("events = %d, want one for the creation and one for the move", len(list.Events))
	}
	for _, e := range list.Events {
		if e.Subject.Kind != "message" || e.Subject.ID != got.Messages[0].ID || strings.Contains(string(e.Data), secretBody) ||
			strings.Contains(string(e.Data), `"body"`) {
			t.Errorf("event = %+v %s", e, e.Data)
		}
	}
	if list.Events[0].Actor.Kind != "session" || list.Events[0].Actor.ID != sender.LaneID {
		t.Errorf("the creation's actor = %+v", list.Events[0].Actor)
	}
}

// openWith opens a session of the machine's atcd that names features, as an upgraded atcd does.
func (m *machine) openWith(features ...string) {
	m.r.t.Helper()
	opened, err := m.client.OpenSession(m.r.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.3.0", Features: features,
		Manifest: protocol.Manifest{Hostname: m.name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		m.r.t.Fatalf("open session: %v", err)
	}
	m.epoch = opened.Epoch
}

// A handle: address and a bare handle reach the session that holds the handle, live or ended as lane: does; an
// unknown handle is not_found (messaging.md, "Addressing").
func TestHandlesAddressSessions(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	setup := r.codex(gamma, "infra-setup")
	sender := r.claude(alpha, "sender")
	for _, address := range []string{"handle:" + setup.Handle, setup.Handle} {
		got, err := alpha.as(sender.LaneID, to(address, "hello "+address))
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		if len(got.Messages) != 1 || got.Messages[0].LaneID != setup.LaneID {
			t.Fatalf("%s reached %+v", address, got.Messages)
		}
		if m := r.stored(got.Messages[0].ID); m.Address != "handle:"+setup.Handle {
			t.Errorf("%s is stored as %q", address, m.Address)
		}
	}
	for address, code := range map[string]string{
		"handle:nobody":           protocol.CodeNotFound,
		"nobody":                  protocol.CodeNotFound,
		"handle:" + sender.Handle: protocol.CodeInvalid,
		"Not-A-Handle":            protocol.CodeInvalid,
		"handle:" + strings.ToUpper(setup.Handle): protocol.CodeInvalid,
	} {
		if _, err := alpha.as(sender.LaneID, to(address, "x")); protocol.CodeOf(err) != code {
			t.Errorf("%s: %v, want %s", address, err, code)
		}
	}
	if _, _, err := r.st.EndSession(r.ctx(), setup.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.as(sender.LaneID, to(setup.Handle, "late")); protocol.CodeOf(err) != protocol.CodeLaneEnded {
		t.Errorf("an ended session's handle: %v", err)
	}
}

// A wrapper line names its sender by handle: only once every machine's atcd names the feature handles; until then by
// the next best address, which a recipient whose atc predates handles can answer.
func TestTheSenderIsNamedByHandleOnceEveryLabdKnowsHandles(t *testing.T) {
	r := newRig(t)
	alpha, gamma := r.machine("alpha"), r.machine("gamma")
	worker := r.session(gamma, seat{name: "worker", socket: "/tmp/cc-socks/w.sock"})
	driven := r.claude(alpha, "driven")
	sent, err := alpha.as(driven.LaneID, to("lane:"+worker.LaneID, "hello"))
	if err != nil {
		t.Fatal(err)
	}
	sender := func() protocol.MessageSender {
		for _, item := range gamma.desired().Messages {
			if item.ID == sent.Messages[0].ID {
				return item.From
			}
		}
		t.Fatal("the message is not in desired state")
		return protocol.MessageSender{}
	}
	if got := sender(); got.Address != "name:driven" {
		t.Errorf("before any atcd names handles: %+v", got)
	}
	alpha.openWith(protocol.FeatureHandles)
	if got := sender(); got.Address != "name:driven" {
		t.Errorf("while gamma's atcd names no handles: %+v", got)
	}
	gamma.openWith(protocol.FeatureHandles, protocol.FeatureTmuxRename)
	if got := sender(); got.Address != "handle:"+driven.Handle {
		t.Errorf("once every atcd names handles: %+v", got)
	}
}

// Idle-worker notices give an explicit owner address because a system sender
// has no implicit reply destination. The coordinator's reason remains in the thread.
func TestSystemNoticeAcknowledgementWithExplicitOwner(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	coord := r.session(alpha, seat{name: "coordinator", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/c.sock"})
	notice, _, err := r.st.CreateMessage(r.ctx(), store.NewMessage{
		Address: "lane:" + coord.LaneID, ToLaneID: coord.LaneID, FromKind: store.FromSystem, FromID: "console", SenderSeq: 1,
		Kind: store.MsgNotice, Body: "Acknowledge with an explicit owner address."})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := alpha.as(coord.LaneID, protocol.SendBody{ReplyTo: notice.ID, To: "owner", Body: "Waiting for CI."})
	if err != nil {
		t.Fatal(err)
	}
	if reply.ThreadID != notice.ThreadID || len(reply.Messages) != 1 || reply.Messages[0].To != "owner" {
		t.Fatalf("reply: %+v", reply)
	}
}
