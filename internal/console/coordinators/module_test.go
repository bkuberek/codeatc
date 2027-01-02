package coordinators_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
	"github.com/bkuberek/codeatc/internal/testwait"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

var ownerToken = strings.Repeat("cd", 32)

// rig is a real console on a real Postgres with the terminal and coordinators modules. Machines register through
// the console's routes, and their daemons are the protocol's own client, so a tool call goes the way atcd's does.
type rig struct {
	t     *testing.T
	st    *store.Store
	clock *storetest.Clock
	srv   *httptest.Server
	owner *http.Client
	ckie  *http.Cookie
	coord *coordinators.Module
	term  *terminal.Module
	con   *console.Console
}

func newRig(t *testing.T, opts ...coordinators.Option) *rig {
	t.Helper()
	return newRigWithStore(t, nil, opts...)
}

func newRigWithStore(t *testing.T, storeOpts []store.Option, opts ...coordinators.Option) *rig {
	t.Helper()
	clock := storetest.NewClock(time.Date(2026, time.December, 13, 15, 0, 0, 0, time.UTC))
	st := storetest.New(t, append(storeOpts, store.WithClock(clock.Now))...)
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL,
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	term := terminal.New(terminal.WithCommandCheck(100*time.Millisecond, 3*time.Second))
	coord := coordinators.New(term, append([]coordinators.Option{coordinators.WithTick(50 * time.Millisecond)}, opts...)...)
	logs := &bytes.Buffer{}
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))),
		console.WithModules(term, messaging.New(messaging.WithAttachmentSweepEvery(0)), coord))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, clock: clock, srv: srv, owner: &http.Client{}, coord: coord, term: term, con: con}
	got := r.do(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken})
	if got.status != http.StatusOK {
		t.Fatalf("sign-in = %d %s", got.status, got.body)
	}
	return r
}

type answer struct {
	status int
	body   []byte
}

func (a answer) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(a.body, v); err != nil {
		t.Fatalf("answer %d is not JSON: %v\n%s", a.status, err, a.body)
	}
}

// do calls an owner route.
func (r *rig) do(method, path string, body any) answer {
	r.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.srv.URL+path, reader)
	if err != nil {
		r.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	req.Header.Set("Origin", baseURL)
	if r.ckie != nil {
		req.AddCookie(r.ckie)
	}
	resp, err := r.owner.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	for _, c := range resp.Cookies() {
		if c.Name == console.SessionCookie {
			r.ckie = c
		}
	}
	return answer{status: resp.StatusCode, body: raw}
}

// machine is a registered machine with its session open and a healthy report, marked for workers. Its atcd names
// owner_override and the features given.
type machine struct {
	r      *rig
	name   string
	id     string
	client *link.Client
	epoch  int64
}

func (r *rig) machine(name string, features ...string) *machine {
	r.t.Helper()
	made := r.do(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	var created protocol.JoinTokenCreated
	made.json(r.t, &created)
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		r.t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: r.srv.URL})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(r.t.Context(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: r.st.NewID(), Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.1.0",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m := &machine{r: r, name: name, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential)}
	opened, err := m.client.OpenSession(r.t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.1.0", Features: append([]string{protocol.FeatureOwnerOverride}, features...),
		Manifest: protocol.Manifest{Hostname: name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m.epoch = opened.Epoch
	if _, err := m.client.Heartbeat(r.t.Context(), protocol.HeartbeatRequest{
		Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(),
		Report: &protocol.ResourceReport{
			IntervalMs: 10000,
			Machine: protocol.MachineReport{
				Cores:       8,
				MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal},
				Volumes:     []protocol.Volume{{Path: "/home/" + name, Roles: []string{"home"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}},
			},
			Providers: []protocol.ProviderInfo{{Provider: "claude", Present: true, Version: "9.9.9", SignIn: protocol.SignedIn}},
			Capacity:  protocol.Capacity{Available: true, Reasons: []string{}},
		},
	}); err != nil {
		r.t.Fatal(err)
	}
	if got := r.do(http.MethodPost, "/v1/machines/"+m.id+"/allow-workers", map[string]bool{"allow_workers": true}); got.status != http.StatusOK {
		r.t.Fatalf("allow workers = %d %s", got.status, got.body)
	}
	// The tests were written for the caps and the coordinator machine that earlier releases compiled in; they are
	// the owner's settings now, so the rig sets them as an owner would.
	if workerCap, ok := rigWorkerCaps[name]; ok {
		if got := r.do(http.MethodPut, "/v1/machines/"+m.id+"/worker-cap", map[string]int{"worker_cap": workerCap}); got.status != http.StatusOK {
			r.t.Fatalf("worker cap = %d %s", got.status, got.body)
		}
	}
	if name == rigCoordinatorMachine {
		if got := r.do(http.MethodPatch, "/v1/settings", map[string]string{"default_coordinator_machine": m.id}); got.status != http.StatusOK {
			r.t.Fatalf("default coordinator machine = %d %s", got.status, got.body)
		}
	}
	return m
}

// rigWorkerCaps and rigCoordinatorMachine are the settings the rig gives the machines it registers.
var rigWorkerCaps = map[string]int{"alpha": 6, "beta": 3, "gamma": 2, "delta": 1}

const rigCoordinatorMachine = "alpha"

func (m *machine) desiredRev() int64 {
	m.r.t.Helper()
	got, err := m.r.st.GetMachine(m.r.t.Context(), m.id)
	if err != nil {
		m.r.t.Fatal(err)
	}
	return got.DesiredRev
}

// project creates a project through the owner's route.
func (r *rig) project(body map[string]any) coordinators.ProjectView {
	r.t.Helper()
	got := r.do(http.MethodPost, coordinators.PathProjects, body)
	if got.status != http.StatusCreated {
		r.t.Fatalf("create project = %d %s", got.status, got.body)
	}
	var out struct {
		Project coordinators.ProjectView `json:"project"`
	}
	got.json(r.t, &out)
	return out.Project
}

// coordinator records a coordinator lane of a project on a machine, as the console's launch makes one.
func (r *rig) coordinator(m *machine, projectID string) store.Session {
	r.t.Helper()
	s, _, err := r.st.CreateLaunch(r.t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: projectID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// launch calls atc_launch as a session of the machine.
func (m *machine) launch(lane string, in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
	return m.client.LabLaunch(m.r.t.Context(), protocol.LabLaunchRequest{
		Epoch: m.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 1}, LabLaunch: in,
	})
}

func codeOf(err error) string {
	var refused *protocol.Error
	if errors.As(err, &refused) {
		return refused.Detail.Code
	}
	return ""
}

// eventually waits for a condition the module's loop brings about.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	if !testwait.Until(5*time.Second, 5*time.Millisecond, cond) {
		t.Fatalf("timed out waiting for %s", what)
	}
}

// sweeps waits until the module's loop has finished n more passes over the projects, so that the n-1 passes between
// ran whole after the test changed something. A test that asserts that nothing happened waits on this, not on a
// sleep: under load a sleep can end before one pass ran, and the assertion then proves nothing.
func (r *rig) sweeps(n int64) {
	r.t.Helper()
	want := coordinators.Sweeps(r.coord) + n
	if !testwait.Until(30*time.Second, time.Millisecond, func() bool { return coordinators.Sweeps(r.coord) >= want }) {
		r.t.Fatalf("the module made %d of %d passes", n-(want-coordinators.Sweeps(r.coord)), n)
	}
}

// Every change of the registry moves every machine to a new revision, and the registry reaches desired state.
func TestRegistryChangesBumpEveryMachine(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	before := []int64{alpha.desiredRev(), beta.desiredRev()}

	p := r.project(map[string]any{"slug": "orion", "name": "Orion", "repositories": []map[string]any{{"repo_url": "git@github.com:example/orion.git"}}})
	if len(p.AllowedMachines) != 2 {
		t.Errorf("allowed machines = %v, want alpha and beta", p.AllowedMachines)
	}
	afterCreate := []int64{alpha.desiredRev(), beta.desiredRev()}
	if afterCreate[0] <= before[0] || afterCreate[1] <= before[1] {
		t.Fatalf("revisions %v after create, %v before: every machine must move", afterCreate, before)
	}

	if got := r.do(http.MethodPut, "/v1/projects/orion/repositories/orion/checkouts/beta", map[string]string{"path": "/srv/orion"}); got.status != http.StatusOK {
		t.Fatalf("set checkout = %d %s", got.status, got.body)
	}
	if alpha.desiredRev() <= afterCreate[0] || beta.desiredRev() <= afterCreate[1] {
		t.Fatal("a checkout path did not move every machine")
	}
	d, err := beta.client.Desired(t.Context(), beta.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Projects) != 1 || d.Projects[0].CheckoutPath != "/srv/orion" {
		t.Errorf("beta's registry = %+v, want orion at /srv/orion", d.Projects)
	}

	// The web UI clears the tracker with none, and names the coordinator machine by ID.
	got := r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"coordinator_machine_id": beta.id, "tracker_kind": "beads", "tracker_ref": "orion", "max_workers": 2})
	if got.status != http.StatusOK {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"tracker_kind": "none"})
	var patched struct {
		Project coordinators.ProjectView `json:"project"`
	}
	got.json(t, &patched)
	if patched.Project.TrackerRef != nil || patched.Project.CoordinatorMachine != "beta" || patched.Project.MaxWorkers != 2 {
		t.Errorf("patched project = %+v", patched.Project)
	}

	if got := r.do(http.MethodDelete, "/v1/projects/orion", nil); got.status != http.StatusOK {
		t.Fatalf("remove = %d %s", got.status, got.body)
	}
	if d, _ := beta.client.Desired(t.Context(), beta.epoch, 0); len(d.Projects) != 0 {
		t.Errorf("a removed project is still in the registry: %+v", d.Projects)
	}
}

