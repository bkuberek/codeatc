package files_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/files"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/browse"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ownerLogin = "owner@example.com"
	baseURL    = "https://lab.example.ts.net"
)

type rig struct {
	t    *testing.T
	st   *store.Store
	srv  *httptest.Server
	ckie *http.Cookie
}

func newRig(t *testing.T) *rig {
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
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		console.WithModules(term, messaging.New(messaging.WithAttachmentSweepEvery(0)), coordinators.New(term),
			files.New(files.WithTiming(3*time.Second, 300*time.Millisecond, 5*time.Second))))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, srv: srv}
	if status, body, _ := r.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, true); status != http.StatusOK {
		t.Fatalf("sign-in = %d %s", status, body)
	}
	return r
}

// send makes one request, with the owner's session cookie when signedIn, and reads the whole answer.
func (r *rig) send(method, p string, body any, signedIn bool) (int, string, http.Header) {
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
	return resp.StatusCode, string(raw), resp.Header
}

func (r *rig) do(method, p string, body any) (int, string, http.Header) {
	r.t.Helper()
	return r.send(method, p, body, true)
}

// atcd is a machine whose files relays are served by the real handler, with the registry desired state gives it.
type atcd struct {
	r      *rig
	id     string
	client *link.Client
	epoch  int64
}

