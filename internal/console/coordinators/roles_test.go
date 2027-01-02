package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

type roleAnswer struct {
	Role coordinators.RoleView `json:"role"`
}

// role adds a role through the owner's route.
func (r *rig) role(project string, body map[string]any) coordinators.RoleView {
	r.t.Helper()
	got := r.do(http.MethodPost, "/v1/projects/"+project+"/roles", body)
	if got.status != http.StatusCreated {
		r.t.Fatalf("create role = %d %s", got.status, got.body)
	}
	var out roleAnswer
	got.json(r.t, &out)
	return out.Role
}

// started reports a pending launch as started in a tmux pane, as atcd's session.launch_started does.
func (r *rig) inPane(lane string, pid int) store.Session {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	out, _, err := r.st.ApplyLaunchStarted(r.t.Context(), store.LaunchStarted{
		LaunchID: *s.LaunchID, PID: pid, ProcessStartedAt: r.clock.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: "lab-x:@1.%1",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// roleProject is a project with a home repository, at the level given, on the rig's alpha machine.
func roleProject(r *rig, slug, autonomy string, extra map[string]any) coordinators.ProjectView {
	body := map[string]any{
		"slug": slug, "name": slug, "repositories": []map[string]any{{"repo_url": "https://github.com/example/" + slug}},
		"autonomy": autonomy, "coordinator_provider": "claude",
	}
	for k, v := range extra {
		body[k] = v
	}
	return r.project(body)
}

func TestRoleRoutes(t *testing.T) {
	r := newRig(t)
	r.machine("alpha", protocol.FeatureRoles)
	roleProject(r, "lyra", "autonomous", nil)

	planner := r.role("lyra", map[string]any{
		"slug": "planner", "name": "Planner", "description": "Plans tasks larger than one worker's.", "lifecycle": "standing", "home": "lyra",
	})
	if planner.Address != "planner:lyra" || planner.Home != "lyra" || planner.HomeKind != "repository" || planner.Mode != "checkout" ||
		planner.Provider != "claude" || planner.MaxSessions != 1 || !planner.CoordinatorMayStart || len(planner.Sessions) != 0 {
		t.Fatalf("planner = %+v", planner)
	}
	reviewer := r.role("lyra", map[string]any{
		"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "lyra", "mode": "worktree", "provider": "other",
		"reviews": true, "max_sessions": 2,
	})
	if reviewer.Provider != "other" || !reviewer.Reviews || reviewer.MaxSessions != 2 {
		t.Fatalf("reviewer = %+v", reviewer)
	}
	for name, body := range map[string]map[string]any{
		"reserved slug":   {"slug": "owner", "name": "x", "lifecycle": "standing", "home": "lyra"},
		"second reviewer": {"slug": "r2", "name": "x", "lifecycle": "on_demand", "home": "lyra", "reviews": true},
		"lane":            {"slug": "r3", "name": "x", "lifecycle": "standing", "home": "lyra", "lane_id": "01JE0000000000000000LANE01"},
		"no home":         {"slug": "r4", "name": "x", "lifecycle": "standing"},
	} {
		if got := r.do(http.MethodPost, "/v1/projects/lyra/roles", body); got.status != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, got.status, got.body)
		}
	}
	if got := r.do(http.MethodPost, "/v1/projects/lyra/roles", map[string]any{"slug": "x", "name": "x", "lifecycle": "standing", "home": "nope"}); got.status != http.StatusNotFound {
		t.Errorf("unknown home = %d %s", got.status, got.body)
	}

	// An edit that changes nothing writes nothing; a slug never changes.
	events := r.countEvents(protocol.EventRoleUpdated)
	if got := r.do(http.MethodPatch, "/v1/projects/lyra/roles/planner", map[string]any{"name": "Planner"}); got.status != http.StatusOK {
		t.Fatalf("same edit = %d %s", got.status, got.body)
	}
	if r.countEvents(protocol.EventRoleUpdated) != events {
		t.Error("an unchanged role was written")
	}
	if got := r.do(http.MethodPatch, "/v1/projects/lyra/roles/planner", map[string]any{"slug": "plan"}); got.status != http.StatusBadRequest {
		t.Errorf("slug edit = %d", got.status)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/lyra/roles/planner", map[string]any{"instructions": "Write plans under plans/.", "machine": "alpha"}); got.status != http.StatusOK {
		t.Fatalf("edit = %d %s", got.status, got.body)
	}

	// The project lists its roles, and atc_project too.
	var one struct {
		Project coordinators.ProjectView `json:"project"`
	}
	r.do(http.MethodGet, "/v1/projects/lyra", nil).json(t, &one)
	if len(one.Project.Roles) != 2 || one.Project.Roles[0].Slug != "planner" || one.Project.Roles[0].Machine != "alpha" ||
		one.Project.Roles[0].Instructions != "Write plans under plans/." {
		t.Fatalf("project roles = %+v", one.Project.Roles)
	}

	// A folder's manager is set by its slug, shows by its address, and only the owner's browser sets it.
	if got := r.do(http.MethodPost, "/v1/projects/lyra/folders", map[string]any{"slug": "notes", "name": "Notes", "access": "write"}); got.status != http.StatusCreated {
		t.Fatalf("folder = %d %s", got.status, got.body)
	}
	got := r.do(http.MethodPatch, "/v1/projects/lyra/folders/notes", map[string]any{"manager_role": "planner"})
	var folder struct {
		Folder coordinators.FolderView `json:"folder"`
	}
	got.json(t, &folder)
	if got.status != http.StatusOK || folder.Folder.ManagerRole != "planner" || folder.Folder.Manager != "planner:lyra" {
		t.Fatalf("manager = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/lyra/folders/notes", map[string]any{"manager_role": nil}); got.status != http.StatusOK || strings.Contains(string(got.body), "planner:lyra") {
		t.Fatalf("clear manager = %d %s", got.status, got.body)
	}

	if got := r.do(http.MethodDelete, "/v1/projects/lyra/roles/reviewer", nil); got.status != http.StatusOK {
		t.Fatalf("delete = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodGet, "/v1/projects/lyra/roles/reviewer", nil); got.status != http.StatusNotFound {
		t.Errorf("deleted role = %d", got.status)
	}
}

// A standing role starts only when the owner starts it, runs its brief, and is restarted like the coordinator: at
// most 3 times an hour, then one notice. The owner's stop is final; manual stops nothing.
func TestAStandingRoleStartsAndRestarts(t *testing.T) {
	r := newRig(t)
	r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "autonomous", map[string]any{"coordinator_brief": "Ship the parser."})
	r.role("lyra", map[string]any{
		"slug": "planner", "name": "Planner", "description": "Plans tasks.", "lifecycle": "standing", "home": "lyra",
		"instructions": "Write each plan to plans/<task>.md and answer with it.",
	})
	r.sweeps(4)
	if sessions, _ := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID}); len(sessions) != 0 {
		t.Fatalf("the console started a role by itself: %+v", sessions)
	}
	started := r.do(http.MethodPost, "/v1/projects/lyra/roles/planner/start", map[string]any{})
	if started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	var lane struct {
		LaneID string `json:"lane_id"`
		Handle string `json:"handle"`
	}
	started.json(t, &lane)
	s, err := r.st.GetSession(t.Context(), lane.LaneID)
	if err != nil || s.Role != "planner" || s.Handle != "lyra-planner-1" || s.CoordinatorLaneID != nil {
		t.Fatalf("planner = %+v, %v", s, err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil || item.Role != "planner" || item.Mode != protocol.ModeCheckout ||
		!strings.Contains(item.Prompt, "planner:lyra") || !strings.Contains(item.Prompt, "Write each plan to plans/<task>.md") ||
		!strings.Contains(item.Prompt, "Ship the parser.") || !strings.Contains(item.Prompt, "You answer to coordinator:lyra") {
		t.Fatalf("launch item = %+v, %v", item, err)
	}
	if role, _ := r.st.FindRole(t.Context(), p.ID, "planner"); deref(role.LaneID) != lane.LaneID || role.Adopted {
		t.Fatalf("role = %+v", role)
	}
	if again := r.do(http.MethodPost, "/v1/projects/lyra/roles/planner/start", map[string]any{}); again.status != http.StatusBadRequest {
		t.Errorf("a second start while it runs = %d %s", again.status, again.body)
	}

	for generation := 2; generation <= 1+coordinators.MaxRestartsPerHour; generation++ {
		if _, _, err := r.st.EndSession(t.Context(), lane.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the planner to be restarted", func() bool {
			s, err := r.st.GetSession(t.Context(), lane.LaneID)
			return err == nil && s.Generation == generation && s.State == store.StatePending
		})
	}
	if _, _, err := r.st.EndSession(t.Context(), lane.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the owner to be told", func() bool { return r.noticesWith("The planner role of lyra") == 1 })
	if s, _ := r.st.GetSession(t.Context(), lane.LaneID); s.State != store.StateEnded {
		t.Errorf("restarted a fourth time: %s", s.State)
	}

	// The owner restarts it; at manual the console neither stops it nor restarts it.
	if again := r.do(http.MethodPost, "/v1/projects/lyra/roles/planner/start", map[string]any{"prompt": "Plan the parser."}); again.status != http.StatusCreated {
		t.Fatalf("owner's restart = %d %s", again.status, again.body)
	}
	r.inPane(lane.LaneID, 4242)
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"autonomy": "manual"}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	r.sweeps(4)
	if s, _ := r.st.GetSession(t.Context(), lane.LaneID); s.StopRequestedAt != nil || s.State == store.StateEnded {
		t.Errorf("manual stopped the planner: %+v", s)
	}
	// The owner's stop is final.
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"autonomy": "autonomous"}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	if _, _, err := r.st.RequestStop(t.Context(), lane.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.st.EndSession(t.Context(), lane.LaneID, store.EndParams{Reason: store.EndStopped, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	r.sweeps(4)
	if s, _ := r.st.GetSession(t.Context(), lane.LaneID); s.State != store.StateEnded {
		t.Errorf("a planner the owner stopped was restarted: %s", s.State)
	}
}

// The owner adopts a session into a standing role and releases it; an adopted session that ends is let go, never
// restarted, and the owner is told.
func TestAdoptAndReleaseAStandingRole(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "supervised", nil)
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	r.role("lyra", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "lyra"})

	row := r.observedRow(100, p.ID)
	lane := alpha.beat(row)[100]
	if got := r.do(http.MethodPut, "/v1/projects/lyra/roles/reviewer/session", map[string]string{"lane_id": lane}); got.status != http.StatusBadRequest {
		t.Errorf("adopt into an on-demand role = %d %s", got.status, got.body)
	}
	got := r.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": lane, "brief": "You plan."})
	if got.status != http.StatusOK {
		t.Fatalf("adopt = %d %s", got.status, got.body)
	}
	var adopted struct {
		Role       coordinators.RoleView `json:"role"`
		MessageIDs []string              `json:"message_ids"`
	}
	got.json(t, &adopted)
	if !adopted.Role.Adopted || deref(adopted.Role.LaneID) != lane || len(adopted.MessageIDs) != 1 || len(adopted.Role.Sessions) != 1 {
		t.Fatalf("adopted = %+v", adopted)
	}
	if s, _ := r.st.GetSession(t.Context(), lane); s.Role != "planner" {
		t.Fatalf("role = %s", s.Role)
	}
	// A coordinator is not adopted into a role.
	coord := r.coordinator(alpha, p.ID)
	if got := r.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": coord.LaneID}); got.status != http.StatusBadRequest {
		t.Errorf("adopt a coordinator = %d %s", got.status, got.body)
	}

	// Release gives it its earlier role back, and tells it.
	if got := r.do(http.MethodDelete, "/v1/projects/lyra/roles/planner/session", nil); got.status != http.StatusOK {
		t.Fatalf("release = %d %s", got.status, got.body)
	}
	if s, _ := r.st.GetSession(t.Context(), lane); s.Role != store.RoleDriven {
		t.Fatalf("released role = %s", s.Role)
	}
	// Adopted again, then it ends: the console lets it go and tells the owner once.
	if got := r.do(http.MethodPut, "/v1/projects/lyra/roles/planner/session", map[string]string{"lane_id": lane}); got.status != http.StatusOK {
		t.Fatalf("adopt again = %d %s", got.status, got.body)
	}
	if _, _, err := r.st.EndSession(t.Context(), lane, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	// The console clears the role's lane in one transaction and tells the owner after it commits, so the lane being
	// clear does not mean the notice is stored yet: wait for the notice itself, then check it was sent only once.
	eventually(t, "the adopted planner to be let go and the owner told", func() bool {
		role, err := r.st.FindRole(t.Context(), p.ID, "planner")
		return err == nil && role.LaneID == nil && r.noticesWith("The planner role of lyra") == 1
	})
	if s, _ := r.st.GetSession(t.Context(), lane); s.Role != store.RoleDriven || s.State != store.StateEnded {
		t.Errorf("ended adopted session = %s %s", s.Role, s.State)
	}
	if n := r.noticesWith("The planner role of lyra"); n != 1 {
		t.Errorf("notices = %d", n)
	}
}

// A coordinator launches an on-demand role with atc_launch {role}: the role's home and provider, other resolved
// against the lane it serves, max_sessions and not max_workers, the machine cap counting it, and the permissions of
// roles.md, "Who may do what".
func TestTheCoordinatorLaunchesAnOnDemandRole(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	r.machine("gamma")
	p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 1, "merge_policy": "coordinator_after_review"})
	coord := r.coordinator(alpha, p.ID)
	r.inPane(coord.LaneID, 10)
	r.role("lyra", map[string]any{
		"slug": "reviewer", "name": "Reviewer", "description": "Reviews pull requests.", "lifecycle": "on_demand", "home": "lyra",
		"mode": "worktree", "provider": "other", "reviews": true, "max_sessions": 1,
	})
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	r.role("lyra", map[string]any{"slug": "auditor", "name": "Auditor", "lifecycle": "on_demand", "home": "lyra", "coordinator_may_start": false})

	worker, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	// Max workers is 1 and one worker is live: the reviewer does not count against it.
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: worker.Handle, Prompt: "Review branch feat/example, range main..feat/example. Run go test ./...."})
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := r.st.GetSession(t.Context(), reply.LaneID)
	if err != nil || reviewer.Role != "reviewer" || reviewer.Provider != "codex" || deref(reviewer.CoordinatorLaneID) != coord.LaneID {
		t.Fatalf("reviewer = %+v, %v", reviewer, err)
	}
	var metadata struct {
		ForLane string `json:"for_lane"`
	}
	if err := json.Unmarshal(reviewer.LaunchSpec, &metadata); err != nil || metadata.ForLane != worker.LaneID {
		t.Fatalf("served lane metadata = %q, %v", metadata.ForLane, err)
	}
	var viewed struct {
		Session struct {
			ForLane string `json:"for_lane"`
		} `json:"session"`
	}
	r.do(http.MethodGet, "/v1/sessions/"+reviewer.LaneID, nil).json(t, &viewed)
	if viewed.Session.ForLane != worker.LaneID {
		t.Fatalf("served lane view = %q", viewed.Session.ForLane)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(reviewer.LaunchSpec, &item); err != nil || item.Mode != protocol.ModeWorktree ||
		!strings.Contains(item.Prompt, "This session serves "+worker.Handle) || !strings.Contains(item.Prompt, "## Your task\n\nReview branch feat/example, range main..feat/example. Run go test ./....") ||
		!strings.Contains(item.Prompt, "You are the project's reviewer.") {
		t.Fatalf("reviewer item = %+v, %v", item, err)
	}
	for _, want := range []string{"git log base..head", "git diff base..head", "the tests the task names", "do not look for or ask for a pull request", "[review changes] <branch>@<sha>", "findings by file and line", "gh pr review with --approve or --request-changes"} {
		if !strings.Contains(item.Prompt, want) {
			t.Errorf("reviewer prompt lacks %q", want)
		}
	}
	// max_sessions binds it.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "Another."}); codeOf(err) != protocol.CodeLimitReached {
		t.Errorf("a second reviewer = %v", err)
	}
	for name, in := range map[string]protocol.LabLaunch{
		"a standing role":            {Role: "planner", Prompt: "x"},
		"a role named with a folder": {Role: "reviewer", Folder: "notes", Prompt: "x"},
	} {
		if _, err := alpha.launch(coord.LaneID, in); codeOf(err) != protocol.CodeInvalid {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "auditor", Prompt: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("coordinator_may_start off = %v", err)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "nobody", Prompt: "x"}); codeOf(err) != protocol.CodeNotFound {
		t.Errorf("an unknown role = %v", err)
	}
	// gamma's atcd does not name roles.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "auditor", Machine: "gamma", Prompt: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("auditor on gamma = %v", err)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/lyra/roles/auditor", map[string]any{"coordinator_may_start": true}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "auditor", Machine: "gamma", Prompt: "x"}); codeOf(err) != protocol.CodeRolesUnsupported {
		t.Errorf("a role on an atcd without roles = %v", err)
	}

	// A role's session launches nothing.
	r.inPane(reviewer.LaneID, 11)
	if _, err := alpha.launch(reviewer.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("a role session's launch = %v", err)
	}
	// The coordinator stops the reviewer it launched, never the planner.
	planner := r.do(http.MethodPost, "/v1/projects/lyra/roles/planner/start", map[string]any{})
	var plannerLane struct {
		LaneID string `json:"lane_id"`
	}
	planner.json(t, &plannerLane)
	stop := func(lane string) error {
		_, err := alpha.client.LabStop(t.Context(), protocol.LabStopRequest{
			Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}, LabStop: protocol.LabStop{LaneID: lane},
		})
		return err
	}
	if err := stop(plannerLane.LaneID); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("stop the planner = %v", err)
	}
	if err := stop(reviewer.LaneID); err != nil {
		t.Errorf("stop the reviewer = %v", err)
	}

	// The coordinator's brief has the Roles section and the reviewer's merge policy.
	var brief struct {
		Brief string `json:"brief"`
	}
	r.do(http.MethodGet, "/v1/projects/lyra/brief", nil).json(t, &brief)
	for _, want := range []string{"## Roles", "reviewer:lyra (Reviewer: Reviews pull requests.): on demand; launch it with atc_launch and role reviewer and for_lane",
		"planner:lyra (Planner): a standing role", "from a session of the reviewer role (reviewer:lyra)", "Launch the reviewer:", "branch and range (base..head)", "[review approve] <branch>@<sha> answer in the thread of your message"} {
		if !strings.Contains(brief.Brief, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}

	// atc_project lists the roles.
	settings, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}})
	if err != nil || len(settings.Roles) != 3 || settings.Roles[2].Address != "reviewer:lyra" {
		t.Fatalf("atc_project roles = %+v, %v", settings.Roles, err)
	}
}

