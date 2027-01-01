package store_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// candidates reads the coordinators between tasks.
func (r *idleRig) candidates(t *testing.T) []store.CompactionCandidate {
	t.Helper()
	got, err := r.CompactionCandidates(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// between says the coordinator is between tasks because of trigger, for reason, or (with trigger empty) that it is not.
func (r *idleRig) between(t *testing.T, trigger, reason string) {
	t.Helper()
	got := r.candidates(t)
	if trigger == "" {
		if len(got) != 0 {
			t.Fatalf("between tasks: %+v", got)
		}
		return
	}
	if len(got) != 1 || got[0].LaneID != r.coord.LaneID || got[0].ProjectID != r.project.ID || got[0].TriggerLaneID != trigger ||
		got[0].TriggerReason != reason || got[0].Generation != r.coord.Generation {
		t.Fatalf("candidates = %+v, want the coordinator for %s (%s)", got, trigger, reason)
	}
}

func (r *idleRig) setState(t *testing.T, lane, state string) {
	t.Helper()
	if _, _, err := r.SetSessionState(r.ctx, lane, store.StateChange{To: state}); err != nil {
		t.Fatal(err)
	}
}

func (r *idleRig) report(t *testing.T, lane, state string) {
	t.Helper()
	r.clock.Advance(time.Second)
	if _, _, err := r.ReportProgress(r.ctx, lane, store.Progress{Item: "E5", State: state}); err != nil {
		t.Fatal(err)
	}
}

func (r *idleRig) compact(t *testing.T) bool {
	t.Helper()
	queued, err := r.QueueCompaction(r.ctx, store.SelfCommand{
		LaneID: r.coord.LaneID, Generation: r.coord.Generation, Command: protocol.CommandCompact, Text: "/compact Keep the lanes.",
		InstructionsBytes: len("Keep the lanes."), ActorKind: store.SystemActor.Kind, ActorID: store.SystemActor.ID,
	}, store.CompactionQueued{ContextUsedTokens: 160000, ThresholdTokens: 150000, TriggerLaneID: r.worker.LaneID, TriggerReason: "done"})
	if err != nil {
		t.Fatal(err)
	}
	return queued
}

// A coordinator is between tasks once a session of its launch reports done or in review, or ends, after its
// generation started or its last compaction; idle, with no message, own command or pending command waiting; and never
// under hands-off or in a paused project (coordinators.md, "Compaction").
func TestCompactionCandidates(t *testing.T) {
	r := newIdleRig(t)
	r.setState(t, r.coord.LaneID, store.StateIdle)
	r.between(t, "", "")

	r.report(t, r.worker.LaneID, "in_progress")
	r.between(t, "", "")
	r.report(t, r.worker.LaneID, "in_review")
	r.between(t, r.worker.LaneID, "in_review")

	// A session the coordinator did not launch puts it nowhere.
	other := r.started(t, r.coord.MachineID, r.project.ID, 7)
	r.report(t, other.LaneID, "done")
	r.between(t, r.worker.LaneID, "in_review")

	// Not while it works, and not while a message waits for it.
	r.setState(t, r.coord.LaneID, store.StateWorking)
	r.between(t, "", "")
	r.setState(t, r.coord.LaneID, store.StateIdle)
	msg, _, err := r.CreateMessage(r.ctx, store.NewMessage{FromKind: store.FromSession, FromID: r.worker.LaneID, SenderSeq: 1,
		Kind: store.MsgAnswer, Address: protocol.AddressLane + r.coord.LaneID, ToLaneID: r.coord.LaneID, Body: "Done."})
	if err != nil {
		t.Fatal(err)
	}
	r.between(t, "", "")
	for _, state := range []string{store.MsgAtWorker, store.MsgAdmitted} {
		if _, _, err := r.TransitionMessage(r.ctx, msg.ID, state, store.Transition{Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
	}
	r.between(t, r.worker.LaneID, "in_review")

	// A notice held for the coordinator's digest waits for no turn of its own, so it does not hold the compaction back.
	digest := json.RawMessage(`{"digest_hold_minutes":30}`)
	if _, err := r.UpdateProject(r.ctx, r.project.ID, store.ProjectUpdate{Economy: &digest}, "owner"); err != nil {
		t.Fatal(err)
	}
	held, _, err := r.CreateMessage(r.ctx, store.NewMessage{FromKind: store.FromSession, FromID: r.worker.LaneID, SenderSeq: 2,
		Kind: store.MsgNotice, Address: protocol.AddressLane + r.coord.LaneID, ToLaneID: r.coord.LaneID, Body: "FYI."})
	if err != nil {
		t.Fatal(err)
	}
	if held.DigestClass == nil || held.State != store.MsgQueued {
		t.Fatalf("the notice was not held for the digest: %+v", held)
	}
	r.between(t, r.worker.LaneID, "in_review")

	// Not under hands-off, nor in a paused project.
	if err := r.SetHandsOff(r.ctx, true, "owner"); err != nil {
		t.Fatal(err)
	}
	r.between(t, "", "")
	if err := r.SetHandsOff(r.ctx, false, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetPaused(r.ctx, r.project.ID, true, "owner"); err != nil {
		t.Fatal(err)
	}
	r.between(t, "", "")
	if _, err := r.SetPaused(r.ctx, r.project.ID, false, "owner"); err != nil {
		t.Fatal(err)
	}
	r.between(t, r.worker.LaneID, "in_review")

	// Queued once, with its event; never over a command already waiting, and the queued command takes the
	// coordinator out of the candidates.
	if !r.compact(t) {
		t.Fatal("the compaction was not queued")
	}
	if r.compact(t) {
		t.Fatal("a second compaction replaced the first")
	}
	evs, err := r.EventsOfType(r.ctx, store.EventCompactionQueued, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].ActorKind != store.ActorSystem || evs[0].SubjectID != r.coord.LaneID {
		t.Fatalf("events = %+v", evs)
	}
	var data map[string]any
	if err := json.Unmarshal(evs[0].Data, &data); err != nil {
		t.Fatal(err)
	}
	if data["command"] != "/compact" || data["context_used_tokens"] != float64(160000) || data["threshold_tokens"] != float64(150000) ||
		data["trigger_lane_id"] != r.worker.LaneID || data["trigger_reason"] != "done" || data["instructions_bytes"] != float64(len("Keep the lanes.")) {
		t.Fatalf("event data = %v", data)
	}
	waiting, err := r.ListSelfCommands(r.ctx)
	if err != nil || len(waiting) != 1 || waiting[0].ActorKind != store.ActorSystem || waiting[0].Text != "/compact Keep the lanes." {
		t.Fatalf("self commands = %+v, %v", waiting, err)
	}
	r.between(t, "", "")

	// Once typed, the same task boundary does not count again: the next needs a new one.
	if dropped, err := r.DropSelfCommand(r.ctx, waiting[0]); err != nil || !dropped {
		t.Fatalf("drop: %v, %v", dropped, err)
	}
	r.between(t, "", "")
	r.clock.Advance(time.Second)
	if _, _, err := r.EndSession(r.ctx, r.worker.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	r.between(t, r.worker.LaneID, "ended")

	// A pending command for the coordinator holds it too. The command names the role the coordinator has now.
	coord, err := r.GetSession(r.ctx, r.coord.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	r.queue(t, coord, coord, protocol.CommandCompact)
	r.between(t, "", "")
}

// The economy settings' context thresholds default to 0, accept whole tokens up to 10,000,000, and a null puts one
// back to its default.
func TestEconomyContextThresholds(t *testing.T) {
	if e := store.ParseEconomy(json.RawMessage(`{}`)); e.CoordinatorCompactAboveTokens != 0 || e.ReuseBelowTokens != 0 {
		t.Fatalf("defaults = %+v", e)
	}
	merged, err := store.MergeEconomy(nil, json.RawMessage(`{"coordinator_compact_above_tokens":150000,"reuse_below_tokens":100000}`))
	if err != nil {
		t.Fatal(err)
	}
	if e := store.ParseEconomy(merged); e.CoordinatorCompactAboveTokens != 150000 || e.ReuseBelowTokens != 100000 {
		t.Fatalf("parsed = %+v", e)
	}
	for _, bad := range []string{`{"reuse_below_tokens":-1}`, `{"coordinator_compact_above_tokens":10000001}`, `{"reuse_below_tokens":1.5}`, `{"coordinator_compact_above_tokens":"150000"}`} {
		if _, err := store.MergeEconomy(merged, json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	back, err := store.MergeEconomy(merged, json.RawMessage(`{"reuse_below_tokens":null,"coordinator_compact_above_tokens":10000000}`))
	if err != nil {
		t.Fatal(err)
	}
	if e := store.ParseEconomy(back); e.ReuseBelowTokens != 0 || e.CoordinatorCompactAboveTokens != 10000000 {
		t.Fatalf("after null = %+v", e)
	}
}
