//go:build browser

package browser

import (
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/chromedp/chromedp"
	"testing"
)

func TestRadarConversationDisclosure(t *testing.T) {
	path := chromium(t)
	for _, c := range commandCases() {
		if c.mode != "normal" || c.scheme != "light" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := startCommandRun(t, path, newCommandWorld(t), c)
			r.openRadar()
			r.pin("workerA")
			p := r.p
			p.waitFor(`document.querySelector('.conv-list')?.firstElementChild?.textContent.includes('45')`)
			r.pressAndWait(".conv-toggle", "collapse", `document.querySelector('.conv-toggle').getAttribute('aria-expanded') === 'false' && document.querySelector('[id^=conv-content-]').hidden`)
			r.w.fromSession(r.w.fleet["workerA"], store.MsgNotice, "Latest while collapsed", "")
			p.read(`localStorage.setItem("lab-ui-sessions-view", JSON.stringify({view: "list"})), ""`)
			p.do(chromedp.Reload())
			r.openRadar()
			r.pin("workerA")
			p.waitFor(`document.querySelector('.conv-toggle')?.getAttribute('aria-expanded') === 'false' && document.querySelector('[id^=conv-content-]').hidden`)
			r.pressAndWait(".conv-toggle", "expand and catch up", `document.querySelector('.conv-list')?.firstElementChild?.textContent.includes('Latest while collapsed') && !document.querySelector('[id^=conv-content-]').hidden`)
			r.w.fromSession(r.w.fleet["workerA"], store.MsgNotice, "Newest live message", "")
			p.waitFor(`document.querySelector('.conv-list')?.firstElementChild?.textContent.includes('Newest live message')`)
			r.shoot("conversation-disclosure")
		})
	}
}
