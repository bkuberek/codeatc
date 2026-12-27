package clone_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/daemon/clone"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// host is the daemon's side the handler needs, in memory; record lists what happened, in order: "recheck" for each
// ask for a check, and each frame the console side read.
type host struct {
	t        *testing.T
	url      string
	projects []protocol.ProjectRef

	mu      sync.Mutex
	applied map[string]string
	record  []string
}

var (
	_ daemon.HandlerHost       = (*host)(nil)
	_ daemon.CheckoutRechecker = (*host)(nil)
)

func (h *host) Emit(context.Context, daemon.EventSpec) (protocol.Event, error) {
	h.t.Error("the clone handler journaled an event")
	return protocol.Event{}, nil
}
func (h *host) Projects() []protocol.ProjectRef { return h.projects }
func (h *host) SetWarning(string, bool)         {}
func (h *host) SetParseRejects(int)             {}
func (h *host) Logger() *slog.Logger            { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *host) Applied(_ context.Context, key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.applied[key]
	return v, ok, nil
}
func (h *host) MarkApplied(_ context.Context, key, outcome string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.applied[key]; !ok {
		h.applied[key] = outcome
	}
	return nil
}
func (h *host) DialRelay(ctx context.Context, _ string) (*websocket.Conn, error) {
	conn, resp, err := websocket.Dial(ctx, h.url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	return conn, err
}
func (h *host) Paths() daemon.Paths { return daemon.Paths{} }
func (h *host) MachineName() string { return "alpha" }
func (h *host) Now() time.Time      { return time.Now() }
func (h *host) RecheckCheckouts()   { h.note("recheck") }
func (h *host) note(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.record = append(h.record, s)
}
func (h *host) events() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.record...)
}

// rig is a console side that accepts the relay and reads atcd's frames, and the handler bound to a host.
type rig struct {
	t       *testing.T
	host    *host
	handler *clone.Handler
	conns   chan *websocket.Conn
	result  chan protocol.CloneResult
	cancel  context.CancelFunc
}

func newRig(t *testing.T, gitPath string, env []string, projects []protocol.ProjectRef) *rig {
	t.Helper()
	r := &rig{t: t, conns: make(chan *websocket.Conn, 1), result: make(chan protocol.CloneResult, 1)}
	r.host = &host{t: t, projects: projects, applied: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		r.conns <- conn
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			frame, err := protocol.DecodeDaemonFrame(data)
			if err != nil {
				continue
			}
			r.host.note(frame.FrameType())
			if res, ok := frame.(protocol.CloneResult); ok {
				r.result <- res
			}
		}
	}))
	t.Cleanup(srv.Close)
	r.host.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	home := t.TempDir()
	r.handler = clone.New(clone.Config{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Home: home, Git: gitPath,
		Env: agentenv.Policy{Home: home, File: filepath.Join(home, ".config", "atcd", "env"), Environ: func() []string { return env }}})
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	if err := r.handler.Bind(ctx, r.host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); r.handler.Wait() })
	return r
}

