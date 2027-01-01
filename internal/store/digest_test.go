package store_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// digestRig is a project with a live coordinator and a worker on alpha, its hold set by the test.
type digestRig struct {
	*fixture
	p      store.Project
	m      store.Machine
	coord  store.Session
	worker store.Session
	seq    int64
}

func newDigestRig(t *testing.T, economy string) *digestRig {
	t.Helper()
	f := newFixture(t)
	r := &digestRig{fixture: f, m: f.machine(t, "alpha"), p: f.project(t, "example")}
	r.coord = f.startedAs(t, r.m.ID, r.p.ID, store.RoleCoordinator, "", 10)
	r.worker = f.startedAs(t, r.m.ID, r.p.ID, store.RoleWorker, r.coord.LaneID, 11)
	if economy != "" {
		raw := json.RawMessage(economy)
		var err error
		if r.p, err = f.UpdateProject(f.ctx, r.p.ID, store.ProjectUpdate{Economy: &raw}, owner); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// toCoord stores a message from the worker to the coordinator.
func (r *digestRig) toCoord(t *testing.T, kind string, mutate ...func(*store.NewMessage)) store.Message {
	t.Helper()
	r.seq++
	m := store.NewMessage{Address: "lane:" + r.coord.LaneID, ToLaneID: r.coord.LaneID, FromKind: store.FromSession,
		FromID: r.worker.LaneID, SenderSeq: r.seq, Kind: kind, Body: kind + " " + r.NewID()}
	for _, fn := range mutate {
		fn(&m)
	}
	out, _, err := r.CreateMessage(r.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *digestRig) desired(t *testing.T) []string {
	t.Helper()
	got, err := r.DesiredMessages(r.ctx, r.m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return ids(got)
}

func (r *digestRig) get(t *testing.T, id string) store.Message {
	t.Helper()
	m, err := r.GetMessage(r.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDigestClasses(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    store.NewMessage
		want string
	}{
		{"owner", store.NewMessage{FromKind: store.FromOwner, Kind: store.MsgNotice}, ""},
		{"a request's message", store.NewMessage{FromKind: store.FromSystem, Kind: store.MsgNotice, RequestID: "r"}, ""},
		{"a peer's notice", store.NewMessage{FromKind: store.FromSession, Kind: store.MsgNotice}, store.DigestPeerNotice},
		{"a worker's report", store.NewMessage{FromKind: store.FromSession, Kind: store.MsgAnswer}, ""},
		{"a peer's instruction", store.NewMessage{FromKind: store.FromSession, Kind: store.MsgInstruction}, ""},
		{"a console notice", store.NewMessage{FromKind: store.FromSystem, Kind: store.MsgNotice}, store.DigestConsoleNotice},
		{"a console notice that wakes", store.NewMessage{FromKind: store.FromSystem, Kind: store.MsgNotice, Class: store.ClassWake}, ""},
		{"a classed console notice", store.NewMessage{FromKind: store.FromSystem, Kind: store.MsgNotice, Class: store.DigestLaunchStarted}, store.DigestLaunchStarted},
	} {
		if got := store.DigestClassOf(tc.m); got != tc.want {
			t.Errorf("%s: class %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDigestOffDeliversEverythingAsBefore(t *testing.T) {
	r := newDigestRig(t, "")
	n := r.toCoord(t, store.MsgNotice)
	if n.DigestClass != nil || !slices.Contains(r.desired(t), n.ID) {
		t.Fatalf("with no hold a notice is held: class %v, desired %v", n.DigestClass, r.desired(t))
	}
}

func TestDigestHoldsNoticesAndTheNextWakeCarriesThem(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	first := r.toCoord(t, store.MsgNotice)
	r.clock.Advance(time.Minute)
	second := r.toCoord(t, store.MsgNotice)
	if first.DigestClass == nil || *first.DigestClass != store.DigestPeerNotice || first.State != store.MsgQueued {
		t.Fatalf("a peer notice to the coordinator was not held: %+v", first)
	}
	if got := r.desired(t); len(got) != 0 {
		t.Fatalf("desired while held = %v, want none", got)
	}
	counts, err := r.HeldDigestCounts(r.ctx)
	if err != nil || counts[r.coord.LaneID] != 2 {
		t.Fatalf("held counts = %v, %v", counts, err)
	}

	// A notice to the worker is never held: only a coordinator's are.
	r.seq++
	toWorker, _, err := r.CreateMessage(r.ctx, store.NewMessage{Address: "lane:" + r.worker.LaneID, ToLaneID: r.worker.LaneID,
		FromKind: store.FromSession, FromID: r.coord.LaneID, SenderSeq: r.seq, Kind: store.MsgNotice, Body: "fyi"})
	if err != nil || toWorker.DigestClass != nil {
		t.Fatalf("a worker's notice was held: %+v, %v", toWorker, err)
	}

	// A report wakes the coordinator and carries both held notices, oldest first.
	report := r.toCoord(t, store.MsgAnswer)
	if report.DigestClass != nil {
		t.Fatal("a report was held")
	}
	// Both were stored in the same millisecond, so their order is their IDs'; the set is what matters.
	if got, want := r.desired(t), []string{toWorker.ID, report.ID}; !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Fatalf("desired = %v, want the worker's message and the report alone", got)
	}
	riders, err := r.DigestRiders(r.ctx, []string{report.ID})
	if err != nil || !slices.Equal(ids(riders[report.ID]), []string{first.ID, second.ID}) {
		t.Fatalf("riders = %v, %v", ids(riders[report.ID]), err)
	}

	// The carried messages follow their carrier, route and all, to admission.
	for _, to := range []string{store.MsgAtWorker, store.MsgHandedOff, store.MsgAdmitted} {
		if _, _, err := r.TransitionMessage(r.ctx, report.ID, to, store.Transition{DeliveredVia: "codex_queue"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{first.ID, second.ID} {
		m := r.get(t, id)
		if m.State != store.MsgAdmitted || m.DeliveredVia == nil || *m.DeliveredVia != "codex_queue" || m.DigestID == nil || *m.DigestID != report.ID {
			t.Fatalf("carried %s = state %s via %v digest %v", id, m.State, m.DeliveredVia, m.DigestID)
		}
	}
	if counts, _ := r.HeldDigestCounts(r.ctx); counts[r.coord.LaneID] != 0 {
		t.Fatalf("held after delivery = %v", counts)
	}
}

func TestDigestNeverHoldsTheOwnerOrADeadline(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	soon := r.toCoord(t, store.MsgNotice, func(m *store.NewMessage) { m.ExpiresAt = r.ms() + (10 * time.Minute).Milliseconds() })
	replyBy := r.ms() + (20 * time.Minute).Milliseconds()
	asked := r.toCoord(t, store.MsgNotice, func(m *store.NewMessage) { m.ReplyBy = &replyBy })
	later := r.ms() + (31 * time.Minute).Milliseconds()
	notSoon := r.toCoord(t, store.MsgNotice, func(m *store.NewMessage) { m.ReplyBy = &later })
	owners, _, err := r.CreateMessage(r.ctx, store.NewMessage{Address: "lane:" + r.coord.LaneID, ToLaneID: r.coord.LaneID,
		FromKind: store.FromOwner, FromID: owner, SenderSeq: 1, Kind: store.MsgNotice, Body: "fyi"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []store.Message{soon, asked, owners} {
		if m.DigestClass != nil {
			t.Errorf("%s was held: %q", m.Body, *m.DigestClass)
		}
	}
	if notSoon.DigestClass == nil {
		t.Error("a notice whose deadline is past the hold wakes")
	}
}

func TestDigestClassesTheOwnerMovesToWakeAreDelivered(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30, "digest_classes": ["launch_started"]}`)
	if n := r.toCoord(t, store.MsgNotice); n.DigestClass != nil {
		t.Fatalf("a peer notice was held though its class wakes: %v", *n.DigestClass)
	}
}

func TestDigestFlushesAtTheHoldAtMaxItemsAndOnDeliverNow(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30, "digest_max_items": 3}`)
	first := r.toCoord(t, store.MsgNotice)
	r.toCoord(t, store.MsgNotice)

	// Not due yet.
	if machines, err := r.FlushDueDigests(r.ctx); err != nil || len(machines) != 0 {
		t.Fatalf("flush before the hold = %v, %v", machines, err)
	}
	// The hold passes: one digest of the console carries both.
	r.clock.Advance(30 * time.Minute)
	machines, err := r.FlushDueDigests(r.ctx)
	if err != nil || !slices.Equal(machines, []string{r.m.ID}) {
		t.Fatalf("flush at the hold = %v, %v", machines, err)
	}
	got := r.desired(t)
	if len(got) != 1 {
		t.Fatalf("desired after the flush = %v, want the digest alone", got)
	}
	digest := r.get(t, got[0])
	if digest.FromKind != store.FromSystem || digest.Kind != store.MsgNotice || digest.DigestClass != nil ||
		!strings.HasPrefix(digest.Body, "[atc digest] 2 held messages") {
		t.Fatalf("digest = %+v", digest)
	}
	if m := r.get(t, first.ID); m.DigestID == nil || *m.DigestID != digest.ID {
		t.Fatalf("the first notice rides with %v, want the digest", m.DigestID)
	}

	// The third held message flushes at once.
	a, b, c := r.toCoord(t, store.MsgNotice), r.toCoord(t, store.MsgNotice), r.toCoord(t, store.MsgNotice)
	riders := map[string]bool{}
	for _, m := range []store.Message{a, b, c} {
		if m = r.get(t, m.ID); m.DigestID == nil {
			t.Fatalf("message %s still held after the third", m.ID)
		}
		riders[*m.DigestID] = true
	}
	if len(riders) != 1 {
		t.Fatalf("max items flushed into %d digests", len(riders))
	}

	// Deliver now flushes what is held; nothing held is no digest.
	r.toCoord(t, store.MsgNotice)
	if _, flushed, err := r.FlushDigest(r.ctx, r.coord.LaneID); err != nil || !flushed {
		t.Fatalf("deliver now = %v, %v", flushed, err)
	}
	if _, flushed, err := r.FlushDigest(r.ctx, r.coord.LaneID); err != nil || flushed {
		t.Fatalf("deliver now with nothing held = %v, %v", flushed, err)
	}
}

func TestDigestHoldSetToZeroFlushes(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	held := r.toCoord(t, store.MsgNotice)
	off := json.RawMessage(`{"digest_hold_minutes": 0}`)
	if _, err := r.UpdateProject(r.ctx, r.p.ID, store.ProjectUpdate{Economy: &off}, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FlushDueDigests(r.ctx); err != nil {
		t.Fatal(err)
	}
	if m := r.get(t, held.ID); m.DigestID == nil {
		t.Fatal("a hold of 0 left a message held")
	}
}

func TestDigestCarriedMessagesExpireAndSettleWithTheirCarrier(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	short := r.toCoord(t, store.MsgNotice, func(m *store.NewMessage) { m.ExpiresAt = r.ms() + (40 * time.Minute).Milliseconds() })
	report := r.toCoord(t, store.MsgAnswer)
	if _, _, err := r.TransitionMessage(r.ctx, report.ID, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	// The carried message's own expiry passes: it waits with its carrier.
	r.clock.Advance(41 * time.Minute)
	if _, err := r.ExpireMessages(r.ctx); err != nil {
		t.Fatal(err)
	}
	if m := r.get(t, short.ID); m.State != store.MsgAtWorker {
		t.Fatalf("a carried message expired on its own: %s", m.State)
	}
	if _, _, err := r.TransitionMessage(r.ctx, report.ID, store.MsgRefused, store.Transition{Reason: store.ReasonUndeliverable}); err != nil {
		t.Fatal(err)
	}
	if m := r.get(t, short.ID); m.State != store.MsgRefused || m.Reason == nil || *m.Reason != store.ReasonUndeliverable {
		t.Fatalf("a carried message after its carrier's refusal = %s %v", m.State, m.Reason)
	}
}
