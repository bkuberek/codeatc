package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// upgrade opens a new session of the machine's atcd that names launch_options, as an atcd of release A2 does.
func (m *machine) upgrade() {
	m.r.t.Helper()
	opened, err := m.client.OpenSession(m.r.t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.3.0", Features: []string{protocol.FeatureHandles, protocol.FeatureLaunchOptions},
		Manifest: protocol.Manifest{Hostname: m.name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		m.r.t.Fatal(err)
	}
	m.epoch = opened.Epoch
}

// relaunch calls atc_relaunch as a session of the machine.
func (m *machine) relaunch(lane string, in protocol.LabRelaunch) (protocol.LabLaunchReply, error) {
	return m.client.LabRelaunch(m.r.t.Context(), protocol.LabRelaunchRequest{
		Epoch: m.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 1}, LabRelaunch: in,
	})
}

// endWith starts a launch, binds its provider session ID (none when empty) and ends it.
func (r *rig) endWith(launch protocol.LabLaunchReply, providerSessionID string) store.Session {
	r.t.Helper()
	s := r.started(launch, store.StateIdle, "")
	if providerSessionID != "" {
		if _, err := r.st.BindProviderSession(r.t.Context(), s.LaneID, s.Generation, providerSessionID); err != nil {
			r.t.Fatal(err)
		}
	}
	return r.end(s.LaneID)
}

func (r *rig) end(lane string) store.Session {
	r.t.Helper()
	s, _, err := r.st.EndSession(r.t.Context(), lane, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

func itemOf(t *testing.T, s store.Session) protocol.LaunchItem {
	t.Helper()
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
		t.Fatal(err)
	}
	return item
}

// A coordinator's add_dirs lie in its project's checkouts or worktrees on the machine: a sibling repository's
// checkout and a directory below one pass, /tmp and a path that only shares a prefix with a checkout do not, and a
// atcd without launch_options is refused.
func TestACoordinatorsLaunchOptionsStayInItsProject(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	beta.upgrade()
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}},
		"autonomy": "autonomous", "max_workers": 6})
	if got := r.do(http.MethodPost, "/v1/projects/lyra/repositories", map[string]any{"repo_url": "git@github.com:example/lyra-website.git"}); got.status != http.StatusCreated {
		t.Fatalf("add repository = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPut, "/v1/projects/lyra/repositories/lyra-website/checkouts/beta", map[string]string{"path": "/srv/lyra/site"}); got.status != http.StatusOK {
		t.Fatalf("set checkout = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPut, "/v1/machines/"+beta.id+"/worker-cap", map[string]int{"worker_cap": 20}); got.status != http.StatusOK {
		t.Fatalf("worker cap = %d %s", got.status, got.body)
	}
	coord := r.coordinator(alpha, p.ID)
	launch := func(machine string, dirs ...string) error {
		_, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: machine, Provider: "codex", Mode: "checkout", AddDirs: dirs})
		return err
	}
	for _, dir := range []string{"/srv/lyra/site", "/srv/lyra/site/assets", homeOf("beta") + "/development/example/lyra/docs", homeOf("beta") + "/development/.worktrees/lyra/lyra/01JX"} {
		if err := launch("beta", dir); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
	for _, dir := range []string{"/tmp", "/srv/lyra/site-old", homeOf("beta") + "/development/example", homeOf("beta") + "/development/.worktrees/other"} {
		if err := launch("beta", dir); codeOf(err) != protocol.CodeForbidden || !strings.Contains(err.Error(), dir) {
			t.Errorf("%s: %v, want forbidden naming it", dir, err)
		}
	}
	if err := launch("beta", homeOf("beta")+"/.ssh"); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("~/.ssh: %v", err)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Mode: "checkout",
		CodexConfig: protocol.CodexConfig{"project_root_markers": []any{".git"}}}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("codex_config for Claude Code: %v", err)
	}
	if err := launch("alpha", homeOf("alpha")+"/development/example/lyra"); codeOf(err) != protocol.CodeLaunchOptionsUnsupported {
		t.Errorf("an atcd without launch_options: %v", err)
	}

	// A supervised project's approval carries the options, and its inbox message names them.
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
		t.Fatalf("supervised = %d %s", got.status, got.body)
	}
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Mode: "checkout", AddDirs: []string{"/srv/lyra/site"},
		CodexConfig: protocol.CodexConfig{"project_root_markers": []any{".git", "go.mod"}}})
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("supervised launch = %+v, %v", reply, err)
	}
	a, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	var asked protocol.LabLaunch
	if err != nil || json.Unmarshal(a.Request, &asked) != nil || len(asked.AddDirs) != 1 || asked.AddDirs[0] != "/srv/lyra/site" || asked.CodexConfig["project_root_markers"] == nil {
		t.Fatalf("approval request = %s, %v", a.Request, err)
	}
	inbox, _ := r.st.GetMessage(t.Context(), reply.ApprovalID)
	if !strings.Contains(inbox.Body, "extra directories /srv/lyra/site") || !strings.Contains(inbox.Body, `project_root_markers=[".git","go.mod"]`) {
		t.Errorf("inbox = %s", inbox.Body)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", nil)
	var decided struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &decided)
	worker, err := r.st.GetSession(t.Context(), decided.LaneID)
	if err != nil || len(itemOf(t, worker).AddDirs) != 1 {
		t.Fatalf("approved worker = %+v, %v", worker, err)
	}
}

