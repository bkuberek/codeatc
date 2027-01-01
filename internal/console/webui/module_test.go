package webui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/webui"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

var ownerToken = strings.Repeat("ab", 32)

// ui is a console with the web UI module on a real Postgres, and a browser that signs in.
type ui struct {
	t      *testing.T
	srv    *httptest.Server
	client *http.Client
	cookie *http.Cookie
}

func newUI(t *testing.T) *ui {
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
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), console.WithModules(webui.New()))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	return &ui{t: t, srv: srv, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type answer struct {
	*http.Response
	Body string
}

func (u *ui) do(method, path, body string, signedIn bool) answer {
	u.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, u.srv.URL+path, strings.NewReader(body))
	if err != nil {
		u.t.Fatal(err)
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	if method != http.MethodGet {
		req.Header.Set("Origin", baseURL)
		req.Header.Set("Content-Type", "application/json")
	}
	if signedIn && u.cookie != nil {
		req.AddCookie(u.cookie)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		u.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return answer{Response: resp, Body: string(raw)}
}

func (u *ui) get(path string) answer { u.t.Helper(); return u.do(http.MethodGet, path, "", true) }

func (u *ui) signIn() {
	u.t.Helper()
	got := u.do(http.MethodPost, "/v1/session", `{"token":"`+ownerToken+`"}`, false)
	if got.StatusCode != http.StatusOK {
		u.t.Fatalf("sign-in = %d %s", got.StatusCode, got.Body)
	}
	for _, c := range got.Cookies() {
		if c.Name == console.SessionCookie {
			u.cookie = c
		}
	}
}

// localRefs finds the files a page loads: every src and href.
var refPattern = regexp.MustCompile(`(?:src|href)="([^"]+)"`)

// TestTheHomePageIsTheUIAndLoadsOnlyItsOwnFiles checks the page a signed-in owner lands on: it is the UI's shell, it
// has no inline script, style or handler, its policy allows no outside source, and every file it names is served.
func TestTheHomePageIsTheUIAndLoadsOnlyItsOwnFiles(t *testing.T) {
	u := newUI(t)
	if home := u.do(http.MethodGet, "/", "", false); home.StatusCode != http.StatusSeeOther || home.Header.Get("Location") != "/sign-in" {
		t.Fatalf("home without a session = %d -> %q", home.StatusCode, home.Header.Get("Location"))
	}
	u.signIn()
	for path, csp := range map[string]string{"/": webui.PageCSP, "/terminal?lane=x": webui.TerminalCSP(baseURL)} {
		page := u.get(path)
		if page.StatusCode != http.StatusOK || !strings.Contains(page.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("GET %s = %d %s", path, page.StatusCode, page.Header.Get("Content-Type"))
		}
		if got := page.Header.Get("Content-Security-Policy"); got != csp {
			t.Errorf("%s policy = %q", path, got)
		}
		if strings.Contains(page.Body, "<style") || regexp.MustCompile(`\son[a-z]+=`).MatchString(page.Body) {
			t.Errorf("%s has an inline style or handler", path)
		}
		for _, m := range regexp.MustCompile(`(?s)<script(.*?)>`).FindAllStringSubmatch(page.Body, -1) {
			if !strings.Contains(m[1], `src="/ui/`) {
				t.Errorf("%s has a script that is not a file of the console: %q", path, m[1])
			}
		}
		refs := refPattern.FindAllStringSubmatch(page.Body, -1)
		if len(refs) == 0 {
			t.Errorf("%s names no file", path)
		}
		for _, m := range refs {
			ref := m[1]
			if strings.HasPrefix(ref, "#") {
				continue
			}
			if !strings.HasPrefix(ref, "/ui/") && !strings.HasPrefix(ref, "/#/") {
				t.Errorf("%s loads %q, which is not a file of the console", path, ref)
				continue
			}
			if strings.HasPrefix(ref, "/ui/usage/") || strings.HasPrefix(ref, "/#/") {
				continue // served by the usage module, which this test does not register
			}
			if got := u.get(ref); got.StatusCode != http.StatusOK || got.Header.Get("Content-Type") == "" {
				t.Errorf("%s names %s, served as %d", path, ref, got.StatusCode)
			}
		}
	}
	if csp := u.get("/").Header.Get("Content-Security-Policy"); strings.Contains(csp, "unsafe-") || strings.Contains(csp, "http") {
		t.Errorf("the page policy is not strict: %q", csp)
	}
	if csp := webui.TerminalCSP(baseURL); !strings.Contains(csp, "wss://console.example.ts.net") || strings.Contains(csp, "script-src 'self' 'unsafe") {
		t.Errorf("terminal policy = %q", csp)
	}
}

// TestTheUIServesItsFilesToTheOwnerOnly checks the asset routes: plain names of the embedded files, nothing else.
func TestTheUIServesItsFilesToTheOwnerOnly(t *testing.T) {
	u := newUI(t)
	if got := u.get("/ui/app/app.js"); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("a file without a session = %d", got.StatusCode)
	}
	u.signIn()
	for path, want := range map[string]string{
		"/ui/app/app.js": "LabUtil", "/ui/app/api.js": "LabAPI", "/ui/app/app.css": ".topbar", "/ui/app/radar.css": ".radar-frame", "/ui/app/terminal.js": "resize",
		"/ui/vendor/xterm/xterm.js": "Terminal", "/ui/vendor/xterm/xterm.css": ".xterm", "/ui/vendor/xterm/addon-fit.js": "FitAddon",
	} {
		if got := u.get(path); got.StatusCode != http.StatusOK || !strings.Contains(got.Body, want) {
			t.Errorf("%s = %d", path, got.StatusCode)
		}
	}
	for _, path := range []string{"/ui/app/index.html", "/ui/app/embed.go", "/ui/app/..%2Fembed.go", "/ui/app/sw.js", "/ui/vendor/xterm/LICENSE", "/ui/vendor/xterm/nothing.js"} {
		if got := u.get(path); got.StatusCode != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, got.StatusCode)
		}
	}
}