// The machine's cap counts role sessions with workers (roles.md, "Limits").
func TestTheMachineCapCountsRoleSessions(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	r.machine("delta", protocol.FeatureRoles) // cap 1
	p := roleProject(r, "lyra", "autonomous", nil)
	coord := r.coordinator(alpha, p.ID)
	r.role("lyra", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "lyra", "max_sessions": 2})
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Machine: "delta", Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "delta", Provider: "claude", Prompt: "x"}); codeOf(err) != protocol.CodeLimitReached ||
		!strings.Contains(err.Error(), "its cap") {
		t.Errorf("a worker past the cap = %v", err)
	}
}

// A supervised project's role launch waits for the owner; approving it launches the role's session.
func TestASupervisedRoleLaunchWaitsForApproval(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "supervised", nil)
	coord := r.coordinator(alpha, p.ID)
	r.role("lyra", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "lyra", "provider": "codex"})
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "Review PR 9."})
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	a, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	var asked protocol.LabLaunch
	if err != nil || json.Unmarshal(a.Request, &asked) != nil || asked.Role != "reviewer" {
		t.Fatalf("approval = %s, %v", a.Request, err)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]any{})
	if got.status != http.StatusOK {
		t.Fatalf("approve = %d %s", got.status, got.body)
	}
	var approved struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &approved)
	s, err := r.st.GetSession(t.Context(), approved.LaneID)
	if err != nil || s.Role != "reviewer" || s.Provider != "codex" || deref(s.ApprovalID) != reply.ApprovalID || deref(s.CoordinatorLaneID) != coord.LaneID {
		t.Fatalf("approved session = %+v, %v", s, err)
	}
}