// atc_relaunch: the checks in their order and codes, an autonomous relaunch that resumes, idempotency, and the
// launch rate counting relaunches.
func TestLabRelaunch(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	beta.upgrade()
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}},
		"autonomy": "autonomous", "max_workers": 6, "launches_per_hour": 100})
	coord := r.coordinator(alpha, p.ID)
	other := r.coordinator(alpha, p.ID)
	launched := func(by store.Session, prompt string, dirs ...string) protocol.LabLaunchReply {
		t.Helper()
		reply, err := alpha.launch(by.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Mode: "checkout", Prompt: prompt, AddDirs: dirs})
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	worker := r.endWith(launched(coord, "the task", homeOf("beta")+"/development/example/lyra/docs"), "conv-1")
	noID := r.endWith(launched(coord, "x"), "")
	others := r.endWith(launched(other, "y"), "conv-2")
	live := r.started(launched(coord, "z"), store.StateIdle, "")
	owners, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: beta.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker,
		Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}
	r.end(owners.LaneID)
	held := r.endWith(launched(coord, "h"), "conv-held")
	holder := r.started(launched(coord, "holder"), store.StateIdle, "")
	if _, err := r.st.BindProviderSession(t.Context(), holder.LaneID, 1, "conv-held"); err != nil {
		t.Fatal(err)
	}
	// A worker whose carried directory is no longer in the project's scope: the registry moved the checkout.
	moved := r.endWith(launched(coord, "m", homeOf("beta")+"/development/example/lyra/sub"), "conv-3")
	if got := r.do(http.MethodPut, "/v1/projects/lyra/repositories/lyra/checkouts/beta", map[string]string{"path": "/srv/lyra"}); got.status != http.StatusOK {
		t.Fatalf("move checkout = %d %s", got.status, got.body)
	}

	if _, err := alpha.client.LabRelaunch(t.Context(), protocol.LabRelaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabRelaunch: protocol.LabRelaunch{LaneID: worker.Handle}}); codeOf(err) != protocol.CodeForbidden || !strings.Contains(err.Error(), "from its page") {
		t.Errorf("the owner at a shell: %v", err)
	}
	for _, tc := range []struct {
		name   string
		caller string
		in     protocol.LabRelaunch
		code   string
	}{
		{"a worker as caller", live.LaneID, protocol.LabRelaunch{LaneID: worker.Handle}, protocol.CodeForbidden},
		{"an unknown lane", coord.LaneID, protocol.LabRelaunch{LaneID: "nobody-1"}, protocol.CodeNotFound},
		{"another coordinator's worker", coord.LaneID, protocol.LabRelaunch{LaneID: others.Handle}, protocol.CodeForbidden},
		{"the owner's worker", coord.LaneID, protocol.LabRelaunch{LaneID: owners.Handle}, protocol.CodeForbidden},
		{"a live worker", coord.LaneID, protocol.LabRelaunch{LaneID: live.Handle}, protocol.CodeInvalid},
		{"a resume with no provider session ID", coord.LaneID, protocol.LabRelaunch{LaneID: noID.Handle, Resume: true}, protocol.CodeInvalid},
		{"a held conversation", coord.LaneID, protocol.LabRelaunch{LaneID: held.Handle, Resume: true}, protocol.CodeConversationInUse},
		{"a carried directory now out of scope", coord.LaneID, protocol.LabRelaunch{LaneID: moved.Handle}, protocol.CodeForbidden},
	} {
		if _, err := alpha.relaunch(tc.caller, tc.in); codeOf(err) != tc.code {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.code)
		}
	}

	// A move of the checkout back lets the worker go again; a resume sends no prompt and starts generation 2.
	if got := r.do(http.MethodPut, "/v1/projects/lyra/repositories/lyra/checkouts/beta", map[string]string{"path": homeOf("beta") + "/development/example/lyra"}); got.status != http.StatusOK {
		t.Fatalf("move checkout back = %d %s", got.status, got.body)
	}
	before, _ := r.st.CountWorkerLaunchesSince(t.Context(), p.ID, 0)
	launchID := protocol.NewULID()
	reply, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: worker.Handle, Resume: true, LaunchID: launchID})
	if err != nil || reply.Status != protocol.LabLaunched || reply.Generation != 2 || reply.Handle != worker.Handle || !reply.Created || reply.LaneID != worker.LaneID {
		t.Fatalf("relaunch = %+v, %v", reply, err)
	}
	s, _ := r.st.GetSession(t.Context(), worker.LaneID)
	item := itemOf(t, s)
	if item.Prompt != "" || item.ResumeProviderSessionID != "conv-1" || len(item.AddDirs) != 1 {
		t.Errorf("relaunched item = %+v", item)
	}
	if after, _ := r.st.CountWorkerLaunchesSince(t.Context(), p.ID, 0); after != before+1 {
		t.Errorf("launches = %d, then %d: a relaunch counts", before, after)
	}
	events, _ := r.st.EventsForSubject(t.Context(), store.Subject{Kind: store.SubjectSession, ID: worker.LaneID}, 0, 50)
	last := events[len(events)-2] // launch_requested, then generation_started
	var requested protocol.SessionLaunchRequested
	_ = json.Unmarshal(last.Data, &requested)
	if last.Type != "session.launch_requested" || last.ActorKind != store.ActorSession || requested.StartReason != store.StartResume ||
		requested.Generation != 2 || len(requested.AddDirs) != 1 {
		t.Errorf("event = %s %s %s", last.Type, last.ActorKind, last.Data)
	}
	again, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: worker.Handle, Resume: true, LaunchID: launchID})
	if err != nil || again.Created || again.LaneID != worker.LaneID || again.Generation != 2 {
		t.Errorf("repeat = %+v, %v", again, err)
	}

	// The switches and the autonomy level gate it.
	if got := r.do(http.MethodPost, "/v1/projects/lyra/pause", nil); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	if _, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: noID.Handle}); codeOf(err) != protocol.CodePaused {
		t.Errorf("paused: %v", err)
	}
	if got := r.do(http.MethodPost, "/v1/projects/lyra/resume", nil); got.status != http.StatusOK {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	// The limits apply: the project's max_workers is reached.
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"max_workers": 1}); got.status != http.StatusOK {
		t.Fatalf("max = %d %s", got.status, got.body)
	}
	if _, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: noID.Handle}); codeOf(err) != protocol.CodeLimitReached {
		t.Errorf("a limit: %v", err)
	}
}

