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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	daemonwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestReviewDroppedOpenIssuesNotice(t *testing.T) {
	testCappedAPINotice(t, "github")
}

func TestReviewDroppedLowerBoundNotice(t *testing.T) {
	testCappedAPINotice(t, "jira")
}

func testCappedAPINotice(t *testing.T, kind string) {
	binary := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	ref := "example/repo"
	var config json.RawMessage
	env := daemonwork.Env{}
	if kind == "jira" {
		ref = "PRJ"
		api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			start, _ := strconv.Atoi(req.URL.Query().Get("nextPageToken"))
			issues := []map[string]any{}
			for n := start; n < start+100; n++ {
				issues = append(issues, map[string]any{"key": fmt.Sprintf("PRJ-%d", n+1), "fields": map[string]any{"summary": "Example", "status": map[string]any{"name": "Open", "statusCategory": map[string]any{"key": "new"}}}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": issues, "nextPageToken": strconv.Itoa(start + 100), "isLast": false})
		}))
		t.Cleanup(api.Close)
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		token := filepath.Join(dir, "jira.toml")
		if err := os.WriteFile(token, []byte(fmt.Sprintf("kind = %q\nurl = %q\nusername = %q\ntoken = %q\n", "jira", api.URL, "reader@example.com", "EXAMPLE_READ_TOKEN")), 0600); err != nil {
			t.Fatal(err)
		}
		config, _ = json.Marshal(map[string]any{"url": api.URL, "deployment": "cloud", "token_file": token})
		env.HTTP = api.Client()
	}
	var err error
	w.project, err = w.st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{TrackerKind: &kind, TrackerRef: &ref, TrackerConfig: &config}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	daemonCtx, stop := context.WithCancel(t.Context())
	defer stop()
	env.GitHubQuery = func(_ context.Context, _ string, vars map[string]any, out any) error {
		total := 501
		if strings.Contains(vars["filter"].(string), "is:closed") {
			total = 0
		}
		start := 0
		if cursor, ok := vars["after"].(string); ok {
			start, _ = strconv.Atoi(cursor)
		}
		var nodes []map[string]any
		end := min(start+vars["first"].(int), total)
		for n := start; n < end; n++ {
			nodes = append(nodes, map[string]any{"__typename": "Issue", "number": n + 1, "title": fmt.Sprintf("Example issue %d", n+1), "state": "OPEN", "repository": map[string]any{"nameWithOwner": "example/repo"}})
		}
		data, _ := json.Marshal(map[string]any{"search": map[string]any{"nodes": nodes, "issueCount": total, "pageInfo": map[string]any{"hasNextPage": end < total, "endCursor": strconv.Itoa(end)}}})
		return json.Unmarshal(data, out)
	}
	w.labd(daemonCtx, env)
	cookie := w.signIn()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(binary), chromedp.NoSandbox)
	alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer stopAlloc()
	browser, stopBrowser := chromedp.NewContext(alloc)
	defer stopBrowser()
	ctx, cancel := context.WithTimeout(browser, 30*time.Second)
	defer cancel()
	httpOnly := true
	if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/work"), poll(`Array.from(document.querySelectorAll('.work .note')).some(n=>n.textContent.includes('not shown'))`)); err != nil {
		t.Fatal(err)
	}
	notice, err := chromedp.Run(ctx, evaluate[string](`Array.from(document.querySelectorAll('.work .note')).find(n=>n.textContent.includes('not shown')).textContent`))
	if err != nil {
		t.Fatal(err)
	}
	expected := "1 item is not shown or not scanned. Causes: the reader limit of 500 items, a size limit, an item the reader refused, or an item that is not valid."
	if kind == "jira" {
		expected = "At least " + expected
	}
	if notice != expected {
		t.Fatalf("capped %s snapshot: notice %q, want %q", kind, notice, expected)
	}
	if dir := os.Getenv(EnvShots); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := chromedp.Do(ctx, poll(`document.fonts.status==='loaded'`)); err != nil {
			t.Fatal(err)
		}
		png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "v14-"+kind+"-omissions.png"), png, 0644); err != nil {
			t.Fatal(err)
		}
	}

}
