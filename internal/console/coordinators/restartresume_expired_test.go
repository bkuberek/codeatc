package coordinators_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/store"
)

// A resumed restart of a coordinator whose launch expired (its machine was away for the launch's ten minutes) bound
// no provider session ID and did not end with launch_failed. The next restart resumes the conversation its launch
// tried to resume (the launch item's resume_provider_session_id), instead of dereferencing the nil ID and taking the
// supervisor, and with it the console, down (X117).
func TestAResumedRestartThatExpiredResumesAgain(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	alpha.upgrade()
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}},
		"autonomy": "autonomous", "coordinator_provider": "claude", "coordinator_prompt": "Coordinate eps.",
	})
	coordinators.StopSupervisor(r.coord)
	if got := r.do(http.MethodPatch, "/v1/projects/eps", map[string]any{"coordinator_restart_resume": true}); got.status != http.StatusOK {
		t.Fatalf("setting = %d %s", got.status, got.body)
	}
	project := func() store.Project {
		t.Helper()
		out, err := r.st.GetProject(t.Context(), p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	s := r.startCoordinator("eps", nil)
	r.runCoordinator(alpha, s, "c-1", nil)
	s = r.end(s.LaneID)

	// The console's restart resumes the conversation: generation 2 waits for its machine.
	if err := coordinators.SuperviseProject(t.Context(), r.coord, project(), false); err != nil {
		t.Fatal(err)
	}
	s, _ = r.st.GetSession(t.Context(), s.LaneID)
	if s.Generation != 2 || s.State != store.StatePending || itemOf(t, s).ResumeProviderSessionID != "c-1" {
		t.Fatalf("the first restart = generation %d, %s, resume %q", s.Generation, s.State, itemOf(t, s).ResumeProviderSessionID)
	}
	// The machine does not take it in time; the console expires the launch, as it does every few seconds.
	r.clock.Advance(11 * time.Minute)
	if _, err := r.st.ExpireLaunches(t.Context()); err != nil {
		t.Fatal(err)
	}
	s, _ = r.st.GetSession(t.Context(), s.LaneID)
	if s.State != store.StateEnded || deref(s.EndReason) != store.EndLaunchExpired || s.ProviderSessionID != nil {
		t.Fatalf("after the expiry = %s, %s, provider session %v", s.State, deref(s.EndReason), s.ProviderSessionID)
	}

	// The next step restarts it again, within the limit of 3 an hour, resuming the same conversation.
	if err := coordinators.SuperviseProject(t.Context(), r.coord, project(), false); err != nil {
		t.Fatalf("the restart after an expired resume: %v", err)
	}
	s, ev := r.restarted(s.LaneID, 3)
	item := itemOf(t, s)
	if ev.StartReason != store.StartResume || ev.ResumeSkipped != "" || item.ResumeProviderSessionID != "c-1" ||
		!strings.Contains(item.Prompt, "restarted you as generation 3") || !strings.Contains(item.Prompt, "(launch_expired)") {
		t.Fatalf("the restart after an expired resume = %+v, item resume %q, prompt %q", ev, item.ResumeProviderSessionID, item.Prompt)
	}
}

// A panic in one project's step is recovered and returned as an error, which superviseAll logs as it logs any other
// failure, so one bad row cannot take the console down (X117).
func TestTheSupervisorRecoversAProjectsPanic(t *testing.T) {
	r := newRig(t)
	coordinators.StopSupervisor(r.coord)
	err := coordinators.SuperviseRecovered(r.coord, func() error { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("recovered = %v", err)
	}
	want := errors.New("plain")
	if got := coordinators.SuperviseRecovered(r.coord, func() error { return want }); !errors.Is(got, want) {
		t.Fatalf("an error = %v", got)
	}
}