// Stop project workers stops an on-demand role's sessions and leaves a standing role's running.
func TestStopWorkersAndRoles(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "autonomous", nil)
	coord := r.coordinator(alpha, p.ID)
	r.role("lyra", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "lyra"})
	r.role("lyra", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "lyra"})
	reviewer, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var planner struct {
		LaneID string `json:"lane_id"`
	}
	r.do(http.MethodPost, "/v1/projects/lyra/roles/planner/start", map[string]any{}).json(t, &planner)
	if got := r.do(http.MethodPost, "/v1/projects/lyra/stop-workers", nil); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	if s, _ := r.st.GetSession(t.Context(), reviewer.LaneID); s.State != store.StateEnded {
		t.Errorf("the reviewer runs on: %s", s.State)
	}
	if s, _ := r.st.GetSession(t.Context(), planner.LaneID); s.State == store.StateEnded {
		t.Error("the planner was stopped")
	}
	// A live role is not deleted.
	if got := r.do(http.MethodDelete, "/v1/projects/lyra/roles/planner", nil); got.status != http.StatusConflict {
		t.Errorf("delete a live role = %d %s", got.status, got.body)
	}
}

// A managed write folder is writable in its manager's launches only (roles.md, "Folders and their manager"): the
// manager runs in it with write, a worker given it reads it.
func TestOnlyTheManagerWritesItsFolder(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureFolders)
	p := roleProject(r, "lyra", "autonomous", nil)
	coord := r.coordinator(alpha, p.ID)
	notes := alpha.home() + "/notes"
	if got := r.do(http.MethodPost, "/v1/projects/lyra/folders", map[string]any{"slug": "notes", "name": "Notes", "access": "write",
		"paths": map[string]string{"alpha": notes}}); got.status != http.StatusCreated {
		t.Fatalf("folder = %d %s", got.status, got.body)
	}
	r.role("lyra", map[string]any{"slug": "notes-manager", "name": "Notes manager", "lifecycle": "standing", "home": "notes"})
	if got := r.do(http.MethodPatch, "/v1/projects/lyra/folders/notes", map[string]any{"manager_role": "notes-manager"}); got.status != http.StatusOK {
		t.Fatalf("manager = %d %s", got.status, got.body)
	}
	var manager struct {
		LaneID string `json:"lane_id"`
	}
	started := r.do(http.MethodPost, "/v1/projects/lyra/roles/notes-manager/start", map[string]any{})
	if started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	started.json(t, &manager)
	s, _ := r.st.GetSession(t.Context(), manager.LaneID)
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil || item.Folder == nil || !item.Folder.Write || item.Directory != notes ||
		item.Mode != protocol.ModeDirectory {
		t.Fatalf("manager item = %+v folder %+v, %v", item, item.Folder, err)
	}
	if !strings.Contains(item.Prompt, "in the project's folder notes at "+notes) {
		t.Errorf("the manager's brief does not place it in its folder:\n%s", item.Prompt)
	}
	worker, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Folders: []string{"notes"}, Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := r.st.GetSession(t.Context(), worker.LaneID)
	if err := json.Unmarshal(w.LaunchSpec, &item); err != nil || len(item.Folders) != 1 || item.Folders[0].Write {
		t.Fatalf("worker folders = %+v, %v", item.Folders, err)
	}
	if !strings.Contains(item.Prompt, "read only") {
		t.Errorf("the worker's note does not say read only:\n%s", item.Prompt)
	}
}