// A project is made with its repositories inline, or with none and repositories added after; the owner lists them,
// edits one, moves the home, and removes one.
// A save of the Settings dialog that changes nothing writes nothing: 200 with the project, no project.updated and
// no new desired revision. A save that changes one field names only that field.
func TestProjectSaveThatChangesNothingWritesNothing(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	save := map[string]any{
		"name": "Orion", "tracker_kind": "beads", "tracker_ref": "orion", "memory_kind": "engram", "memory_ref": "orion",
		"brief_template": "", "merge_policy": "owner", "coordinator_provider": "claude", "coordinator_model": "",
		"coordinator_machine": "alpha", "coordinator_prompt": "", "worker_prompt": "Be brief.", "max_workers": 2,
		"launches_per_hour": 0, "allowed_machines": []string{"alpha"}, "autonomy": "manual",
	}
	p := r.project(map[string]any{"slug": "orion", "name": "Orion", "repositories": []map[string]any{{"repo_url": "git@github.com:example/orion.git"}}})
	if got := r.do(http.MethodPatch, "/v1/projects/"+p.ID, save); got.status != http.StatusOK {
		t.Fatalf("first save = %d %s", got.status, got.body)
	}
	events := func() int {
		t.Helper()
		evs, err := r.st.EventsOfType(t.Context(), "project.updated", 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	before, rev := events(), alpha.desiredRev()

	got := r.do(http.MethodPatch, "/v1/projects/"+p.ID, save)
	if got.status != http.StatusOK {
		t.Fatalf("unchanged save = %d %s", got.status, got.body)
	}
	var saved struct {
		Project coordinators.ProjectView `json:"project"`
	}
	got.json(t, &saved)
	if saved.Project.ID != p.ID || saved.Project.WorkerPrompt != "Be brief." || saved.Project.MaxWorkers != 2 {
		t.Errorf("unchanged save answered %+v", saved.Project)
	}
	if n := events(); n != before {
		t.Errorf("project.updated events = %d after a save that changed nothing, want %d", n, before)
	}
	if alpha.desiredRev() != rev {
		t.Errorf("a save that changed nothing moved the desired revision from %d to %d", rev, alpha.desiredRev())
	}

	save["max_workers"] = 3
	if got := r.do(http.MethodPatch, "/v1/projects/"+p.ID, save); got.status != http.StatusOK {
		t.Fatalf("changed save = %d %s", got.status, got.body)
	}
	evs, err := r.st.EventsOfType(t.Context(), "project.updated", 0, 100)
	if err != nil || len(evs) != before+1 {
		t.Fatalf("project.updated = %d events, %v; want %d", len(evs), err, before+1)
	}
	found := false
	for _, ev := range evs {
		var data map[string]any
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data["max_workers"] == float64(3) {
			found = true
			if len(data) != 1 {
				t.Errorf("project.updated names %v, want only max_workers", data)
			}
		}
	}
	if !found {
		t.Error("no project.updated names max_workers 3")
	}
}

func TestProjectRepositoriesThroughTheOwnerAPI(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	bare := r.project(map[string]any{"slug": "empty", "name": "Empty"})
	if len(bare.Repositories) != 0 || bare.HomeRepositoryID != nil {
		t.Fatalf("a project made with no repository = %+v", bare)
	}
	if got := r.do(http.MethodPost, coordinators.PathProjects, map[string]any{"slug": "old", "name": "Old", "repo_url": "git@github.com:a/b.git"}); got.status != http.StatusBadRequest {
		t.Errorf("a top-level repo_url = %d %s, want 400", got.status, got.body)
	}

	p := r.project(map[string]any{"slug": "widget", "name": "Widget", "repositories": []map[string]any{
		{"repo_url": "git@github.com:example/widget-workspace.git"},
		{"repo_url": "git@github.com:example/widget.git", "default_branch": "develop"},
	}})
	if len(p.Repositories) != 2 || p.HomeRepository != "widget-workspace" || !p.Repositories[1].Home ||
		p.Repositories[0].Slug != "widget" || p.Repositories[0].DefaultBranch != "develop" {
		t.Fatalf("project = %+v", p)
	}
	got := r.do(http.MethodPost, "/v1/projects/widget/repositories", map[string]any{"slug": "packs", "name": "Packs", "repo_url": "https://github.com/example/widget-packs"})
	if got.status != http.StatusCreated {
		t.Fatalf("add = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, "/v1/projects/widget/repositories", map[string]any{"slug": "packs", "repo_url": "https://github.com/x/y"}); got.status != http.StatusBadRequest {
		t.Errorf("a second packs = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/widget/repositories/packs", map[string]any{"name": "Language packs", "home": true}); got.status != http.StatusOK {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	var list struct {
		Repositories []coordinators.RepositoryView `json:"repositories"`
	}
	r.do(http.MethodGet, "/v1/projects/widget/repositories", nil).json(t, &list)
	if len(list.Repositories) != 3 || list.Repositories[0].Name != "Language packs" || !list.Repositories[0].Home || list.Repositories[2].Home {
		t.Fatalf("repositories = %+v", list.Repositories)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/widget", map[string]any{"home_repository": "widget"}); got.status != http.StatusOK {
		t.Fatalf("home by the project = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodDelete, "/v1/projects/widget/repositories/widget", nil); got.status != http.StatusOK {
		t.Fatalf("remove = %d %s", got.status, got.body)
	}
	var after struct {
		Project coordinators.ProjectView `json:"project"`
	}
	r.do(http.MethodGet, "/v1/projects/widget", nil).json(t, &after)
	if len(after.Project.Repositories) != 2 || after.Project.HomeRepository == "" || after.Project.HomeRepository == "widget" {
		t.Errorf("after removing the home = %+v", after.Project)
	}
}

// An autonomous project's coordinator launches workers within its limits, and is refused with the reason past them.
func TestAutonomousLaunchesAndLimits(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous", "max_workers": 1})
	coord := r.coordinator(alpha, p.ID)

	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", BeadsIssue: "lyra-1", Branch: "lyra-1-fix", Prompt: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Status != protocol.LabLaunched || !reply.Created || reply.Machine != "beta" || reply.Project != "lyra" {
		t.Fatalf("launch = %+v", reply)
	}
	worker, err := r.st.GetSession(t.Context(), reply.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if worker.Role != store.RoleWorker || deref(worker.CoordinatorLaneID) != coord.LaneID || deref(worker.Branch) != "lyra-1-fix" {
		t.Errorf("worker = role %s coordinator %v branch %v", worker.Role, worker.CoordinatorLaneID, worker.Branch)
	}
	d, err := beta.client.Desired(t.Context(), beta.epoch, 0)
	if err != nil || len(d.Launches) != 1 || d.Launches[0].Worktree == nil {
		t.Fatalf("beta's launches = %+v, %v", d.Launches, err)
	}

	// The project's limit of one worker refuses the next launch, and says so.
	_, err = alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "more"})
	if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "limit is 1") {
		t.Fatalf("second launch = %v, want limit_reached for max_workers", err)
	}

	// A worker is no coordinator, and cannot launch.
	if _, err := beta.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{
		Epoch: beta.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: worker.LaneID}, LabLaunch: protocol.LabLaunch{Machine: "alpha", Provider: "codex"},
	}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("a worker's launch = %v, want forbidden", err)
	}

	// The coordinator stops its worker by its handle; a pending launch ends at once. An unknown handle is not_found.
	if _, err := alpha.client.LabStop(t.Context(), protocol.LabStopRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}, LabStop: protocol.LabStop{LaneID: "nobody"},
	}); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("stop of an unknown handle = %v, want not_found", err)
	}
	workerRow, err := r.st.GetSession(t.Context(), worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := alpha.client.LabStop(t.Context(), protocol.LabStopRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}, LabStop: protocol.LabStop{LaneID: "handle:" + workerRow.Handle},
	})
	if err != nil || stopped.State != store.StateEnded || stopped.LaneID != worker.LaneID {
		t.Fatalf("stop = %+v, %v", stopped, err)
	}

	// A launch may name another repository of the project: its checkout and its worktree are that repository's.
	if got := r.do(http.MethodPost, "/v1/projects/lyra/repositories", map[string]any{"repo_url": "git@github.com:example/lyra-website.git", "default_branch": "trunk"}); got.status != http.StatusCreated {
		t.Fatalf("add repository = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPut, "/v1/projects/lyra/repositories/lyra-website/checkouts/beta", map[string]string{"path": "/srv/lyra/site"}); got.status != http.StatusOK {
		t.Fatalf("set checkout = %d %s", got.status, got.body)
	}
	site, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Repository: "lyra-website", BeadsIssue: "lyra-2", Prompt: "the site"})
	if err != nil || site.Status != protocol.LabLaunched {
		t.Fatalf("launch in lyra-website = %+v, %v", site, err)
	}
	d, err = beta.client.Desired(t.Context(), beta.epoch, 0)
	if err != nil || len(d.Launches) != 1 {
		t.Fatalf("beta's launches = %+v, %v", d.Launches, err)
	}
	item := d.Launches[0]
	if item.Project.Repository != "lyra-website" || item.Project.CheckoutPath != "/srv/lyra/site" || item.Project.DefaultBranch != "trunk" ||
		item.Worktree.BaseRef != "origin/trunk" || !strings.Contains(item.Worktree.Path, "/development/.worktrees/lyra/lyra-website/"+site.LaneID) {
		t.Errorf("launch item = %+v, worktree %+v", item.Project, item.Worktree)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Repository: "nope", Prompt: "x"}); codeOf(err) != protocol.CodeNotFound {
		t.Errorf("a launch in an unknown repository = %v, want not_found", err)
	}
	if _, err := alpha.client.LabStop(t.Context(), protocol.LabStopRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}, LabStop: protocol.LabStop{LaneID: site.LaneID},
	}); err != nil {
		t.Fatal(err)
	}

	// atc_hosts and atc_project.
	hosts, err := alpha.client.Hosts(t.Context(), alpha.epoch)
	if err != nil || len(hosts.Hosts) != 2 || len(hosts.Hosts[0].Blocked) != 0 {
		t.Fatalf("hosts = %+v, %v", hosts, err)
	}
	settings, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}})
	if err != nil || settings.Slug != "lyra" || settings.Limits.MaxWorkers != 1 || settings.LaunchesLastHour != 2 ||
		len(settings.Repositories) != 2 || !settings.Repositories[0].Home || settings.Repositories[0].Slug != "lyra" {
		t.Fatalf("project = %+v, %v", settings, err)
	}
}

