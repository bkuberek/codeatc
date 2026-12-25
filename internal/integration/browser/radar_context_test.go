//go:build browser

package browser

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func TestRadarContextAndActions(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	w.seedRadar()
	project, err := w.st.GetProjectBySlug(t.Context(), "harbor")
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := w.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: project.ID, Live: true})
	if err != nil {
		t.Fatal(err)
	}
	var idle store.Session
	for i, s := range sessions {
		pct := float64(35)
		if s.State == store.StateIdle {
			idle = s
			pct = 80
		}
		if i == 0 {
			pct = 100
		}
		used, window := int64(pct*1000), int64(100000)
		if _, err := w.st.RecordSessionUsage(t.Context(), store.SessionUsage{LaneID: s.LaneID, Generation: s.Generation, TakenAt: w.st.Now().UnixMilli(), Provider: s.Provider, MachineID: s.MachineID,
			Source: store.SourceTranscript, ContextUsedTokens: &used, ContextWindowTokens: &window, ContextPct: &pct}); err != nil {
			t.Fatal(err)
		}
	}
	if idle.LaneID == "" {
		t.Fatal("no idle fixture")
	}
	pid, started := 9001, w.st.Now().UnixMilli()
	observed, _, err := w.st.DiscoverSession(t.Context(), store.Discovered{MachineID: idle.MachineID, ProjectID: project.ID, Provider: store.ProviderCodex, State: store.StateIdle,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started, TmuxSocket: "/tmp/tmux-1000/observed", TmuxTarget: "alpha:@2.%2"})
	if err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "radar-context-" + size + "-" + scheme
				p.navigate(w.base + "/#/")
				p.waitFor(`document.querySelector('[data-view="radar"]')`)
				p.read(`String(document.querySelector('[data-view="radar"]').click())`)
				p.waitFor(`document.querySelector('.radar-options')?.textContent.includes('context 80%')`)
				p.read(`String(delete LabAPI.clearInput)`)
				selectItem := func(id string) {
					t.Helper()
					p.read(`String(document.querySelector('.radar-item[data-blip="` + id + `"]').click())`)
					p.waitFor(`document.querySelector('.radar-card:not(.hidden)')`)
					p.read(`(()=>{const toggle=document.querySelector('.radar-panel-toggle');if(toggle.getAttribute('aria-expanded')==='false')toggle.click();return 'ok';})()`)
				}
				selectItem(idle.LaneID)
				p.waitFor(`document.querySelector('.radar-card').textContent.includes('80%')`)
				if p.read(`String(!!document.querySelector('.radar-card [aria-label="Clear input"]'))`) != "false" {
					t.Fatal("clear shown without capability")
				}
				p.waitFor(`document.querySelector('.radar-card [aria-label="Message"] svg') && document.querySelector('.radar-card [aria-label="Terminal"] svg')`)
				if got := p.read(`document.querySelector('.radar-card [aria-label="Terminal"]').getAttribute('href')`); !strings.Contains(got, "/terminal?lane=") {
					t.Fatal(got)
				}
				if err := chromedp.Do(p.ctx, chromedp.Focus(chromedp.CSS(`.radar-card [aria-label="Message"]`)), chromedp.KeyEvent(kb.Enter)); err != nil {
					t.Fatal(err)
				}
				p.waitFor(`document.querySelector('dialog.modal')`)
				p.read(`String(document.querySelector('dialog.modal').close())`)
				p.shoot("context-actions")
				// X6 is supplied by another feature: exercise this card's capability and confirmation boundary without a pane daemon.
				p.read(`(()=>{window.clearCalls=[];LabAPI.clearInput=(lane,observed)=>{clearCalls.push({lane,observed});return Promise.resolve({cleared:'draft'});};return 'ok';})()`)
				selectItem(idle.LaneID)
				p.waitFor(`document.querySelector('.radar-card [aria-label="Clear input"] svg')`)
				p.read(`String(document.querySelector('.radar-card [aria-label="Clear input"]').click())`)
				p.waitFor(`document.querySelector('dialog[aria-label="Clear input"]')`)
				p.read(`String(document.querySelector('dialog.modal form').requestSubmit())`)
				p.waitFor(`window.clearCalls.length===1 && document.querySelector('.toasts')?.textContent.includes('Cleared: draft')`)
				selectItem(observed.LaneID)
				p.read(`String(document.querySelector('.radar-card [aria-label="Clear input"]').click())`)
				p.waitFor(`document.querySelector('#confirm-text') && document.querySelector('dialog.modal button[type=submit]').disabled`)
				p.shoot("observed-confirmation")
				p.read(`(()=>{const input=document.querySelector('#confirm-text');input.value='` + observedMachineName(t, w, observed) + `';input.dispatchEvent(new Event('input'));document.querySelector('dialog.modal form').requestSubmit();return 'ok';})()`)
				p.waitFor(`window.clearCalls.length===2 && window.clearCalls[1].observed===true`)
				p.waitFor(`!document.querySelector('dialog.modal')`)
				p.read(`(()=>{LabAPI.clearInput=()=>Promise.reject(new Error('Session is not idle'));return 'ok';})()`)
				selectItem(idle.LaneID)
				p.read(`String(document.querySelector('.radar-card [aria-label="Clear input"]').click())`)
				p.waitFor(`document.querySelector('dialog.modal')`)
				p.read(`String(document.querySelector('dialog.modal form').requestSubmit())`)
				p.waitFor(`document.querySelector('dialog.modal .form-error')?.textContent.includes('not idle')`)
				p.shoot("clear-refused")
				p.read(`String(document.querySelector('dialog.modal').close())`)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatal(errs)
				}
			})
		}
	}
}

func observedMachineName(t *testing.T, w *world, s store.Session) string {
	t.Helper()
	machine, err := w.st.GetMachine(t.Context(), s.MachineID)
	if err != nil {
		t.Fatal(err)
	}
	return machine.Name
}