func TestCoordinatorRoleProviderAndModelChoices(t *testing.T) {
	for _, chooses := range []bool{false, true} {
		t.Run(map[bool]string{false: "bound", true: "chooses"}[chooses], func(t *testing.T) {
			r := newRig(t)
			alpha := r.machine("alpha", protocol.FeatureRoles)
			p := roleProject(r, "example", "autonomous", nil)
			coord := r.coordinator(alpha, p.ID)
			r.role("example", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "example", "provider": "codex", "model": "review-model", "coordinator_chooses": chooses, "max_sessions": 5})
			for _, in := range []protocol.LabLaunch{{Role: "reviewer", Provider: "claude"}, {Role: "reviewer", Model: "small-model"}} {
				reply, err := alpha.launch(coord.LaneID, in)
				if !chooses {
					if codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "binds") {
						t.Fatalf("override = %+v, %v", reply, err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				s, err := r.st.GetSession(t.Context(), reply.LaneID)
				if err != nil {
					t.Fatal(err)
				}
				var spec protocol.LaunchItem
				if err := json.Unmarshal(s.LaunchSpec, &spec); err != nil {
					t.Fatal(err)
				}
				wantProvider, wantModel := "codex", "review-model"
				if in.Provider != "" {
					wantProvider = in.Provider
				}
				if in.Model != "" {
					wantModel = in.Model
				}
				if s.Provider != wantProvider || spec.Model != wantModel {
					t.Fatalf("override session: %+v; model %s", s, spec.Model)
				}
			}
			reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer"})
			if err != nil {
				t.Fatal(err)
			}
			s, err := r.st.GetSession(t.Context(), reply.LaneID)
			if err != nil || s.Provider != "codex" {
				t.Fatalf("fallback = %+v, %v", s, err)
			}
			var spec protocol.LaunchItem
			if err := json.Unmarshal(s.LaunchSpec, &spec); err != nil || spec.Model != "review-model" {
				t.Fatalf("fallback model = %+v, %v", spec, err)
			}
			// Owner launches can still override either field.
			ownerReply, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, LabLaunch: protocol.LabLaunch{Project: "example", Role: "reviewer", Provider: "claude", Model: "owner-model"}})
			if err != nil {
				t.Fatal(err)
			}
			ownerSession, err := r.st.GetSession(t.Context(), ownerReply.LaneID)
			if err != nil || ownerSession.Provider != "claude" {
				t.Fatalf("owner override = %+v %v", ownerSession, err)
			}
		})
	}
}

