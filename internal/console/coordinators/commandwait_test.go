package coordinators_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A pending command that waits past command_wait_notice_minutes tells the coordinator that queued it, once, why it
// waits, as its worker's machine last said; one typed or replaced before the bound tells nothing, and 0 turns the
// notice off (X165).
func TestAWaitingCommandTellsItsCoordinatorWhyOnce(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	launch := func() store.Session {
		launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
		if err != nil {
			t.Fatal(err)
		}
		return r.started(launched, store.StateIdle, "")
	}
	worker, quiet := launch(), launch()
	seq := int64(0)
	upload := func(lane store.Session, typ string, data any) {
		t.Helper()
		seq++
		ev, err := protocol.NewEvent(seq, protocol.NewULID(), typ, r.clock.Now().UnixMilli(), lane.LaneID, lane.Generation, data)
		if err != nil {
			t.Fatal(err)
		}
		if reply, err := alpha.client.Upload(t.Context(), protocol.UploadRequest{Epoch: alpha.epoch, Events: []protocol.Event{ev}}); err != nil || len(reply.Rejected) != 0 {
			t.Fatalf("upload %s = %+v, %v", typ, reply, err)
		}
	}
	told := func(text string) int {
		t.Helper()
		open, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range open {
			if strings.Contains(m.Body, text) {
				n++
			}
		}
		return n
	}

	cmd, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact", Instructions: "secret plan", WhenIdle: true, TimeoutMs: time.Hour.Milliseconds()})
	if err != nil {
		t.Fatal(err)
	}
	typed, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: quiet.LaneID, Command: "/compact", WhenIdle: true, TimeoutMs: time.Hour.Milliseconds()})
	if err != nil {
		t.Fatal(err)
	}
	upload(worker, protocol.EventSessionCommandWaiting, protocol.CommandWaiting{CommandID: cmd.CommandID, Reason: protocol.CommandWaitingNotAtPrompt, State: protocol.StateWorking})
	upload(worker, protocol.EventSessionCommandWaiting, protocol.CommandWaiting{CommandID: cmd.CommandID, Reason: protocol.CommandWaitingTurnRunning})
	upload(quiet, protocol.EventSessionCommandTyped, protocol.CommandTyped{CommandID: typed.CommandID, Command: protocol.CommandCompact, Generation: quiet.Generation})

	// Before the bound: nothing.
	r.clock.Advance(9 * time.Minute)
	r.sweeps(3)
	if n := told("has waited"); n != 0 {
		t.Fatalf("told %d times before the bound", n)
	}
	// Past it: once, with the last reason, the time left and no instructions, however many ticks pass.
	r.clock.Advance(2 * time.Minute)
	eventually(t, "the wait notice", func() bool { return told("has waited") == 1 })
	r.sweeps(3)
	ref := worker.Handle
	if ref == "" {
		ref = protocol.AddressLane + worker.LaneID
	}
	want := "Your /compact for " + ref + " has waited 11 minutes and is not typed yet: the worker's screen shows a running turn. " +
		"It stays queued for 49 minutes more"
	if told(want) != 1 || told("has waited") != 1 || told("secret plan") != 0 {
		open, _ := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		t.Fatalf("notices %+v, want one holding %q", open, want)
	}

	// Off: a replacing command waits past the bound and tells nothing.
	if got := r.do(http.MethodPatch, "/v1/settings", map[string]any{"command_wait_notice_minutes": 0}); got.status != http.StatusOK {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact", WhenIdle: true, TimeoutMs: time.Hour.Milliseconds()}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(30 * time.Minute)
	r.sweeps(3)
	if n := told("has waited"); n != 1 {
		t.Fatalf("told %d times with the notice off", n)
	}
}
