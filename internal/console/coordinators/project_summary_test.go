package coordinators_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestProjectSummaryIsOptInAndIncludesEmptyAndArchivedProjects(t *testing.T) {
	r := newRig(t)
	p := r.project(map[string]any{"slug": "alpha", "name": "Alpha"})
	read := func(path string) []map[string]json.RawMessage {
		t.Helper()
		got := r.do(http.MethodGet, path, nil)
		if got.status != http.StatusOK {
			t.Fatalf("read = %d %s", got.status, got.body)
		}
		var out struct {
			Projects []map[string]json.RawMessage `json:"projects"`
		}
		got.json(t, &out)
		return out.Projects
	}
	if _, ok := read("/v1/projects")[0]["summary"]; ok {
		t.Fatal("ordinary list includes summary")
	}
	projects := read("/v1/projects?with=summary")
	if len(projects) != 1 || len(projects[0]["summary"]) == 0 || string(projects[0]["summary"]) == "null" {
		t.Fatalf("missing summary: %s", projects)
	}
	if err := r.st.ArchiveProject(t.Context(), p.ID, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if got := read("/v1/projects?with=summary"); len(got) != 0 {
		t.Fatalf("archived project leaked: %v", got)
	}
	if got := read("/v1/projects?with=summary&include_archived=1"); len(got) != 1 {
		t.Fatalf("archived project missing: %v", got)
	}
}

func TestProjectSummaryCountsAndSpendExpireTogether(t *testing.T) {
	r := newRig(t)
	// This read test owns the queue fixture; the supervisor must not consume it.
	coordinators.StopSupervisor(r.coord)
	m := r.machine("alpha")
	p := r.project(map[string]any{"slug": "alpha", "name": "Alpha", "autonomy": "manual"})
	s := r.coordinator(m, p.ID)
	r.inPane(s.LaneID, 101)
	if _, _, err := r.st.SetSessionState(t.Context(), s.LaneID, store.StateChange{To: store.StateWorking}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.st.CreateApproval(t.Context(), store.NewApproval{ProjectID: p.ID, LaunchID: r.st.NewID(), Request: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.QueueLaunch(t.Context(), store.QueuedLaunch{ProjectID: p.ID, LaunchID: r.st.NewID(), Request: json.RawMessage(`{}`), RequestedByKind: store.ActorOwner, RequestedByID: ownerLogin, ExpiresAt: r.clock.Now().Add(time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, _, err := r.st.CreateMessage(t.Context(), store.NewMessage{Address: "owner", FromKind: store.ActorSession, FromID: s.LaneID, SenderSeq: int64(i + 1), Kind: "instruction", Body: "Please review"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.st.PutProjectWork(t.Context(), store.ProjectWork{ProjectID: p.ID, Summary: json.RawMessage(`{"counts":{"in_progress":2},"ready":1,"total":3}`)}); err != nil {
		t.Fatal(err)
	}
	cost := 1.25
	if err := r.st.AddUsageMinute(t.Context(), store.UsageMinute{MachineID: m.id, Provider: store.ProviderClaude, Model: "example", ProviderSessionID: s.LaneID, ProjectID: &p.Slug, MinuteAt: r.clock.Now().Add(-time.Minute).Truncate(time.Minute).UnixMilli(), CostUSD: &cost}); err != nil {
		t.Fatal(err)
	}
	read := func() coordinators.ProjectSummary {
		t.Helper()
		got := r.do(http.MethodGet, "/v1/projects?with=summary", nil)
		if got.status != http.StatusOK {
			t.Fatalf("summary = %d %s", got.status, got.body)
		}
		var out struct {
			Projects []struct {
				Summary coordinators.ProjectSummary `json:"summary"`
			} `json:"projects"`
		}
		got.json(t, &out)
		return out.Projects[0].Summary
	}
	got := read()
	if got.Work == nil || got.Work.ProjectID != p.ID {
		t.Fatalf("work summary missing: %+v", got)
	}
	if got.Sessions.Total != 1 || got.Sessions.ByRole[store.RoleCoordinator] != 1 || got.Sessions.ByState[store.StateWorking] != 1 || got.Sessions.ByRoleState[store.RoleCoordinator][store.StateWorking] != 1 {
		t.Fatalf("sessions = %+v", got.Sessions)
	}
	if got.Waiting.LaunchApprovals != 1 || got.Waiting.HeldLaunches != 1 || got.Waiting.Threads != 2 {
		t.Fatalf("waiting = %+v", got.Waiting)
	}
	if got.Spend.TodayUSD == nil || *got.Spend.TodayUSD != cost || got.Spend.WeekUSD == nil || *got.Spend.WeekUSD != cost || len(got.Spend.Days) != 7 {
		t.Fatalf("spend = %+v", got.Spend)
	}
	if _, _, err := r.st.SetSessionState(t.Context(), s.LaneID, store.StateChange{To: store.StateIdle}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Sessions.ByState[store.StateIdle] != 1 {
		t.Fatalf("cache did not invalidate: %+v", got)
	}
	r.clock.Advance(time.Minute)
	if got := read(); got.Sessions.ByState[store.StateIdle] != 1 {
		t.Fatalf("cache did not expire: %+v", got)
	}
}

func TestOwnerAnswerInvalidatesProjectSummaryImmediately(t *testing.T) {
	r := newRig(t)
	coordinators.StopSupervisor(r.coord)
	m := r.machine("alpha")
	p := r.project(map[string]any{"slug": "alpha", "name": "Alpha", "autonomy": "manual"})
	s := r.coordinator(m, p.ID)
	r.inPane(s.LaneID, 101)
	req, err := r.st.CreateRequest(t.Context(), store.NewRequest{ID: r.st.NewID(), AskerLaneID: s.LaneID, AskerGeneration: s.Generation, ProjectID: p.ID, Kind: protocol.RequestDecision, Question: "Which option?", Options: []string{"First", "Second"}, ExpiresAt: r.clock.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	read := func() int {
		t.Helper()
		got := r.do(http.MethodGet, "/v1/projects?with=summary", nil)
		if got.status != http.StatusOK {
			t.Fatalf("summary = %d %s", got.status, got.body)
		}
		var out struct {
			Projects []struct {
				Summary coordinators.ProjectSummary `json:"summary"`
			} `json:"projects"`
		}
		got.json(t, &out)
		return out.Projects[0].Summary.Waiting.Requests
	}
	if got := read(); got != 1 {
		t.Fatalf("before answer = %d", got)
	}
	if _, err := r.st.AnswerRequest(t.Context(), req.Request.ID, store.RequestAnswer{Index: 0, Owner: ownerLogin}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != 0 {
		t.Fatalf("immediately after answer = %d", got)
	}
}
