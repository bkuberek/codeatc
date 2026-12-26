//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/console/checkouts"
	"github.com/bkuberek/codeatc/internal/console/logins"
	"github.com/bkuberek/codeatc/internal/daemon/clone/clonehost"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// checkoutGitEnv is an environment for Git that reads no configuration of the user running the tests.
func checkoutGitEnv(t *testing.T) []string {
	t.Helper()
	return []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com"}
}

// checkoutRemote is a bare repository at <dir>/example/acme.git with one commit.
func checkoutRemote(t *testing.T, env []string) string {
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

// checkoutMachine is beta, enrolled through a join token with the feature checkouts, its home a directory of the
// test's own; beat sends a report that names its home and the checkouts.
type checkoutMachine struct {
	store.Machine
	home  string
	host  *clonehost.Host
	beat  func(checked ...protocol.CheckoutStatus)
	ready func() bool
}

func (w *world) enrollCheckoutMachine(cookie *http.Cookie, env []string) checkoutMachine {
	t := w.t
	t.Helper()
	status, body := w.ownerCall(cookie, http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: "beta"})
	var created protocol.JoinTokenCreated
	if status != http.StatusCreated || json.Unmarshal([]byte(body), &created) != nil {
		t.Fatalf("join token = %d %s", status, body)
	}
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: w.base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(t.Context(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: w.st.NewID(), Name: "beta", OS: "linux", Arch: "amd64", LabdVersion: "0.17.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	client := anonymous.WithIdentity(got.MachineID, got.Credential)
	opened, err := client.OpenSession(t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.17.0", Features: []string{protocol.FeatureCheckouts},
		Manifest: protocol.Manifest{Hostname: "beta", OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "user")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	beat := func(checked ...protocol.CheckoutStatus) {
		t.Helper()
		report := protocol.ResourceReport{
			IntervalMs: 10000,
			Machine: protocol.MachineReport{Cores: 8, MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30,
				MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal},
				Volumes: []protocol.Volume{{Path: home, Roles: []string{protocol.VolumeRoleHome, protocol.VolumeRoleWorktrees}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}}},
			Providers: []protocol.ProviderInfo{},
			Capacity:  protocol.Capacity{Available: true, Reasons: []string{}},
			Checkouts: checked,
		}
		if _, err := client.Heartbeat(t.Context(), protocol.HeartbeatRequest{Epoch: opened.Epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: &report}); err != nil {
			t.Fatal(err)
		}
	}
	beat()
	host := clonehost.Serve(t, client, opened.Epoch, "beta", home, env)
	m, err := w.st.GetMachine(t.Context(), got.MachineID)
	if err != nil {
		t.Fatal(err)
	}
	return checkoutMachine{Machine: m, home: home, host: host, beat: beat}
}

// TestTheCheckoutsInABrowser proves the checkouts of console-api.md, "Checkouts in the UI", at a desk's and a phone's
// size in both schemes: the Repositories panel of the project's Settings page names each repository's path for every
// machine and where it came from, and each machine's path and state; Clone here clones a missing checkout through
// atcd's real clone handler and shows the outcome; and the machine's page lists its checkouts. With ATC_BROWSER_SHOTS
// set it keeps a screenshot of each step.
func TestTheCheckoutsInABrowser(t *testing.T) {
	path := chromium(t)
	shots := os.Getenv(EnvShots)
	for _, size := range []struct {
		name          string
		width, height int64
		mobile        bool
	}{{"desk", 1440, 1000, false}, {"phone", 390, 844, true}} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				w := newWorld(t, logins.New(), checkouts.New())
				cookie := w.signIn()
				env := checkoutGitEnv(t)
				remote := checkoutRemote(t, env)
				beta := w.enrollCheckoutMachine(cookie, env)
				ctx0 := t.Context()
				p, err := w.st.CreateProject(ctx0, store.NewProject{Slug: "acme", Name: "Acme", Repositories: []store.NewRepository{
					{Slug: "acme", RepoURL: remote},
					{Slug: "docs", RepoURL: "git@github.com:example/acme-docs.git"},
					{Slug: "tools", RepoURL: "git@github.com:example/tools.git"},
				}}, "owner")
				if err != nil {
					t.Fatal(err)
				}
				repo := func(slug string) store.Repository {
					r, err := w.st.FindRepository(ctx0, p.ID, slug)
					if err != nil {
						t.Fatal(err)
					}
					return r
				}
				acme, docs, tools := repo("acme"), repo("docs"), repo("tools")
				docsPath := filepath.Join(beta.home, "development", "acme", "docs")
				if err := w.st.SetRepositoryCheckout(ctx0, docs.ID, beta.ID, docsPath, "owner"); err != nil {
					t.Fatal(err)
				}
				if _, err := w.st.SetRepositoryCheckoutPath(ctx0, tools.ID, "~/src/tools", "owner"); err != nil {
					t.Fatal(err)
				}
				acmePath := filepath.Join(beta.home, "development", "example", "acme")
				toolsPath := filepath.Join(beta.home, "src", "tools")
				beta.beat(
					protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: acme.ID, Path: acmePath, State: protocol.CheckoutMissing, CheckedAgeMs: 4000},
					protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: docs.ID, Path: docsPath, State: protocol.CheckoutReady, CheckedAgeMs: 4000},
					protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: tools.ID, Path: toolsPath, State: protocol.CheckoutDifferentRemote, CheckedAgeMs: 4000},
				)

				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox)
				alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer cancelAlloc()
				browser, cancelBrowser := chromedp.NewContext(alloc)
				defer cancelBrowser()
				ctx, cancel := context.WithTimeout(browser, 120*time.Second)
				defer cancel()
				read := func(js string) string {
					t.Helper()
					out, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
					if err != nil {
						t.Fatalf("%s: %v", js, err)
					}
					return out
				}
				waitFor := func(js string) {
					t.Helper()
					deadline := time.Now().Add(30 * time.Second)
					for read(`String(Boolean(`+js+`))`) != "true" {
						if time.Now().After(deadline) {
							t.Fatalf("waiting for %s; the page: %q", js, read(`document.body.innerText.slice(0, 4000)`))
						}
						time.Sleep(50 * time.Millisecond)
					}
				}
				shot := func(step string) {
					t.Helper()
					if shots == "" {
						return
					}
					buf, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
					if err == nil {
						_ = os.MkdirAll(shots, 0o755)
						err = os.WriteFile(filepath.Join(shots, "checkouts-"+size.name+"-"+scheme+"-"+step+".jpg"), buf, 0o644)
					}
					if err != nil {
						t.Error(err)
					}
				}
				httpOnly := true
				if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
						Width: size.width, Height: size.height, DeviceScaleFactor: 1, Mobile: size.mobile}); err != nil {
						return err
					}
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{
						{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/projects/"+p.ID+"/settings?section=repositories")); err != nil {
					t.Fatal(err)
				}

				// The Repositories panel: each repository's path for every machine, and each machine's.
				waitFor(`document.querySelectorAll('.checkout-row').length === 6 && document.querySelector('button[aria-label="Clone here on beta"]')`)
				text := read(`[...document.querySelectorAll('.checkouts')].map(c => c.innerText).join('\n---\n')`)
				for _, want := range []string{
					"~/development/example/acme", "from the URL", "~/src/tools", "set for every machine",
					acmePath, docsPath, toolsPath, "(own path)", "No path yet",
					"Missing", "Ready", "Different remote", "Not checked",
				} {
					if !strings.Contains(text, want) {
						t.Errorf("the Repositories panel lacks %q:\n%s", want, text)
					}
				}
				if got := read(`String(document.querySelectorAll('button[aria-label^="Clone here"]').length)`); got != "1" {
					t.Errorf("%s Clone here buttons, want 1 (the missing checkout only)", got)
				}
				if got := read(`String(document.documentElement.scrollWidth <= window.innerWidth)`); got != "true" {
					t.Error("the Settings page scrolls sideways")
				}
				shot("settings")

				// Clone here: atcd's handler clones the bare remote into beta's path, and the row says so. The trusted
				// click waits until the button is centred and is what the page hits at its centre (no sticky bar over
				// it, no scroll under way), and is pressed again only while the page shows no clone yet.
				const cloneButton = `button[aria-label="Clone here on beta"]`
				hit := `(b => { if (!b || b.disabled) return false; const r = b.getBoundingClientRect();
					return r.width > 0 && document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2) === b; })(document.querySelector('` + cloneButton + `'))`
				started := `!document.querySelector('` + cloneButton + `') || document.querySelector('` + cloneButton + `').disabled ||
					[...document.querySelectorAll('.checkout-clone')].some(e => e.textContent !== '')`
				deadline := time.Now().Add(30 * time.Second)
				for read(`String(Boolean(`+started+`))`) != "true" {
					if time.Now().After(deadline) {
						t.Fatal("Clone here never took the click")
					}
					read(`(b => { if (b) b.scrollIntoView({block: 'center'}); return ''; })(document.querySelector('` + cloneButton + `'))`)
					if read(`String(Boolean(`+hit+`))`) == "true" {
						if err := chromedp.Do(ctx, chromedp.Click(cloneButton)); err != nil {
							t.Fatal(err)
						}
					}
					time.Sleep(100 * time.Millisecond)
				}
				waitFor(`[...document.querySelectorAll('.checkout-clone')].some(e => e.textContent === 'Cloned.')`)
				if got := read(`String(document.querySelectorAll('button[aria-label^="Clone here"]').length)`); got != "0" {
					t.Errorf("%s Clone here buttons after the clone, want none", got)
				}
				if _, err := os.Stat(filepath.Join(acmePath, ".git")); err != nil {
					t.Fatalf("the clone left no checkout: %v", err)
				}
				if beta.host.Rechecks() == 0 {
					t.Error("the handler did not ask for a check after the clone")
				}
				shot("cloned")

				// atcd's next report shows it ready; the machine's page lists its checkouts.
				beta.beat(
					protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: acme.ID, Path: acmePath, State: protocol.CheckoutReady, CheckedAgeMs: 1000},
					protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: docs.ID, Path: docsPath, State: protocol.CheckoutReady, CheckedAgeMs: 1000},
					protocol.CheckoutStatus{ProjectID: p.ID, RepositoryID: tools.ID, Path: toolsPath, State: protocol.CheckoutDifferentRemote, CheckedAgeMs: 1000},
				)
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/machines/"+beta.ID)); err != nil {
					t.Fatal(err)
				}
				waitFor(`document.querySelectorAll('.checkouts-panel:not(.hidden) .checkout-row').length === 3`)
				panel := read(`document.querySelector('.checkouts-panel').innerText`)
				for _, want := range []string{"acme / acme", "acme / docs", "acme / tools", acmePath, "Ready", "Different remote"} {
					if !strings.Contains(panel, want) {
						t.Errorf("the Checkouts panel lacks %q:\n%s", want, panel)
					}
				}
				if strings.Contains(panel, "Missing") || read(`String(document.querySelectorAll('.checkouts-panel button[aria-label^="Clone here"]').length)`) != "0" {
					t.Errorf("a ready checkout still offers Clone here:\n%s", panel)
				}
				if got := read(`String(document.documentElement.scrollWidth <= window.innerWidth)`); got != "true" {
					t.Error("the machine's page scrolls sideways")
				}
				if err := chromedp.Do(ctx, chromedp.ScrollIntoView(`.checkouts-panel`)); err != nil {
					t.Fatal(err)
				}
				shot("machine")
			})
		}
	}
}
