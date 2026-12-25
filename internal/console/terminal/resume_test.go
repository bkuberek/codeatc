package terminal_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// optionsMachine is a machine whose atcd names launch_options, with a project.
func optionsMachine(t *testing.T, e *env, name string) *machine {
	t.Helper()
	m := e.join(name, newHome(t))
	m.reopen(protocol.FeatureHandles, protocol.FeatureLaunchOptions)
	m.project("demo")
	return m
}

// endedManaged launches a worker, starts it with a provider session ID and ends it, as atcd's events would.
func endedManaged(t *testing.T, e *env, body map[string]any, providerSessionID string) store.Session {
	t.Helper()
	lane, r := e.launch(e.owner(), body)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("launch = %d %s", r.StatusCode, r.Body)
	}
	s := e.session(lane)
	if _, _, err := e.st.ApplyLaunchStarted(e.ctx(), store.LaunchStarted{
		LaunchID: *s.LaunchID, PID: 7000 + len(lane), ProcessStartedAt: 1, TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "lab-x:@1.%1",
	}); err != nil {
		t.Fatal(err)
	}
	if providerSessionID != "" {
		if _, err := e.st.BindProviderSession(e.ctx(), lane, s.Generation, providerSessionID); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.st.EndSession(e.ctx(), lane, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	return e.session(lane)
}

func lastItem(t *testing.T, s store.Session) protocol.LaunchItem {
	t.Helper()
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
		t.Fatal(err)
	}
	return item
}

// joinOS registers a machine of an OS, as join does a Linux one.
func (e *env) joinOS(name, home, os string) *machine {
	e.t.Helper()
	r := e.owner().post(protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	var created protocol.JoinTokenCreated
	r.json(e.t, &created)
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		e.t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: e.srv.URL})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(e.ctx(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: e.st.NewID(), Name: name, OS: os, Arch: "arm64", LabdVersion: "0.1.0",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return &machine{e: e, name: name, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential), home: home}
}

// The owner's launch takes the options: the provider check, the places no path may name, an atcd that cannot apply
// them, and an accepted launch whose item, event and session view carry them.
func TestTheOwnersLaunchChecksAndCarriesItsOptions(t *testing.T) {
	e := newEnv(t)
	m := optionsMachine(t, e, "beta")
	old := e.join("alpha", newHome(t))
	p, err := e.st.GetProjectBySlug(e.ctx(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateProject(e.ctx(), p.ID, store.ProjectUpdate{AllowedMachineIDs: &[]string{m.id, old.id}}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	owner := e.owner()
	body := func(mutate func(map[string]any)) map[string]any {
		b := map[string]any{"machine": "beta", "project": "demo", "provider": "codex", "mode": "checkout"}
		mutate(b)
		return b
	}
	for _, tc := range []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"codex_config for Claude Code", body(func(b map[string]any) {
			b["provider"] = "claude"
			b["codex_config"] = map[string]any{"project_root_markers": []string{".git"}}
		}), http.StatusBadRequest, protocol.CodeInvalid},
		{"a key off the allowlist", body(func(b map[string]any) { b["codex_config"] = map[string]any{"sandbox_mode": "danger-full-access"} }),
			http.StatusBadRequest, protocol.CodeInvalid},
		{"the root", body(func(b map[string]any) { b["add_dirs"] = []string{"/"} }), http.StatusForbidden, protocol.CodeForbidden},
		{"the home", body(func(b map[string]any) { b["add_dirs"] = []string{m.home} }), http.StatusForbidden, protocol.CodeForbidden},
		{"~/.ssh", body(func(b map[string]any) { b["add_dirs"] = []string{m.home + "/.ssh"} }), http.StatusForbidden, protocol.CodeForbidden},
		{"below ~/.codex", body(func(b map[string]any) { b["add_dirs"] = []string{m.home + "/.codex/sessions"} }), http.StatusForbidden, protocol.CodeForbidden},
		{"an atcd without launch_options", body(func(b map[string]any) { b["machine"] = "alpha"; b["add_dirs"] = []string{"/srv/data"} }),
			http.StatusConflict, protocol.CodeLaunchOptionsUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := owner.post(terminal.PathLaunches, tc.body)
			if r.StatusCode != tc.status || r.code() != tc.code {
				t.Errorf("answer = %d %s, want %d %s", r.StatusCode, r.Body, tc.status, tc.code)
			}
		})
	}
	// On Linux, ~/.SSH is another directory: the owner may name it.
	lane, r := e.launch(owner, body(func(b map[string]any) {
		b["add_dirs"] = []string{"/srv/data", m.home + "/.SSH"}
		b["codex_config"] = map[string]any{"project_root_markers": []string{".git", "go.mod"}}
	}))
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("a launch with options = %d %s", r.StatusCode, r.Body)
	}
	// A launch without options goes to any atcd.
	if _, r := e.launch(owner, body(func(b map[string]any) { b["machine"] = "alpha" })); r.StatusCode != http.StatusCreated {
		t.Fatalf("a launch without options on an older atcd = %d %s", r.StatusCode, r.Body)
	}
	item := lastItem(t, e.session(lane))
	if len(item.AddDirs) != 2 || protocol.CodexConfigArguments(item.CodexConfig)[1] != `project_root_markers=[".git","go.mod"]` {
		t.Errorf("item options = %v %v", item.AddDirs, item.CodexConfig)
	}
	desired := m.desired()
	if len(desired.Launches) != 1 || len(desired.Launches[0].AddDirs) != 2 {
		t.Errorf("desired launches = %+v", desired.Launches)
	}
	events, _ := e.st.EventsForSubject(e.ctx(), store.Subject{Kind: store.SubjectSession, ID: lane}, 0, 10)
	var requested protocol.SessionLaunchRequested
	if err := json.Unmarshal(events[0].Data, &requested); err != nil || len(requested.AddDirs) != 2 || requested.CodexConfig["project_root_markers"] == nil ||
		requested.StartReason != "initial" || requested.Generation != 1 {
		t.Errorf("launch_requested = %s", events[0].Data)
	}
	var detail struct {
		Session struct {
			LaunchOptions *protocol.LaunchOptions `json:"launch_options"`
			ResumedAs     []any                   `json:"resumed_as"`
		} `json:"session"`
	}
	owner.get("/v1/sessions/"+lane).json(t, &detail)
	if detail.Session.LaunchOptions == nil || len(detail.Session.LaunchOptions.AddDirs) != 2 || detail.Session.ResumedAs == nil {
		t.Errorf("session detail = %+v", detail.Session)
	}
}

