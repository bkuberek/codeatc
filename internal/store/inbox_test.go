package store_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// toOwner stores a message from a session to the owner's inbox.
func (f *msgFixture) toOwner(t *testing.T, from string, seq int64, mutate ...func(*store.NewMessage)) store.Message {
	t.Helper()
	m := store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: from, SenderSeq: seq, Kind: store.MsgInstruction, Body: "may I merge?"}
	for _, fn := range mutate {
		fn(&m)
	}
	got, created, err := f.CreateMessage(f.ctx, m)
	if err != nil || !created || got.State != store.MsgAdmitted {
		t.Fatalf("CreateMessage to the owner: %+v created=%v err=%v", got, created, err)
	}
	return got
}

// version is the row version of a message (store.MessageRowVersion).
func (f *msgFixture) version(t *testing.T, id string) string {
	t.Helper()
	v, err := f.MessageRowVersion(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// unwritten checks that the rows of the messages are as they were.
func (f *msgFixture) unwritten(t *testing.T, before map[string]string) {
	t.Helper()
	for id, v := range before {
		if got := f.version(t, id); got != v {
			t.Errorf("message %s was written (row version %s, was %s)", id, got, v)
		}
	}
}

func TestMarkInboxClosesWhatAwaitsTheOwnerAndWritesNothingElse(t *testing.T) {
	f := newMsgFixture(t)
	p := f.project(t, "lab")
	ask := f.toOwner(t, f.coord.LaneID, 1)
	other := f.toOwner(t, f.worker.LaneID, 1)
	notice, _, err := f.CreateMessage(f.ctx, store.NewMessage{
		Address: "owner", FromKind: store.FromSystem, FromID: "console", SenderSeq: 1, Kind: store.MsgNotice, Body: "a guard tripped",
	})
	if err != nil {
		t.Fatal(err)
	}
	toLane := f.send(t, 2)
	answered := f.toOwner(t, f.coord.LaneID, 3)
	if _, _, err := f.CreateMessage(f.ctx, store.NewMessage{
		Address: "lane:" + f.coord.LaneID, ToLaneID: f.coord.LaneID, FromKind: store.FromOwner, FromID: owner, SenderSeq: 1,
		ReplyTo: answered.ID, Kind: store.MsgAnswer, Body: "yes",
	}); err != nil {
		t.Fatal(err)
	}
	approval := newApproval(t, f.fixture, p, "launch-1", f.coord.LaneID)
	request := f.toOwner(t, f.coord.LaneID, 4, func(m *store.NewMessage) { m.ID = approval.ID })
	const missing = "01MISSING00000000000000000"

	f.clock.Advance(time.Second)
	untouched := map[string]string{}
	for _, id := range []string{notice.ID, toLane.ID, answered.ID, request.ID} {
		untouched[id] = f.version(t, id)
	}
	changed := f.countEvents(t, "message.changed")

	got, err := f.MarkInbox(f.ctx, []string{ask.ID, ask.ID, notice.ID, toLane.ID, answered.ID, request.ID, missing, "", other.ID}, store.InboxAnswered, owner)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.InboxMark{
		{ID: ask.ID, Result: store.MarkMarked}, {ID: notice.ID, Result: store.MarkSkipped}, {ID: toLane.ID, Result: store.MarkNotFound},
		{ID: answered.ID, Result: store.MarkUnchanged}, {ID: request.ID, Result: store.MarkSkipped}, {ID: missing, Result: store.MarkNotFound},
		{ID: other.ID, Result: store.MarkMarked},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("results = %+v\nwant %+v", got, want)
	}
	f.unwritten(t, untouched)

	closed, err := f.GetMessage(f.ctx, ask.ID)
	if err != nil || closed.State != store.MsgReplied || closed.Reply != nil || closed.UpdatedAt != f.ms() {
		t.Fatalf("the marked message = %+v, %v", closed, err)
	}
	f.hasEvents(t, store.SubjectMessage, ask.ID, "message.changed", "message.changed", "message.marked_answered")
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectMessage, ID: ask.ID}, 0, 10)
	for _, e := range evs[1:] {
		if e.ActorKind != store.ActorOwner || e.ActorID != owner {
			t.Errorf("%s actor = %s %s, want the owner", e.Type, e.ActorKind, e.ActorID)
		}
	}
	if mark := evs[2]; jsonField(t, mark.Data, "thread_id") != ask.ThreadID || jsonField(t, mark.Data, "from_id") != f.coord.LaneID {
		t.Errorf("message.marked_answered data = %s", mark.Data)
	}
	if jsonField(t, evs[1].Data, "state") != store.MsgReplied {
		t.Errorf("message.changed data = %s", evs[1].Data)
	}
	if n := f.countEvents(t, "message.changed"); n != changed+2 {
		t.Errorf("message.changed events = %d, want %d: one move for each message marked", n, changed+2)
	}
	if n := f.countEvents(t, "message.marked_answered"); n != 2 {
		t.Errorf("message.marked_answered events = %d, want 2", n)
	}

	// A message already closed stays as it was, whichever way it is marked again.
	again := map[string]string{ask.ID: f.version(t, ask.ID), other.ID: f.version(t, other.ID)}
	got, err = f.MarkInbox(f.ctx, []string{ask.ID, other.ID}, store.InboxDismissed, owner)
	if err != nil || got[0].Result != store.MarkUnchanged || got[1].Result != store.MarkUnchanged {
		t.Fatalf("a second mark = %+v, %v", got, err)
	}
	f.unwritten(t, again)
	if n := f.countEvents(t, "message.dismissed"); n != 0 {
		t.Errorf("message.dismissed events = %d after a mark that changed nothing", n)
	}

	dismissed := f.toOwner(t, f.worker.LaneID, 2)
	if got, err := f.MarkInbox(f.ctx, []string{dismissed.ID}, store.InboxDismissed, owner); err != nil || got[0].Result != store.MarkMarked {
		t.Fatalf("dismiss = %+v, %v", got, err)
	}
	f.hasEvents(t, store.SubjectMessage, dismissed.ID, "message.changed", "message.changed", "message.dismissed")

	resolutions, err := f.InboxResolutions(f.ctx, []string{ask.ID, other.ID, dismissed.ID, answered.ID, notice.ID, missing})
	if err != nil {
		t.Fatal(err)
	}
	wantResolutions := map[string]string{ask.ID: store.InboxAnswered, other.ID: store.InboxAnswered, dismissed.ID: store.InboxDismissed}
	if len(resolutions) != len(wantResolutions) {
		t.Errorf("resolutions = %v, want %v", resolutions, wantResolutions)
	}
	for id, as := range wantResolutions {
		if resolutions[id] != as {
			t.Errorf("resolution of %s = %q, want %q", id, resolutions[id], as)
		}
	}
}

