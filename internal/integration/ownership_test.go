package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Observed on Linux on December 24, 2026: a Codex worker a coordinator launched had its managed lane ended as
// process_gone while it ran (the lane split that release v0.12.0 fixed, under an older atcd). The console adopted the
// process as an observed session with the handle `<name>-2`, and after upgrades and restarts of atcd and the console
// the coordinator's `atc stop` was still refused: the owner killed the tmux session by hand. Here gamma, a Codex
// session in a real tmux pane, stands for that worker: the console ends its managed lane while it runs, adopts the
// process from atcd's next row, and keeps the launch's ownership across a restart of atcd and of the console; the
// coordinator's `atc stop`, run from its pane, stops it. The coordinator still cannot stop a session it did not
// launch.
func TestACoordinatorStopsItsAdoptedWorkerAfterRestartsOfAtcdAndTheConsole(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{launchWorkers: true})
	alphaLane, charlieLane, gammaLane := s.lanes()
	ctx := context.Background()
	st := s.console.st
	p, err := st.CreateProject(ctx, store.NewProject{
		Slug: "lab", Name: "lab", Repositories: []store.NewRepository{{Slug: "lab", RepoURL: "git@github.com:example/lab.git"}},
		AllowedMachineIDs: []string{s.id},
	}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetAutonomy(ctx, p.ID, store.AutonomyAutonomous, ownerLogin); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s.console.dbURL, "UPDATE sessions SET project_id = $2, role = 'coordinator' WHERE lane_id = $1", alphaLane, p.ID)
	storetest.Exec(t, s.console.dbURL, "UPDATE sessions SET project_id = $2 WHERE lane_id = $1", charlieLane, p.ID)
	// gamma is the worker alpha launched, as the launch left it.
	storetest.Exec(t, s.console.dbURL,
		"UPDATE sessions SET project_id = $2, kind = 'managed', role = 'worker', coordinator_lane_id = $3, launch_id = $4, handle = 'example-fix' WHERE lane_id = $1",
		gammaLane, p.ID, alphaLane, protocol.NewULID())

	// The console ends the lane as gone while its process runs, and adopts the process from atcd's next row.
	if _, _, err := st.EndSession(ctx, gammaLane, store.EndParams{Reason: store.EndProcessGone, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	pid := s.gamma.proc.PID
	var adopted store.Session
	eventually(t, "the console to adopt gamma's process under a new lane", func() bool {
		live, err := st.FindLiveSessionByProcess(ctx, s.id, pid, s.gamma.proc.StartedAt())
		adopted = live
		return err == nil && live.LaneID != gammaLane
	})
	if adopted.Kind != store.KindObserved || adopted.Role != store.RoleWorker || deref(adopted.CoordinatorLaneID) != alphaLane ||
		deref(adopted.ProjectID) != p.ID || adopted.Handle != "example-fix-2" {
		t.Fatalf("adopted = %s role %s coordinator %v project %v handle %q", adopted.Kind, adopted.Role, adopted.CoordinatorLaneID,
			adopted.ProjectID, adopted.Handle)
	}
	eventually(t, "atcd to report gamma under the adopted lane", func() bool {
		return len(s.owner.events(protocol.EventSessionProviderSessionBound, adopted.LaneID)) > 0
	})

	// atcd and the console restart, as an upgrade restarts them: the adopted lane stays gamma's, and no new lane starts.
	if err := s.run.Stop(); err != nil {
		t.Fatalf("atcd stopped with %v", err)
	}
	s.console.Stop()
	s.owner.client.CloseIdleConnections()
	s.console.Start()
	s.owner.do(http.MethodGet, "/v1/session", nil, nil)
	s.run = s.startLabd()
	eventually(t, "the restarted atcd to report gamma under the adopted lane", func() bool {
		status, err := s.status()
		return err == nil && status.DiscoveryComplete && status.Events.Pending == 0
	})
	if live, err := st.FindLiveSessionByProcess(ctx, s.id, pid, s.gamma.proc.StartedAt()); err != nil || live.LaneID != adopted.LaneID {
		t.Fatalf("gamma after the restarts = %s, %v, want lane %s", live.LaneID, err, adopted.LaneID)
	}

	// The coordinator cannot stop charlie, a session it did not launch.
	refused := s.alphaCtl.run(s.env(), s.atc, "stop", s.handleOf(charlieLane))
	if refused.status == 0 || !strings.Contains(refused.output, "stops only the workers") {
		t.Fatalf("atc stop of charlie exited %d:\n%s", refused.status, refused.output)
	}
	// The coordinator stops gamma by its handle, from its pane.
	stopped := s.alphaCtl.run(s.env(), s.atc, "stop", adopted.Handle)
	if stopped.status != 0 {
		t.Fatalf("atc stop of the adopted worker exited %d:\n%s", stopped.status, stopped.output)
	}
	eventually(t, "the adopted worker's process to stop and its lane to end", func() bool {
		s, err := st.GetSession(ctx, adopted.LaneID)
		return err == nil && s.State == store.StateEnded
	})
	table, err := proc.System().Table(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := table.Get(pid); ok && p.Start.Equal(s.gamma.proc.Start) {
		t.Fatal("gamma's process still runs")
	}
}