// On macOS the places compare ignoring case: ~/.SSH is ~/.ssh.
func TestMacOSRefusesAPlaceInAnotherCase(t *testing.T) {
	e := newEnv(t)
	m := e.joinOS("mac", newHome(t), "darwin")
	m.reopen(protocol.FeatureHandles, protocol.FeatureLaunchOptions)
	m.project("demo")
	r := e.owner().post(terminal.PathLaunches, map[string]any{
		"machine": "mac", "project": "demo", "provider": "claude", "mode": "checkout", "add_dirs": []string{m.home + "/.SSH/keys"},
	})
	if r.StatusCode != http.StatusForbidden || !strings.Contains(string(r.Body), "~/.ssh") {
		t.Errorf("answer = %d %s", r.StatusCode, r.Body)
	}
}

// A relaunch repeats the lane's options, or the ones it names; a resume sends no prompt unless it names one, and a
// plain relaunch repeats the last; a resume needs a provider session ID and no live holder of the conversation.
func TestARelaunchKeepsOrReplacesItsOptionsAndResumesWithoutAPrompt(t *testing.T) {
	e := newEnv(t)
	m := optionsMachine(t, e, "beta")
	s := endedManaged(t, e, map[string]any{
		"machine": "beta", "project": "demo", "provider": "codex", "mode": "checkout", "prompt": "the task",
		"add_dirs": []string{"/srv/a"}, "codex_config": map[string]any{"project_root_markers": []string{".git"}},
	}, "thread-1")
	by := store.OwnerActor(ownerLogin)

	resumed, err := e.mod.Relaunch(e.ctx(), s.LaneID, terminal.RelaunchRequest{Resume: true}, by)
	if err != nil {
		t.Fatal(err)
	}
	item := lastItem(t, resumed)
	if item.Prompt != "" || item.ResumeProviderSessionID != "thread-1" || len(item.AddDirs) != 1 || len(item.CodexConfig) != 1 || item.Generation != 2 {
		t.Errorf("resumed item = %+v", item)
	}
	gens, _ := e.st.ListGenerations(e.ctx(), s.LaneID)
	if gens[len(gens)-1].StartReason != store.StartResume {
		t.Errorf("generations = %+v", gens)
	}

	if _, err := e.st.BindProviderSession(e.ctx(), s.LaneID, 2, "thread-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.st.EndSession(e.ctx(), s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	cleared, task := protocol.LaunchOptions{}, "the task again"
	fresh, err := e.mod.Relaunch(e.ctx(), s.LaneID, terminal.RelaunchRequest{Options: &cleared, Prompt: &task}, by)
	if err != nil {
		t.Fatal(err)
	}
	item = lastItem(t, fresh)
	if item.Prompt != task || item.ResumeProviderSessionID != "" || len(item.AddDirs) != 0 || len(item.CodexConfig) != 0 {
		t.Errorf("relaunched item = %+v", item)
	}

	// A plain relaunch with no prompt repeats the last one.
	if _, _, err := e.st.EndSession(e.ctx(), s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	again, err := e.mod.Relaunch(e.ctx(), s.LaneID, terminal.RelaunchRequest{}, by)
	if err != nil {
		t.Fatal(err)
	}
	if item := lastItem(t, again); item.Prompt != task || item.ResumeProviderSessionID != "" {
		t.Errorf("a plain relaunch's item = %+v", item)
	}

	// A resume with no provider session ID, and one whose conversation a live session holds.
	noID := endedManaged(t, e, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"}, "")
	if _, err := e.mod.Relaunch(e.ctx(), noID.LaneID, terminal.RelaunchRequest{Resume: true}, by); protocolCode(err) != protocol.CodeInvalid {
		t.Errorf("no provider session ID: %v", err)
	}
	held := endedManaged(t, e, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"}, "held-1")
	row := observedRow(4321, "/tmp/tmux-1000/default", "main:@1.%1")
	row.ProviderSessionID = "held-1"
	holder := m.observe(row)
	_, err = e.mod.Relaunch(e.ctx(), held.LaneID, terminal.RelaunchRequest{Resume: true}, by)
	if protocolCode(err) != protocol.CodeConversationInUse || !strings.Contains(err.Error(), e.session(holder).Handle) {
		t.Errorf("a held conversation: %v", err)
	}
}

func protocolCode(err error) string {
	var perr *protocol.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &perr):
		return perr.Code()
	}
	return err.Error()
}

// Resume here: each check in its order, then a new driven lane in the observed session's directory that resumes its
// conversation, linked both ways, and idempotent on its launch ID.
func TestResumeHere(t *testing.T) {
	e := newEnv(t)
	m := optionsMachine(t, e, "beta")
	m.reopen(protocol.FeatureHandles, protocol.FeatureLaunchOptions, protocol.FeatureLaunchEffort)
	owner := e.owner()
	path := func(lane string) string { return strings.Replace(terminal.PathResumeHere, "{lane_id}", lane, 1) }

	observe := func(pid int, mutate func(*protocol.SessionRow)) string {
		row := observedRow(pid, "/tmp/tmux-1000/default", "main:@1.%1")
		row.CWD = m.home + "/development/by-hand"
		if mutate != nil {
			mutate(&row)
		}
		return m.observe(row)
	}
	end := func(lane, reason string) {
		if _, _, err := e.st.EndSession(e.ctx(), lane, store.EndParams{Reason: reason}); err != nil {
			t.Fatal(err)
		}
	}
	managed, _ := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})
	live := observe(5001, nil)
	dormant := observe(5002, nil)
	end(dormant, store.EndDormant)
	noID := observe(5003, func(r *protocol.SessionRow) { r.ProviderSessionID = "" })
	end(noID, store.EndExited)
	noCWD := observe(5004, func(r *protocol.SessionRow) { r.CWD = "" })
	end(noCWD, store.EndExited)
	heldRow := func(r *protocol.SessionRow) { r.ProviderSessionID = "shared-1" }
	held := observe(5005, heldRow)
	end(held, store.EndExited)
	observe(5006, heldRow) // live, holding shared-1
	ready := observe(5007, func(r *protocol.SessionRow) { r.Title = "fix the login" })
	end(ready, store.EndExited)

	for _, tc := range []struct {
		name, lane string
		body       map[string]any
		status     int
		code       string
	}{
		{"a bad name", ready, map[string]any{"name": "-x"}, http.StatusBadRequest, protocol.CodeInvalid},
		{"an unknown lane", protocol.NewULID(), nil, http.StatusNotFound, protocol.CodeNotFound},
		{"a managed lane", managed, nil, http.StatusBadRequest, protocol.CodeInvalid},
		{"a live session", live, nil, http.StatusConflict, protocol.CodeSessionAlive},
		{"a dormant session", dormant, nil, http.StatusConflict, protocol.CodeSessionAlive},
		{"no provider session ID", noID, nil, http.StatusBadRequest, protocol.CodeInvalid},
		{"no directory", noCWD, nil, http.StatusBadRequest, protocol.CodeInvalid},
		{"a live holder", held, nil, http.StatusConflict, protocol.CodeConversationInUse},
		{"no project", ready, nil, http.StatusBadRequest, protocol.CodeInvalid},
		{"an unknown project", ready, map[string]any{"project": "nothing"}, http.StatusNotFound, protocol.CodeNotFound},
		{"a refused directory", ready, map[string]any{"project": "demo", "add_dirs": []string{m.home + "/.aws"}}, http.StatusForbidden, protocol.CodeForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := owner.post(path(tc.lane), tc.body)
			if r.StatusCode != tc.status || r.code() != tc.code {
				t.Errorf("answer = %d %s, want %d %s", r.StatusCode, r.Body, tc.status, tc.code)
			}
		})
	}

	launchID := protocol.NewULID()
	r := owner.post(path(ready), map[string]any{"project": "demo", "launch_id": launchID, "effort": "max", "add_dirs": []string{"/srv/notes"}})
	var made struct {
		LaneID            string `json:"lane_id"`
		Handle            string `json:"handle"`
		Generation        int    `json:"generation"`
		State             string `json:"state"`
		ResumedFromLaneID string `json:"resumed_from_lane_id"`
		Created           bool   `json:"created"`
	}
	r.json(t, &made)
	if r.StatusCode != http.StatusCreated || made.Generation != 1 || made.State != store.StatePending || made.ResumedFromLaneID != ready || !made.Created ||
		made.Handle != "fix-the-login" {
		t.Fatalf("resume here = %d %s", r.StatusCode, r.Body)
	}
	s := e.session(made.LaneID)
	item := lastItem(t, s)
	if s.Kind != store.KindManaged || s.Role != store.RoleDriven || item.Mode != protocol.ModeDirectory || item.Directory != m.home+"/development/by-hand" ||
		item.ResumeProviderSessionID != "provider-5007" || item.Role != protocol.RoleDriven || item.Prompt != "" || item.Project.Repository != "demo" ||
		len(item.AddDirs) != 1 || item.Name != "fix the login" || item.Effort != "max" {
		t.Errorf("the new lane = %+v, item %+v", s, item)
	}
	gens, _ := e.st.ListGenerations(e.ctx(), s.LaneID)
	if len(gens) != 1 || gens[0].StartReason != store.StartResume {
		t.Errorf("generations = %+v", gens)
	}
	again := owner.post(path(ready), map[string]any{"project": "demo", "launch_id": launchID, "effort": "max", "add_dirs": []string{"/srv/notes"}})
	var repeat struct {
		LaneID  string `json:"lane_id"`
		Created bool   `json:"created"`
	}
	again.json(t, &repeat)
	if again.StatusCode != http.StatusOK || repeat.LaneID != made.LaneID || repeat.Created {
		t.Errorf("repeat = %d %s", again.StatusCode, again.Body)
	}

	var fromDetail, toDetail struct {
		Session struct {
			ResumedFromLaneID *string `json:"resumed_from_lane_id"`
			ResumedFromHandle *string `json:"resumed_from_handle"`
			ResumedAs         []struct {
				LaneID string `json:"lane_id"`
				Handle string `json:"handle"`
			} `json:"resumed_as"`
		} `json:"session"`
	}
	owner.get("/v1/sessions/"+made.LaneID).json(t, &toDetail)
	owner.get("/v1/sessions/"+ready).json(t, &fromDetail)
	if deref(toDetail.Session.ResumedFromLaneID) != ready || deref(toDetail.Session.ResumedFromHandle) != e.session(ready).Handle {
		t.Errorf("the new lane's detail = %+v", toDetail.Session)
	}
	if len(fromDetail.Session.ResumedAs) != 1 || fromDetail.Session.ResumedAs[0].LaneID != made.LaneID || fromDetail.Session.ResumedAs[0].Handle != made.Handle {
		t.Errorf("the observed lane's detail = %+v", fromDetail.Session)
	}
	var list struct {
		Sessions []struct {
			LaneID            string  `json:"lane_id"`
			ResumedFromLaneID *string `json:"resumed_from_lane_id"`
		} `json:"sessions"`
	}
	owner.get("/v1/sessions").json(t, &list)
	found := false
	for _, v := range list.Sessions {
		if v.LaneID == made.LaneID {
			found = deref(v.ResumedFromLaneID) == ready
		}
	}
	if !found {
		t.Errorf("the list does not carry resumed_from_lane_id: %+v", list.Sessions)
	}

	// A machine whose atcd cannot apply a driven launch is refused.
	old := e.join("alpha", newHome(t))
	oldRow := observedRow(6001, "/tmp/tmux-1000/default", "main:@1.%1")
	oldLane := old.observe(oldRow)
	end(oldLane, store.EndExited)
	if r := owner.post(path(oldLane), map[string]any{"project": "demo"}); r.code() != protocol.CodeLaunchOptionsUnsupported {
		t.Errorf("an older atcd: %d %s", r.StatusCode, r.Body)
	}
}

