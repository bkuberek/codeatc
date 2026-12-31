package checkouts_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/checkouts"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/daemon/clone/clonehost"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

type rig struct {
	t    *testing.T
	st   *store.Store
	srv  *httptest.Server
	ckie *http.Cookie
}

func newRig(t *testing.T) *rig { return newRigWait(t, 5*time.Second) }

// newRigWait is newRig with the wait for atcd to open a clone's relay set to openWait.
func newRigWait(t *testing.T, openWait time.Duration) *rig {
	t.Helper()
	st := storetest.New(t)
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL,
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	term := terminal.New()
	clones := checkouts.New(checkouts.WithTiming(openWait, time.Minute, 5*time.Second))
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		console.WithModules(term, coordinators.New(term, coordinators.WithClones(clones)), clones))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, srv: srv}
	if status, body := r.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, true); status != http.StatusOK {
		t.Fatalf("sign-in = %d %s", status, body)
	}
	return r
}

// send makes one request as the owner's browser, with its cookie when signedIn.
func (r *rig) send(method, p string, body any, signedIn bool) (int, string) {
	r.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.srv.URL+p, reader)
	if err != nil {
		r.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	req.Header.Set("Origin", baseURL)
	if r.ckie != nil && signedIn {
		req.AddCookie(r.ckie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range resp.Cookies() {
		if c.Name == console.SessionCookie {
			r.ckie = c
		}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func (r *rig) do(method, p string, body any) (int, string) {
	r.t.Helper()
	return r.send(method, p, body, true)
}

// machine is an enrolled machine with a home directory of the test's own.
type machine struct {
	r      *rig
	id     string
	name   string
	client *link.Client
	epoch  int64
	home   string
}

func (r *rig) machine(name string, features ...string) *machine {
	r.t.Helper()
	status, body := r.do(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	var created protocol.JoinTokenCreated
	if status != http.StatusCreated && status != http.StatusOK || json.Unmarshal([]byte(body), &created) != nil {
		r.t.Fatalf("join token = %d %s", status, body)
	}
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
		JoinToken: js.Token, MachineID: r.st.NewID(), Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.17.0",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m := &machine{r: r, id: got.MachineID, name: name, client: anonymous.WithIdentity(got.MachineID, got.Credential), home: r.t.TempDir()}
	opened, err := m.client.OpenSession(r.t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.17.0", Features: features, Manifest: protocol.Manifest{Hostname: name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m.epoch = opened.Epoch
	return m
}

// beat sends a heartbeat whose report names the machine's home and the checkouts.
func (m *machine) beat(checked ...protocol.CheckoutStatus) {
	m.r.t.Helper()
	report := protocol.ResourceReport{
		IntervalMs: 10000,
		Machine: protocol.MachineReport{Cores: 4, MachineLoad: protocol.MachineLoad{
			MemoryTotalBytes: 8 << 30, MemoryAvailableBytes: 6 << 30, MemoryPressure: "normal"},
			Volumes: []protocol.Volume{{Path: m.home, Roles: []string{"home", "worktrees"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}}},
		Providers: []protocol.ProviderInfo{},
		Capacity:  protocol.Capacity{Available: true, Reasons: []string{}},
		Checkouts: checked,
	}
	if _, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: &report}); err != nil {
		m.r.t.Fatal(err)
	}
}

// beatWithoutHome sends a heartbeat whose report names no home volume.
func (m *machine) beatWithoutHome() {
	m.r.t.Helper()
	report := protocol.ResourceReport{
		IntervalMs: 10000,
		Machine:    protocol.MachineReport{Cores: 4},
		Providers:  []protocol.ProviderInfo{},
		Capacity:   protocol.Capacity{Available: true, Reasons: []string{}},
	}
	if _, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: &report}); err != nil {
		m.r.t.Fatal(err)
	}
}

// serve runs atcd's real clone handler for the machine until the test ends.
func (m *machine) serve(env []string) *clonehost.Host {
	m.r.t.Helper()
	return clonehost.Serve(m.r.t, m.client, m.epoch, m.name, m.home, env)
}

// gitEnv is an environment for Git that reads no configuration of the user running the tests.
func gitEnv(t *testing.T) []string {
	t.Helper()
	return []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com"}
}

// bareRemote is a bare repository at <dir>/example/acme.git with one commit.
func bareRemote(t *testing.T, env []string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	work, remote := filepath.Join(root, "work"), filepath.Join(root, "example", "acme.git")
	git := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(root, "init", "-q", "-b", "main", work)
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(work, "add", "README.md")
	git(work, "commit", "-q", "-m", "first")
	git(root, "clone", "-q", "--bare", work, remote)
	return remote
}

type repositoryView struct {
	ProjectCheckoutPath string `json:"project_checkout_path"`
	CheckoutPathSource  string `json:"checkout_path_source"`
	CheckoutPath        *string
	Machines            []struct {
		Machine   string          `json:"machine"`
		Path      string          `json:"path"`
		Own       bool            `json:"own"`
		State     string          `json:"state"`
		CheckedAt *int64          `json:"checked_at"`
		Clone     *checkouts.View `json:"clone"`
	} `json:"machines"`
}

func (r *rig) repository(path string) repositoryView {
	r.t.Helper()
	status, body := r.do(http.MethodGet, path, nil)
	var got struct {
		Repository repositoryView `json:"repository"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil {
		r.t.Fatalf("repository = %d %s", status, body)
	}
	return got.Repository
}

func decodeClone(t *testing.T, body string) checkouts.View {
	t.Helper()
	var got struct {
		Clone checkouts.View `json:"clone"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return got.Clone
}

// waitClone reads the clone until it finished.
func (r *rig) waitClone(path string) checkouts.View {
	r.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last checkouts.View
	for time.Now().Before(deadline) {
		status, body := r.do(http.MethodGet, path, nil)
		if status != http.StatusOK {
			r.t.Fatalf("clone = %d %s", status, body)
		}
		if last = decodeClone(r.t, body); last.FinishedAt != nil {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.t.Fatalf("the clone did not finish: %+v", last)
	return last
}

func TestCloneHere(t *testing.T) {
	r := newRig(t)
	env := gitEnv(t)
	remote := bareRemote(t, env)
	alpha := r.machine("alpha", protocol.FeatureCheckouts)
	alpha.beat()
	p, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "acme", Name: "acme",
		Repositories: []store.NewRepository{{Slug: "acme", RepoURL: remote}}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	repoPath := "/v1/projects/acme/repositories/acme"
	clonePath := repoPath + "/checkouts/alpha/clone"
	want := filepath.Join(alpha.home, "development", "example", "acme")

	// Before atcd reports it, the checkout is unknown, at the URL's default below alpha's home.
	v := r.repository(repoPath)
	if v.ProjectCheckoutPath != "~/development/example/acme" || v.CheckoutPathSource != store.CheckoutSourceURL ||
		len(v.Machines) != 1 || v.Machines[0].Path != want || v.Machines[0].State != protocol.CheckoutUnknown || v.Machines[0].Own {
		t.Fatalf("repository before the report = %+v", v)
	}
	if status, _ := r.do(http.MethodGet, clonePath, nil); status != http.StatusNotFound {
		t.Fatalf("a clone before any = %d", status)
	}

	// Only the owner's browser clones.
	if status, _ := r.send(http.MethodPost, clonePath, nil, false); status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Fatalf("clone without the owner's session = %d", status)
	}

	host := alpha.serve(env)
	status, body := r.do(http.MethodPost, clonePath, nil)
	if status != http.StatusAccepted {
		t.Fatalf("clone = %d %s", status, body)
	}
	started := decodeClone(t, body)
	if started.State != checkouts.StateStarting || started.Path != want || started.Machine != "alpha" {
		t.Fatalf("clone started = %+v", started)
	}
	done := r.waitClone(clonePath)
	if done.State != checkouts.StateCloned {
		t.Fatalf("clone = %+v", done)
	}
	if _, err := os.Stat(filepath.Join(want, ".git")); err != nil {
		t.Fatalf("the checkout after the clone: %v", err)
	}
	if host.Rechecks() == 0 {
		t.Fatal("the handler did not ask for a check after the clone")
	}

	// atcd's next report shows it ready, on the repository's page and the machine's.
	repo, err := r.st.FindRepository(t.Context(), p.ID, "acme")
	if err != nil {
		t.Fatal(err)
	}
	alpha.beat(protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: repo.ID, Path: want, State: protocol.CheckoutReady, CheckedAgeMs: 500})
	v = r.repository(repoPath)
	if v.Machines[0].State != protocol.CheckoutReady || v.Machines[0].CheckedAt == nil || v.Machines[0].Clone == nil || v.Machines[0].Clone.State != checkouts.StateCloned {
		t.Fatalf("repository after the report = %+v", v.Machines[0])
	}
	status, body = r.do(http.MethodGet, "/v1/machines/"+alpha.id, nil)
	var mv struct {
		Checkouts []struct{ Project, Repository, Path, State string } `json:"checkouts"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &mv) != nil || len(mv.Checkouts) != 1 ||
		mv.Checkouts[0].Project != "acme" || mv.Checkouts[0].Repository != "acme" || mv.Checkouts[0].State != protocol.CheckoutReady {
		t.Fatalf("machine view = %d %s", status, body)
	}

	// A second clone into the checkout, which now holds the repository, is refused.
	if status, body := r.do(http.MethodPost, clonePath, nil); status != http.StatusAccepted {
		t.Fatalf("second clone = %d %s", status, body)
	}
	refused := r.waitClone(clonePath)
	if refused.State != checkouts.StateRefused || refused.Reason != protocol.CloneReasonExists {
		t.Fatalf("second clone = %+v", refused)
	}
}

func TestCloneHereRefusals(t *testing.T) {
	r := newRig(t)
	if _, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "acme", Name: "acme",
		Repositories: []store.NewRepository{{Slug: "acme", RepoURL: "git@github.com:example/acme.git"}}}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	old := r.machine("beta") // an atcd without the feature checkouts
	old.beat()
	if status, body := r.do(http.MethodPost, "/v1/projects/acme/repositories/acme/checkouts/beta/clone", nil); status != http.StatusConflict ||
		!bytes.Contains([]byte(body), []byte(protocol.CodeCloneUnsupported)) {
		t.Fatalf("clone on an older atcd = %d %s", status, body)
	}
	r.machine("gamma", protocol.FeatureCheckouts) // never beat: unreachable
	if status, body := r.do(http.MethodPost, "/v1/projects/acme/repositories/acme/checkouts/gamma/clone", nil); status != http.StatusConflict ||
		!bytes.Contains([]byte(body), []byte(protocol.CodeMachineUnreachable)) {
		t.Fatalf("clone on an unreachable machine = %d %s", status, body)
	}
	for _, p := range []string{
		"/v1/projects/nope/repositories/acme/checkouts/beta/clone",
		"/v1/projects/acme/repositories/nope/checkouts/beta/clone",
		"/v1/projects/acme/repositories/acme/checkouts/nope/clone",
	} {
		if status, _ := r.do(http.MethodPost, p, nil); status != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", p, status)
		}
	}
	// A refusal of atcd's comes back with its reason: a URL with credentials in it.
	delta := r.machine("delta", protocol.FeatureCheckouts)
	delta.beat()
	if _, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "secret", Name: "secret",
		Repositories: []store.NewRepository{{Slug: "secret", RepoURL: "https://user:token@example.com/example/secret.git"}}}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	delta.serve(gitEnv(t))
	path := "/v1/projects/secret/repositories/secret/checkouts/delta/clone"
	if status, body := r.do(http.MethodPost, path, nil); status != http.StatusAccepted {
		t.Fatalf("clone = %d %s", status, body)
	}
	got := r.waitClone(path)
	if got.State != checkouts.StateRefused || got.Reason != protocol.CloneReasonCredentialsInURL {
		t.Fatalf("clone with credentials = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(delta.home, "development")); !os.IsNotExist(err) {
		t.Fatalf("a refused clone wrote to the home: %v", err)
	}
}

// The owner sets the path for every machine; the repository view shows it on each machine.
func TestRepositoryCheckoutPathRoute(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureCheckouts)
	alpha.beat()
	if _, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "acme", Name: "acme",
		Repositories: []store.NewRepository{{Slug: "acme", RepoURL: "git@github.com:example/acme.git"}}}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	repoPath := "/v1/projects/acme/repositories/acme"
	if status, body := r.do(http.MethodPatch, repoPath, map[string]any{"checkout_path": "~/work/acme"}); status != http.StatusOK {
		t.Fatalf("patch = %d %s", status, body)
	}
	v := r.repository(repoPath)
	if v.ProjectCheckoutPath != "~/work/acme" || v.CheckoutPathSource != store.CheckoutSourceOwner || v.Machines[0].Path != filepath.Join(alpha.home, "work", "acme") {
		t.Fatalf("repository = %+v", v)
	}
	for _, bad := range []string{"work/acme", "~/development/.worktrees/x", "/", "~/a/../b"} {
		if status, body := r.do(http.MethodPatch, repoPath, map[string]any{"checkout_path": bad}); status != http.StatusBadRequest {
			t.Errorf("patch %q = %d %s", bad, status, body)
		}
	}
	// A valid checkout_path never lets another field through unchecked.
	if status, body := r.do(http.MethodPatch, repoPath, map[string]any{"checkout_path": "~/work/acme", "repo_url": "not-a-url"}); status != http.StatusBadRequest ||
		!strings.Contains(body, "repo_url") {
		t.Errorf("patch with a bad repo_url = %d %s", status, body)
	}
	if status, body := r.do(http.MethodPost, "/v1/projects/acme/repositories", map[string]any{"checkout_path": "~/work/tools", "repo_url": "not-a-url"}); status != http.StatusBadRequest ||
		!strings.Contains(body, "repo_url") {
		t.Errorf("post with a bad repo_url = %d %s", status, body)
	}
	if status, body := r.do(http.MethodPatch, repoPath, map[string]any{"checkout_path": nil}); status != http.StatusOK {
		t.Fatalf("clear = %d %s", status, body)
	}
	if v := r.repository(repoPath); v.CheckoutPathSource != store.CheckoutSourceURL || v.ProjectCheckoutPath != "~/development/example/acme" {
		t.Fatalf("after clearing = %+v", v)
	}
}

// A clone that has not finished blocks a second one of the same repository, and a machine runs at most
// MaxPerMachine clones at once; a machine that has not reported its home has no path to clone into (console-api.md,
// "Clone here"). No atcd serves the relay, so each clone stays open for the whole test.
func TestCloneHereConcurrencyRefusals(t *testing.T) {
	r := newRigWait(t, time.Minute)
	repos := []store.NewRepository{
		{Slug: "one", RepoURL: "git@github.com:example/one.git"},
		{Slug: "two", RepoURL: "git@github.com:example/two.git"},
		{Slug: "three", RepoURL: "git@github.com:example/three.git"},
	}
	if _, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "acme", Name: "acme", Repositories: repos}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	alpha := r.machine("alpha", protocol.FeatureCheckouts)
	alpha.beat()
	beta := r.machine("beta", protocol.FeatureCheckouts)
	beta.beat()
	clonePath := func(repo, machine string) string {
		return "/v1/projects/acme/repositories/" + repo + "/checkouts/" + machine + "/clone"
	}
	refusedWith := func(path, code string) {
		t.Helper()
		status, body := r.do(http.MethodPost, path, nil)
		var got protocol.ErrorBody
		if status != http.StatusConflict || json.Unmarshal([]byte(body), &got) != nil || got.Error.Code != code {
			t.Fatalf("POST %s = %d %s, want 409 %s", path, status, body, code)
		}
	}
	if status, body := r.do(http.MethodPost, clonePath("one", "alpha"), nil); status != http.StatusAccepted {
		t.Fatalf("first clone = %d %s", status, body)
	}
	// The same repository on the same machine: refused while the first has not finished.
	refusedWith(clonePath("one", "alpha"), protocol.CodeCloneInProgress)
	if status, body := r.do(http.MethodPost, clonePath("two", "alpha"), nil); status != http.StatusAccepted {
		t.Fatalf("second clone = %d %s", status, body)
	}
	// The machine's third: refused, though it is a different repository.
	refusedWith(clonePath("three", "alpha"), protocol.CodeCloneInProgress)
	// The limit is per machine: another machine takes the same clone.
	if status, body := r.do(http.MethodPost, clonePath("three", "beta"), nil); status != http.StatusAccepted {
		t.Fatalf("clone on another machine = %d %s", status, body)
	}

	// A machine whose report names no home has no path: 400 invalid, and no clone is recorded.
	gamma := r.machine("gamma", protocol.FeatureCheckouts)
	gamma.beatWithoutHome()
	status, body := r.do(http.MethodPost, clonePath("one", "gamma"), nil)
	var got protocol.ErrorBody
	if status != http.StatusBadRequest || json.Unmarshal([]byte(body), &got) != nil || got.Error.Code != protocol.CodeInvalid {
		t.Fatalf("clone on a machine without a home = %d %s, want 400 %s", status, body, protocol.CodeInvalid)
	}
}
