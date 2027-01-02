//go:build browser

package browser

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Open in a tab draws a markdown or a text file on its own page, never its download (messaging.md, "The artifact
// viewer"): beside its request, a markdown file's Open in a tab is a link to #/attachments/<id> in a new tab with no
// way back; pressed, the new tab draws the file rendered, named from its route's headers, with Download and no Open in
// a tab of its own. The same page draws a log as numbered lines, and says so when the console knows no such file.
func TestOpenInATabDrawsADocumentOnItsPage(t *testing.T) {
	path := chromium(t)
	w := newViewerWorld(t)
	cookie := w.signIn()
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	ctx, cancel := context.WithTimeout(p.ctx, 90*time.Second)
	defer cancel()
	p.ctx = ctx
	md, log := w.files["empty-state.md"], w.files["backfill.log"]
	page := "/#/attachments/" + md
	p.navigate(w.base + "/#/approvals?request=" + w.req + "&review=" + md)
	tab := `document.querySelector('.rv-beside .vw-open-tab')`
	p.waitFor(`!!document.querySelector('.rv-beside .vw-doc .md table') && ` + tab + `.getAttribute('href') === '` + page + `' && ` + tab + `.target === '_blank' && ` +
		tab + `.rel === 'noopener noreferrer' && document.querySelector('.rv-beside .vw-download').getAttribute('href') === '/v1/attachments/` + md + `'`)
	created := chromedp.WaitNewTarget(ctx, func(info *target.Info) bool { return info.Type == "page" && strings.HasSuffix(info.URL, page) })
	if err := chromedp.Do(ctx, nativeButtonClick(`.rv-beside .vw-open-tab`)); err != nil {
		t.Fatal(err)
	}
	var id target.ID
	select {
	case id = <-created:
	case <-ctx.Done():
		t.Fatal("Open in a tab opened no tab")
	}
	tabCtx, closeTab := chromedp.NewContext(ctx, chromedp.WithTargetID(id))
	defer closeTab()
	checkPoll(tabCtx, t, `!!document.querySelector('.vw-page .vw-doc .md table') && document.querySelector('.vw-page .vw-doc .md strong').textContent === 'one of two designs' && `+
		`document.querySelector('.vw-page .vw-name').textContent === 'empty-state.md' && document.querySelector('.vw-page .vw-type').textContent === 'MD' && `+
		`!document.querySelector('.vw-page .vw-open-tab') && document.querySelector('.vw-page .vw-download').getAttribute('href') === '/v1/attachments/`+md+`'`)
	if err := chromedp.Do(tabCtx, chromedp.Navigate(w.base+"/#/attachments/"+log)); err != nil {
		t.Fatal(err)
	}
	checkPoll(tabCtx, t, `document.querySelectorAll('.vw-page .vw-lines .vw-line').length === 6 && document.querySelector('.vw-page .vw-name').textContent === 'backfill.log' && `+
		`document.querySelector('.vw-page .vw-type').textContent === 'LOG'`)
	if err := chromedp.Do(tabCtx, chromedp.Navigate(w.base+"/#/attachments/01NOSUCHFILE")); err != nil {
		t.Fatal(err)
	}
	checkPoll(tabCtx, t, `!!document.querySelector('.vw-page') && document.querySelector('.vw-page').textContent.includes('not known to the console')`)
	if errs := p.errs(); len(errs) > 0 {
		t.Fatalf("exceptions in the page: %v", errs)
	}
}