func TestRandomRoleProviderAndStandingRestart(t *testing.T) {
	for pick, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			var draws atomic.Int64
			r := newRig(t, coordinators.WithRoleRandomSource(func(n int) int {
				if n != 2 {
					t.Errorf("random bound %d", n)
				}
				return (pick + int(draws.Add(1)) - 1) % 2
			}))
			r.machine("alpha", protocol.FeatureRoles)
			roleProject(r, "example", "autonomous", nil)
			r.role("example", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "example", "provider": "random"})
			got := r.do(http.MethodPost, "/v1/projects/example/roles/planner/start", nil)
			if got.status != http.StatusCreated {
				t.Fatalf("start = %d %s", got.status, got.body)
			}
			var started struct {
				LaneID string `json:"lane_id"`
			}
			got.json(t, &started)
			s := r.inPane(started.LaneID, 40)
			if s.Provider != provider {
				t.Fatalf("provider %s, want %s", s.Provider, provider)
			}
			// Pause automatic supervision while arranging a restart of the other provider.
			r.do(http.MethodPost, "/v1/projects/example/pause", nil)
			if _, _, err := r.st.EndSession(t.Context(), s.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
				t.Fatal(err)
			}
			next := r.do(http.MethodPost, "/v1/projects/example/roles/planner/start", nil)
			if next.status != http.StatusCreated {
				t.Fatalf("restart = %d %s", next.status, next.body)
			}
			var restarted struct {
				LaneID string `json:"lane_id"`
			}
			next.json(t, &restarted)
			after, err := r.st.GetSession(t.Context(), restarted.LaneID)
			if err != nil || after.LaneID != s.LaneID || after.Provider != provider || after.Generation != 2 || draws.Load() != 1 {
				t.Fatalf("restart = %+v, %v", after, err)
			}
		})
	}
}

