package discovery_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type nestedSource struct {
	proc.Source
	environment proc.LaneEnvironmentSource
}

func (s nestedSource) LaneEnvironment(ctx context.Context, pid int) (proc.LaneEnvironment, error) {
	return s.environment.LaneEnvironment(ctx, pid)
}

type fixtureLaneEnvironment struct {
	lane string
	err  error
}

func (f fixtureLaneEnvironment) LaneEnvironment(context.Context, int) (proc.LaneEnvironment, error) {
	return proc.LaneEnvironment{LaneID: f.lane, Project: "example", Role: "reviewer"}, f.err
}

func TestNestedAttributionAndUnreadableEnvironment(t *testing.T) {
	parent := protocol.NewULID()
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"nested", nil, parent}, {"unreadable", errors.New("unreadable"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRigWith(t, caseNamed(t, claudeIdle), func(cfg *discovery.Config) {
				cfg.Procs = nestedSource{cfg.Procs, fixtureLaneEnvironment{parent, tc.err}}
			})
			rows := ofType(r.step(0), protocol.EventSessionUpdated)
			if len(rows) != 1 {
				t.Fatalf("rows: %d", len(rows))
			}
			row := rowOf(t, rows[0])
			if row.ParentLaneID != tc.want || row.Kind != protocol.KindObserved {
				t.Fatal("incorrect nested attribution")
			}
			lane := protocol.NewULID()
			r.engine.AssignLanes([]protocol.LaneAssignment{{PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, LaneID: lane, Generation: 1}})
			r.step(2 * time.Second)
			if r.engine.Snapshot().Rows[0].ParentLaneID != tc.want {
				t.Fatal("assignment lost parent")
			}
		})
	}
}

func TestObservedStartingWithoutTranscriptIsBounded(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeNoReg))
	r.step(0)
	snap := r.engine.Snapshot()
	if len(snap.Rows) != 1 {
		t.Fatalf("rows: %d", len(snap.Rows))
	}
	row := snap.Rows[0]
	r.now = time.UnixMilli(row.ProcessStartedAt).Add(discovery.NoTranscriptAfter - time.Second)
	r.step(0)
	if r.engine.Snapshot().Rows[0].State != protocol.StateStarting {
		t.Fatal("diagnostic fired before the bound")
	}
	r.step(2 * time.Second)
	row = r.engine.Snapshot().Rows[0]
	if row.State != protocol.StateIdle || row.StateReason != "no_transcript" {
		t.Fatalf("state %s reason %s", row.State, row.StateReason)
	}
	// A later registry state clears the diagnostic, including idle to idle.
	p, _ := r.procs.Procs.Get(row.PID)
	registryFor(t, r.home, p, "11111111-2222-4333-8444-555555555555", "/tmp/example", "idle", "")
	r.step(31 * time.Second)
	row = r.engine.Snapshot().Rows[0]
	if row.StateReason == "no_transcript" || row.StateSource != protocol.SourceRegistry {
		t.Fatal("provider state did not clear diagnostic")
	}
}

func TestRealTmuxNestedFakeCarriesParentLane(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", "claude")
	copyExecutable(t, agent)
	parent := protocol.NewULID()
	command := "env HOME=" + home + " " + fakeAgentEnv + "=1 ATC_LANE_ID=" + parent + " ATC_PROJECT=example ATC_ROLE=reviewer " + agent
	env.tmux("labtest", "new-session", "-d", "-s", "nested", command)
	pid, err := strconv.Atoi(env.output("labtest", "list-panes", "-a", "-F", "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	child := waitForClaude(t, pid)
	engine, err := discovery.New(discovery.Config{
		Home: home, StateDir: filepath.Join(home, "state"), TmuxTmpDir: env.base, UID: os.Getuid(),
		Procs: nestedSource{scoped(child.PID), proc.System().(proc.LaneEnvironmentSource)},
	})
	if err != nil {
		t.Fatal(err)
	}
	engine.Step(t.Context())
	rows := engine.Snapshot().Rows
	if len(rows) != 1 || rows[0].ParentLaneID != parent || rows[0].Kind != protocol.KindObserved {
		t.Fatal("real tmux nested process lost parent attribution")
	}
}