// A supervised project's relaunch is an approval of kind relaunch, which the owner approves into the lane's next
// generation; one whose lane was relaunched in between is canceled.
func TestASupervisedRelaunchWaitsForTheOwner(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	beta.upgrade()
	p := r.project(map[string]any{"slug": "vega", "name": "Vega", "repositories": []map[string]any{{"repo_url": "https://github.com/example/vega"}},
		"autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	launch := func() store.Session {
		reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Mode: "checkout", Prompt: "task"})
		if err != nil {
			t.Fatal(err)
		}
		return r.endWith(reply, "thread-"+reply.LaneID)
	}
	first, second := launch(), launch()
	if got := r.do(http.MethodPatch, "/v1/projects/vega", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
		t.Fatalf("supervised = %d %s", got.status, got.body)
	}
	prompt := "pick it up"
	reply, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: first.Handle, Resume: true, Prompt: &prompt})
	if err != nil || reply.Status != protocol.LabAwaitingApproval || reply.Handle != first.Handle {
		t.Fatalf("relaunch = %+v, %v", reply, err)
	}
	var view struct {
		Approval coordinators.ApprovalView `json:"approval"`
	}
	r.do(http.MethodGet, "/v1/approvals/"+reply.ApprovalID, nil).json(t, &view)
	if view.Approval.Kind != store.ApprovalKindRelaunch || !strings.Contains(string(view.Approval.Request), `"handle":"`+first.Handle+`"`) {
		t.Errorf("approval = %+v %s", view.Approval, view.Approval.Request)
	}
	inbox, _ := r.st.GetMessage(t.Context(), reply.ApprovalID)
	if !strings.Contains(inbox.Body, "Relaunch "+first.Handle+" as generation 2") || !strings.Contains(inbox.Body, "resuming its conversation") {
		t.Errorf("inbox = %s", inbox.Body)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", nil)
	if got.status != http.StatusOK {
		t.Fatalf("approve = %d %s", got.status, got.body)
	}
	s, _ := r.st.GetSession(t.Context(), first.LaneID)
	item := itemOf(t, s)
	if s.Generation != 2 || deref(s.LaunchID) != reply.LaunchID || item.Prompt != prompt || item.ResumeProviderSessionID == "" {
		t.Errorf("approved relaunch = gen %d launch %v item %+v", s.Generation, s.LaunchID, item)
	}

	// The owner relaunches the second worker before approving its coordinator's request: the approval is canceled.
	stale, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: second.Handle})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPost, "/v1/sessions/"+second.LaneID+"/relaunch", map[string]any{}); got.status != http.StatusCreated {
		t.Fatalf("owner's relaunch = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, "/v1/approvals/"+stale.ApprovalID+"/approve", nil); got.status != http.StatusConflict || !strings.Contains(string(got.body), protocol.CodeApprovalClosed) {
		t.Errorf("a stale approval = %d %s", got.status, got.body)
	}
	if a, _ := r.st.GetApproval(t.Context(), stale.ApprovalID); a.State != store.ApprovalCanceled {
		t.Errorf("stale approval = %s", a.State)
	}
}