func TestMarkInboxValidates(t *testing.T) {
	f := newMsgFixture(t)
	m := f.toOwner(t, f.coord.LaneID, 1)
	many := make([]string, store.MaxInboxMark+1)
	for i := range many {
		many[i] = "01MANY" + strconv.Itoa(1000000000+i) + "0000000000"
	}
	tests := map[string]struct {
		ids []string
		as  string
	}{
		"no IDs":         {nil, store.InboxAnswered},
		"only blanks":    {[]string{"", ""}, store.InboxAnswered},
		"too many":       {many, store.InboxDismissed},
		"an unknown way": {[]string{m.ID}, "archived"},
		"no way":         {[]string{m.ID}, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := f.MarkInbox(f.ctx, tt.ids, tt.as, owner); !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
	if n := f.countEvents(t, "message.changed"); n != 1 {
		t.Errorf("message.changed events = %d, want only the creation", n)
	}
}

func TestSettleRepliedMovesAMessageOnceWithTheReply(t *testing.T) {
	f := newMsgFixture(t)
	m := f.toOwner(t, f.coord.LaneID, 1)
	f.clock.Advance(time.Second)
	got, changed, err := f.SettleReplied(f.ctx, m.ID, "Answers both\n\ndone", store.OwnerActor(owner))
	if err != nil || !changed || got.State != store.MsgReplied || got.Reply == nil || *got.Reply != "Answers both\n\ndone" || got.UpdatedAt != f.ms() {
		t.Fatalf("settle = %+v changed=%v err=%v", got, changed, err)
	}
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectMessage, ID: m.ID}, 0, 10)
	if len(evs) != 2 || evs[1].Type != "message.changed" || evs[1].ActorKind != store.ActorOwner {
		t.Fatalf("events = %+v", evs)
	}

	before := map[string]string{m.ID: f.version(t, m.ID)}
	if again, changed, err := f.SettleReplied(f.ctx, m.ID, "again", store.OwnerActor(owner)); err != nil || changed || *again.Reply != "Answers both\n\ndone" {
		t.Fatalf("a second settle = %+v changed=%v err=%v", again, changed, err)
	}
	f.unwritten(t, before)
	if n := f.countEvents(t, "message.changed"); n != 2 {
		t.Errorf("message.changed events = %d, want 2", n)
	}
	if _, _, err := f.SettleReplied(f.ctx, "01MISSING00000000000000000", "x", store.OwnerActor(owner)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown message: %v", err)
	}
}

func TestInboxMessagesAndPendingApprovals(t *testing.T) {
	f := newMsgFixture(t)
	p := f.project(t, "lab")
	first := f.toOwner(t, f.coord.LaneID, 1)
	f.clock.Advance(time.Second)
	second := f.toOwner(t, f.worker.LaneID, 1)
	toLane := f.send(t, 2)
	approval := newApproval(t, f.fixture, p, "launch-1", f.coord.LaneID)

	got, err := f.InboxMessages(f.ctx, []string{second.ID, toLane.ID, first.ID, "01MISSING00000000000000000"})
	if err != nil || len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Fatalf("inbox messages = %+v, %v", got, err)
	}
	if none, err := f.InboxMessages(f.ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("no IDs = %+v, %v", none, err)
	}

	pending, err := f.PendingApprovals(f.ctx, []string{approval.ID, first.ID})
	if err != nil || !pending[approval.ID] || pending[first.ID] {
		t.Fatalf("pending = %v, %v", pending, err)
	}
	if _, _, err := f.DecideApproval(f.ctx, approval.ID, store.Decision{Approve: false, By: owner}); err != nil {
		t.Fatal(err)
	}
	if pending, err := f.PendingApprovals(f.ctx, []string{approval.ID}); err != nil || pending[approval.ID] {
		t.Fatalf("pending after the decision = %v, %v", pending, err)
	}
}
