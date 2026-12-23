package store_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// msgFixture is two machines with a coordinator and a worker lane.
type msgFixture struct {
	*fixture
	host   store.Machine
	worker store.Session
	coord  store.Session
}

func newMsgFixture(t *testing.T) *msgFixture {
	t.Helper()
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	return &msgFixture{fixture: f, host: m, worker: f.started(t, m.ID, p.ID, 11), coord: f.started(t, m.ID, p.ID, 12)}
}

func (f *msgFixture) send(t *testing.T, seq int64, mutate ...func(*store.NewMessage)) store.Message {
	t.Helper()
	m := store.NewMessage{
		Address: "lane:" + f.worker.LaneID, ToLaneID: f.worker.LaneID, FromKind: store.FromSession, FromID: f.coord.LaneID,
		SenderSeq: seq, Kind: store.MsgInstruction, Body: "please review",
	}
	for _, fn := range mutate {
		fn(&m)
	}
	got, created, err := f.CreateMessage(f.ctx, m)
	if err != nil || !created {
		t.Fatalf("CreateMessage: created=%v err=%v", created, err)
	}
	return got
}

func TestCreateMessage(t *testing.T) {
	f := newMsgFixture(t)
	before, _ := f.GetMachine(f.ctx, f.host.ID)
	m := f.send(t, 1, func(m *store.NewMessage) { m.ToGeneration = ptr(1) })
	if m.State != store.MsgQueued || m.ThreadID != m.ID || m.Envelope != 1 || len(m.ID) != 26 ||
		m.StaleAt != m.CreatedAt+store.DefaultStaleAfter.Milliseconds() ||
		m.ExpiresAt != m.CreatedAt+store.DefaultExpiresIn.Milliseconds() || *m.ToGeneration != 1 {
		t.Fatalf("message = %+v", m)
	}
	after, _ := f.GetMachine(f.ctx, f.host.ID)
	if after.DesiredRev <= before.DesiredRev {
		t.Fatal("the recipient's machine was not told about the message")
	}
	f.hasEvents(t, store.SubjectMessage, m.ID, "message.changed")
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectMessage, ID: m.ID}, 0, 10)
	if evs[0].ActorKind != store.ActorSession || evs[0].ActorID != f.coord.LaneID {
		t.Fatalf("actor = %s %s", evs[0].ActorKind, evs[0].ActorID)
	}
	for _, secret := range []string{"please review"} {
		if strings.Contains(string(evs[0].Data), secret) {
			t.Fatalf("message.changed carries the body: %s", evs[0].Data)
		}
	}
	if jsonField(t, evs[0].Data, "state") != "queued" {
		t.Fatalf("event data = %s", evs[0].Data)
	}
}

func TestCreateMessageIsIdempotent(t *testing.T) {
	f := newMsgFixture(t)
	first := f.send(t, 1, func(m *store.NewMessage) { m.ID = "01MESSAGE00000000000000001" })

	// A retry with the same client-generated ID stores nothing.
	again, created, err := f.CreateMessage(f.ctx, store.NewMessage{
		ID: first.ID, Address: first.Address, ToLaneID: f.worker.LaneID, FromKind: first.FromKind, FromID: first.FromID,
		SenderSeq: 1, Kind: first.Kind, Body: first.Body,
	})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("retry by ID = %v created=%v err=%v", again.ID, created, err)
	}
	// A retry that lost its ID but keeps the sender sequence is the same message.
	again, created, err = f.CreateMessage(f.ctx, store.NewMessage{
		Address: first.Address, ToLaneID: f.worker.LaneID, FromKind: first.FromKind, FromID: first.FromID,
		SenderSeq: 1, Kind: first.Kind, Body: "different words",
	})
	if err != nil || created || again.ID != first.ID || again.Body != first.Body {
		t.Fatalf("retry by sequence = %v created=%v err=%v", again.ID, created, err)
	}
	if n := f.countEvents(t, "message.changed"); n != 1 {
		t.Fatalf("message.changed events = %d, want 1", n)
	}
	// The same sequence to another lane is another message.
	other := f.send(t, 1, func(m *store.NewMessage) { m.ToLaneID = f.coord.LaneID; m.FromID = "someone-else" })
	if other.ID == first.ID {
		t.Fatal("a message to another lane was deduplicated")
	}
}

