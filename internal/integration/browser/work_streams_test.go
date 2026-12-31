//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"

	daemonwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A Linear project in scope without a stream is proposed above the filters; Make a stream makes one, after which the
// lanes and the radar's sectors go by stream, Dismiss puts the other one in stream_skip, the Group by choice keeps the
// Linear project lanes one click away, and Settings lists the stream, with buttons named for it (work.md, "Streams").
func TestWorkStreamsFromLinearProjects(t *testing.T) {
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
			// A paths-only stream first, so Make a stream adds the second in the owner's order.
			if _, err := w.st.CreateStream(t.Context(), w.project.ID, store.NewStream{Name: "Web", Paths: []string{"services/web/"}}, store.OwnerActor("owner")); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			t.Cleanup(stop)
			w.labd(ctx, daemonwork.Env{HTTP: client, Now: func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) }})
			cookie := w.signIn()
			p := (&terminalWorld{world: w.world}).openTerminalPage(t, binary, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "w1-streams-" + size
			p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
			p.waitFor(`document.querySelector('[data-mode="board"]')`)
			p.read(`String(__browserClick(document.querySelector('[data-mode="board"]')))`)

			// Grouped by stream: Web (empty), then each Linear project without a stream, then No stream.
			p.waitFor(`Array.from(document.querySelectorAll('.work-lane h2')).map(n=>n.textContent).join(',')==='Web,Alpha service,Beta service,No stream'`)
			p.waitFor(`document.querySelector('.work-proposals')?.textContent.startsWith('2 Linear projects have no stream')`)
			p.shoot("proposed")
			p.read(`String(__browserClick(document.querySelector('.work-proposals [data-project="00000000-0000-4000-8000-000000000002"]')))`)
			p.waitFor(`Array.from(document.querySelectorAll('.work-lane h2')).map(n=>n.textContent).join(',')==='Web,Beta service,Alpha service,No stream'`)
			p.waitFor(`document.querySelector('[data-lane="stream:beta-service"]')?.textContent.includes('OPS-1') && document.querySelector('.work-proposals')?.textContent.startsWith('1 Linear project has no stream')`)
			p.shoot("made")
			streams, err := w.st.ListStreams(t.Context(), w.project.ID)
			if err != nil || len(streams) != 2 || streams[1].Slug != "beta-service" || streams[1].ScopeKind != protocol.StreamScopeTrackerProject {
				t.Fatalf("streams = %+v, %v", streams, err)
			}

			// Dismiss, named for its Linear project, adds the other one to stream_skip and empties the line; its lane stays.
			p.waitFor(`document.querySelector('.work-proposals [data-dismiss="00000000-0000-4000-8000-000000000001"]')?.getAttribute('aria-label')==='Dismiss the Linear project Alpha service: do not propose a stream for it'`)
			p.read(`String(__browserClick(document.querySelector('.work-proposals [data-dismiss="00000000-0000-4000-8000-000000000001"]')))`)
			p.waitFor(`!document.querySelector('.work-proposals') && document.querySelector('[data-lane="project:00000000-0000-4000-8000-000000000001"]')`)
			if got, err := w.st.GetProject(t.Context(), w.project.ID); err != nil || len(got.StreamSkip) != 1 || got.StreamSkip[0] != "00000000-0000-4000-8000-000000000001" {
				t.Fatalf("stream_skip = %v, %v", got.StreamSkip, err)
			}

			// Group by assignee puts back the Linear project lanes.
			p.read(`(() => { const s = document.querySelector('[data-focus-key="work-group"]'); s.value = 'assignee'; s.dispatchEvent(new Event('change', {bubbles: true})); return 'ok'; })()`)
			p.waitFor(`Array.from(document.querySelectorAll('.work-lane h2')).map(n=>n.textContent).join(',')==='Alpha service,Beta service'`)
			p.read(`(() => { const s = document.querySelector('[data-focus-key="work-group"]'); s.value = 'stream'; s.dispatchEvent(new Event('change', {bubbles: true})); return 'ok'; })()`)
			p.waitFor(`document.querySelector('[data-lane="stream:beta-service"]')`)

			// The radar's sectors are the streams with items, then No stream.
			p.read(`String(__browserClick(document.querySelector('[data-mode="radar"]')))`)
			p.waitFor(`document.querySelectorAll('.radar-scope [role=option]').length===2 && document.querySelector('.work figcaption')?.textContent.includes('2 items in 2 groups')`)
			p.shoot("radar")

			// Settings lists both streams in order, with the Linear project's scope.
			p.navigate(w.base + "/#/projects/" + w.project.ID + "/settings?section=streams")
			p.waitFor(`Array.from(document.querySelectorAll('#settings-streams .stream-card')).map(n=>n.dataset.stream).join(',')==='web,beta-service'`)
			p.waitFor(`document.querySelector('[data-stream="beta-service"]').textContent.includes('Linear project 00000000-0000-4000-8000-000000000002')`)
			p.waitFor(`Array.from(document.querySelectorAll('[data-stream="beta-service"] button')).map(b=>b.getAttribute('aria-label')).join(',')==='Move Beta service up,Move Beta service down,Edit Beta service,Remove Beta service'`)
			p.waitFor(`document.querySelector('#settings-streams .stream-skip')?.textContent.startsWith('1 Linear project is not proposed')`)
			p.shoot("settings")
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
