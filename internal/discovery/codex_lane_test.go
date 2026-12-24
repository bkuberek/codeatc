package discovery_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestManagedCodexChildCannotTakeTheLane(t *testing.T) {
	r := newRig(t, caseNamed(t, "codex/0.172.0/linux/managed-nested-codex"))
	events := r.engine.Step(t.Context())
	var parent, child protocol.SessionRow
	for _, ev := range ofType(events, protocol.EventSessionUpdated) {
		row := rowOf(t, ev)
		switch row.PID {
		case 100:
			parent = row
		case 120:
			child = row
		}
	}
	if parent.State != protocol.StateWorking || parent.Kind != protocol.KindManaged || parent.LaneID == "" {
		t.Fatalf("parent: %+v", parent)
	}
	if child.PID != 120 || child.Kind != protocol.KindObserved || child.LaneID != "" || child.TmuxTarget != "" || child.TTY != "" {
		t.Fatalf("nested Codex inherited its parent's pane or lane: %+v", child)
	}
	// The nested process exits while its parent keeps writing the same rollout.
	var live []proc.Proc
	for _, p := range r.procs.Procs.All() {
		if p.PID != 120 {
			live = append(live, p)
		}
	}
	r.procs.Procs = proc.NewTable(live)
	r.now = r.now.Add(31 * time.Second)
	for _, ev := range r.engine.Step(t.Context()) {
		if ev.Type == protocol.EventSessionEnded && ev.LaneID == parent.LaneID {
			t.Fatal("child exit ended the managed lane")
		}
	}
	rows := r.engine.Snapshot().Rows
	found := false
	for _, row := range rows {
		if row.PID == 100 {
			found = true
		}
		if row.PID == 100 && (row.LaneID != parent.LaneID || row.State != protocol.StateWorking) {
			t.Fatalf("parent changed: %+v", row)
		}
	}
	if !found {
		t.Fatal("managed parent disappeared from the snapshot")
	}
}