// atc_hosts names a machine's subscription by its account's email, unmasked, unless the owner named it.
func TestHostsNameTheSubscriptionByItsEmail(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	r.machine("beta")
	if err := r.st.DetectSubscription(t.Context(), alpha.id, protocol.ProviderClaude, strings.Repeat("ab", 32), "max", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	subscriptionOf := func(machine string) string {
		t.Helper()
		hosts, err := alpha.client.Hosts(t.Context(), alpha.epoch)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hosts.Hosts {
			if h.Name != machine {
				continue
			}
			for _, cli := range h.Providers {
				if cli.Provider == protocol.ProviderClaude {
					return cli.SubscriptionName
				}
			}
		}
		t.Fatalf("no claude provider on %s in %+v", machine, hosts.Hosts)
		return ""
	}
	if got := subscriptionOf("alpha"); got != "alice@example.com" {
		t.Errorf("alpha's subscription = %q", got)
	}
	if got := subscriptionOf("beta"); got != "Unattributed" {
		t.Errorf("beta's subscription = %q", got)
	}
	subs, err := r.st.ListSubscriptions(t.Context())
	if err != nil || len(subs) != 1 {
		t.Fatalf("subscriptions = %+v, %v", subs, err)
	}
	if err := r.st.RenameSubscription(t.Context(), subs[0].ID, "Personal"); err != nil {
		t.Fatal(err)
	}
	if got := subscriptionOf("alpha"); got != "Personal" {
		t.Errorf("alpha's subscription after a rename = %q", got)
	}
}

// A machine that signs in to an account other machines already report for shows the account's windows in atc_hosts
// before it reports any of its own.
func TestHostsShowTheAccountsWindowsOnAMachineThatJoinsIt(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	beta := r.machine("beta")
	key := strings.Repeat("ab", 32)
	for _, m := range []string{alpha.id, beta.id} {
		if err := r.st.DetectSubscription(t.Context(), m, protocol.ProviderClaude, key, "max", ""); err != nil {
			t.Fatal(err)
		}
	}
	sub, err := r.st.ResolveSubscription(t.Context(), alpha.id, protocol.ProviderClaude, key, "max")
	if err != nil || sub == nil {
		t.Fatal("missing subscription", err)
	}
	reset := r.clock.Now().Add(72 * time.Hour).UnixMilli()
	if _, err := r.st.RecordProviderWindow(t.Context(), store.ProviderWindow{
		MachineID: alpha.id, SubscriptionID: sub, Provider: protocol.ProviderClaude, WindowName: "weekly", UsedPct: 61,
		ObservedAt: r.clock.Now().UnixMilli(), ResetsAt: &reset, Source: store.SourceStatusline,
	}); err != nil {
		t.Fatal(err)
	}
	hosts, err := alpha.client.Hosts(t.Context(), alpha.epoch)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, h := range hosts.Hosts {
		for _, cli := range h.Providers {
			if cli.Provider != protocol.ProviderClaude {
				continue
			}
			seen++
			if cli.SubscriptionID != *sub || len(cli.Windows) != 1 || cli.Windows[0].Window != "weekly" ||
				cli.Windows[0].UsedPct == nil || *cli.Windows[0].UsedPct != 61 {
				t.Errorf("%s: claude = %+v, want the account's weekly 61%%", h.Name, cli)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("claude on %d machines in %+v", seen, hosts.Hosts)
	}
}

// atc_project lists each repository's checkout paths, by machine, as the owner's API does; a repository with none
// lists an empty array, never null.
func TestTheProjectViewListsTheCheckouts(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "git@github.com:example/lyra.git"}, {"repo_url": "git@github.com:example/lyra-website.git"}}})
	if got := r.do(http.MethodPut, "/v1/projects/lyra/repositories/lyra-website/checkouts/beta", map[string]string{"path": "/srv/lyra/site"}); got.status != http.StatusOK {
		t.Fatalf("set checkout = %d %s", got.status, got.body)
	}
	settings, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, Project: "lyra"})
	if err != nil || len(settings.Repositories) != 2 {
		t.Fatalf("project = %+v, %v", settings, err)
	}
	bySlug := map[string]protocol.ProjectRepository{}
	for _, repo := range settings.Repositories {
		bySlug[repo.Slug] = repo
	}
	if got := bySlug["lyra-website"].Checkouts; len(got) != 1 || got[0] != (protocol.ProjectCheckout{Machine: "beta", Path: "/srv/lyra/site"}) {
		t.Errorf("lyra-website's checkouts = %+v", got)
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if bySlug["lyra"].Checkouts == nil || !strings.Contains(string(raw), `"checkouts":[]`) || strings.Contains(string(raw), `"checkouts":null`) {
		t.Errorf("a repository with no checkout: %s", raw)
	}
}