// The owner's relaunch: a resume without a prompt sends none, without resume the last one is repeated, and named
// options replace the last ones.
func TestTheOwnersRelaunchRoute(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	beta.upgrade()
	p := r.project(map[string]any{"slug": "kappa", "name": "Kappa", "repositories": []map[string]any{{"repo_url": "https://github.com/example/kappa"}},
		"autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Mode: "checkout", Prompt: "task"})
	if err != nil {
		t.Fatal(err)
	}
	w := r.endWith(reply, "thread-k")
	if got := r.do(http.MethodPost, "/v1/sessions/"+w.Handle+"/relaunch", map[string]any{"resume": true, "add_dirs": []string{"/srv/notes"}}); got.status != http.StatusCreated {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	s, _ := r.st.GetSession(t.Context(), w.LaneID)
	if item := itemOf(t, s); item.Prompt != "" || len(item.AddDirs) != 1 || item.ResumeProviderSessionID != "thread-k" {
		t.Errorf("resumed item = %+v", item)
	}
	r.end(w.LaneID)
	if got := r.do(http.MethodPost, "/v1/sessions/"+w.Handle+"/relaunch", map[string]any{"add_dirs": []string{}}); got.status != http.StatusCreated {
		t.Fatalf("relaunch = %d %s", got.status, got.body)
	}
	s, _ = r.st.GetSession(t.Context(), w.LaneID)
	if item := itemOf(t, s); !strings.HasSuffix(item.Prompt, "task") || len(item.AddDirs) != 0 || item.ResumeProviderSessionID != "" {
		t.Errorf("relaunched item = %+v", item)
	}
}

// startCoordinator starts the project's coordinator through the owner's route and returns its lane.
func (r *rig) startCoordinator(slug string, body map[string]any) store.Session {
	r.t.Helper()
	got := r.do(http.MethodPost, "/v1/projects/"+slug+"/coordinator", body)
	if got.status != http.StatusCreated {
		r.t.Fatalf("start = %d %s", got.status, got.body)
	}
	var out struct {
		LaneID string `json:"lane_id"`
	}
	got.json(r.t, &out)
	s, err := r.st.GetSession(r.t.Context(), out.LaneID)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// runCoordinator moves the coordinator's pending launch to a live session with a provider session ID (none when
// empty), and records its context use when pct is not nil.
func (r *rig) runCoordinator(m *machine, s store.Session, providerSessionID string, pct *float64) {
	r.t.Helper()
	r.started(protocol.LabLaunchReply{LaunchID: deref(s.LaunchID), LaneID: s.LaneID}, store.StateIdle, "")
	if providerSessionID != "" {
		if _, err := r.st.BindProviderSession(r.t.Context(), s.LaneID, s.Generation, providerSessionID); err != nil {
			r.t.Fatal(err)
		}
	}
	if pct != nil {
		if _, err := r.st.RecordSessionUsage(r.t.Context(), store.SessionUsage{
			LaneID: s.LaneID, Generation: s.Generation, TakenAt: r.clock.Now().UnixMilli(), Provider: s.Provider, MachineID: m.id,
			Source: "transcript", ContextPct: pct,
		}); err != nil {
			r.t.Fatal(err)
		}
	}
}

// restarted waits for the console's restart of a coordinator lane to its next generation, and answers the
// launch_requested event of it.
func (r *rig) restarted(lane string, generation int) (store.Session, protocol.SessionLaunchRequested) {
	r.t.Helper()
	var s store.Session
	eventually(r.t, "the coordinator's restart", func() bool {
		var err error
		s, err = r.st.GetSession(r.t.Context(), lane)
		return err == nil && s.Generation == generation && s.State == store.StatePending
	})
	events, _ := r.st.EventsForSubject(r.t.Context(), store.Subject{Kind: store.SubjectSession, ID: lane}, 0, 200)
	var requested protocol.SessionLaunchRequested
	for _, e := range events {
		if e.Type == "session.launch_requested" {
			requested = protocol.SessionLaunchRequested{}
			_ = json.Unmarshal(e.Data, &requested)
		}
	}
	return s, requested
}

// With coordinator_restart_resume on, the console's restart resumes the coordinator's conversation with the resume
// notice, and starts fresh, recording why, when the last generation has no provider session ID, was a resume that
// failed, or used 80% or more of its context; an unknown context use resumes.
func TestCoordinatorRestartsThatResume(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	alpha.upgrade()
	r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}}, "autonomy": "autonomous",
		"coordinator_provider": "claude", "coordinator_prompt": "Coordinate eps.",
	})
	pct := func(v float64) *float64 { return &v }

	// Off: a fresh restart with the coordinator prompt.
	s := r.startCoordinator("eps", nil)
	r.runCoordinator(alpha, s, "c-1", nil)
	r.end(s.LaneID)
	s, ev := r.restarted(s.LaneID, 2)
	if item := itemOf(t, s); ev.StartReason != store.StartRelaunch || item.Prompt != "Coordinate eps." || item.ResumeProviderSessionID != "" {
		t.Fatalf("a restart with the setting off = %+v, %+v", ev, item)
	}

	if got := r.do(http.MethodPatch, "/v1/projects/eps", map[string]any{"coordinator_restart_resume": true}); got.status != http.StatusOK ||
		!strings.Contains(string(got.body), `"coordinator_restart_resume":true`) {
		t.Fatalf("setting = %d %s", got.status, got.body)
	}
	// On, with a null context use: it resumes with the notice.
	r.runCoordinator(alpha, s, "c-2", nil)
	r.end(s.LaneID)
	s, ev = r.restarted(s.LaneID, 3)
	item := itemOf(t, s)
	if ev.StartReason != store.StartResume || ev.ResumeSkipped != "" || item.ResumeProviderSessionID != "c-2" ||
		!strings.Contains(item.Prompt, "restarted you as generation 3") || !strings.Contains(item.Prompt, "(exited)") {
		t.Fatalf("a resumed restart = %+v, %q", ev, item.Prompt)
	}
	// The resumed generation failed to launch: the next restart starts fresh, with the coordinator prompt.
	r.failLaunch(alpha, s.LaneID, protocol.LaunchConversationInUse, "held")
	s, ev = r.restarted(s.LaneID, 4)
	if ev.StartReason != store.StartRelaunch || ev.ResumeSkipped != coordinators.SkipResumeFailed || itemOf(t, s).Prompt != "Coordinate eps." {
		t.Fatalf("after a failed resume = %+v", ev)
	}
	// No provider session ID, past the hour of the first three restarts.
	r.clock.Advance(2 * time.Hour)
	r.runCoordinator(alpha, s, "", nil)
	r.end(s.LaneID)
	s, ev = r.restarted(s.LaneID, 5)
	if ev.ResumeSkipped != coordinators.SkipNoProviderSession {
		t.Fatalf("no provider session = %+v", ev)
	}
	// Exactly 80.00% of the context is too full.
	r.runCoordinator(alpha, s, "c-5", pct(80.00))
	r.end(s.LaneID)
	s, ev = r.restarted(s.LaneID, 6)
	if ev.ResumeSkipped != coordinators.SkipContextHigh || ev.ContextPct == nil || *ev.ContextPct != 80 {
		t.Fatalf("context at 80%% = %+v", ev)
	}
	// 79.99% resumes.
	r.runCoordinator(alpha, s, "c-6", pct(79.99))
	r.end(s.LaneID)
	_, ev = r.restarted(s.LaneID, 7)
	if ev.StartReason != store.StartResume || ev.ResumeSkipped != "" {
		t.Fatalf("context at 79.99%% = %+v", ev)
	}
}