// clone asks for a clone of the repository through a relay item, as desired state does.
func (r *rig) clone(projectID, repositoryID string) {
	r.t.Helper()
	item := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayClone, ReadOnly: true, ProjectID: projectID,
		RepositoryID: repositoryID, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	if err := r.handler.Apply(context.Background(), protocol.DesiredState{Relays: []protocol.RelayItem{item}}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) waitResult() protocol.CloneResult {
	r.t.Helper()
	select {
	case res := <-r.result:
		return res
	case <-time.After(30 * time.Second):
		r.t.Fatal("no clone_result")
	}
	return protocol.CloneResult{}
}

func gitEnv(t *testing.T) []string {
	t.Helper()
	return []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com"}
}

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

func registry(projectID, repositoryID, url, path string) []protocol.ProjectRef {
	return []protocol.ProjectRef{{ID: projectID, Slug: "acme", Repositories: []protocol.RepositoryRef{
		{ID: repositoryID, Slug: "acme", RepoURL: url, CheckoutPath: path, DefaultBranch: "main"}}}}
}

// A clone of the registry's repository into its path: cloned, and the checks run again before the console hears it.
func TestTheHandlerClonesTheRegistrysRepository(t *testing.T) {
	env := gitEnv(t)
	remote := bareRemote(t, env)
	project, repo := protocol.NewULID(), protocol.NewULID()
	path := filepath.Join(t.TempDir(), "development", "example", "acme")
	r := newRig(t, "", env, registry(project, repo, remote, path))
	r.clone(project, repo)
	if res := r.waitResult(); res.Outcome != protocol.CloneCloned {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatalf("the checkout after the clone: %v", err)
	}
	events := r.host.events()
	recheck, result := -1, -1
	for i, e := range events {
		if e == "recheck" && recheck < 0 {
			recheck = i
		}
		if e == protocol.FrameCloneResult {
			result = i
		}
	}
	if recheck < 0 || result < 0 || recheck > result {
		t.Fatalf("recheck and result in %v: the checks must run again before the result", events)
	}
}

// What the handler refuses, before Git runs: a repository the registry does not name, a path that holds a file, and
// a URL with credentials.
func TestTheHandlerRefuses(t *testing.T) {
	env := gitEnv(t)
	project, repo := protocol.NewULID(), protocol.NewULID()
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		projects []protocol.ProjectRef
		reason   string
	}{
		{"not registered", nil, protocol.CloneReasonNotRegistered},
		{"a file at the path", registry(project, repo, "/srv/git/example/acme.git", file), protocol.CloneReasonExists},
		{"credentials", registry(project, repo, "https://user:token@example.invalid/example/acme.git", filepath.Join(dir, "c")), protocol.CloneReasonCredentialsInURL},
		{"a query", registry(project, repo, "https://example.invalid/example/acme.git?private_token=x", filepath.Join(dir, "q")), protocol.CloneReasonCredentialsInURL},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "", env, c.projects)
			r.clone(project, repo)
			res := r.waitResult()
			if res.Outcome != protocol.CloneRefused || res.Reason != c.reason || strings.Contains(res.Message, "token") {
				t.Fatalf("result = %+v", res)
			}
		})
	}
}

// When the relay closes while Git runs, the handler stops Git and leaves nothing at the path.
func TestAClosedRelayStopsTheClone(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	fake := filepath.Join(dir, "git")
	// A Git that writes into its target, says it started, and waits to be stopped.
	script := "#!/bin/sh\nfor a; do t=\"$a\"; done\nmkdir -p \"$t/partial\"\n: > " + started + "\nexec sleep 120\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	project, repo := protocol.NewULID(), protocol.NewULID()
	path := filepath.Join(dir, "development", "example", "acme")
	r := newRig(t, fake, gitEnv(t), registry(project, repo, "/srv/git/example/acme.git", path))
	r.clone(project, repo)
	conn := <-r.conns
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake git never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "the owner left")
	r.cancel()
	r.handler.Wait()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a stopped clone left %s: %v", path, err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("a stopped clone left %s", e.Name())
	}
}

func TestCloneHereKeepsDaemonSSHAgent(t *testing.T) {
	env := append(gitEnv(t), "SSH_AUTH_SOCK=/tmp/alpha.sock", "ATC_TEST_DAEMON=alpha")
	remote := bareRemote(t, env)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "git")
	script := `#!/bin/sh
[ "$SSH_AUTH_SOCK" = /tmp/alpha.sock ] || exit 91
[ "$ATC_TEST_DAEMON" = alpha ] || exit 92
exec '` + realGit + `' "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	project, repo := protocol.NewULID(), protocol.NewULID()
	path := filepath.Join(t.TempDir(), "example", "repo")
	r := newRig(t, wrapper, env, registry(project, repo, remote, path))
	r.clone(project, repo)
	if res := r.waitResult(); res.Outcome != protocol.CloneCloned {
		t.Fatalf("daemon clone lost its own environment: %s", res.Outcome)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatal("daemon did not clone the repository")
	}
}