// TestEveryScriptTheUIEmbedsIsLoadedByAPage keeps the embed list, the pages and the files in step.
func TestEveryScriptTheUIEmbedsIsLoadedByAPage(t *testing.T) {
	u := newUI(t)
	u.signIn()
	pages := u.get("/").Body + u.get("/terminal").Body
	for _, name := range []string{"util", "api", "ui", "live", "sessions", "pane", "machines", "projects", "selection", "markdown", "files", "requests", "messages", "conversation", "broadcast", "control", "settings", "app", "terminal", "work", "folders"} {
		if !strings.Contains(pages, "/ui/app/"+name+".js") {
			t.Errorf("no page loads %s.js", name)
		}
	}
}

// TestTheUIIsAnInstallableApp checks what a phone installs the console from: the manifest with its icons, and the
// service worker at the root, with this build's ID and a policy of its own. The manifest and its icons need the
// owner's identity only, because a browser and its installer fetch them without the session cookie; the worker and
// the app's own files need the session.
func TestTheUIIsAnInstallableApp(t *testing.T) {
	u := newUI(t)
	if got := u.get(webui.PathWorker); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("the service worker without a session = %d", got.StatusCode)
	}
	if got := u.get("/ui/app/app.js"); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("an app script without a session = %d", got.StatusCode)
	}
	if got := u.get("/ui/brand/app.js"); got.StatusCode != http.StatusNotFound {
		t.Errorf("an app script under the brand path = %d, want 404", got.StatusCode)
	}
	raw := u.get("/ui/brand/manifest.webmanifest")
	if raw.StatusCode != http.StatusOK || raw.Header.Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest = %d %s", raw.StatusCode, raw.Header.Get("Content-Type"))
	}
	var manifest struct {
		Name      string `json:"name"`
		ShortName string `json:"short_name"`
		StartURL  string `json:"start_url"`
		Scope     string `json:"scope"`
		Display   string `json:"display"`
		Icons     []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Type    string `json:"type"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	if err := json.Unmarshal([]byte(raw.Body), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "CodeATC" || manifest.ShortName != "CodeATC" || manifest.StartURL != "/" || manifest.Scope != "/" || manifest.Display != "standalone" {
		t.Errorf("manifest = %+v", manifest)
	}
	maskable := map[string]bool{}
	for _, icon := range manifest.Icons {
		if icon.Purpose == "maskable" {
			maskable[icon.Sizes] = true
		}
		if got := u.get(icon.Src); got.StatusCode != http.StatusOK || got.Header.Get("Content-Type") != icon.Type {
			t.Errorf("icon %s = %d %s, want %s", icon.Src, got.StatusCode, got.Header.Get("Content-Type"), icon.Type)
		}
	}
	if !maskable["192x192"] || !maskable["512x512"] {
		t.Errorf("maskable icons = %v, want 192 and 512", maskable)
	}
	// The brand's fonts, their licences and the wordmark need no session either: the sign-in page uses them.
	for file, want := range map[string]string{
		"inter.woff2": "font/woff2", "space-grotesk.woff2": "font/woff2", "jetbrains-mono.woff2": "font/woff2",
		"inter-OFL.txt": "text/plain", "wordmark-on-dark.svg": "image/svg+xml",
	} {
		if got := u.get("/ui/brand/" + file); got.StatusCode != http.StatusOK || !strings.HasPrefix(got.Header.Get("Content-Type"), want) {
			t.Errorf("/ui/brand/%s = %d %s, want %s", file, got.StatusCode, got.Header.Get("Content-Type"), want)
		}
	}
	if page := u.get("/sign-in"); !strings.Contains(page.Body, `rel="manifest" href="/ui/brand/manifest.webmanifest"`) {
		t.Error("the sign-in page does not link the manifest")
	}

	u.signIn()
	worker := u.get(webui.PathWorker)
	if worker.StatusCode != http.StatusOK || !strings.HasPrefix(worker.Header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("GET /sw.js = %d %s", worker.StatusCode, worker.Header.Get("Content-Type"))
	}
	if got := worker.Header.Get("Content-Security-Policy"); got != webui.WorkerCSP {
		t.Errorf("worker policy = %q", got)
	}
	if !strings.Contains(worker.Body, "'"+webui.BuildID()+"'") || strings.Contains(worker.Body, "__LAB_BUILD__") {
		t.Error("the service worker does not carry the build's ID")
	}
	if !strings.Contains(worker.Body, "var ACCESS = 'tailscale';") || strings.Contains(worker.Body, "__LAB_ACCESS__") {
		t.Error("the service worker does not carry the access provider's name")
	}

	if home := u.get("/"); !strings.Contains(home.Body, `rel="manifest" href="/ui/brand/manifest.webmanifest"`) {
		t.Error("the home page does not link the manifest")
	}
	if !strings.Contains(webui.PageCSP, "manifest-src 'self'") || !strings.Contains(webui.PageCSP, "worker-src 'self'") {
		t.Errorf("the page policy does not allow the manifest and the worker: %q", webui.PageCSP)
	}
	// The one frame the UI makes is an HTML artifact's, from the console's own artifact route (messaging.md).
	if !strings.Contains(webui.PageCSP, "frame-src 'self'") {
		t.Errorf("the page policy does not let the UI frame an HTML artifact: %q", webui.PageCSP)
	}
}

// TestTheAlertsIconAndBadgeReachTheWorkersBrowser checks what Chrome needs to show an alert with the brand's icon:
// the worker's policy lets images load from the console (the browser checks a notification's icon and badge against
// it, and under default-src 'none' skips them), the two files answer the owner's identity with no session, and the
// badge is a white silhouette on transparent, which Android reads for its alpha only. Every other file under the
// app's own path still needs the session.
func TestTheAlertsIconAndBadgeReachTheWorkersBrowser(t *testing.T) {
	u := newUI(t)
	u.signIn()
	policy := u.get(webui.PathWorker).Header.Get("Content-Security-Policy")
	if !slices.Contains(strings.Split(policy, "; "), "img-src 'self'") {
		t.Errorf("the worker's policy %q does not allow images from the console", policy)
	}
	for _, file := range []string{"icon-192.png", "badge-96.png"} {
		if got := u.do(http.MethodGet, "/ui/brand/"+file, "", false); got.StatusCode != http.StatusOK || got.Header.Get("Content-Type") != "image/png" {
			t.Errorf("/ui/brand/%s with the identity and no session = %d %s", file, got.StatusCode, got.Header.Get("Content-Type"))
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, u.srv.URL+"/ui/brand/"+file, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := u.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("/ui/brand/%s without the owner's identity = %d, want 403", file, resp.StatusCode)
		}
	}
	if got := u.do(http.MethodGet, "/ui/app/badge-96.png", "", false); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("a file under /ui/app/ with no session = %d, want 401", got.StatusCode)
	}

	raw := u.get("/ui/brand/badge-96.png")
	img, err := png.Decode(bytes.NewReader([]byte(raw.Body)))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 96 || b.Dy() != 96 {
		t.Errorf("badge = %dx%d, want 96x96", b.Dx(), b.Dy())
	}
	opaque := 0
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			switch {
			case a == 0:
			case r == a && g == a && b == a: // white at this alpha, premultiplied
				opaque++
			default:
				t.Fatalf("pixel %d,%d is not white on transparent: %d %d %d %d", x, y, r, g, b, a)
			}
		}
	}
	if opaque < 96*96/10 || opaque > 96*96*7/10 {
		t.Errorf("badge has %d visible pixels of %d: not a silhouette of the mark", opaque, 96*96)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Errorf("the badge's corner has alpha %d, want transparent", a)
	}
}
