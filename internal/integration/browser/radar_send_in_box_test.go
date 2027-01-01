//go:build browser

package browser

import (
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// The radar's broadcast composer keeps Send inside the message box, at its bottom right corner, as an icon button
// (console-api.md, "Broadcasts in the UI"): after several lines of text it is inside the box and on screen, the text
// wraps clear of it, Ctrl+Enter asks for the confirmation too, and its accessible name says how many sessions get the
// message. With ATC_BROWSER_SHOTS set it keeps a screenshot of the box with the text typed, at a desk's, a phone's and a
// phone's landscape size in both schemes.
func TestRadarBroadcastSendInBox(t *testing.T) {
	path := chromium(t)
	for _, c := range commandCases() {
		if c.mode == "full" && c.size != "landscape" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			r := startCommandRun(t, path, newCommandWorld(t), c)
			p := r.p
			r.openRadar()
			r.openComposer()
			r.focusField(".bc-text")
			lines := []string{"Report in with a one-line status.", "Name the branch you are on.", "Say what blocks you, if anything.",
				"Do not start new work until the coordinator answers.", "Keep each answer under three lines.", "Mention the last test you ran.",
				"Say whether it passed.", "Name the next step.", "Say how long it will take.", "Ask for help early.", "Do not guess.", "Thank you."}
			for i, line := range lines {
				p.keys(line)
				if i < len(lines)-1 {
					p.keys(kb.Enter, chromedp.ModifierShift)
				}
			}
			p.waitFor(`document.querySelector('.bc-text').value.split('\n').length === ` + strconv.Itoa(len(lines)) + ` && document.querySelector('.bc-send').getAttribute('aria-label') === 'Send to 4 sessions' && !document.querySelector('.bc-send').disabled`)

			var got struct {
				Inside, OnScreen, Grown, Clear bool
				Label, Title, Text, Icon       string
				Rows                           int
			}
			p.decode(`(() => {
      const t = document.querySelector('.bc-text'), b = document.querySelector('.bc-send'), box = document.querySelector('.bc-box');
      const tr = t.getBoundingClientRect(), br = b.getBoundingClientRect();
      const pad = parseFloat(getComputedStyle(t).paddingRight);
      return {
        inside: br.left >= tr.left - 1 && br.right <= tr.right + 1 && br.top >= tr.top - 1 && br.bottom <= tr.bottom + 1 && t.parentNode === box && b.parentNode === box,
        onScreen: br.top >= 0 && br.left >= 0 && br.bottom <= innerHeight + 1 && br.right <= innerWidth + 1 && b.contains(document.elementFromPoint((br.left + br.right) / 2, (br.top + br.bottom) / 2)),
        grown: t.rows === 10 && t.scrollHeight > t.clientHeight,
        clear: pad >= br.width + (tr.right - br.right),
        label: b.getAttribute('aria-label'), title: b.title, text: b.textContent.trim(), icon: b.querySelector('svg.icon-send') ? 'send' : '',
        rows: t.rows,
      };
    })()`, &got)
			if !got.Inside || !got.OnScreen || !got.Grown || !got.Clear || got.Label != "Send to 4 sessions" || got.Title != got.Label || got.Text != "" || got.Icon != "send" {
				t.Errorf("Send in the box = %+v", got)
			}
			r.shoot("send-in-box")

			// Ctrl+Enter asks for the confirmation, as Send does.
			p.keys(kb.Enter, chromedp.ModifierCtrl)
			p.waitFor(`document.querySelector('dialog.bc-confirm[open]')`)
			if title := p.read(`document.querySelector('dialog.bc-confirm h2').textContent`); !strings.HasPrefix(title, "Send to 4 sessions") {
				t.Errorf("the confirmation after Ctrl+Enter = %q", title)
			}
			// Escape closes the dialog. In real full screen some browsers (Chrome 159) take that first Escape to leave
			// full screen instead, and the dialog never sees it: then the next one closes the dialog.
			full := p.read(`String(!!document.fullscreenElement)`) == "true"
			p.keys(kb.Escape)
			if full {
				p.waitFor(`!document.querySelector('dialog.bc-confirm') || !document.fullscreenElement`)
				if p.read(`String(!!document.querySelector('dialog.bc-confirm'))`) == "true" {
					p.keys(kb.Escape)
				}
			}
			p.waitFor(`!document.querySelector('dialog.bc-confirm')`)

			// With nothing to send, Ctrl+Enter asks for nothing, and Send is off.
			p.read(`(() => { const t = document.querySelector('.bc-text'); t.value = ''; t.dispatchEvent(new Event('input', { bubbles: true })); t.focus(); return ''; })()`)
			p.waitFor(`document.querySelector('.bc-send').disabled && document.querySelector('.bc-text').rows === 4`)
			p.keys(kb.Enter, chromedp.ModifierCtrl)
			if p.read(`String(!!document.querySelector('dialog.bc-confirm'))`) != "false" {
				t.Error("Ctrl+Enter confirmed an empty message")
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Fatal(errs)
			}
		})
	}
}