func TestRandomRoleApprovalKeepsResolvedProvider(t *testing.T) {
	var draws atomic.Int64
	r := newRig(t, coordinators.WithRoleRandomSource(func(int) int { return int(draws.Add(1)) % 2 }))
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "example", "supervised", nil)
	coord := r.coordinator(alpha, p.ID)
	r.role("example", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "example", "provider": "random", "model": "review-model"})
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer"})
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("approval = %+v, %v", reply, err)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]any{})
	if got.status != http.StatusOK {
		t.Fatalf("approve = %d %s", got.status, got.body)
	}
	var approved struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &approved)
	s, err := r.st.GetSession(t.Context(), approved.LaneID)
	if err != nil || s.Provider != "codex" || draws.Load() != 1 {
		t.Fatalf("approved = %+v %v", s, err)
	}
}

func TestRandomRoleRefusesNamedCoordinatorProviderBeforeDrawing(t *testing.T) {
	for pick, resolved := range []string{"claude", "codex"} {
		t.Run(resolved, func(t *testing.T) {
			var draws atomic.Int64
			r := newRig(t, coordinators.WithRoleRandomSource(func(int) int { draws.Add(1); return pick }))
			alpha := r.machine("alpha", protocol.FeatureRoles)
			p := roleProject(r, "example", "autonomous", nil)
			coord := r.coordinator(alpha, p.ID)
			r.role("example", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "example", "provider": "random"})
			for _, named := range []string{"claude", "codex"} {
				_, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", Provider: named})
				if codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "picks its provider at random") {
					t.Fatalf("provider %s with draw %s = %v", named, resolved, err)
				}
			}
			if draws.Load() != 0 {
				t.Fatalf("refused launches drew %d times", draws.Load())
			}
			reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer"})
			if err != nil {
				t.Fatal(err)
			}
			session, err := r.st.GetSession(t.Context(), reply.LaneID)
			if err != nil || session.Provider != resolved || draws.Load() != 1 {
				t.Fatalf("omitted provider = %+v, %v; draws %d", session, err, draws.Load())
			}
		})
	}
}