// The owner's resume: true restarts the lane the console launched on its machine and with its provider even when the
// settings name others, sends the resume notice without a prompt, and is refused without a provider session ID.
func TestTheOwnersCoordinatorResume(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	alpha.upgrade()
	p := r.project(map[string]any{
		"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}}, "autonomy": "autonomous",
		"coordinator_provider": "claude",
	})
	s := r.startCoordinator("eta", map[string]any{"prompt": "go"})
	r.runCoordinator(alpha, s, "", nil)
	// Stopped by the owner, so the console does not restart it on its own.
	if _, _, err := r.st.RequestStop(t.Context(), s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	r.end(s.LaneID)
	if got := r.do(http.MethodPost, "/v1/projects/eta/coordinator", map[string]any{"resume": true}); got.status != http.StatusBadRequest {
		t.Fatalf("a resume with no provider session ID = %d %s", got.status, got.body)
	}
	if _, err := r.st.BindProviderSession(t.Context(), s.LaneID, s.Generation, "c-eta"); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/eta", map[string]any{"coordinator_provider": "codex"}); got.status != http.StatusOK {
		t.Fatalf("settings = %d %s", got.status, got.body)
	}
	resumed := r.startCoordinator("eta", map[string]any{"resume": true})
	item := itemOf(t, resumed)
	if resumed.LaneID != s.LaneID || resumed.Provider != store.ProviderClaude || item.ResumeProviderSessionID != "c-eta" ||
		!strings.Contains(item.Prompt, "resuming your conversation") {
		t.Fatalf("resumed = %+v item %+v", resumed, item)
	}
	if got, _ := r.st.GetProject(t.Context(), p.ID); deref(got.CoordinatorLaneID) != s.LaneID {
		t.Errorf("the project's coordinator = %v", got.CoordinatorLaneID)
	}
	// A plain restart after the resume would send the opening prompt the coordinator was started with, not the notice.
	r.started(protocol.LabLaunchReply{LaunchID: deref(resumed.LaunchID), LaneID: s.LaneID}, store.StateIdle, "")
	if _, _, err := r.st.RequestStop(t.Context(), s.LaneID, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err != nil {
		t.Fatal(err)
	}
	r.end(s.LaneID)
	if got := r.do(http.MethodPatch, "/v1/projects/eta", map[string]any{"coordinator_provider": "claude"}); got.status != http.StatusOK {
		t.Fatalf("settings = %d %s", got.status, got.body)
	}
	fresh := r.startCoordinator("eta", nil)
	if prompt := itemOf(t, fresh).Prompt; prompt != "go" {
		t.Errorf("a plain restart sent %q, want the coordinator's opening prompt", prompt)
	}
}

// A lane resumed here is the owner's own, driven: no coordinator may stop, relaunch, type into, read or answer it.
func TestEveryCoordinatorToolRefusesAResumeHereLane(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "iota", "name": "Iota", "repositories": []map[string]any{{"repo_url": "https://github.com/example/iota"}},
		"autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	observed, _, err := r.st.DiscoverSession(t.Context(), store.Discovered{MachineID: alpha.id, ProjectID: p.ID, Provider: store.ProviderClaude,
		State: store.StateIdle, StateSource: store.StateSourceRegistry, ProviderSessionID: "by-hand", CWD: homeOf("alpha") + "/x"})
	if err != nil {
		t.Fatal(err)
	}
	r.end(observed.LaneID)
	driven, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleDriven,
		Spec: json.RawMessage(`{}`), StartReason: store.StartResume, ResumedFromLaneID: observed.LaneID, RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}
	from := protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID, Generation: 1}
	ctx := t.Context()
	_, stopErr := alpha.client.LabStop(ctx, protocol.LabStopRequest{Epoch: alpha.epoch, From: from, LabStop: protocol.LabStop{LaneID: driven.Handle}})
	_, commandErr := alpha.client.LabCommand(ctx, protocol.LabCommandRequest{Epoch: alpha.epoch, From: from, LabCommand: protocol.LabCommand{LaneID: driven.Handle, Command: protocol.CommandCompact}})
	_, screenErr := alpha.client.LabScreen(ctx, protocol.LabScreenRequest{Epoch: alpha.epoch, From: from, LabScreen: protocol.LabScreen{LaneID: driven.Handle}})
	_, answerErr := alpha.client.LabAnswer(ctx, protocol.LabAnswerRequest{Epoch: alpha.epoch, From: from, LabAnswer: protocol.LabAnswer{LaneID: driven.Handle, Key: "Enter"}})
	r.end(driven.LaneID)
	_, relaunchErr := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: driven.Handle, Resume: true})
	for name, err := range map[string]error{"atc_stop": stopErr, "atc_command": commandErr, "atc_screen": screenErr, "atc_answer": answerErr, "atc_relaunch": relaunchErr} {
		if codeOf(err) != protocol.CodeForbidden {
			t.Errorf("%s: %v, want forbidden", name, err)
		}
	}
}

