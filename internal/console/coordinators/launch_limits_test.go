package coordinators_test

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Prepare both requests before either transaction: preflight checks cannot protect
// the last slot. This contract runs on SQLite and Postgres through storetest.
func TestPreparedLaunchesSerializeLimits(t *testing.T) {
	for _, limit := range []string{"project", "stream", "machine", "hourly", "role", "owner_role", "browser"} {
		t.Run(limit, func(t *testing.T) {
			r := newRig(t)
			alpha := r.machine("alpha", protocol.FeatureRoles)
			target := r.machine("delta", protocol.FeatureRoles)
			settings := map[string]any{"max_workers": 5, "launches_per_hour": 0}
			if limit == "project" {
				settings["max_workers"] = 1
			}
			if limit == "hourly" {
				settings["launches_per_hour"] = 1
			}
			p := roleProject(r, "lyra", "autonomous", settings)
			coord := r.coordinator(alpha, p.ID)
			stream := ""
			if limit == "stream" {
				// The stream's cap is the only one with one slot: the project's has five.
				stream = r.stream("lyra", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "max_workers": 1}).ID
			}
			// All cases have one slot in the relevant bucket only.
			if limit != "machine" && limit != "browser" {
				target = alpha
			}
			role := store.RoleWorker
			if limit == "role" || limit == "owner_role" {
				r.role("lyra", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "lyra", "max_sessions": 1})
				role = "reviewer"
			}
			scope := limit != "owner_role" && limit != "browser"
			safety := terminal.SafetyUnchecked
			if limit == "browser" {
				safety = terminal.SafetyChecked
			}
			requests := make([]store.LaunchRequest, 2)
			for i := range requests {
				req, err := r.term.Prepare(t.Context(), terminal.LaunchRequest{
					LaunchID: protocol.NewULID(), Machine: target.id, Project: p.ID, Provider: "claude", Role: role,
					CoordinatorLaneID: coord.LaneID, CoordinatorScope: scope, Safety: safety, Stream: stream,
				}, store.OwnerActor(ownerLogin))
				if err != nil {
					t.Fatal(err)
				}
				requests[i] = req
			}
			start := make(chan struct{})
			errs := make(chan error, 2)
			var wg sync.WaitGroup
			for _, req := range requests {
				wg.Go(func() { <-start; _, _, err := r.st.CreateLaunch(t.Context(), req); errs <- err })
			}
			close(start)
			wg.Wait()
			close(errs)
			successes, refused := 0, 0
			for err := range errs {
				switch codeOf(err) {
				case "":
					if err != nil {
						t.Fatal(err)
					}
					successes++
				case protocol.CodeLimitReached, protocol.CodeLaunchBlocked:
					refused++
				default:
					t.Fatalf("unexpected refusal: %v", err)
				}
			}
			if successes != 1 || refused != 1 {
				t.Fatalf("successes=%d refused=%d", successes, refused)
			}
			live, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, CapCounted: true, Live: true})
			if err != nil || live != 1 {
				t.Fatalf("live=%d: %v", live, err)
			}
			// The rejected request must spend neither an event nor a desired revision.
			launches, err := r.st.CountWorkerLaunchesSince(t.Context(), p.ID, 0)
			if role == store.RoleWorker && (err != nil || launches != 1) {
				t.Fatalf("launches=%d: %v", launches, err)
			}
			for _, req := range requests {
				existing, err := r.st.GetSessionByLaunchID(t.Context(), req.LaunchID)
				if err != nil {
					continue
				}
				again, created, err := r.st.CreateLaunch(t.Context(), req)
				if err != nil || created || again.LaneID != existing.LaneID {
					t.Fatalf("retry: created=%v err=%v", created, err)
				}
			}
		})
	}
}