// A supervised project's launch waits for the owner, who approves it from the inbox; the coordinator is told.
func TestSupervisedLaunchWaitsForApproval(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "vega", "name": "Vega", "repositories": []map[string]any{{"repo_url": "https://github.com/example/vega"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)

	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", BeadsIssue: "g-7", Prompt: "review it"})
	if err != nil || reply.Status != protocol.LabAwaitingApproval || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	inbox, err := r.st.GetMessage(t.Context(), reply.ApprovalID)
	if err != nil || inbox.ToLaneID != nil || inbox.Kind != store.MsgInstruction || !strings.Contains(inbox.Body, "g-7") {
		t.Fatalf("inbox message = %+v, %v", inbox, err)
	}

	var listed struct {
		Approvals []coordinators.ApprovalView `json:"approvals"`
	}
	r.do(http.MethodGet, "/v1/approvals?state=pending", nil).json(t, &listed)
	if len(listed.Approvals) != 1 || listed.Approvals[0].ID != reply.ApprovalID {
		t.Fatalf("pending approvals = %+v", listed.Approvals)
	}

	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]string{"note": "go"})
	if got.status != http.StatusOK {
		t.Fatalf("approve = %d %s", got.status, got.body)
	}
	// The decided approval is read back newest first and by the time it settled, and bad parameters are refused.
	r.do(http.MethodGet, "/v1/approvals?state=all&order=desc&closed_since=1&limit=5", nil).json(t, &listed)
	if len(listed.Approvals) != 1 || listed.Approvals[0].ID != reply.ApprovalID || listed.Approvals[0].State != store.ApprovalApproved {
		t.Fatalf("decided approvals = %+v", listed.Approvals)
	}
	r.do(http.MethodGet, "/v1/approvals?closed_since=9999999999999", nil).json(t, &listed)
	if len(listed.Approvals) != 0 {
		t.Fatalf("approvals settled in the future = %+v", listed.Approvals)
	}
	for _, bad := range []string{"order=sideways", "closed_since=soon", "closed_since=0"} {
		if got := r.do(http.MethodGet, "/v1/approvals?"+bad, nil); got.status != http.StatusBadRequest {
			t.Errorf("GET /v1/approvals?%s = %d, want 400", bad, got.status)
		}
	}
	var decided struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &decided)
	worker, err := r.st.GetSession(t.Context(), decided.LaneID)
	if err != nil || deref(worker.ApprovalID) != reply.ApprovalID || deref(worker.LaunchID) != reply.LaunchID {
		t.Fatalf("approved worker = %+v, %v", worker, err)
	}
	if inbox, _ = r.st.GetMessage(t.Context(), reply.ApprovalID); inbox.State != store.MsgReplied {
		t.Errorf("the inbox message is %s, want replied", inbox.State)
	}
	told := func() int {
		toCoordinator, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, msg := range toCoordinator {
			if strings.Contains(msg.Body, "(approval "+reply.ApprovalID+"): approved") {
				count++
			}
		}
		return count
	}
	eventually(t, "the coordinator's approval notice", func() bool { return told() == 1 })
	r.sweeps(2)
	if count := told(); count != 1 {
		t.Fatalf("the coordinator was told %d times", count)
	}

	// A repeat of the request answers the launch the approval made.
	again, err := alpha.launch(coord.LaneID, protocol.LabLaunch{LaunchID: reply.LaunchID, Machine: "beta", Provider: "codex", BeadsIssue: "g-7", Prompt: "review it"})
	if err != nil || again.LaneID != decided.LaneID || again.Created {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
}