func TestBranchReviewBriefWithoutReviewerRole(t *testing.T) {
	for _, policy := range []string{"coordinator_after_review", "owner-merges"} {
		t.Run(policy, func(t *testing.T) {
			r := newRig(t)
			r.machine("alpha")
			mergePolicy := policy
			if policy == "owner-merges" {
				mergePolicy = "owner"
			}
			r.project(map[string]any{"slug": "example", "name": "Example", "autonomy": "autonomous", "merge_policy": mergePolicy})
			var reply struct {
				Brief string `json:"brief"`
			}
			got := r.do(http.MethodGet, "/v1/projects/example/brief", nil)
			if got.status != http.StatusOK {
				t.Fatalf("brief = %d %s", got.status, got.body)
			}
			got.json(t, &reply)
			for _, want := range []string{"or pushes the branch", "[review approve] <branch>@<sha>", "answer coordinator:example", "AGENTS.md, goal, or owner", "head changed", "assigned reviewer", "when a review target is ready"} {
				if !strings.Contains(reply.Brief, want) {
					t.Errorf("brief lacks %q", want)
				}
			}
			if policy == "owner-merges" && (!strings.Contains(reply.Brief, "you never merge") || strings.Contains(reply.Brief, "fast-forwards the default branch")) {
				t.Fatal("owner policy lost")
			}
			if policy != "owner-merges" && !strings.Contains(reply.Brief, "head still matches the approved SHA") {
				t.Fatal("merge did not pin head")
			}
		})
	}
}
