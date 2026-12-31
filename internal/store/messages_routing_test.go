package store_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// coordinator records a coordinator session of the project on a machine.
func (f *msgFixture) coordinator(t *testing.T, machineID, projectID string, pid int) store.Session {
	t.Helper()
	started := f.ms()
	s, _, err := f.DiscoverSession(f.ctx, store.Discovered{
		MachineID: machineID, ProjectID: projectID, Provider: store.ProviderClaude, Role: store.RoleCoordinator, State: store.StateIdle,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func ids(messages []store.Message) []string {
	out := make([]string, len(messages))
	for i, m := range messages {
		out[i] = m.ID
	}
	return out
}

func TestNextSenderSeqGrowsForEachSenderAlone(t *testing.T) {
	f := newMsgFixture(t)
	for _, tc := range []struct {
		kind, id string
		want     int64
	}{{store.FromSession, f.coord.LaneID, 1}, {store.FromOwner, owner, 1}} {
		got, err := f.NextSenderSeq(f.ctx, tc.kind, tc.id)
		if err != nil || got != tc.want {
			t.Fatalf("%s %s: sequence %d, %v, want %d", tc.kind, tc.id, got, err, tc.want)
		}
	}
	f.send(t, 7)
	f.send(t, 3)
	if got, _ := f.NextSenderSeq(f.ctx, store.FromSession, f.coord.LaneID); got != 8 {
		t.Fatalf("after 7 and 3, the next is %d, want 8", got)
	}
	if got, _ := f.NextSenderSeq(f.ctx, store.FromSession, f.worker.LaneID); got != 1 {
		t.Fatalf("another sender's next is %d, want 1", got)
	}
	// The same ID of another kind is another sender.
	if got, _ := f.NextSenderSeq(f.ctx, store.FromOwner, f.coord.LaneID); got != 1 {
		t.Fatalf("an owner with that ID has %d", got)
	}
}

func TestMessagesByBroadcastAndOldestInWindow(t *testing.T) {
	f := newMsgFixture(t)
	third := f.started(t, f.host.ID, "", 13)
	base := store.NewMessage{
		Address: "project:ropeshift", BroadcastID: "bcast", FromKind: store.FromSession, FromID: f.coord.LaneID, SenderSeq: 1,
		Kind: store.MsgNotice, Body: "all hands",
	}
	f.clock.Advance(time.Second)
	rows, err := f.CreateBroadcast(f.ctx, base, []string{f.worker.LaneID, third.LaneID})
	if err != nil || len(rows) != 2 {
		t.Fatalf("broadcast = %+v, %v", rows, err)
	}
	got, err := f.MessagesByBroadcast(f.ctx, "bcast")
	gotIDs, wantIDs := ids(got), ids(rows)
	slices.Sort(gotIDs)
	slices.Sort(wantIDs)
	if err != nil || !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("MessagesByBroadcast = %v, %v, want %v", gotIDs, err, wantIDs)
	}
	if none, _ := f.MessagesByBroadcast(f.ctx, "nope"); len(none) != 0 {
		t.Fatalf("a broadcast that is not there has %d rows", len(none))
	}

	at, ok, err := f.OldestBroadcastSince(f.ctx, f.coord.LaneID, 0)
	if err != nil || !ok || at != rows[0].CreatedAt {
		t.Fatalf("OldestBroadcastSince = %d, %v, %v", at, ok, err)
	}
	f.clock.Advance(time.Minute)
	f.send(t, 2)
	if at, ok, _ := f.OldestToLaneSince(f.ctx, f.coord.LaneID, f.worker.LaneID, 0); !ok || at != rows[0].CreatedAt {
		t.Fatalf("OldestToLaneSince = %d, %v, want the broadcast's row", at, ok)
	}
	if _, ok, _ := f.OldestToLaneSince(f.ctx, f.coord.LaneID, f.worker.LaneID, f.ms()-1); !ok {
		t.Fatal("the newest message is in a window that starts just before it")
	}
	if _, ok, _ := f.OldestToLaneSince(f.ctx, f.coord.LaneID, f.worker.LaneID, f.ms()+1); ok {
		t.Fatal("nothing is in a window that starts after the last message")
	}
	if _, ok, _ := f.OldestBroadcastSince(f.ctx, f.worker.LaneID, 0); ok {
		t.Fatal("a sender that broadcast nothing has a broadcast")
	}
}

func TestListThreadsAndTheInboxBadge(t *testing.T) {
	f := newMsgFixture(t)
	p, _ := f.GetProjectBySlug(f.ctx, "ropeshift")
	boss := f.coordinator(t, f.host.ID, p.ID, 40)
	ask := func(from string, seq int64, kind string) store.Message {
		m, _, err := f.CreateMessage(f.ctx, store.NewMessage{
			Address: "owner", FromKind: store.FromSession, FromID: from, SenderSeq: seq, Kind: kind, Body: "may I merge?",
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	// A coordinator's instruction waits for the owner. A worker's, and a notice, do not count.
	waiting := ask(boss.LaneID, 1, store.MsgInstruction)
	ask(f.worker.LaneID, 1, store.MsgInstruction)
	ask(boss.LaneID, 2, store.MsgNotice)
	if n, err := f.CountInboxAwaiting(f.ctx); err != nil || n != 1 {
		t.Fatalf("awaiting = %d, %v, want 1", n, err)
	}

	f.clock.Advance(time.Minute)
	queued := f.send(t, 5)
	f.clock.Advance(time.Minute)
	if _, _, err := f.CreateMessage(f.ctx, store.NewMessage{
		Address: "lane:" + boss.LaneID, ToLaneID: boss.LaneID, FromKind: store.FromOwner, FromID: owner, SenderSeq: 1,
		ReplyTo: waiting.ID, Kind: store.MsgAnswer, Body: "yes",
	}); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.CountInboxAwaiting(f.ctx); n != 0 {
		t.Fatalf("awaiting after the answer = %d", n)
	}

	threads, err := f.ListThreads(f.ctx, 10, 0)
	if err != nil || len(threads) != 4 {
		t.Fatalf("threads = %+v, %v", threads, err)
	}
	// The thread that changed last is first, and carries both its messages.
	if first := threads[0]; first.ThreadID != waiting.ID || first.Messages != 2 || first.Open != 1 || first.Awaiting != 0 {
		t.Fatalf("first thread = %+v", threads[0])
	}
	if second := threads[1]; second.ThreadID != queued.ID || second.Messages != 1 || second.Open != 1 {
		t.Fatalf("second thread = %+v", second)
	}
	older, err := f.ListThreads(f.ctx, 10, threads[0].LastAt)
	if err != nil || len(older) != 3 || older[0].ThreadID != queued.ID {
		t.Fatalf("threads before the first = %+v, %v", older, err)
	}
	if one, _ := f.ListThreads(f.ctx, 1, 0); len(one) != 1 {
		t.Fatalf("a limit of one gave %d threads", len(one))
	}
}

func TestSaturatedProjectsAndTheMachinesToTell(t *testing.T) {
	f := newMsgFixture(t)
	other := f.machine(t, "beta")
	p, _ := f.GetProjectBySlug(f.ctx, "ropeshift")
	remote := f.started(t, other.ID, p.ID, 21)
	loner := f.started(t, other.ID, "", 22)

	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		for seq := range int64(3) {
			if _, _, err := tx.CreateMessage(ctx, store.NewMessage{
				Address: "lane:" + f.worker.LaneID, ToLaneID: f.worker.LaneID, FromKind: store.FromOwner, FromID: owner, SenderSeq: seq + 1,
				Kind: store.MsgNotice, Body: "x",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, 1, func(m *store.NewMessage) { m.ToLaneID = loner.LaneID }) // no project

	if got, err := f.SaturatedProjects(f.ctx, 0, 3); err != nil || !slices.Equal(got, []string{p.ID}) {
		t.Fatalf("saturated at 3 = %v, %v", got, err)
	}
	if got, _ := f.SaturatedProjects(f.ctx, 0, 4); len(got) != 0 {
		t.Fatalf("saturated at 4 = %v", got)
	}
	if got, _ := f.SaturatedProjects(f.ctx, f.ms()+1, 1); len(got) != 0 {
		t.Fatalf("saturated in a window that starts after every message = %v", got)
	}

	f.send(t, 2, func(m *store.NewMessage) { m.ToLaneID = remote.LaneID })
	all, err := f.MachinesWithQueued(f.ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("machines with queued messages = %v, %v", all, err)
	}
	inProject, err := f.MachinesWithQueued(f.ctx, p.ID)
	slices.Sort(inProject)
	want := []string{f.host.ID, other.ID}
	slices.Sort(want)
	if err != nil || !slices.Equal(inProject, want) {
		t.Fatalf("machines with queued messages in the project = %v, %v, want %v", inProject, err, want)
	}
	if got, _ := f.MachinesWithQueued(f.ctx, "no-such-project"); len(got) != 0 {
		t.Fatalf("machines in a project that is not there = %v", got)
	}
}

// DesiredMessages keeps back the messages a kill switch holds and the ones past a project's hourly limit, and
// releases them when the switch is off or the hour has room.
func TestDesiredMessagesHoldBackWhatTheSwitchesAndTheLimitHold(t *testing.T) {
	f := newMsgFixture(t)
	p, _ := f.GetProjectBySlug(f.ctx, "ropeshift")
	boss := f.coordinator(t, f.host.ID, p.ID, 40)
	free := f.started(t, f.host.ID, "", 41)
	desired := func() []string {
		got, err := f.DesiredMessages(f.ctx, f.host.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ids(got)
	}
	to := func(from store.Session, seq int64) store.Message {
		return f.send(t, seq, func(m *store.NewMessage) {
			m.FromID, m.ToLaneID, m.Address = from.LaneID, free.LaneID, "lane:"+free.LaneID
		})
	}

	if _, err := f.SetPaused(f.ctx, p.ID, true, owner); err != nil {
		t.Fatal(err)
	}
	fromBoss, fromWorker := to(boss, 1), to(f.worker, 1)
	fromOutside := f.send(t, 3, func(m *store.NewMessage) {
		m.FromKind, m.FromID, m.ToLaneID, m.Address = store.FromOwner, owner, free.LaneID, "lane:"+free.LaneID
	})
	if got := desired(); !slices.Equal(got, []string{fromOutside.ID}) {
		t.Fatalf("desired while the project is paused = %v, want only the owner's", got)
	}
	before, _ := f.GetMachine(f.ctx, f.host.ID)
	if _, err := f.SetPaused(f.ctx, p.ID, false, owner); err != nil {
		t.Fatal(err)
	}
	if after, _ := f.GetMachine(f.ctx, f.host.ID); after.DesiredRev <= before.DesiredRev {
		t.Fatal("resuming the project did not tell the machine")
	}
	if got := desired(); len(got) != 3 || !slices.Contains(got, fromBoss.ID) || !slices.Contains(got, fromWorker.ID) {
		t.Fatalf("desired after the resume = %v", got)
	}

	// A message already at the worker is not held back by a switch: atcd has it.
	if err := f.SetHandsOff(f.ctx, true, owner); err != nil {
		t.Fatal(err)
	}
	if got := desired(); slices.Contains(got, fromBoss.ID) || !slices.Contains(got, fromWorker.ID) {
		t.Fatalf("desired while hands-off = %v, want the worker's and not the coordinator's", got)
	}
	if _, _, err := f.TransitionMessage(f.ctx, fromBoss.ID, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	if got := desired(); !slices.Contains(got, fromBoss.ID) {
		t.Fatalf("a message at the worker was held back: %v", got)
	}
	before, _ = f.GetMachine(f.ctx, f.host.ID)
	if err := f.SetHandsOff(f.ctx, false, owner); err != nil {
		t.Fatal(err)
	}
	if after, _ := f.GetMachine(f.ctx, f.host.ID); after.DesiredRev <= before.DesiredRev {
		t.Fatal("turning hands-off off did not tell the machine")
	}
}

func TestDesiredMessagesWaitPastTheProjectLimitUntilTheHourHasRoom(t *testing.T) {
	f := newMsgFixture(t)
	other := f.machine(t, "beta")
	p, _ := f.GetProjectBySlug(f.ctx, "ropeshift")
	busy := f.started(t, other.ID, p.ID, 21)

	var first store.Message
	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		for seq := range int64(store.ProjectMessageLimit) {
			m, _, err := tx.CreateMessage(ctx, store.NewMessage{
				Address: "lane:" + busy.LaneID, ToLaneID: busy.LaneID, FromKind: store.FromOwner, FromID: owner, SenderSeq: seq + 1,
				Kind: store.MsgNotice, Body: "x",
			})
			if err != nil {
				return err
			}
			if seq == 0 {
				first = m
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(30 * time.Minute)
	held := f.send(t, 1)
	f.clock.Advance(time.Second)
	later := f.send(t, 2)
	desired := func() []string {
		got, err := f.DesiredMessages(f.ctx, f.host.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ids(got)
	}
	if got := desired(); len(got) != 0 {
		t.Fatalf("messages past the limit are offered: %v", got)
	}
	// The first hour ends for the 300 earlier messages: the held ones fit now, in the order they came.
	f.clock.Advance(31 * time.Minute)
	if got := desired(); !slices.Equal(got, []string{held.ID, later.ID}) {
		t.Fatalf("desired after the earlier messages left the window = %v, want %v then %v", got, held.ID, later.ID)
	}
	_ = first
}

func TestThreadOpenCountsOnlyWhatStillNeedsTheRecipient(t *testing.T) {
	f := newMsgFixture(t)
	// A handed-off instruction stays open; a handed-off answer or notice does not.
	for i, kind := range []string{store.MsgInstruction, store.MsgAnswer, store.MsgNotice} {
		m := f.send(t, int64(100+i), func(n *store.NewMessage) { n.Kind = kind })
		if _, _, err := f.TransitionMessage(f.ctx, m.ID, store.MsgAtWorker, store.Transition{Actor: store.MachineActor(f.host.ID)}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.TransitionMessage(f.ctx, m.ID, store.MsgHandedOff, store.Transition{DeliveredVia: "claude_socket"}); err != nil {
			t.Fatal(err)
		}
		all, err := f.ListThreads(f.ctx, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int{store.MsgInstruction: 1}[kind]
		for _, th := range all {
			if th.ThreadID == m.ID && th.Open != want {
				t.Errorf("handed-off %s: open = %d, want %d", kind, th.Open, want)
			}
		}
	}
}

// The project hold is decided against one cutoff per project (X121): the message that brings the project's hour to
// ProjectMessageLimit is offered and the next ones wait, a message the machine already holds (at_worker) is offered
// past the limit, and another project on the same machine is not held by the first one's hour.
func TestDesiredMessagesHoldStartsAfterTheProjectsLimitthMessage(t *testing.T) {
	f := newMsgFixture(t)
	other := f.machine(t, "beta")
	p, _ := f.GetProjectBySlug(f.ctx, "ropeshift")
	busy := f.started(t, other.ID, p.ID, 21)
	quiet := f.project(t, "example")
	elsewhere := f.started(t, f.host.ID, quiet.ID, 22)

	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		for seq := range int64(store.ProjectMessageLimit - 1) {
			if _, _, err := tx.CreateMessage(ctx, store.NewMessage{
				Address: "lane:" + busy.LaneID, ToLaneID: busy.LaneID, FromKind: store.FromOwner, FromID: owner, SenderSeq: seq + 1,
				Kind: store.MsgNotice, Body: "x",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Second)
	last := f.send(t, 1) // the project's ProjectMessageLimit-th message of the hour
	f.clock.Advance(time.Second)
	held := f.send(t, 2)
	taken := f.send(t, 3)
	if _, _, err := f.TransitionMessage(f.ctx, taken.ID, store.MsgAtWorker, store.Transition{Actor: store.MachineActor(f.host.ID)}); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Second)
	unrelated := f.send(t, 4, func(n *store.NewMessage) { n.Address, n.ToLaneID = "lane:"+elsewhere.LaneID, elsewhere.LaneID })

	got, err := f.DesiredMessages(f.ctx, f.host.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{last.ID, taken.ID, unrelated.ID}; !slices.Equal(ids(got), want) {
		t.Fatalf("desired = %v, want %v (the %dth message, the one at the worker, the other project's); %v is held",
			ids(got), want, store.ProjectMessageLimit, held.ID)
	}
}
