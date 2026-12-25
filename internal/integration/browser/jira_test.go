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
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	daemonwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestJiraSettingsAndWorkInBrowser(t *testing.T) {
	binary := chromium(t)
	first, err := os.ReadFile("../../daemon/work/jira/testdata/cloud_first.json")
	if err != nil {
		t.Fatal(err)
	}
	last, err := os.ReadFile("../../daemon/work/jira/testdata/cloud_last.json")
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/ex/jira/example-cloud-id/rest/api/3/search/jql" {
			t.Error("unexpected Jira API request")
			http.Error(w, "invalid", 400)
			return
		}
		if r.URL.Query().Get("nextPageToken") == "" {
			_, _ = w.Write(first)
		} else {
			_, _ = w.Write(last)
		}
	}))
	t.Cleanup(api.Close)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(dir, "jira.toml")
	apiBase := api.URL + "/ex/jira/example-cloud-id"
	if err := os.WriteFile(tokenFile, []byte(fmt.Sprintf("kind = %q\nurl = %q\nusername = %q\ntoken = %q\n", "jira", apiBase, "reader@example.com", "EXAMPLE_READ_TOKEN")), 0600); err != nil {
		t.Fatal(err)
	}

	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			kind, ref, name := "jira", "PRJ", "Example Jira"
			configBytes, _ := json.Marshal(map[string]any{"url": apiBase, "token_file": tokenFile, "deployment": "cloud"})
			config := json.RawMessage(configBytes)
			w.project, err = w.st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{Name: &name, TrackerKind: &kind, TrackerRef: &ref, TrackerConfig: &config}, "owner")
			if err != nil {
				t.Fatal(err)
			}
			daemonCtx, stopDaemon := context.WithCancel(t.Context())
			t.Cleanup(stopDaemon)
			w.labd(daemonCtx, daemonwork.Env{HTTP: api.Client()})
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
				if err := os.WriteFile(filepath.Join(dir, "e4-"+size.name+"-"+part+".png"), image, 0644); err != nil {
					t.Fatal(err)
				}
			}
			wait(`document.querySelector('[aria-label="Tracker"]')?.value==='jira' && !!document.querySelector('.tracker-jira')`)
			wait(`document.querySelector('[aria-label="Jira project key"]').value==='PRJ' && document.querySelector('[aria-label="Jira deployment"]').value==='cloud'`)
			eval(`Array.from(document.querySelectorAll('button')).find(b=>b.textContent==='Test connection').click()`)
			wait(`document.querySelector('.tracker-test')?.textContent.includes('6 items')`)
			eval(`Array.from(document.querySelectorAll('.tracker-seen li')).find(li=>li.textContent.startsWith('Waiting')).querySelector('button').click()`)
			eval(`var row=Array.from(document.querySelectorAll('.tracker-map-row')).find(r=>r.querySelector('input').value==='waiting');var category=row.querySelector('select');category.value='backlog';category.dispatchEvent(new Event('change',{bubbles:true}));document.querySelector('.settings-save button[type="submit"]').click()`)
			wait(`document.querySelector('.settings-save').classList.contains('hidden') && Array.from(document.querySelectorAll('.tracker-map-row')).some(r=>r.querySelector('input').value==='waiting' && r.querySelector('select').value==='backlog')`)
			saved, err := w.st.GetProject(t.Context(), w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := protocol.ParseTrackerConfig("jira", saved.TrackerConfig)
			if err != nil || parsed.URL != apiBase || parsed.TokenFile != tokenFile || parsed.Deployment != "cloud" || parsed.StateMap["waiting"] != "backlog" {
				t.Fatalf("Jira config did not round trip: %v", err)
			}
			wait(`document.documentElement.scrollWidth<=innerWidth`)
			shot("settings")
			eval(`location.hash='#/projects/` + w.project.ID + `/work'`)
			wait(`document.querySelector('.work')?.textContent.includes('PRJ-1') && document.querySelector('.work')?.textContent.includes('Ready example')`)
			wait(`document.documentElement.scrollWidth<=innerWidth`)
			shot("work")
		})
	}
}