// The kill switches refuse launches at once and end what a coordinator asked for that has not started.
func TestKillSwitches(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "draco", "name": "Draco", "repositories": []map[string]any{{"repo_url": "https://github.com/example/draco"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "one"})
	if err != nil {
		t.Fatal(err)
	}

	if got := r.do(http.MethodPost, "/v1/projects/draco/pause", map[string]any{}); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	if s, _ := r.st.GetSession(t.Context(), reply.LaneID); s.State != store.StateEnded {
		t.Errorf("the pending launch is %s after the pause, want ended", s.State)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "two"}); codeOf(err) != protocol.CodePaused {
		t.Fatalf("launch while paused = %v, want paused", err)
	}
	if got := r.do(http.MethodPost, "/v1/projects/draco/resume", map[string]any{}); got.status != http.StatusOK {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}

	if got := r.do(http.MethodPost, "/v1/hands-off", map[string]bool{"on": true}); got.status != http.StatusOK {
		t.Fatalf("hands-off = %d %s", got.status, got.body)
	}
	var state struct {
		On bool `json:"on"`
	}
	r.do(http.MethodGet, "/v1/hands-off", nil).json(t, &state)
	if !state.On {
		t.Error("hands-off reads off after it was turned on")
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "three"}); codeOf(err) != protocol.CodePaused {
		t.Fatalf("launch during hands-off = %v, want paused", err)
	}

	// The owner flips a switch through atc as well, only toward stopping (decision A13); a session cannot at all.
	on, off := true, false
	if _, err := alpha.client.LabSwitch(t.Context(), protocol.LabSwitchRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}, LabSwitch: protocol.LabSwitch{Switch: protocol.SwitchHandsOff, On: &on},
	}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("a session's switch = %v, want forbidden", err)
	}
	const towardStopping = "resuming a project and turning hands-off off are done in the console's page, not through atc: " +
		"an agent can pass for the owner here, and a kill switch it could undo protects nothing"
	for _, sw := range []protocol.LabSwitch{{Switch: protocol.SwitchHandsOff, On: &off}, {Switch: protocol.SwitchResume, Project: "draco"}} {
		_, err := alpha.client.LabSwitch(t.Context(), protocol.LabSwitchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, LabSwitch: sw})
		var refused *protocol.Error
		if !errors.As(err, &refused) || refused.Detail.Code != protocol.CodeForbidden || refused.Detail.Message != towardStopping {
			t.Errorf("owner's %s through atc = %v, want 403 forbidden that says to use the console's page", sw.Switch, err)
		}
	}
	r.do(http.MethodGet, "/v1/hands-off", nil).json(t, &state)
	if !state.On {
		t.Error("hands-off off through atc turned it off")
	}
	switches, err := alpha.client.LabSwitch(t.Context(), protocol.LabSwitchRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, LabSwitch: protocol.LabSwitch{Switch: protocol.SwitchPause, Project: "draco"},
	})
	if err != nil || len(switches.Projects) != 1 || !switches.Projects[0].Paused || !switches.HandsOff {
		t.Fatalf("owner's pause through atc = %+v, %v", switches, err)
	}
	if _, err := alpha.client.LabSwitch(t.Context(), protocol.LabSwitchRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, LabSwitch: protocol.LabSwitch{Switch: protocol.SwitchHandsOff, On: &on},
	}); err != nil {
		t.Fatalf("owner's hands-off on through atc = %v", err)
	}
	// The console's page still flips both ways.
	if got := r.do(http.MethodPost, "/v1/hands-off", map[string]bool{"on": false}); got.status != http.StatusOK {
		t.Fatalf("hands-off off in the page = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, "/v1/projects/draco/resume", map[string]any{}); got.status != http.StatusOK {
		t.Fatalf("resume in the page = %d %s", got.status, got.body)
	}
	events, err := r.st.EventsOfType(t.Context(), "console.hands_off_changed", 0, 10)
	if err != nil || len(events) < 2 || events[0].ActorKind != store.ActorOwner {
		t.Errorf("hands-off events = %+v, %v", events, err)
	}
}

// The console starts no coordinator by itself: a project that names a provider for one, saved or edited, gets none
// until the owner starts it. The one the owner started is restarted when it ends, and the console gives up after
// three restarts in an hour.
func TestCoordinatorLaunchAndRestart(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eps", "name": "Epsilon", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eps"}}, "autonomy": "supervised",
		"coordinator_provider": "claude", "coordinator_brief": "Ship the parser.",
	})
	if got := r.do(http.MethodPatch, "/v1/projects/eps", map[string]any{"coordinator_provider": "claude", "autonomy": "autonomous"}); got.status != http.StatusOK {
		t.Fatalf("settings = %d %s", got.status, got.body)
	}
	r.sweeps(6)
	if got, _ := r.st.GetProject(t.Context(), p.ID); got.CoordinatorLaneID != nil {
		t.Fatalf("the console started a coordinator by itself: lane %s", *got.CoordinatorLaneID)
	}
	if sessions, _ := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID}); len(sessions) != 0 {
		t.Fatalf("sessions = %+v", sessions)
	}

	started := r.do(http.MethodPost, "/v1/projects/eps/coordinator", map[string]any{})
	if started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	got, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil || got.CoordinatorLaneID == nil || got.CoordinatorAdopted {
		t.Fatalf("project = %+v, %v", got, err)
	}
	lane := *got.CoordinatorLaneID
	s, err := r.st.GetSession(t.Context(), lane)
	if err != nil || s.Role != store.RoleCoordinator {
		t.Fatalf("coordinator = %+v, %v", s, err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil || item.Mode != protocol.ModeCheckout ||
		!strings.Contains(item.Prompt, "Ship the parser.") || !strings.Contains(item.Prompt, "coordinator:eps") {
		t.Fatalf("launch item = %+v, %v", item, err)
	}

	for generation := 2; generation <= 1+coordinators.MaxRestartsPerHour; generation++ {
		if _, _, err := r.st.EndSession(t.Context(), lane, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the coordinator to be restarted", func() bool {
			s, err := r.st.GetSession(t.Context(), lane)
			return err == nil && s.Generation == generation && s.State == store.StatePending
		})
		// Each restart sends again the opening prompt the coordinator was started with.
		s, _ := r.st.GetSession(t.Context(), lane)
		var again protocol.LaunchItem
		if err := json.Unmarshal(s.LaunchSpec, &again); err != nil || again.Prompt != item.Prompt {
			t.Fatalf("generation %d's prompt differs from the first's: %v", generation, err)
		}
	}
	if _, _, err := r.st.EndSession(t.Context(), lane, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the owner to be told", func() bool {
		inbox, err := r.st.ListInbox(t.Context(), 10)
		return err == nil && len(inbox) > 0 && strings.Contains(inbox[0].Body, "stopped restarting")
	})
	if s, _ := r.st.GetSession(t.Context(), lane); s.State != store.StateEnded {
		t.Errorf("the coordinator was restarted a fourth time: %s", s.State)
	}

	// The owner restarts it anyway, and chooses to send it nothing.
	if again := r.do(http.MethodPost, "/v1/projects/eps/coordinator", map[string]any{"prompt": ""}); again.status != http.StatusCreated {
		t.Fatalf("owner's restart = %d %s", again.status, again.body)
	}
	s, _ = r.st.GetSession(t.Context(), lane)
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil || item.Prompt != "" {
		t.Fatalf("the restart sent %q, %v", item.Prompt, err)
	}
}

// failLaunch reports that the current generation of a lane failed to launch, as atcd's session.launch_failed does.
func (r *rig) failLaunch(m *machine, lane, code, detail string) {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	at := r.clock.Now().UnixMilli()
	if _, err := r.st.AppendEvent(r.t.Context(), store.NewEvent{
		Type: string(protocol.EventSessionLaunchFailed), Actor: store.MachineActor(m.id), Subject: store.Subject{Kind: store.SubjectSession, ID: lane},
		Data: map[string]any{"launch_id": *s.LaunchID, "code": code, "detail": detail}, OccurredAt: &at,
	}); err != nil {
		r.t.Fatal(err)
	}
	if _, _, err := r.st.FailLaunch(r.t.Context(), *s.LaunchID, code, at); err != nil {
		r.t.Fatal(err)
	}
}

