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
				p.read(`(()=>{window.clearInputAPI=LabAPI.clearInput;return 'ok';})()`)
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
				p.waitFor(`document.querySelector('dialog.modal[open]')`)
				p.read(`String(document.querySelector('dialog.modal[open]').close())`)
				p.waitFor(`!document.querySelector('dialog.modal')`)
				p.shoot("context-actions")
				// Exercise retained clear UI with a synthetic enabled capability and HTTP replies.
				p.read(`(()=>{
                  LabAPI.clearInput=window.clearInputAPI;
                  const nativeSessions=LabAPI.sessions;
                  LabAPI.sessions=(...args)=>nativeSessions(...args).then(r=>{r.sessions.forEach(s=>s.clear_input=true);return r;});
                  window.clearCalls=[];window.clearReply={cleared:'draft'};window.clearStatus=200;
                  window.nativeFetch=window.fetch;
                  window.fetch=(input,init)=>{
                    const url=new URL(input,location.href);
                    if(url.pathname.startsWith('/v1/panes/') && url.pathname.endsWith('/clear')) {
                      clearCalls.push({url:url.pathname+url.search,method:init.method,body:init.body,credentials:init.credentials});
                      return Promise.resolve(new Response(JSON.stringify(clearReply),{status:clearStatus,headers:{'Content-Type':'application/json'}}));
                    }
                    return nativeFetch(input,init);
                  };
                  return 'ok';
                })()`)
				p.read(`(()=>{const label=[...document.querySelectorAll('label')].find(l=>l.textContent.includes('Show ended'));label.querySelector('input').click();return 'ok';})()`)
				clearDialog := `dialog.modal[open][aria-label="Clear input"]`
				openClear := func(id string) {
					t.Helper()
					p.waitFor(`!document.querySelector('dialog.modal')`)
					selectItem(id)
					p.waitFor(`document.querySelector('.radar-card [aria-label="Clear input"] svg')`)
					p.read(`String(document.querySelector('.radar-card [aria-label="Clear input"]').click())`)
					p.waitFor(`document.querySelector('` + clearDialog + `')`)
				}
				submitClear := func() {
					t.Helper()
					p.read(`String(document.querySelector('` + clearDialog + ` form').requestSubmit())`)
				}
				openClear(idle.LaneID)
				submitClear()
				p.waitFor(`window.clearCalls.length===1 && !document.querySelector('dialog.modal')`)
				p.waitFor(`document.querySelector('.toasts')?.lastElementChild?.textContent==='Cleared: draft'`)
				if got := p.read(`clearCalls[0].url+'|'+clearCalls[0].method+'|'+clearCalls[0].body+'|'+clearCalls[0].credentials`); got != "/v1/panes/"+idle.LaneID+"/clear|POST|{}|same-origin" {
					t.Fatal(got)
				}

				p.read(`String(window.clearReply={cleared:''})`)
				openClear(idle.LaneID)
				submitClear()
				p.waitFor(`window.clearCalls.length===2 && !document.querySelector('dialog.modal')`)
				p.waitFor(`document.querySelector('.toasts')?.lastElementChild?.textContent==='Input is empty.'`)

				p.read(`String(window.clearReply={cleared:'draft'})`)
				openClear(observed.LaneID)
				p.waitFor(`document.querySelector('` + clearDialog + ` #confirm-text') && document.querySelector('` + clearDialog + ` button[type=submit]').disabled`)
				p.shoot("observed-confirmation")
				p.read(`(()=>{const input=document.querySelector('` + clearDialog + ` #confirm-text');input.value='` + observedMachineName(t, w, observed) + `';input.dispatchEvent(new Event('input'));return 'ok';})()`)
				submitClear()
				p.waitFor(`window.clearCalls.length===3 && !document.querySelector('dialog.modal')`)
				if got := p.read(`clearCalls[2].url`); got != "/v1/panes/"+observed.LaneID+"/clear?confirm=observed" {
					t.Fatal(got)
				}

				p.read(`(()=>{window.clearReply={error:{code:'busy',message:'Session is not idle'}};window.clearStatus=409;return 'ok';})()`)
				openClear(idle.LaneID)
				submitClear()
				p.waitFor(`window.clearCalls.length===4 && document.querySelector('` + clearDialog + ` .form-error')?.textContent.includes('not idle')`)
				p.shoot("clear-refused")
				p.read(`String(document.querySelector('` + clearDialog + `').close())`)
				p.waitFor(`!document.querySelector('dialog.modal')`)
				p.waitFor(`LabAPI.clearInput===window.clearInputAPI`)
				p.read(`String(window.fetch=window.nativeFetch)`)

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