func (r *rig) machine(name string, features ...string) *atcd {
	r.t.Helper()
	status, body, _ := r.do(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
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
		JoinToken: js.Token, MachineID: r.st.NewID(), Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.3.0",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m := &atcd{r: r, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential)}
	opened, err := m.client.OpenSession(r.t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.3.0", Features: features, Manifest: protocol.Manifest{Hostname: name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m.epoch = opened.Epoch
	return m
}

// serve answers every files relay desired state asks for, as atcd does, until the test ends. served counts the
// relays it opened, and closed receives each one that ended.
func (m *atcd) serve(rules attachpath.Rules) (served func() int, closed <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	m.r.t.Cleanup(cancel)
	ended := make(chan struct{}, 16)
	seen := map[string]bool{}
	count := make(chan int, 1)
	count <- 0
	go func() {
		for ctx.Err() == nil {
			d, err := m.client.Desired(ctx, m.epoch, 0)
			if err != nil {
				return
			}
			for _, item := range d.Relays {
				if item.Kind != protocol.RelayFiles || seen[item.RelayID] {
					continue
				}
				seen[item.RelayID] = true
				conn, err := m.client.DialRelay(ctx, m.epoch, item.RelayID)
				if err != nil {
					continue
				}
				count <- <-count + 1
				projects := d.Projects
				go func() {
					defer func() { ended <- struct{}{} }()
					defer func() { _ = conn.CloseNow() }()
					browse.Serve(ctx, conn, browse.Project{ID: item.ProjectID, Registry: func() []protocol.ProjectRef { return projects }, Rules: rules})
				}()
			}
			// atcd polls desired state; between two polls it still stops with the test.
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return func() int { n := <-count; count <- n; return n }, ended
}

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func q(v map[string]string) string {
	values := url.Values{}
	for k, x := range v {
		values.Set(k, x)
	}
	return values.Encode()
}

// The Files view reads a project's checkout and folder through the files relay, serves files by type with the
// attachment and artifact headers, refuses secrets and paths out of a root, answers only the owner, and closes the
// relay when nobody asks.
func TestTheFilesViewReadsThroughTheRelay(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureFolders, protocol.FeatureFiles)
	old := r.machine("beta", protocol.FeatureFolders)
	home := t.TempDir()
	checkout := filepath.Join(home, "development", "demo")
	notes := filepath.Join(home, "notes")
	write(t, filepath.Join(checkout, "docs", "plan.md"), "# Plan\n")
	write(t, filepath.Join(checkout, "docs", "design.html"), "<!doctype html><script>document.title='x'</script>")
	write(t, filepath.Join(checkout, "secrets", ".env"), "TOKEN=secret")
	write(t, filepath.Join(checkout, "pixel.png"), "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")
	write(t, filepath.Join(notes, "index.md"), "# Notes\n")
	write(t, filepath.Join(home, ".codex", "auth.json"), `{"token":"secret"}`)
	if err := os.Symlink(filepath.Join(home, ".codex", "auth.json"), filepath.Join(checkout, "auth-link")); err != nil {
		t.Fatal(err)
	}
	status, body, _ := r.do(http.MethodPost, "/v1/projects", map[string]any{
		"slug": "demo", "name": "Demo", "repositories": []map[string]any{{"repo_url": "git@github.com:example/demo.git"}},
	})
	if status != http.StatusCreated {
		t.Fatalf("project = %d %s", status, body)
	}
	if status, body, _ := r.do(http.MethodPut, "/v1/projects/demo/repositories/demo/checkouts/"+m.id, map[string]string{"path": checkout}); status != http.StatusOK {
		t.Fatalf("checkout = %d %s", status, body)
	}
	if status, body, _ := r.do(http.MethodPut, "/v1/projects/demo/repositories/demo/checkouts/"+old.id, map[string]string{"path": "/srv/demo"}); status != http.StatusOK {
		t.Fatalf("checkout = %d %s", status, body)
	}
	if status, body, _ := r.do(http.MethodPost, "/v1/projects/demo/folders", map[string]any{"slug": "notes", "name": "Notes",
		"paths": map[string]string{m.id: notes}}); status != http.StatusCreated {
		t.Fatalf("folder = %d %s", status, body)
	}
	served, closed := m.serve(attachpath.Rules{Home: home, GOOS: runtime.GOOS})
	rev, err := r.st.LatestEventRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	// The machines need no relay.
	status, body, _ = r.do(http.MethodGet, "/v1/projects/demo/files/machines", nil)
	var machines struct {
		Machines []files.MachineView `json:"machines"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &machines) != nil || len(machines.Machines) != 2 {
		t.Fatalf("machines = %d %s", status, body)
	}
	if a, b := machines.Machines[0], machines.Machines[1]; a.Name != "alpha" || !a.Files || !a.Default || b.Name != "beta" || b.Files {
		t.Errorf("machines = %+v", machines.Machines)
	}
	if served() != 0 {
		t.Error("the machines opened a relay")
	}
	if status, body, _ := r.do(http.MethodGet, "/v1/projects/demo/files/roots?machine=beta", nil); status != http.StatusConflict || !strings.Contains(body, protocol.CodeFilesUnsupported) {
		t.Errorf("an old atcd = %d %s", status, body)
	}

	status, body, _ = r.do(http.MethodGet, "/v1/projects/demo/files/roots?machine=alpha", nil)
	var roots struct {
		Roots []protocol.Root `json:"roots"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &roots) != nil || len(roots.Roots) != 2 || !roots.Roots[0].Exists || roots.Roots[1].Slug != "notes" {
		t.Fatalf("roots = %d %s", status, body)
	}
	status, body, _ = r.do(http.MethodGet, "/v1/projects/demo/files/list?"+q(map[string]string{"machine": "alpha", "root": "demo", "path": "docs"}), nil)
	if status != http.StatusOK || !strings.Contains(body, `"name":"design.html"`) || !strings.Contains(body, `"name":"plan.md"`) {
		t.Fatalf("list = %d %s", status, body)
	}
	status, body, _ = r.do(http.MethodGet, "/v1/projects/demo/files/list?"+q(map[string]string{"machine": "alpha", "root": "demo", "path": "secrets"}), nil)
	if status != http.StatusOK || !strings.Contains(body, `"refused"`) || strings.Contains(body, "TOKEN") {
		t.Errorf("a listing with .env = %d %s", status, body)
	}

	raw := func(kind string, v map[string]string) (int, string, http.Header) {
		v["machine"] = "alpha"
		return r.do(http.MethodGet, "/v1/projects/demo/files/"+kind+"?"+q(v), nil)
	}
	status, body, head := raw("raw", map[string]string{"root": "demo", "path": "docs/plan.md"})
	if status != http.StatusOK || body != "# Plan\n" || head.Get("Content-Type") != "text/markdown; charset=utf-8" ||
		!strings.HasPrefix(head.Get("Content-Disposition"), "attachment") || head.Get("Content-Security-Policy") != console.AttachmentPolicy ||
		head.Get("Cache-Control") != "no-store" || head.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("raw markdown = %d %q %v", status, body, head)
	}
	if status, _, head := raw("raw", map[string]string{"root": "demo", "path": "pixel.png"}); status != http.StatusOK || !strings.HasPrefix(head.Get("Content-Disposition"), "inline") {
		t.Errorf("raw image = %d %v", status, head)
	}
	if status, _, head := raw("raw", map[string]string{"root": "demo", "path": "pixel.png", "download": "1"}); status != http.StatusOK || !strings.HasPrefix(head.Get("Content-Disposition"), "attachment") {
		t.Errorf("an image to download = %d %v", status, head)
	}
	status, body, head = raw("artifact", map[string]string{"root": "demo", "path": "docs/design.html"})
	if status != http.StatusOK || !strings.Contains(body, "document.title") {
		t.Fatalf("artifact = %d %s", status, body)
	}
	for k, v := range console.ArtifactHeaders("design.html") {
		if head.Get(k) != v {
			t.Errorf("artifact %s = %q, want %q", k, head.Get(k), v)
		}
	}
	if head.Get("Cache-Control") != "no-store" || head.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("artifact = %v", head)
	}
	if status, _, _ := raw("artifact", map[string]string{"root": "demo", "path": "docs/plan.md"}); status != http.StatusNotFound {
		t.Errorf("a markdown file as an artifact = %d", status)
	}
	if status, body, _ := raw("raw", map[string]string{"root": "notes", "path": "index.md"}); status != http.StatusOK || body != "# Notes\n" {
		t.Errorf("a folder's file = %d %s", status, body)
	}

	// Secrets and paths out of a root never come back.
	for _, c := range []struct {
		path   string
		status int
	}{
		{"secrets/.env", http.StatusForbidden},
		{"auth-link", http.StatusForbidden},
		{"../notes/index.md", http.StatusBadRequest},
		{".git/config", http.StatusBadRequest},
		{"docs/none.md", http.StatusNotFound},
	} {
		status, body, _ := raw("raw", map[string]string{"root": "demo", "path": c.path})
		if status != c.status || strings.Contains(body, "TOKEN") || strings.Contains(body, `"token"`) {
			t.Errorf("%s = %d %s, want %d", c.path, status, body, c.status)
		}
	}
	if status, _, _ := raw("raw", map[string]string{"root": "other", "path": "x"}); status != http.StatusNotFound {
		t.Errorf("a root the project does not have = %d", status)
	}

	// Only the owner's browser: no cookie, no file.
	if status, _, _ := r.send(http.MethodGet, "/v1/projects/demo/files/raw?"+q(map[string]string{"machine": "alpha", "root": "demo", "path": "docs/plan.md"}), nil, false); status != http.StatusUnauthorized {
		t.Errorf("without the session cookie = %d", status)
	}

	// One relay served every request, and it closes once nobody asks.
	if n := served(); n != 1 {
		t.Errorf("%d relays opened, want 1", n)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay stayed open with nobody asking")
	}

	// Reading wrote no event.
	if after, err := r.st.LatestEventRev(t.Context()); err != nil || after != rev {
		t.Errorf("events were written while files were read: %d -> %d (%v)", rev, after, err)
	}

	source := filepath.Join(checkout, "docs", "proposals", "plan.md")
	a, err := r.st.CreateAttachment(t.Context(), store.NewAttachment{Filename: "plan.md", MediaType: protocol.MediaMarkdown, SizeBytes: 10,
		SHA256: strings.Repeat("ab", 32), UploadedByKind: store.FromOwner, UploadedByID: "owner", SourcePath: &source})
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ = r.do(http.MethodGet, "/v1/files/resolve?"+q(map[string]string{"machine": "alpha", "attachment": a.ID, "path": "../plan.md"}), nil)
	var attachmentResult files.Resolved
	if status != http.StatusOK || json.Unmarshal([]byte(body), &attachmentResult) != nil || attachmentResult.Path != "docs/plan.md" {
		t.Errorf("resolve attachment source = %d %s", status, body)
	}
	// The resolver finds the root that holds an absolute path.
	status, body, _ = r.do(http.MethodGet, "/v1/files/resolve?"+q(map[string]string{"machine": "alpha", "path": filepath.Join(checkout, "docs", "plan.md")}), nil)
	var res files.Resolved
	if status != http.StatusOK || json.Unmarshal([]byte(body), &res) != nil || res.Project != "demo" || res.Root != "demo" || res.Path != "docs/plan.md" || res.Machine != "alpha" {
		t.Errorf("resolve = %d %s", status, body)
	}
	status, body, _ = r.do(http.MethodGet, "/v1/files/resolve?"+q(map[string]string{"machine": "alpha", "path": filepath.Join(notes, "index.md")}), nil)
	if status != http.StatusOK || json.Unmarshal([]byte(body), &res) != nil || res.Root != "notes" || res.Path != "index.md" {
		t.Errorf("resolve a folder's file = %d %s", status, body)
	}
	if status, _, _ := r.do(http.MethodGet, "/v1/files/resolve?"+q(map[string]string{"machine": "alpha", "path": filepath.Join(home, ".codex", "auth.json")}), nil); status != http.StatusNotFound {
		t.Errorf("resolve a path in no root = %d", status)
	}
}
