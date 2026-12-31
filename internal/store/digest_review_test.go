package store_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// consoleNotice stores a notice of the console to the coordinator: a console_notice, held when the project holds it.
func (r *digestRig) consoleNotice(t *testing.T, mutate ...func(*store.NewMessage)) store.Message {
	t.Helper()
	seq, err := r.NextSenderSeq(r.ctx, store.FromSystem, store.SystemActor.ID)
	if err != nil {
		t.Fatal(err)
	}
	m := store.NewMessage{Address: "lane:" + r.coord.LaneID, ToLaneID: r.coord.LaneID, FromKind: store.FromSystem,
		FromID: store.SystemActor.ID, SenderSeq: seq, Kind: store.MsgNotice, Body: "notice " + r.NewID()}
	for _, fn := range mutate {
		fn(&m)
	}
	out, _, err := r.CreateMessage(r.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *digestRig) move(t *testing.T, id string, to ...string) {
	t.Helper()
	for _, s := range to {
		if _, _, err := r.TransitionMessage(r.ctx, id, s, store.Transition{}); err != nil {
			t.Fatal(err)
		}
	}
}

// A new generation of the coordinator keeps what the console holds for it: the held messages are readdressed to the
// new generation and stay held, with their hold time and deadlines, and a carrier's riders that had not left the
// console are held again.
func TestDigestNewGenerationKeepsHeldMessages(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 60}`)
	gen := r.coord.Generation
	toGen := func(m *store.NewMessage) { m.ToGeneration = &gen }
	held := r.consoleNotice(t, toGen)
	carrier := r.toCoord(t, store.MsgAnswer, toGen)
	r.clock.Advance(time.Minute)
	later := r.toCoord(t, store.MsgNotice, toGen)
	if r.get(t, held.ID).DigestID == nil || later.DigestClass == nil || later.DigestID != nil {
		t.Fatal("the rig did not hold and attach as expected")
	}

	s, err := r.StartGeneration(r.ctx, r.coord.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "p2"})
	if err != nil {
		t.Fatal(err)
	}
	if c := r.get(t, carrier.ID); c.State != store.MsgExpired {
		t.Fatalf("the old generation's carrier = %s, want expired", c.State)
	}
	for _, before := range []store.Message{held, later} {
		m := r.get(t, before.ID)
		if m.State != store.MsgQueued || m.DigestID != nil || m.ToGeneration == nil || *m.ToGeneration != s.Generation ||
			m.CreatedAt != before.CreatedAt || m.ExpiresAt != before.ExpiresAt {
			t.Fatalf("held message after a new generation = state %s digest %v generation %v created %d (was %d) expires %d (was %d)",
				m.State, m.DigestID, m.ToGeneration, m.CreatedAt, before.CreatedAt, m.ExpiresAt, before.ExpiresAt)
		}
	}
	if counts, _ := r.HeldDigestCounts(r.ctx); counts[r.coord.LaneID] != 2 {
		t.Fatalf("held after a new generation = %v, want 2", counts)
	}
	// The hold counts from when they were first held: the oldest is due 60 minutes after it was stored.
	r.clock.Advance(59 * time.Minute)
	if machines, err := r.FlushDueDigests(r.ctx); err != nil || len(machines) != 1 {
		t.Fatalf("flush at the original hold = %v, %v", machines, err)
	}
	if m := r.get(t, held.ID); m.DigestID == nil {
		t.Fatal("the readdressed message was not flushed at its hold")
	}
}

// A carrier that desired state holds back because its sender is stopped by a kill switch carries nothing: the held
// messages stay held, so Deliver now and the hold's end still reach them.
func TestDigestNeverRidesACarrierHeldBack(t *testing.T) {
	for _, sw := range []string{"paused", "hands-off"} {
		t.Run(sw, func(t *testing.T) {
			r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
			held := r.consoleNotice(t)
			from := r.worker
			if sw == "paused" {
				if _, err := r.SetPaused(r.ctx, r.p.ID, true, owner); err != nil {
					t.Fatal(err)
				}
			} else {
				// Hands-off holds back a coordinator: another project's coordinator writes to this one.
				other := r.project(t, "example-two")
				from = r.startedAs(t, r.m.ID, other.ID, store.RoleCoordinator, "", 12)
				if err := r.SetHandsOff(r.ctx, true, owner); err != nil {
					t.Fatal(err)
				}
			}
			carrier := r.toCoord(t, store.MsgInstruction, func(m *store.NewMessage) { m.FromID = from.LaneID })
			if slices.Contains(r.desired(t), carrier.ID) {
				t.Fatal("the rig's carrier is not held back")
			}
			if m := r.get(t, held.ID); m.DigestID != nil {
				t.Fatalf("a held notice rides a carrier held back: digest %v", *m.DigestID)
			}
			digest, flushed, err := r.FlushDigest(r.ctx, r.coord.LaneID)
			if err != nil || !flushed {
				t.Fatalf("deliver now = %v, %v", flushed, err)
			}
			if m := r.get(t, held.ID); m.DigestID == nil || *m.DigestID != digest.ID || !slices.Contains(r.desired(t), digest.ID) {
				t.Fatalf("deliver now did not deliver the held notice: digest %v, desired %v", m.DigestID, r.desired(t))
			}
		})
	}
}

// A carrier a kill switch holds back after its riders attached gives them up at the hold's end: the flush reclaims
// them and delivers them as a digest.
func TestDigestFlushReclaimsRidersOfACarrierHeldBack(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	held := r.consoleNotice(t)
	carrier := r.toCoord(t, store.MsgInstruction)
	if m := r.get(t, held.ID); m.DigestID == nil || *m.DigestID != carrier.ID {
		t.Fatal("the rig did not attach the notice")
	}
	if _, err := r.SetPaused(r.ctx, r.p.ID, true, owner); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(31 * time.Minute)
	if _, err := r.FlushDueDigests(r.ctx); err != nil {
		t.Fatal(err)
	}
	m := r.get(t, held.ID)
	if m.DigestID == nil || *m.DigestID == carrier.ID {
		t.Fatalf("the notice still rides the carrier held back: %v", m.DigestID)
	}
	if !slices.Contains(r.desired(t), *m.DigestID) {
		t.Fatalf("the digest that reclaimed it is not offered: %v", r.desired(t))
	}
}

// Riders follow their carrier to replied as well: they move to admitted, and none is left at the worker.
func TestDigestRidersFollowACarrierThatIsReplied(t *testing.T) {
	for _, path := range [][]string{{store.MsgAtWorker}, {store.MsgAtWorker, store.MsgHandedOff}} {
		t.Run(strings.Join(path, "-"), func(t *testing.T) {
			r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
			held := r.toCoord(t, store.MsgNotice)
			carrier := r.toCoord(t, store.MsgInstruction)
			r.move(t, carrier.ID, path...)
			r.seq++
			if _, _, err := r.CreateMessage(r.ctx, store.NewMessage{Address: "lane:" + r.worker.LaneID, ToLaneID: r.worker.LaneID,
				FromKind: store.FromSession, FromID: r.coord.LaneID, SenderSeq: r.seq, Kind: store.MsgAnswer, Body: "done",
				ReplyTo: carrier.ID}); err != nil {
				t.Fatal(err)
			}
			if c := r.get(t, carrier.ID); c.State != store.MsgReplied {
				t.Fatalf("carrier = %s, want replied", c.State)
			}
			if m := r.get(t, held.ID); m.State != store.MsgAdmitted {
				t.Fatalf("rider = %s, want admitted", m.State)
			}
		})
	}
}

// A message a session sends in reply to one the coordinator sent wakes it, whatever its kind: it answers the
// coordinator's own question.
func TestDigestAReplyToTheCoordinatorWakes(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	r.seq++
	question, _, err := r.CreateMessage(r.ctx, store.NewMessage{Address: "lane:" + r.worker.LaneID, ToLaneID: r.worker.LaneID,
		FromKind: store.FromSession, FromID: r.coord.LaneID, SenderSeq: r.seq, Kind: store.MsgInstruction, Body: "which?"})
	if err != nil {
		t.Fatal(err)
	}
	answer := r.toCoord(t, store.MsgNotice, func(m *store.NewMessage) { m.ReplyTo = question.ID })
	if answer.DigestClass != nil {
		t.Fatalf("a notice that answers the coordinator's question was held as %s", *answer.DigestClass)
	}
	if !slices.Contains(r.desired(t), answer.ID) {
		t.Fatal("the answer is not offered")
	}
	// A notice in reply to someone else's message is still held.
	other := r.toCoord(t, store.MsgNotice)
	if again := r.toCoord(t, store.MsgNotice, func(m *store.NewMessage) { m.ReplyTo = other.ID }); again.DigestClass == nil {
		t.Fatal("a notice that replies to a peer's message woke")
	}
}

// Unchecking a class releases its held messages at the next flush.
func TestDigestUncheckingAClassReleasesIt(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	peer := r.toCoord(t, store.MsgNotice)
	console := r.consoleNotice(t)
	only := json.RawMessage(`{"digest_classes": ["console_notice"]}`)
	if _, err := r.UpdateProject(r.ctx, r.p.ID, store.ProjectUpdate{Economy: &only}, owner); err != nil {
		t.Fatal(err)
	}
	machines, err := r.FlushDueDigests(r.ctx)
	if err != nil || len(machines) != 1 {
		t.Fatalf("flush after unchecking a class = %v, %v", machines, err)
	}
	if m := r.get(t, peer.ID); m.DigestID == nil {
		t.Fatal("the unchecked class is still held")
	}
	if m := r.get(t, console.ID); m.DigestID == nil {
		t.Fatal("the flush left the checked class behind")
	}
}

// A flush that races carriers never sends a digest that carries nothing.
func TestDigestFlushRacingACarrierNeverSendsAnEmptyDigest(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	for range 40 {
		r.toCoord(t, store.MsgNotice)
		var wg sync.WaitGroup
		var digest store.Message
		var flushed bool
		var flushErr, carryErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			digest, flushed, flushErr = r.FlushDigest(r.ctx, r.coord.LaneID)
		}()
		r.seq++
		seq := r.seq
		go func() {
			defer wg.Done()
			<-start
			_, _, carryErr = r.CreateMessage(r.ctx, store.NewMessage{Address: "lane:" + r.coord.LaneID, ToLaneID: r.coord.LaneID,
				FromKind: store.FromSession, FromID: r.worker.LaneID, SenderSeq: seq, Kind: store.MsgAnswer, Body: "report"})
		}()
		close(start)
		wg.Wait()
		if flushErr != nil || carryErr != nil {
			t.Fatalf("flush %v, carrier %v", flushErr, carryErr)
		}
		if !flushed {
			continue
		}
		riders, err := r.DigestRiders(r.ctx, []string{digest.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(riders[digest.ID]) == 0 {
			t.Fatalf("an empty digest was sent: %q", digest.Body)
		}
	}
}

// A flush whose held messages a carrier took after the flush read them stores no digest: it would wake the
// coordinator to say it carries messages it does not.
func TestDigestFlushThatFindsNothingLeftStoresNoDigest(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	held := r.toCoord(t, store.MsgNotice)
	carrier := r.NewID()
	defer store.SetFlushHook(func(ctx context.Context, q *store.Queries) error {
		return q.AttachHeldElsewhere(ctx, r.coord.LaneID, carrier)
	})()
	before, err := r.RawCount(r.ctx, "messages", "from_kind = 'system'")
	if err != nil {
		t.Fatal(err)
	}
	if digest, flushed, err := r.FlushDigest(r.ctx, r.coord.LaneID); err != nil || flushed {
		t.Fatalf("a flush that carries nothing = flushed %v, %v: %q", flushed, err, digest.Body)
	}
	if after, _ := r.RawCount(r.ctx, "messages", "from_kind = 'system'"); after != before {
		t.Fatalf("an empty digest was stored: %d system messages, was %d", after, before)
	}
	// The flush's transaction rolled back with it: the message is still held.
	if m := r.get(t, held.ID); m.DigestID != nil {
		t.Fatalf("held message after the empty flush rides %v", *m.DigestID)
	}
}

// A rider whose carrier is settled while it is still open expires at its own deadline: no rider stays open for ever.
func TestDigestExpiresARiderLeftOpenByItsCarrier(t *testing.T) {
	r := newDigestRig(t, `{"digest_hold_minutes": 30}`)
	held := r.toCoord(t, store.MsgNotice)
	carrier := r.toCoord(t, store.MsgInstruction)
	r.move(t, carrier.ID, store.MsgAtWorker)
	if err := r.SetMessageStateRaw(r.ctx, carrier.ID, store.MsgAdmitted); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(store.DefaultExpiresIn + time.Minute)
	if _, err := r.ExpireMessages(r.ctx); err != nil {
		t.Fatal(err)
	}
	if m := r.get(t, held.ID); m.State != store.MsgExpired {
		t.Fatalf("a rider whose carrier is settled = %s, want expired", m.State)
	}
}