// A launch, a resume without a prompt, then a plain relaunch: the relaunch sends the original task, which the
// stored spec keeps as its opening prompt, and atcd's item never carries it.
func TestAPlainRelaunchAfterAPromptlessResumeSendsTheOriginalTask(t *testing.T) {
	e := newEnv(t)
	m := optionsMachine(t, e, "beta")
	s := endedManaged(t, e, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout", "prompt": "the task"}, "conv-1")
	by := store.OwnerActor(ownerLogin)
	resumed, err := e.mod.Relaunch(e.ctx(), s.LaneID, terminal.RelaunchRequest{Resume: true}, by)
	if err != nil {
		t.Fatal(err)
	}
	if item := lastItem(t, resumed); item.Prompt != "" {
		t.Fatalf("the resume sent %q", item.Prompt)
	}
	if strings.Contains(string(mustJSON(t, m.desired().Launches)), "opening_prompt") {
		t.Error("desired state carries the opening prompt")
	}
	if _, _, err := e.st.EndSession(e.ctx(), s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	fresh, err := e.mod.Relaunch(e.ctx(), s.LaneID, terminal.RelaunchRequest{}, by)
	if err != nil {
		t.Fatal(err)
	}
	if item := lastItem(t, fresh); item.Prompt != "the task" {
		t.Errorf("the plain relaunch sent %q, want the original task", item.Prompt)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestEffortFeatureGateDoesNotHideForbiddenPaths(t *testing.T) {
	e := newEnv(t)
	m := optionsMachine(t, e, "alpha")
	got := e.owner().post("/v1/launches", map[string]any{"machine": "alpha", "project": "demo", "provider": "codex", "mode": "checkout", "effort": "high", "add_dirs": []string{m.home + "/.aws"}})
	if got.StatusCode != http.StatusForbidden || got.code() != protocol.CodeForbidden {
		t.Fatalf("path gate = %d %s", got.StatusCode, got.Body)
	}
}

func TestRelaunchKeepsServedLaneMetadata(t *testing.T) {
	e := newEnv(t)
	optionsMachine(t, e, "beta")
	served := protocol.NewULID()
	launched, err := e.mod.Launch(e.ctx(), terminal.LaunchRequest{Machine: "beta", Project: "demo", Provider: "codex", Mode: "checkout", ServedLaneID: served}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatal(err)
	}
	s := launched.Session
	if _, _, err := e.st.ApplyLaunchStarted(e.ctx(), store.LaunchStarted{LaunchID: *s.LaunchID, PID: 8100, ProcessStartedAt: 1, TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "atc-beta:@1.%1"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.st.EndSession(e.ctx(), s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	next, err := e.mod.Relaunch(e.ctx(), s.LaneID, terminal.RelaunchRequest{}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatal(err)
	}
	var metadata struct {
		ForLane string `json:"for_lane"`
	}
	if err := json.Unmarshal(next.LaunchSpec, &metadata); err != nil || metadata.ForLane != served {
		t.Fatalf("served lane after relaunch = %q, %v", metadata.ForLane, err)
	}
}