// launchFailure is the coordinator_launch_failure of a project, as GET /v1/projects/{project} and GET /v1/projects
// answer it, which must agree.
func (r *rig) launchFailure(slug string) json.RawMessage {
	r.t.Helper()
	var one struct {
		Project map[string]json.RawMessage `json:"project"`
	}
	r.do(http.MethodGet, "/v1/projects/"+slug, nil).json(r.t, &one)
	var all struct {
		Projects []map[string]json.RawMessage `json:"projects"`
	}
	r.do(http.MethodGet, coordinators.PathProjects, nil).json(r.t, &all)
	got, ok := one.Project["coordinator_launch_failure"]
	if !ok {
		r.t.Fatalf("the project has no coordinator_launch_failure: %v", one.Project)
	}
	for _, p := range all.Projects {
		if string(p["slug"]) == `"`+slug+`"` && string(p["coordinator_launch_failure"]) != string(got) {
			r.t.Fatalf("the list says %s, the project %s", p["coordinator_launch_failure"], got)
		}
	}
	return got
}

// noticesWith counts the owner's inbox messages that hold a text.
// noticeAbout is the session the owner's notice that holds the text is about, "" for none (messaging.md, "Replies to
// notices of the console").
func (r *rig) noticeAbout(text string) string {
	r.t.Helper()
	inbox, err := r.st.ListInbox(r.t.Context(), 100)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, msg := range inbox {
		if strings.Contains(msg.Body, text) {
			return deref(msg.AboutLaneID)
		}
	}
	r.t.Fatalf("no notice of the owner holds %q", text)
	return ""
}

func (r *rig) noticesWith(text string) int {
	r.t.Helper()
	inbox, err := r.st.ListInbox(r.t.Context(), 100)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, msg := range inbox {
		if strings.Contains(msg.Body, text) {
			n++
		}
	}
	return n
}

// A coordinator whose launch failed for a cause a restart cannot fix is not restarted: the owner is told once, with
// the cause, and the project shows it. One that failed for a passing cause is restarted, and when it ends too often
// the notice names its last launch failure.
func TestCoordinatorLaunchFailures(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	if got := r.launchFailure("eta"); string(got) != "null" {
		t.Fatalf("a project without a coordinator has the launch failure %s", got)
	}
	if started := r.do(http.MethodPost, "/v1/projects/eta/coordinator", map[string]any{}); started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	project, _ := r.st.GetProject(t.Context(), p.ID)
	lane := *project.CoordinatorLaneID

	r.failLaunch(alpha, lane, protocol.LaunchNotLoggedIn, "claude is not signed in")
	eventually(t, "the owner to be told why", func() bool { return r.noticesWith("claude is not signed in") == 1 })
	r.sweeps(6)
	if s, _ := r.st.GetSession(t.Context(), lane); s.Generation != 1 || s.State != store.StateEnded {
		t.Fatalf("the coordinator was restarted: generation %d, %s", s.Generation, s.State)
	}
	if n := r.noticesWith("failed to launch (launch failure not_logged_in: claude is not signed in)"); n != 1 {
		t.Fatalf("the owner was told %d times", n)
	}
	if reads := coordinators.LaunchFailureReads(r.coord); reads != 1 {
		t.Fatalf("the loop read the launch failure of one generation %d times", reads)
	}
	var failure coordinators.LaunchFailureView
	if err := json.Unmarshal(r.launchFailure("eta"), &failure); err != nil || failure != (coordinators.LaunchFailureView{
		Code: protocol.LaunchNotLoggedIn, Detail: "claude is not signed in", At: r.clock.Now().UnixMilli(), MachineID: alpha.id, Machine: "alpha",
	}) {
		t.Fatalf("coordinator_launch_failure = %+v, %v", failure, err)
	}

	// The owner restarts it at once; the new generation has no launch failure.
	if again := r.do(http.MethodPost, "/v1/projects/eta/coordinator", map[string]any{}); again.status != http.StatusCreated {
		t.Fatalf("owner's restart = %d %s", again.status, again.body)
	}
	if got := r.launchFailure("eta"); string(got) != "null" {
		t.Fatalf("a pending coordinator has the launch failure %s", got)
	}

	// A passing cause is restarted, until the coordinator ended too often.
	for generation := 3; generation <= 1+coordinators.MaxRestartsPerHour; generation++ {
		r.failLaunch(alpha, lane, protocol.LaunchExitedAtStart, "the pane died")
		eventually(t, "the coordinator to be restarted", func() bool {
			s, err := r.st.GetSession(t.Context(), lane)
			return err == nil && s.Generation == generation && s.State == store.StatePending
		})
	}
	r.failLaunch(alpha, lane, protocol.LaunchExitedAtStart, "the pane died")
	eventually(t, "the owner to be told", func() bool {
		return r.noticesWith("stopped restarting") == 1 && r.noticesWith("launch failure exited_at_start: the pane died") == 1
	})
	if s, _ := r.st.GetSession(t.Context(), lane); s.State != store.StateEnded {
		t.Errorf("the coordinator was restarted again: %s", s.State)
	}
}

// The owner starts a coordinator with an opening prompt of their own, which is sent as given.
func TestCoordinatorStartsWithTheOwnersPrompt(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	p := r.project(map[string]any{
		"slug": "zet", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zet"}}, "autonomy": "autonomous",
		"coordinator_provider": "claude",
	})
	var preview struct {
		Brief string `json:"brief"`
	}
	r.do(http.MethodGet, "/v1/projects/zet/brief", nil).json(t, &preview)
	if strings.Contains(preview.Brief, "bd ready") || strings.Contains(preview.Brief, "Beads issue") || strings.Contains(preview.Brief, "\n\n- Engram") {
		t.Errorf("a project with no Beads database is briefed on Beads: %q", preview.Brief)
	}
	own := "You coordinate Zeta. Read PLAN.md and ask me before launching anything."
	if got := r.do(http.MethodPost, "/v1/projects/zet/coordinator", map[string]any{"prompt": own, "directory": "/home/user/development/zeta-workspace"}); got.status != http.StatusCreated {
		t.Fatalf("start = %d %s", got.status, got.body)
	}
	got, _ := r.st.GetProject(t.Context(), p.ID)
	s, _ := r.st.GetSession(t.Context(), deref(got.CoordinatorLaneID))
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil || item.Prompt != own || item.Mode != protocol.ModeDirectory ||
		item.Directory != "/home/user/development/zeta-workspace" {
		t.Fatalf("the opening prompt = %q, %v", item.Prompt, err)
	}

	// The owner saves prompts in the settings: they are kept as written, and a restart sends the coordinator prompt.
	saved := "  Coordinate Zeta from TODO.md.  "
	patched := r.do(http.MethodPatch, "/v1/projects/zet", map[string]any{"coordinator_prompt": saved, "worker_prompt": "Run make test before you report."})
	var view struct {
		Project coordinators.ProjectView `json:"project"`
	}
	patched.json(t, &view)
	if patched.status != http.StatusOK || view.Project.CoordinatorPrompt != "Coordinate Zeta from TODO.md." || view.Project.WorkerPrompt != "Run make test before you report." {
		t.Fatalf("patch = %d %s", patched.status, patched.body)
	}
	var briefed struct {
		Prompt string `json:"prompt"`
		Custom bool   `json:"custom"`
	}
	r.do(http.MethodGet, "/v1/projects/zet/brief", nil).json(t, &briefed)
	if !briefed.Custom || briefed.Prompt != "Coordinate Zeta from TODO.md." {
		t.Errorf("brief = %+v", briefed)
	}
	if _, _, err := r.st.EndSession(t.Context(), s.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the coordinator to be restarted with the saved prompt", func() bool {
		s, err := r.st.GetSession(t.Context(), s.LaneID)
		var next protocol.LaunchItem
		return err == nil && s.Generation == 2 && json.Unmarshal(s.LaunchSpec, &next) == nil && next.Prompt == "Coordinate Zeta from TODO.md." &&
			next.Directory == "/home/user/development/zeta-workspace"
	})
	// null clears a prompt.
	if cleared := r.do(http.MethodPatch, "/v1/projects/zet", map[string]any{"coordinator_prompt": nil}); cleared.status != http.StatusOK {
		t.Fatalf("clear = %d %s", cleared.status, cleared.body)
	}
	if got, _ := r.st.GetProject(t.Context(), p.ID); got.CoordinatorPrompt != "" || got.WorkerPrompt == "" || got.CoordinatorMachineID != p.CoordinatorMachineID {
		t.Errorf("after clearing: %q %q", got.CoordinatorPrompt, got.WorkerPrompt)
	}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// The owner sets how many workers a project's coordinators may launch in an hour; 0 lifts the limit.
