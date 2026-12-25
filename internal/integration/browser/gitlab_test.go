//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	daemonwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestGitLabSettingsAndWorkInBrowser(t *testing.T) {
	binary := chromium(t)
	opened, err := os.ReadFile("../../daemon/work/gitlab/testdata/opened.json")
	if err != nil {
		t.Fatal(err)
	}
	closed, err := os.ReadFile("../../daemon/work/gitlab/testdata/closed.json")
	if err != nil {
		t.Fatal(err)
	}
	lists, err := os.ReadFile("../../daemon/work/gitlab/testdata/lists.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" {
			t.Error("reader attempted a write")
		}
		switch {
		case strings.HasSuffix(req.URL.Path, "/lists"):
			_, _ = w.Write(lists)
		case strings.HasSuffix(req.URL.Path, "/issues/1"):
			_, _ = w.Write([]byte(`{"iid":1,"title":"Add retry support","state":"opened","labels":["Ready"],"description":"# Retry support\n\nA safe fixture detail."}`))
		case req.URL.Query().Get("state") == "closed":
			_, _ = w.Write(closed)
		default:
			_, _ = w.Write(opened)
		}
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(dir, "gitlab.toml")
	base := server.URL + "/api/v4"
	if err := os.WriteFile(tokenFile, []byte(fmt.Sprintf("kind = %q\nurl = %q\ntoken = %q\n", "gitlab", base, "fixture-token")), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			kind, ref, name := "gitlab", "example/repo", "Example GitLab"
			encodedConfig, err := json.Marshal(protocol.TrackerConfig{URL: base, TokenFile: tokenFile, Board: "1"})
			if err != nil {
				t.Fatal(err)
			}
			config := json.RawMessage(encodedConfig)
			w.project, err = w.st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{Name: &name, TrackerKind: &kind, TrackerRef: &ref, TrackerConfig: &config}, "owner")
			if err != nil {
				t.Fatal(err)
			}
			daemonCtx, stopDaemon := context.WithCancel(t.Context())
			t.Cleanup(stopDaemon)
			w.labd(daemonCtx, daemonwork.Env{Now: func() time.Time { return now }, HTTP: server.Client()})
			cookie := w.signIn()
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(binary), chromedp.NoSandbox)
			alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer stopAlloc()
			browser, stopBrowser := chromedp.NewContext(alloc)
			defer stopBrowser()
			ctx, cancel := context.WithTimeout(browser, 60*time.Second)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
				_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/settings?section=tracker")); err != nil {
				t.Fatal(err)
			}
			eval := func(js string) {
				t.Helper()
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](js)); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](js)); err != nil {
					t.Fatalf("%s: %v", js, err)
				}
			}
			shot := func(part string) {
				t.Helper()
				dir := os.Getenv(EnvShots)
				if dir == "" {
					return
				}
				wait(`document.fonts.status==='loaded' && !document.getAnimations().some(a=>a.playState==='running' && a.effect?.getComputedTiming().iterations!==Infinity)`)
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				capture := chromedp.FullScreenshot(90)
				if part == "settings" {
					capture = chromedp.Screenshot("#settings-tracker", chromedp.NodeVisible)
				}
				image, err := chromedp.Run(ctx, capture)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "e5-"+size.name+"-"+part+".png"), image, 0644); err != nil {
					t.Fatal(err)
				}
			}
			wait(`document.querySelector('[aria-label="Tracker"]')?.value==='gitlab' && !!document.querySelector('.tracker-gitlab')`)
			wait(`document.querySelector('[aria-label="GitLab project"]').value==='example/repo' && document.querySelector('[aria-label="GitLab board"]').value==='1'`)
			eval(`Array.from(document.querySelectorAll('button')).find(b=>b.textContent==='Test connection').click()`)
			wait(`document.querySelector('.tracker-test')?.textContent.includes('4 items') && document.querySelector('.tracker-test')?.textContent.includes('Unused')`)
			eval(`Array.from(document.querySelectorAll('.tracker-seen li')).find(li=>li.textContent.startsWith('Unused')).querySelector('button').click()`)
			eval(`var row=Array.from(document.querySelectorAll('.tracker-map-row')).find(r=>r.querySelector('input').value==='unused');var category=row.querySelector('select');category.value='backlog';category.dispatchEvent(new Event('change',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && Array.from(document.querySelectorAll('.tracker-map-row')).some(r=>r.querySelector('input').value==='unused' && r.querySelector('select').value==='backlog')`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := protocol.ParseTrackerConfig("gitlab", saved.TrackerConfig)
			if err != nil || parsed.StateMap["unused"] != "backlog" {
				t.Fatalf("mapping not saved: %v", err)
			}
			wait(`document.documentElement.scrollWidth<=innerWidth`)
			shot("settings")
			eval(`location.hash='#/projects/` + w.project.ID + `/work'`)
			wait(`document.querySelector('.work')?.textContent.includes('#1') && document.querySelector('.work')?.textContent.includes('Add retry support')`)
			wait(`document.documentElement.scrollWidth<=innerWidth`)
			shot("work")
			eval(`Array.from(document.querySelectorAll('.work-card, .work tbody tr')).find(c=>c.textContent.includes('Add retry support')).click()`)
			wait(`document.querySelector('.work-sheet')?.textContent.includes('A safe fixture detail.')`)
			shot("detail")
		})
	}
}
