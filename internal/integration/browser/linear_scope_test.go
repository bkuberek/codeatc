//go:build browser

package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"

	daemonwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/store"
)

type linearFixtureTransport func(*http.Request) (*http.Response, error)

func (f linearFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLinearWorkGroupsProjects(t *testing.T) {
	binary := chromium(t)
	client, token := linearFixtureClient(t)
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			w := newWorkWorld(t)
			w.seed(t.TempDir())
			kind, ref := "linear", ""
			rawConfig, _ := json.Marshal(map[string]any{"scope": "mine", "assigned_to_me": true, "token_file": token})
			config := json.RawMessage(rawConfig)

			var err error
			w.project, err = w.st.UpdateProject(t.Context(), w.project.ID, store.ProjectUpdate{TrackerKind: &kind, TrackerRef: &ref, TrackerConfig: &config}, "owner")
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			t.Cleanup(stop)
			w.labd(ctx, daemonwork.Env{HTTP: client, Now: func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) }})
			cookie := w.signIn()
			p := (&terminalWorld{world: w.world}).openTerminalPage(t, binary, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "e6-linear-projects-" + size
			p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
			for _, mode := range []string{"board", "list"} {
				p.waitFor(`document.querySelector('[data-mode="` + mode + `"]')`)
				p.read(`String(__browserClick(document.querySelector('[data-mode="` + mode + `"]')))`)
				p.waitFor(`document.querySelectorAll('.work-lane').length===2 && Array.from(document.querySelectorAll('.work-lane h2')).map(n=>n.textContent).join(',')==='Alpha service,Beta service'`)
				p.waitFor(`document.querySelector('[data-lane="project:00000000-0000-4000-8000-000000000002"]').textContent.includes('OPS-1')`)
				p.shoot(mode)
			}
			p.read(`String(__browserClick(document.querySelector('[data-mode="radar"]')))`)
			p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===2 && document.querySelector('.work figcaption')?.textContent.includes('2 items in 2 groups')`)
			p.shoot("radar")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}

// linearFixtureClient is a Linear API on the recorded fixtures of the Linear reader, in scope mine, and the key file
// that names it: the two projects Alpha service and Beta service, an item in each.
func linearFixtureClient(t *testing.T) (*http.Client, string) {
	t.Helper()
	fixtures := map[string][]byte{}
	for _, name := range []string{"viewer", "projects-first", "projects-last", "mine-issues", "mine-detail"} {
		b, err := os.ReadFile("../../daemon/work/linear/testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		fixtures[name] = b
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(dir, "linear.toml")
	if err := os.WriteFile(token, []byte("kind = \"linear\"\nurl = \"https://api.linear.app/graphql\"\ntoken = \"example-read-key\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: linearFixtureTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.linear.app/graphql" || req.Method != "POST" {
			return nil, errors.New("unexpected Linear destination")
		}
		var request struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			return nil, err
		}
		name := ""
		switch {
		case strings.Contains(request.Query, "CodeATCLinearViewer"):
			name = "viewer"
		case strings.Contains(request.Query, "CodeATCLinearProjects"):
			name = "projects-first"
			if request.Variables["after"] != nil {
				name = "projects-last"
			}
		case strings.Contains(request.Query, "CodeATCLinearIssue("):
			name = "mine-detail"
		case strings.Contains(request.Query, "CodeATCLinearIssues"):
			name = "mine-issues"
			state := request.Variables["filter"].(map[string]any)["state"].(map[string]any)
			if _, closed := state["in"]; closed {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":{"issues":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}`))}, nil
			}
		default:
			return nil, errors.New("unexpected Linear query")
		}
		body := append([]byte(`{"data":`), fixtures[name]...)
		body = append(body, '}')
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	return client, token
}