func TestTheLaunchRateIsTheProjects(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "rho", "name": "Rho", "repositories": []map[string]any{{"repo_url": "https://github.com/example/rho"}},
		"autonomy": "autonomous", "max_workers": 6})
	if got, _ := r.st.GetProject(t.Context(), p.ID); got.LaunchesPerHour != coordinators.DefaultLaunchesPerHour {
		t.Fatalf("a new project's rate = %d", got.LaunchesPerHour)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/rho", map[string]any{"launches_per_hour": 1}); got.status != http.StatusOK {
		t.Fatalf("set the rate = %d %s", got.status, got.body)
	}
	coord := r.coordinator(alpha, p.ID)
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "two"}); codeOf(err) != protocol.CodeLimitReached ||
		!strings.Contains(err.Error(), "in the last hour, its limit is 1") {
		t.Fatalf("second launch = %v, want the hourly limit", err)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/rho", map[string]any{"launches_per_hour": 0}); got.status != http.StatusOK {
		t.Fatalf("lift the rate = %d %s", got.status, got.body)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "two"}); err != nil {
		t.Fatalf("a launch with no hourly limit = %v", err)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/rho", map[string]any{"launches_per_hour": -1}); got.status != http.StatusBadRequest {
		t.Errorf("a negative rate = %d", got.status)
	}
}

func TestProjectGoalValidation(t *testing.T) {
	r := newRig(t)
	p := r.project(map[string]any{"slug": "goal", "name": "Goal", "coordinator_brief": "Ship reliable handoffs."})
	path := "/v1/projects/" + p.ID
	for _, tc := range []struct{ name, goal string }{
		{"too_many_bytes", strings.Repeat("é", coordinators.MaxProjectPromptBytes/2+1)},
		{"null_character", "Ship\x00reliable handoffs."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, method := range []string{http.MethodPost, http.MethodPatch} {
				target := path
				body := map[string]any{"coordinator_brief": tc.goal}
				if method == http.MethodPost {
					target = "/v1/projects"
					body["slug"], body["name"] = "invalid-goal", "Invalid goal"
				}
				got := r.do(method, target, body)
				// The body decoder refuses a null character and names no field (X126); the size is the field's own check.
				want := "coordinator_brief"
				if tc.name == "null_character" {
					want = "null character"
				}
				if got.status != http.StatusBadRequest || !bytes.Contains(got.body, []byte(want)) {
					t.Fatalf("%s goal validation = %d %s", method, got.status, got.body)
				}
			}
		})
	}
	saved, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil || saved.CoordinatorBrief != "Ship reliable handoffs." {
		t.Fatalf("invalid goal changed the project: %v", err)
	}
	limit := strings.Repeat("é", coordinators.MaxProjectPromptBytes/2)
	if got := r.do(http.MethodPost, "/v1/projects", map[string]any{"slug": "valid-goal", "name": "Valid goal", "coordinator_brief": limit}); got.status != http.StatusCreated {
		t.Fatalf("create goal at byte limit = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPatch, path, map[string]any{"coordinator_brief": limit}); got.status != http.StatusOK {
		t.Fatalf("patch goal at byte limit = %d %s", got.status, got.body)
	}
}

func TestProjectBriefTemplateRoutes(t *testing.T) {
	r := newRig(t)
	p := r.project(map[string]any{"slug": "tools", "name": "Tools", "tracker_kind": "beads", "tracker_ref": " tasks ", "memory_kind": "engram", "brief_template": " {{.Slug}} {{.Memory.Ref}} {{template \"tracker.project\" .}} ", "coordinator_prompt": "own"})
	path := "/v1/projects/" + p.ID
	if deref(p.TrackerRef) != "tasks" || deref(p.MemoryRef) != "tools" {
		t.Fatal("tool references")
	}
	for _, body := range []map[string]any{{"beads_database": nil}, {"engram_project": "old"}, {"brief_template": "{{.Missing}}", "tracker_kind": "none"}, {"brief_template": "{{if}}"}, {"brief_template": strings.Repeat("x", 65537)}} {
		if got := r.do(http.MethodPatch, path, body); got.status != http.StatusBadRequest {
			t.Errorf("invalid patch returned %d", got.status)
		}
	}
	var out struct {
		Brief, Prompt, Template string
		Custom                  bool
		TemplateCustom          bool `json:"template_custom"`
	}
	r.do(http.MethodGet, path+"/brief", nil).json(t, &out)
	if out.Brief != "tools tools - Beads database: tasks" || out.Prompt != "own" || !out.Custom || !out.TemplateCustom {
		t.Errorf("preview = %+v", out)
	}
	r.do(http.MethodGet, path+"/brief?template=1", nil).json(t, &out)
	if !strings.Contains(out.Template, "tracker.find") {
		t.Error("missing core template")
	}
}