func TestLiveAndQueuedLaunchesShareLastSlot(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	r.machine("delta")
	p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 1})
	coord := r.coordinator(alpha, p.ID)
	start := make(chan struct{})
	errs := make(chan error, 12)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			<-start
			_, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "delta", Provider: "claude", Queue: i%2 == 0})
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && codeOf(err) != protocol.CodeLimitReached {
			t.Fatal(err)
		}
	}
	live, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Live: true})
	if err != nil || live != 1 {
		t.Fatalf("live=%d: %v", live, err)
	}
}

func TestPreparedApprovalRechecksLimitAndRollsBackDecision(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := roleProject(r, "lyra", "supervised", map[string]any{"max_workers": 1})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	// An owner launch fills the slot after the approval was requested.
	got := r.do(http.MethodPost, "/v1/launches", map[string]any{"project": p.ID, "machine": "alpha", "provider": "claude"})
	if got.status != http.StatusCreated {
		t.Fatalf("owner launch: %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]any{})
	if got.status != http.StatusTooManyRequests {
		t.Fatalf("approval: %d %s", got.status, got.body)
	}
	approval, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	if err != nil || approval.State != store.ApprovalPending {
		t.Fatalf("decision: %s %v", approval.State, err)
	}
}

func TestLiveLaunchRacesRelaunchAndSchedule(t *testing.T) {
	for _, path := range []string{"relaunch", "schedule"} {
		t.Run(path, func(t *testing.T) {
			r := newRig(t)
			alpha := r.machine("alpha")
			p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 1, "launches_per_hour": 0})
			coord := r.coordinator(alpha, p.ID)
			var relaunch terminal.PreparedRelaunch
			if path == "relaunch" {
				reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude"})
				if err != nil {
					t.Fatal(err)
				}
				r.end(reply.LaneID)
				relaunch, err = r.term.PrepareRelaunch(t.Context(), reply.LaneID, terminal.RelaunchRequest{CoordinatorScope: true}, store.SessionActor(coord.LaneID))
				if err != nil {
					t.Fatal(err)
				}
			}
			live, err := r.term.Prepare(t.Context(), terminal.LaunchRequest{LaunchID: protocol.NewULID(), Machine: alpha.id, Project: p.ID, Provider: "claude", CoordinatorScope: true}, store.SessionActor(coord.LaneID))
			if err != nil {
				t.Fatal(err)
			}
			scheduled, err := r.term.Prepare(t.Context(), terminal.LaunchRequest{LaunchID: protocol.NewULID(), Machine: alpha.id, Project: p.ID, Provider: "claude"}, store.SystemActor)
			if err != nil {
				t.Fatal(err)
			}
			machine, err := r.st.GetMachine(t.Context(), alpha.id)
			if err != nil {
				t.Fatal(err)
			}
			project, err := r.st.GetProject(t.Context(), p.ID)
			if err != nil {
				t.Fatal(err)
			}
			start := make(chan struct{})
			results := make(chan error, 2)
			go func() { <-start; _, _, err := r.st.CreateLaunch(t.Context(), live); results <- err }()
			go func() {
				<-start
				if path == "relaunch" {
					_, err := r.st.RelaunchSession(t.Context(), relaunch.Relaunch)
					results <- err
					return
				}
				results <- r.st.InTx(t.Context(), func(ctx context.Context, tx *store.Tx) error {
					if err := r.coord.ProjectLimits(ctx, tx, project, machine, "claude", ""); err != nil {
						return err
					}
					_, _, err := tx.CreateLaunch(ctx, scheduled)
					return err
				})
			}()
			close(start)
			successes := 0
			for range 2 {
				err := <-results
				if err == nil {
					successes++
				} else if codeOf(err) != protocol.CodeLimitReached {
					t.Fatal(err)
				}
			}
			if successes != 1 {
				t.Fatalf("successes=%d", successes)
			}
			count, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Live: true})
			if err != nil || count != 1 {
				t.Fatalf("live=%d: %v", count, err)
			}
		})
	}
}
