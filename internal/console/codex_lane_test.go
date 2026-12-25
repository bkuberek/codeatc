package console_test

import (
	"bufio"
	"os"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/fixtures/capture"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func workingCodexFixture(t *testing.T, name string) codex.TailState {
	t.Helper()
	dir := "../../testdata/fixtures/codex/0.172.0/linux/" + name
	if problems := capture.Check(dir, "", ""); len(problems) != 0 {
		t.Fatal(problems)
	}
	f, err := os.Open(dir + "/rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var tail codex.TailState
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line, err := codex.ParseLine(scanner.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		tail.Apply(line)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return tail
}

func TestManagedCodexProviderStatePrecedesLaunchFact(t *testing.T) {
	for _, snapshot := range []bool{false, true} {
		name := "upload"
		if snapshot {
			name = "snapshot"
		}
		t.Run(name, func(t *testing.T) {
			tail := workingCodexFixture(t, "managed-starting-race")
			derived := merge.Codex(&tail)
			h := newHarness(t)
			h.clock.Set(tail.LastAt.Add(time.Second))
			d := h.joined("alpha")
			d.mustBeat(report(), nil)
			pending := h.launch(d, protocol.ProviderCodex)
			row := h.row(100)
			row.ProcessStartedAt = tail.LastTaskAt.Add(-time.Second).UnixMilli()
			row.StartedAt, row.LastActivityAt, row.CWD = row.ProcessStartedAt, tail.LastAt.UnixMilli(), tail.Meta.CWD
			row.Model, row.CLIVersion = tail.Model, tail.Meta.CLIVersion
			row.Provider, row.Kind, row.LaneID = protocol.ProviderCodex, protocol.KindManaged, protocol.NullString(pending.LaneID)
			row.State, row.StateAt, row.StateReason, row.StateSource = derived.State, derived.At.UnixMilli(), derived.Reason, derived.Source
			row.ProviderSessionID = tail.Meta.ID
			// Discovery reports working while the console is still waiting for the launch fact.
			if reply := d.upload(d.event(protocol.EventSessionUpdated, pending.LaneID, 1, row)); len(reply.Rejected) != 0 {
				t.Fatal(reply.Rejected)
			}
			started := protocol.LaunchStarted{LaunchID: *pending.LaunchID, PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "lab-example-worker:@1.%1", CWD: row.CWD}
			if reply := d.upload(d.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, started)); len(reply.Rejected) != 0 {
				t.Fatal(reply.Rejected)
			}
			before, _ := h.st.GetSession(h.ctx(), pending.LaneID)
			if before.State != store.StateStarting || before.StateAt <= row.StateAt {
				t.Fatalf("race not reproduced: %s %d", before.State, before.StateAt)
			}
			if snapshot {
				d.mustBeat(nil, []protocol.SessionRow{row})
			} else if reply := d.upload(d.event(protocol.EventSessionUpdated, pending.LaneID, 1, row)); len(reply.Rejected) != 0 {
				t.Fatal(reply.Rejected)
			}
			got, _ := h.st.GetSession(h.ctx(), pending.LaneID)
			if got.State != store.StateWorking || deref(got.StateSource) != protocol.SourceRollout || got.StateAt <= before.StateAt || got.Generation != 1 || deref(got.ProviderSessionID) != tail.Meta.ID {
				t.Fatalf("provider state lost to launch timestamp: %s source %s at %d generation %d", got.State, deref(got.StateSource), got.StateAt, got.Generation)
			}
			// An old initial row cannot regress the recovered state.
			initial := row
			initial.State, initial.StateSource = protocol.StateStarting, protocol.SourceProcess
			d.mustBeat(nil, []protocol.SessionRow{initial})
			got, _ = h.st.GetSession(h.ctx(), pending.LaneID)
			if got.State != store.StateWorking {
				t.Fatalf("regressed to %s", got.State)
			}
		})
	}
}

func TestManagedCodexLaneRefusesAnotherProcess(t *testing.T) {
	for _, reused := range []bool{false, true} {
		name := "different-pid"
		if reused {
			name = "reused-pid"
		}
		t.Run(name, func(t *testing.T) {
			tail := workingCodexFixture(t, "managed-nested-codex")
			h := newHarness(t)
			h.clock.Set(tail.LastAt.Add(time.Second))
			d := h.joined("alpha")
			d.mustBeat(report(), nil)
			worker := h.launch(d, protocol.ProviderCodex)
			row := h.row(100)
			row.ProcessStartedAt = tail.LastTaskAt.Add(-time.Second).UnixMilli()
			row.StartedAt, row.LastActivityAt, row.CWD = row.ProcessStartedAt, tail.LastAt.UnixMilli(), tail.Meta.CWD
			row.Model, row.CLIVersion = tail.Model, tail.Meta.CLIVersion
			row.Provider, row.Kind, row.LaneID = protocol.ProviderCodex, protocol.KindManaged, protocol.NullString(worker.LaneID)
			started := protocol.LaunchStarted{LaunchID: *worker.LaunchID, PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "lab-example-worker:@1.%1", CWD: row.CWD}
			derived := merge.Codex(&tail)
			row.State, row.StateReason, row.StateSource, row.StateAt = derived.State, derived.Reason, derived.Source, h.nowMs()+1
			row.ProviderSessionID = tail.Meta.ID
			if reply := d.upload(d.event(protocol.EventSessionLaunchStarted, worker.LaneID, 1, started), d.event(protocol.EventSessionUpdated, worker.LaneID, 1, row)); len(reply.Rejected) != 0 {
				t.Fatal(reply.Rejected)
			}
			child := row
			if reused {
				child.ProcessStartedAt += int64(time.Second / time.Millisecond)
			} else {
				child.PID++
			}
			child.StateAt = h.nowMs() + 2
			ended := child
			ended.State = protocol.StateEnded
			reply := d.upload(d.event(protocol.EventSessionUpdated, worker.LaneID, 1, child), d.event(protocol.EventSessionEnded, worker.LaneID, 1, protocol.SessionEnded{SessionRow: ended, SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndProcessGone}}))
			if len(reply.Rejected) != 2 {
				t.Errorf("rejected %d rows, want both", len(reply.Rejected))
			}
			d.mustBeat(nil, []protocol.SessionRow{child, row})
			got, _ := h.st.GetSession(h.ctx(), worker.LaneID)
			if got.State != store.StateWorking || *got.PID != row.PID || *got.ProcessStartedAt != row.ProcessStartedAt {
				t.Fatalf("another process moved or ended the lane: %s", got.State)
			}
		})
	}
}