// The owner gives a project a colour, in either case, and clears it with null or an empty string. Only a change writes
// project.updated, and none moves a machine's desired state.
func TestProjectColorThroughTheOwnerAPI(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "hue", "name": "Hue", "color": "#ABCDEF"})
	if p.Color == nil || *p.Color != "#abcdef" {
		t.Fatalf("created color = %v, want #abcdef", p.Color)
	}
	updates := func() int {
		t.Helper()
		evs, err := r.st.EventsOfType(t.Context(), "project.updated", 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	patch := func(body map[string]any) (coordinators.ProjectView, json.RawMessage) {
		t.Helper()
		got := r.do(http.MethodPatch, "/v1/projects/hue", body)
		if got.status != http.StatusOK {
			t.Fatalf("patch %v = %d %s", body, got.status, got.body)
		}
		var out struct {
			Project json.RawMessage `json:"project"`
		}
		got.json(t, &out)
		var view coordinators.ProjectView
		if err := json.Unmarshal(out.Project, &view); err != nil {
			t.Fatal(err)
		}
		return view, out.Project
	}
	rev, before := alpha.desiredRev(), updates()

	if view, _ := patch(map[string]any{"color": "#10A37F"}); view.Color == nil || *view.Color != "#10a37f" {
		t.Fatalf("patched color = %v, want #10a37f", view.Color)
	}
	if updates() != before+1 || alpha.desiredRev() != rev {
		t.Fatalf("a colour change: %d project.updated (want %d), desired revision %d (want %d)", updates(), before+1, alpha.desiredRev(), rev)
	}
	patch(map[string]any{"color": "#10a37f"})
	if updates() != before+1 {
		t.Fatal("the colour the project has wrote project.updated")
	}
	for _, bad := range []any{"blue", "#10a37", "#10a37fff", 7} {
		if got := r.do(http.MethodPatch, "/v1/projects/hue", map[string]any{"color": bad}); got.status != http.StatusBadRequest || !strings.Contains(string(got.body), "invalid") {
			t.Errorf("color %v = %d %s, want 400 invalid", bad, got.status, got.body)
		}
	}
	view, raw := patch(map[string]any{"color": nil})
	if view.Color != nil || !strings.Contains(string(raw), `"color":null`) {
		t.Fatalf("cleared project = %s", raw)
	}
	patch(map[string]any{"color": ""})
	if updates() != before+2 {
		t.Fatalf("project.updated = %d, want %d: clearing twice writes once", updates(), before+2)
	}

	listed := r.do(http.MethodGet, "/v1/projects", nil)
	if !strings.Contains(string(listed.body), `"color":null`) {
		t.Errorf("the list does not show the colour: %s", listed.body)
	}
	if got := r.do(http.MethodPost, coordinators.PathProjects, map[string]any{"slug": "bad", "name": "Bad", "color": "red"}); got.status != http.StatusBadRequest {
		t.Errorf("a new project with color red = %d %s", got.status, got.body)
	}
}

// Creating a project honors the limits the body names, as a change does: max_workers, launches_per_hour (0 is no
// limit) and subscription_ceiling_pct; without them the defaults apply.
func TestCreateProjectTakesItsLimits(t *testing.T) {
	r := newRig(t)
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "max_workers": 4, "launches_per_hour": 7, "subscription_ceiling_pct": 70})
	if p.MaxWorkers != 4 || p.LaunchesPerHour != 7 || p.SubscriptionCeilingPct != 70 {
		t.Errorf("created with max %d, rate %d, ceiling %d", p.MaxWorkers, p.LaunchesPerHour, p.SubscriptionCeilingPct)
	}
	stored, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil || stored.MaxWorkers != 4 || stored.LaunchesPerHour != 7 || stored.SubscriptionCeilingPct != 70 {
		t.Errorf("stored %+v, %v", stored, err)
	}
	unlimited := r.project(map[string]any{"slug": "vega", "name": "Vega", "launches_per_hour": 0})
	if unlimited.LaunchesPerHour != 0 {
		t.Errorf("launches_per_hour 0 became %d", unlimited.LaunchesPerHour)
	}
	plain := r.project(map[string]any{"slug": "orion", "name": "Orion"})
	if plain.MaxWorkers != store.DefaultMaxWorkers || plain.LaunchesPerHour != coordinators.DefaultLaunchesPerHour || plain.SubscriptionCeilingPct != store.DefaultCeilingPct {
		t.Errorf("defaults: max %d, rate %d, ceiling %d", plain.MaxWorkers, plain.LaunchesPerHour, plain.SubscriptionCeilingPct)
	}
	if got := r.do(http.MethodPost, coordinators.PathProjects, map[string]any{"slug": "bad", "name": "Bad", "launches_per_hour": -1}); got.status != http.StatusBadRequest {
		t.Errorf("a negative rate = %d %s", got.status, got.body)
	}
}

// The tracker of a project through the owner API (work.md, "Trackers"): task files with a config and a tracker
// machine by name, the refusals named by field, and none clearing all of it.
func TestProjectTrackerThroughTheOwnerAPI(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	p := r.project(map[string]any{"slug": "tasks", "name": "Tasks", "tracker_kind": "files", "tracker_ref": "odd/tasks/*.md", "tracker_machine": "alpha"})
	if p.TrackerKind != "files" || deref(p.TrackerRef) != "odd/tasks/*.md" || p.TrackerMachine != "alpha" || string(p.TrackerConfig) != "{}" {
		t.Fatalf("created = %+v", p)
	}
	for name, body := range map[string]map[string]any{
		"files with no reference":    {"tracker_ref": ""},
		"a glob out of the checkout": {"tracker_ref": "../*.md"},
		"a table with a glob":        {"tracker_config": map[string]any{"layout": "table"}},
		"an unknown machine":         {"tracker_machine": "nowhere"},
		"an unknown kind":            {"tracker_kind": "unsupported", "tracker_ref": "a/b"},
	} {
		if got := r.do(http.MethodPatch, "/v1/projects/tasks", body); got.status != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, got.status, got.body)
		}
	}
	got := r.do(http.MethodPatch, "/v1/projects/tasks", map[string]any{
		"tracker_ref": "docs/ledger.md", "tracker_config": map[string]any{"layout": "table", "state_map": map[string]string{"simmering": "in_progress"}},
		"tracker_machine": nil,
	})
	var patched struct {
		Project coordinators.ProjectView `json:"project"`
	}
	got.json(t, &patched)
	if got.status != http.StatusOK || deref(patched.Project.TrackerRef) != "docs/ledger.md" || patched.Project.TrackerMachineID != nil ||
		!strings.Contains(string(patched.Project.TrackerConfig), "simmering") {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPatch, "/v1/projects/tasks", map[string]any{"tracker_kind": "beads"})
	got.json(t, &patched)
	if deref(patched.Project.TrackerRef) != ".beads" || string(patched.Project.TrackerConfig) != "{}" {
		t.Fatalf("to beads = %s", got.body)
	}
	got = r.do(http.MethodPatch, "/v1/projects/tasks", map[string]any{"tracker_kind": "none"})
	got.json(t, &patched)
	if patched.Project.TrackerRef != nil || string(patched.Project.TrackerConfig) != "{}" {
		t.Fatalf("to none = %s", got.body)
	}
}

// atc_hosts carries the worktree count of each machine's last report, and none for a machine whose report has none.
func TestHostsCarryTheWorktreeCount(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	r.machine("beta")
	machine, err := r.st.GetMachine(t.Context(), alpha.id)
	if err != nil {
		t.Fatal(err)
	}
	var report protocol.ResourceReport
	if err := json.Unmarshal(machine.LastReport, &report); err != nil {
		t.Fatal(err)
	}
	report.Worktrees = &protocol.WorktreeUsage{Count: 5, Bytes: 3 << 30, CheckedAgeMs: 1000}
	if _, err := alpha.client.Heartbeat(t.Context(), protocol.HeartbeatRequest{Epoch: alpha.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: &report}); err != nil {
		t.Fatal(err)
	}
	hosts, err := alpha.client.Hosts(t.Context(), alpha.epoch)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts.Hosts {
		switch {
		case h.Name == "alpha" && (h.Worktrees == nil || h.Worktrees.Count != 5 || h.Worktrees.Bytes != 3<<30):
			t.Errorf("alpha's worktrees = %+v", h.Worktrees)
		case h.Name == "beta" && h.Worktrees != nil:
			t.Errorf("beta's worktrees = %+v", h.Worktrees)
		}
	}
}