// homeOf is the home directory the rig's machines report: /home/<name>.
func homeOf(name string) string { return "/home/" + name }

func TestRelaunchRestoresProjectAuthorization(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	alpha.upgrade()
	project := func(slug string) coordinators.ProjectView {
		return r.project(map[string]any{"slug": slug, "name": slug, "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "max_workers": 6, "launches_per_hour": 100})
	}
	p, other := project("alpha"), project("beta")
	coord, otherCoord := r.coordinator(alpha, p.ID), r.coordinator(alpha, other.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Mode: "checkout"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.endWith(reply, "")
	if _, err := r.st.UpdateSession(t.Context(), worker.LaneID, store.SessionUpdate{ProjectID: &other.ID}); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPost, "/v1/sessions/"+worker.LaneID+"/relaunch", map[string]any{"override": true}); got.status != http.StatusCreated {
		t.Fatalf("relaunch: %d %s", got.status, got.body)
	}
	restored, err := r.st.GetSession(t.Context(), worker.LaneID)
	if err != nil || restored.ProjectID == nil || *restored.ProjectID != p.ID {
		t.Fatalf("membership: %+v %v", restored.ProjectID, err)
	}
	r.end(worker.LaneID)
	if _, err := alpha.relaunch(otherCoord.LaneID, protocol.LabRelaunch{LaneID: worker.Handle}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("other project authorization: %v", err)
	}
	if _, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: worker.Handle}); err != nil {
		t.Fatalf("launch project authorization: %v", err)
	}
}