func TestCreateMessageValidates(t *testing.T) {
	f := newMsgFixture(t)
	base := store.NewMessage{Address: "owner", FromKind: store.FromOwner, FromID: owner, SenderSeq: 1, Kind: store.MsgNotice, Body: "x"}
	tests := map[string]func(*store.NewMessage){
		"empty body":     func(m *store.NewMessage) { m.Body = "" },
		"huge body":      func(m *store.NewMessage) { m.Body = strings.Repeat("a", store.MaxBodyBytes+1) },
		"unknown kind":   func(m *store.NewMessage) { m.Kind = "gossip" },
		"unknown sender": func(m *store.NewMessage) { m.FromKind = "robot" },
		"no address":     func(m *store.NewMessage) { m.Address = "" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			m := base
			mutate(&m)
			if _, _, err := f.CreateMessage(f.ctx, m); !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
	maxBody := base
	maxBody.Body = strings.Repeat("a", store.MaxBodyBytes)
	if _, created, err := f.CreateMessage(f.ctx, maxBody); err != nil || !created {
		t.Fatalf("a body of exactly %d bytes: created=%v err=%v", store.MaxBodyBytes, created, err)
	}
	unknownLane := base
	unknownLane.SenderSeq = 2
	unknownLane.ToLaneID = "nope"
	if _, _, err := f.CreateMessage(f.ctx, unknownLane); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown lane: %v, want ErrNotFound", err)
	}
}

func TestOwnerInboxMessagesStartAdmitted(t *testing.T) {
	f := newMsgFixture(t)
	m := f.send(t, 1, func(m *store.NewMessage) {
		m.Address, m.ToLaneID, m.Kind = "owner", "", store.MsgInstruction
		m.Body = "approve my launch?"
	})
	if m.ToLaneID != nil || m.State != store.MsgAdmitted {
		t.Fatalf("inbox message = %+v", m)
	}
	inbox, err := f.ListInbox(f.ctx, 10)
	if err != nil || len(inbox) != 1 || inbox[0].ID != m.ID {
		t.Fatalf("inbox = %+v, %v", inbox, err)
	}
	// Retrying an owner message dedupes by its ID.
	_, created, err := f.CreateMessage(f.ctx, store.NewMessage{ID: m.ID, Address: "owner", FromKind: m.FromKind, FromID: m.FromID,
		SenderSeq: 1, Kind: store.MsgInstruction, Body: "approve my launch?"})
	if err != nil || created {
		t.Fatalf("retry: created=%v err=%v", created, err)
	}
	// The owner's reply settles it, and the reply goes to the coordinator's lane.
	reply := f.send(t, 1, func(r *store.NewMessage) {
		r.FromKind, r.FromID = store.FromOwner, owner
		r.ToLaneID, r.Address = f.coord.LaneID, "lane:"+f.coord.LaneID
		r.ReplyTo, r.Kind, r.Body = m.ID, store.MsgAnswer, "approved"
	})
	if reply.ThreadID != m.ThreadID {
		t.Fatalf("reply thread = %s, want %s", reply.ThreadID, m.ThreadID)
	}
	parent, _ := f.GetMessage(f.ctx, m.ID)
	if parent.State != store.MsgReplied || *parent.Reply != "approved" {
		t.Fatalf("parent = %s reply %v", parent.State, parent.Reply)
	}
	// An inbox message never times out.
	f.clock.Advance(48 * time.Hour)
	if n, err := f.ExpireMessages(f.ctx); err != nil || n != 1 { // only the queued reply to a lane
		t.Fatalf("ExpireMessages = %d, %v", n, err)
	}
}

func TestReplyInheritsThreadAndSettlesParent(t *testing.T) {
	f := newMsgFixture(t)
	root := f.send(t, 1)
	if _, _, err := f.TransitionMessage(f.ctx, root.ID, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	reply := f.send(t, 1, func(m *store.NewMessage) {
		m.FromID, m.ToLaneID, m.Address = f.worker.LaneID, f.coord.LaneID, "lane:"+f.coord.LaneID
		m.ReplyTo, m.Kind, m.Body = root.ID, store.MsgAnswer, "done"
	})
	if reply.ThreadID != root.ThreadID || *reply.ReplyTo != root.ID {
		t.Fatalf("reply = %+v", reply)
	}
	got, _ := f.GetMessage(f.ctx, root.ID)
	if got.State != store.MsgReplied || *got.Reply != "done" {
		t.Fatalf("root = %s %v", got.State, got.Reply)
	}
	thread, err := f.ListThread(f.ctx, root.ThreadID)
	if err != nil || len(thread) != 2 || thread[0].ID != root.ID {
		t.Fatalf("thread = %+v, %v", thread, err)
	}
	// A reply to a message that has not reached the worker leaves it where it is.
	queued := f.send(t, 2)
	f.send(t, 2, func(m *store.NewMessage) {
		m.FromID, m.ToLaneID, m.ReplyTo, m.Body = f.worker.LaneID, f.coord.LaneID, queued.ID, "early"
	})
	if got, _ := f.GetMessage(f.ctx, queued.ID); got.State != store.MsgQueued {
		t.Fatalf("queued parent moved to %s", got.State)
	}
	if _, _, err := f.CreateMessage(f.ctx, store.NewMessage{Address: "x", FromKind: store.FromOwner, FromID: owner,
		SenderSeq: 9, ReplyTo: "nope", Kind: store.MsgNotice, Body: "x"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reply to nothing: %v", err)
	}
}

// The moves table of data-model.md, checked for every pair of states.
func TestMessageMovesTable(t *testing.T) {
	allowed := map[string][]string{
		store.MsgQueued:    {store.MsgAtWorker, store.MsgExpired},
		store.MsgAtWorker:  {store.MsgHandedOff, store.MsgAdmitted, store.MsgReplied, store.MsgRefused, store.MsgExpired},
		store.MsgHandedOff: {store.MsgAdmitted, store.MsgReplied, store.MsgRefused, store.MsgExpired},
		store.MsgAdmitted:  {store.MsgReplied},
		store.MsgExpired:   {store.MsgAdmitted, store.MsgReplied},
		store.MsgReplied:   nil,
		store.MsgRefused:   nil,
	}
	states := []string{store.MsgQueued, store.MsgAtWorker, store.MsgHandedOff, store.MsgAdmitted, store.MsgReplied, store.MsgRefused, store.MsgExpired}
	f := newMsgFixture(t)
	// Drive one message into each source state by the shortest legal path, then try every target.
	paths := map[string][]string{
		store.MsgQueued:    nil,
		store.MsgAtWorker:  {store.MsgAtWorker},
		store.MsgHandedOff: {store.MsgAtWorker, store.MsgHandedOff},
		store.MsgAdmitted:  {store.MsgAtWorker, store.MsgAdmitted},
		store.MsgReplied:   {store.MsgAtWorker, store.MsgReplied},
		store.MsgRefused:   {store.MsgAtWorker, store.MsgRefused},
		store.MsgExpired:   {store.MsgExpired},
	}
	seq := int64(100)
	for _, from := range states {
		for _, to := range states {
			seq++
			m := f.send(t, seq)
			for _, step := range paths[from] {
				if _, _, err := f.TransitionMessage(f.ctx, m.ID, step, store.Transition{}); err != nil {
					t.Fatalf("path to %s: %v", from, err)
				}
			}
			got, changed, err := f.TransitionMessage(f.ctx, m.ID, to, store.Transition{})
			switch {
			case from == to:
				if err != nil || changed {
					t.Errorf("%s -> %s: changed=%v err=%v, want an idempotent no-op", from, to, changed, err)
				}
			case slices.Contains(allowed[from], to):
				if err != nil || !changed || got.State != to {
					t.Errorf("%s -> %s: state=%s changed=%v err=%v, want it allowed", from, to, got.State, changed, err)
				}
			default:
				if !errors.Is(err, store.ErrInvalidTransition) {
					t.Errorf("%s -> %s: err = %v, want ErrInvalidTransition", from, to, err)
				}
				if cur, _ := f.GetMessage(f.ctx, m.ID); cur.State != from {
					t.Errorf("%s -> %s: a refused move changed the state to %s", from, to, cur.State)
				}
			}
			if store.MessageMoveAllowed(from, to) != slices.Contains(allowed[from], to) {
				t.Errorf("MessageMoveAllowed(%s, %s) disagrees with the spec table", from, to)
			}
		}
	}
}

func TestTransitionRecordsReasonViaAndReply(t *testing.T) {
	f := newMsgFixture(t)
	m := f.send(t, 1)
	for _, step := range []struct {
		to string
		tr store.Transition
	}{
		{store.MsgAtWorker, store.Transition{Actor: store.MachineActor(f.host.ID)}},
		{store.MsgHandedOff, store.Transition{DeliveredVia: "claude_socket"}},
		{store.MsgAdmitted, store.Transition{}},
		{store.MsgReplied, store.Transition{Reply: "ok"}},
	} {
		if _, _, err := f.TransitionMessage(f.ctx, m.ID, step.to, step.tr); err != nil {
			t.Fatalf("-> %s: %v", step.to, err)
		}
	}
	got, _ := f.GetMessage(f.ctx, m.ID)
	if got.State != store.MsgReplied || *got.DeliveredVia != "claude_socket" || *got.Reply != "ok" || got.Reason != nil {
		t.Fatalf("message = %+v", got)
	}
	if n := len(f.eventTypes(t, store.SubjectMessage, m.ID)); n != 5 {
		t.Fatalf("events = %d, want 5 (created + 4 moves)", n)
	}
	for _, tr := range []store.Transition{{Reason: "because"}, {DeliveredVia: "pigeon"}} {
		if _, _, err := f.TransitionMessage(f.ctx, m.ID, store.MsgReplied, tr); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%+v: err = %v, want ErrInvalid", tr, err)
		}
	}
	if _, _, err := f.TransitionMessage(f.ctx, "missing", store.MsgAtWorker, store.Transition{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing message: %v", err)
	}
}

func TestExpireMessages(t *testing.T) {
	f := newMsgFixture(t)
	quick := f.send(t, 1, func(m *store.NewMessage) { m.ExpiresAt = f.ms() + 1000 })
	slow := f.send(t, 2)
	atWorker := f.send(t, 3, func(m *store.NewMessage) { m.ExpiresAt = f.ms() + 1000 })
	if _, _, err := f.TransitionMessage(f.ctx, atWorker.ID, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	admitted := f.send(t, 4, func(m *store.NewMessage) { m.ExpiresAt = f.ms() + 1000 })
	for _, to := range []string{store.MsgAtWorker, store.MsgAdmitted} {
		if _, _, err := f.TransitionMessage(f.ctx, admitted.ID, to, store.Transition{}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.ExpireMessages(f.ctx); err != nil || n != 0 {
		t.Fatalf("too early: %d, %v", n, err)
	}
	f.clock.Advance(2 * time.Second)
	n, err := f.ExpireMessages(f.ctx)
	if err != nil || n != 2 {
		t.Fatalf("ExpireMessages = %d, %v, want 2", n, err)
	}
	for id, want := range map[string]string{quick.ID: store.MsgExpired, atWorker.ID: store.MsgExpired, slow.ID: store.MsgQueued, admitted.ID: store.MsgAdmitted} {
		got, _ := f.GetMessage(f.ctx, id)
		if got.State != want {
			t.Errorf("message %s state = %s, want %s", id, got.State, want)
		}
	}
	if got, _ := f.GetMessage(f.ctx, quick.ID); *got.Reason != store.ReasonTimedOut {
		t.Fatalf("reason = %v", got.Reason)
	}
	// An expired message can still be admitted late (the moves table allows it).
	if _, _, err := f.TransitionMessage(f.ctx, quick.ID, store.MsgAdmitted, store.Transition{}); err != nil {
		t.Fatalf("late admission: %v", err)
	}
}

func TestEndingASessionSettlesItsOpenMessages(t *testing.T) {
	f := newMsgFixture(t)
	queued := f.send(t, 1)
	handedOff := f.send(t, 2)
	for _, to := range []string{store.MsgAtWorker, store.MsgHandedOff} {
		if _, _, err := f.TransitionMessage(f.ctx, handedOff.ID, to, store.Transition{}); err != nil {
			t.Fatal(err)
		}
	}
	admitted := f.send(t, 3)
	for _, to := range []string{store.MsgAtWorker, store.MsgAdmitted} {
		if _, _, err := f.TransitionMessage(f.ctx, admitted.ID, to, store.Transition{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.EndSession(f.ctx, f.worker.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{queued.ID: store.MsgExpired, handedOff.ID: store.MsgRefused, admitted.ID: store.MsgAdmitted} {
		got, _ := f.GetMessage(f.ctx, id)
		if got.State != want {
			t.Errorf("message %s = %s, want %s", id, got.State, want)
		}
		if want != store.MsgAdmitted && *got.Reason != store.ReasonGenerationEnded {
			t.Errorf("message %s reason = %v", id, got.Reason)
		}
	}
	if open, _ := f.ListOpenMessages(f.ctx, f.worker.LaneID); len(open) != 0 {
		t.Fatalf("open messages = %d", len(open))
	}
}

func TestNewGenerationSettlesMessagesForOlderOnes(t *testing.T) {
	f := newMsgFixture(t)
	old := f.send(t, 1, func(m *store.NewMessage) { m.ToGeneration = ptr(1) })
	unaddressed := f.send(t, 2) // no generation: addressed to the lane
	if _, err := f.StartGeneration(f.ctx, f.worker.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "new"}); err != nil {
		t.Fatal(err)
	}
	next := f.send(t, 3, func(m *store.NewMessage) { m.ToGeneration = ptr(2) })
	for id, want := range map[string]string{old.ID: store.MsgExpired, unaddressed.ID: store.MsgQueued, next.ID: store.MsgQueued} {
		if got, _ := f.GetMessage(f.ctx, id); got.State != want {
			t.Errorf("message %s = %s, want %s", id, got.State, want)
		}
	}
}

func TestBroadcastWritesOneRowPerRecipient(t *testing.T) {
	f := newMsgFixture(t)
	base := store.NewMessage{
		Address: "project:ropeshift", BroadcastID: "bcast-1", FromKind: store.FromSession, FromID: f.coord.LaneID,
		SenderSeq: 7, Kind: store.MsgNotice, Body: "heads up",
	}
	rows, err := f.CreateBroadcast(f.ctx, base, []string{f.worker.LaneID, f.coord.LaneID})
	if err != nil || len(rows) != 2 {
		t.Fatalf("CreateBroadcast = %d rows, %v", len(rows), err)
	}
	if rows[0].ID == rows[1].ID || *rows[0].BroadcastID != "bcast-1" || rows[0].ThreadID == rows[1].ThreadID {
		t.Fatalf("rows = %+v", rows)
	}
	// A retry with the same sender sequence stores nothing new.
	again, err := f.CreateBroadcast(f.ctx, base, []string{f.worker.LaneID, f.coord.LaneID})
	if err != nil || again[0].ID != rows[0].ID || again[1].ID != rows[1].ID {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	if n := f.countEvents(t, "message.changed"); n != 2 {
		t.Fatalf("message.changed events = %d, want 2", n)
	}
	if _, err := f.CreateBroadcast(f.ctx, store.NewMessage{}, []string{"x"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("no broadcast ID: %v", err)
	}
	if _, err := f.CreateBroadcast(f.ctx, base, nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("no recipients: %v", err)
	}
}

func TestGuardCounts(t *testing.T) {
	f := newMsgFixture(t)
	for seq := int64(1); seq <= 3; seq++ {
		f.send(t, seq)
	}
	f.clock.Advance(11 * time.Minute)
	f.send(t, 4)
	base := store.NewMessage{Address: "project:ropeshift", BroadcastID: "b1", FromKind: store.FromSession, FromID: f.coord.LaneID,
		SenderSeq: 10, Kind: store.MsgNotice, Body: "hi"}
	if _, err := f.CreateBroadcast(f.ctx, base, []string{f.worker.LaneID, f.coord.LaneID}); err != nil {
		t.Fatal(err)
	}
	window := f.ms() - 10*time.Minute.Milliseconds()

	if n, err := f.CountMessagesToLane(f.ctx, f.coord.LaneID, f.worker.LaneID, window); err != nil || n != 2 {
		t.Fatalf("to lane in 10 minutes = %d, %v, want 2 (one direct, one broadcast)", n, err)
	}
	if n, _ := f.CountMessagesToLane(f.ctx, f.coord.LaneID, f.worker.LaneID, 0); n != 5 {
		t.Fatalf("to lane ever = %d, want 5", n)
	}
	p, _ := f.GetSession(f.ctx, f.worker.LaneID)
	if n, err := f.CountProjectMessages(f.ctx, *p.ProjectID, 0); err != nil || n != 6 {
		t.Fatalf("project messages = %d, %v, want 6", n, err)
	}
	if n, err := f.CountProjectMessages(f.ctx, *p.ProjectID, window); err != nil || n != 3 {
		t.Fatalf("project messages in the window = %d, %v, want 3", n, err)
	}
	if n, err := f.CountBroadcasts(f.ctx, f.coord.LaneID, 0); err != nil || n != 1 {
		t.Fatalf("broadcasts = %d, %v, want 1 (two rows, one broadcast)", n, err)
	}
}

func TestDesiredMessagesAreTheOnesLabdHasToDeliverOldestFirstAndCapped(t *testing.T) {
	f := newMsgFixture(t)
	other := f.machine(t, "beta")
	remote := f.started(t, other.ID, "", 5)
	first := f.send(t, 1)
	f.clock.Advance(time.Second)
	second := f.send(t, 2)
	f.clock.Advance(time.Second)
	handed := f.send(t, 3)
	if _, _, err := f.TransitionMessage(f.ctx, handed.ID, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	f.send(t, 4, func(m *store.NewMessage) { m.ToLaneID = remote.LaneID })

	handedOff := f.send(t, 5)
	for _, to := range []string{store.MsgAtWorker, store.MsgHandedOff} {
		if _, _, err := f.TransitionMessage(f.ctx, handedOff.ID, to, store.Transition{}); err != nil {
			t.Fatal(err)
		}
	}

	// A message atcd took (at_worker) is offered again, so that an atcd that restarts before it hands the message
	// off still delivers it; one it handed off is not.
	got, err := f.DesiredMessages(f.ctx, f.host.ID)
	if err != nil || len(got) != 3 || got[0].ID != first.ID || got[1].ID != second.ID || got[2].ID != handed.ID {
		t.Fatalf("desired messages = %+v, %v", got, err)
	}
	for seq := int64(10); seq < 10+store.DesiredMessageLimit+5; seq++ {
		f.send(t, seq)
	}
	if got, _ := f.DesiredMessages(f.ctx, f.host.ID); len(got) != store.DesiredMessageLimit {
		t.Fatalf("desired messages = %d, want the cap of %d", len(got), store.DesiredMessageLimit)
	}
	if open, _ := f.ListOpenMessages(f.ctx, f.worker.LaneID); len(open) < 52 {
		t.Fatalf("open messages = %d", len(open))
	}
}
