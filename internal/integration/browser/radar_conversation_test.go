//go:build browser

package browser

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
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
			for n := 46; n <= 150; n++ {
				r.w.fromSession(r.w.fleet["workerA"], store.MsgNotice, fmt.Sprintf("Worker note %02d", n), "")
			}
			r.pressAndWait(".conv-toggle", "expand across a gap", `document.querySelector('.conv-list')?.firstElementChild?.textContent.includes('150')`)
			p.waitFor(`document.querySelectorAll('.conv-msg').length === 20`)
			for loaded := 20; loaded < 150; {
				loaded += 20
				if loaded > 150 {
					loaded = 150
				}
				r.pressAndWait(".conv-older", "page across the gap", fmt.Sprintf(`document.querySelectorAll('.conv-msg').length === %d`, loaded))
			}
			var numbers []string
			if err := json.Unmarshal([]byte(p.read(`JSON.stringify([...document.querySelectorAll('.conv-msg .conv-body')].map(b => b.textContent.match(/\d+/)[0]))`)), &numbers); err != nil {
				t.Fatal(err)
			}
			if len(numbers) != 150 {
				t.Fatalf("got %d messages, want 150", len(numbers))
			}
			for i, n := range numbers {
				if n != fmt.Sprintf("%02d", 150-i) {
					t.Fatalf("message %d = %s", i, n)
				}
			}
			r.pressAndWait(".conv-toggle", "collapse again", `document.querySelector('.conv-toggle').getAttribute('aria-expanded') === 'false'`)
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
