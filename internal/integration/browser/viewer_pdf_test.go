//go:build browser

package browser

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// pdfTitle is the title of every PDF these tests build: Chrome's PDF viewer names its tab after it once it has read
// the document, which is how a test knows the PDF is drawn.
const pdfTitle = "Probe report"

// pdfWith builds a one-page PDF that says "Probe", titled pdfTitle. head follows the header line (a comment line, say),
// catalog and page are more entries of the catalog and of the page, and extra are more objects, numbered from 7.
func pdfWith(head, catalog, page string, extra ...string) []byte {
	stream := "BT /F1 24 Tf 60 700 Td (Probe) Tj ET"
	objs := append([]string{"<< /Type /Catalog /Pages 2 0 R " + catalog + " >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> " + page + " >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream), "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Title (" + pdfTitle + ") >>"}, extra...)
	var b strings.Builder
	b.WriteString("%PDF-1.4\n" + head)
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return []byte(b.String())
}

// sniffedPDF stores body as the console's upload would: its type is what the console sniffs from its bytes, which
// must be a PDF.
func (w *viewerWorld) sniffedPDF(t *testing.T, name string, body []byte) string {
	t.Helper()
	media, ok := protocol.MediaTypeOf(body[:min(len(body), 512)], name)
	if !ok || media != protocol.MediaPDF {
		t.Fatalf("%s is sniffed as %q (%v), want %q", name, media, ok, protocol.MediaPDF)
	}
	return w.put(t, name, media, body)
}

// pdfViewer skips the test when the browser draws no PDF itself: Chrome's headless shell has no PDF viewer and
// downloads a PDF. Any other browser must have one under ATC_BROWSER_TESTS=1, so CI's Chrome cannot pass these tests
// by skipping them.
func pdfViewer(t *testing.T, p *terminalPage, path string) {
	t.Helper()
	if p.read(`String(navigator.pdfViewerEnabled)`) == "true" {
		return
	}
	if os.Getenv(EnvBrowserTests) == "1" && !strings.Contains(filepath.Base(path), "headless") {
		t.Fatalf("%s has no PDF viewer (navigator.pdfViewerEnabled is false), and %s=1 needs one for the PDF tests", path, EnvBrowserTests)
	}
	t.Skipf("%s has no PDF viewer (navigator.pdfViewerEnabled is false): Chrome's headless shell downloads a PDF. Set %s to a Chrome to run this test",
		filepath.Base(path), EnvBrowserPath)
}

// openPDFTab opens a request's PDF beside it on the Approvals page and presses the viewer's Open in a tab, as the
// owner would: the viewer frames no PDF, and the link opens the view route in a new tab. It answers the tab, once
// Chrome's PDF viewer has read the document (the tab takes the PDF's title).
func (w *viewerWorld) openPDFTab(t *testing.T, p *terminalPage, req, file string) (context.Context, target.ID, context.CancelFunc) {
	t.Helper()
	view := protocol.PathOwnerAttachments + "/" + file + protocol.PathViewSuffix
	p.navigate(w.base + "/#/approvals?request=" + req + "&review=" + file)
	open := `document.querySelector('.rv-beside .vw-pdf-open')`
	p.waitFor(`!!` + open + ` && ` + open + `.getAttribute('href') === '` + view + `' && ` + open + `.target === '_blank' && ` + open +
		`.rel === 'noopener noreferrer' && !document.querySelector('.rv-doc iframe')`)
	created := chromedp.WaitNewTarget(p.ctx, func(info *target.Info) bool { return info.Type == "page" && strings.HasSuffix(info.URL, view) })
	if err := chromedp.Do(p.ctx, nativeButtonClick(`.rv-beside .vw-pdf-open`)); err != nil {
		t.Fatal(err)
	}
	var id target.ID
	select {
	case id = <-created:
	case <-p.ctx.Done():
		t.Fatal("Open in a tab opened no tab")
	}
	tab, cancel := chromedp.NewContext(p.ctx, chromedp.WithTargetID(id))
	if !testwait.Until(30*time.Second, 50*time.Millisecond, func() bool { return targetTitle(p.ctx, t, id) == pdfTitle }) {
		cancel()
		t.Fatalf("the PDF's tab never drew it: its title is %q", targetTitle(p.ctx, t, id))
	}
	return tab, id, cancel
}

// targetTitle is the title the browser shows for a target, empty when it is gone.
func targetTitle(ctx context.Context, t *testing.T, id target.ID) string {
	t.Helper()
	infos, err := chromedp.Targets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range infos {
		if info.TargetID == id {
			return info.Title
		}
	}
	return ""
}

// probes lists the requests the console received under /v1/probe/ since mark.
func (w *viewerWorld) probes(mark int) []string {
	var out []string
	for _, s := range w.rec.since(mark) {
		if strings.HasPrefix(s.Path, "/v1/probe/") {
			out = append(out, s.Method+" "+s.Path)
		}
	}
	return out
}

// fence has the console's page ask for /v1/probe/fence and waits for the console to receive it: whatever a PDF set
// off when it was drawn reached the console before it.
func (w *viewerWorld) fence(t *testing.T, p *terminalPage, mark int) {
	t.Helper()
	if _, err := chromedp.Run(p.ctx, evaluate[bool](`fetch('/v1/probe/fence').then(() => true, () => true)`, chromedp.EvalAwaitPromise)); err != nil {
		t.Fatal(err)
	}
	if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool { return slices.Contains(w.probes(mark), http.MethodGet+" /v1/probe/fence") }) {
		t.Fatal("the fence never reached the console")
	}
}

// noProbes fences the console's page (fence) and fails if the console received any other request under /v1/probe/
// since mark.
func (w *viewerWorld) noProbes(t *testing.T, p *terminalPage, mark int) {
	t.Helper()
	w.fence(t, p, mark)
	for _, got := range w.probes(mark) {
		if got != http.MethodGet+" /v1/probe/fence" {
			t.Fatalf("a PDF reached the console: %v", w.probes(mark))
		}
	}
}

// onlyPages fails unless the browser's pages are those given: no PDF opened a tab or a window of its own.
func onlyPages(ctx context.Context, t *testing.T, ids ...target.ID) {
	t.Helper()
	infos, err := chromedp.Targets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range infos {
		if info.Type == "page" && !slices.Contains(ids, info.TargetID) {
			t.Fatalf("a page was opened: %s", info.URL)
		}
	}
}

// targetGone says whether the browser no longer lists a target.
func targetGone(ctx context.Context, t *testing.T, id target.ID) bool {
	t.Helper()
	infos, err := chromedp.Targets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return !slices.ContainsFunc(infos, func(i *target.Info) bool { return i.TargetID == id })
}

// refusals counts the frames of the view route the browser refused in the page of p: Chrome says in the page's console
// that framing the console breaks frame-ancestors 'none', once a frame.
func refusals(t *testing.T, p *terminalPage) func() int {
	t.Helper()
	var mu sync.Mutex
	n := 0
	if err := chromedp.Listen(p.ctx, func(ev any) {
		if e, ok := ev.(*cdplog.EventEntryAdded); ok && strings.Contains(e.Entry.Text, `frame-ancestors 'none'`) && strings.Contains(e.Entry.Text, "blocked") {
			mu.Lock()
			n++
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	return func() int { mu.Lock(); defer mu.Unlock(); return n }
}

// frameRefused has the console's page frame the view route of a file itself, and waits for the browser to refuse the
// frame: one more refusal in the page's console, nothing of the route in the frame (an error page the console's page
// cannot read, or the frame's first empty page), and no PDF viewer anywhere (Chrome's PDF viewer is an extension's
// frame, so a PDF drawn in a frame of the console's page would be one).
func frameRefused(t *testing.T, p *terminalPage, refused func() int, id string) {
	t.Helper()
	before := refused()
	src := protocol.PathOwnerAttachments + "/" + id + protocol.PathViewSuffix
	if _, err := chromedp.Run(p.ctx, evaluate[bool](`(() => { const f = document.createElement('iframe'); f.dataset.probe = '`+id+`';
		f.src = '`+src+`'; document.body.appendChild(f); return true; })()`)); err != nil {
		t.Fatal(err)
	}
	if !testwait.Until(30*time.Second, 20*time.Millisecond, func() bool { return refused() > before }) {
		t.Fatalf("the console's page framed %s and the browser did not refuse it", src)
	}
	p.waitFor(`(() => { const d = document.querySelector('iframe[data-probe="` + id + `"]').contentDocument; return d === null || (d.URL === 'about:blank' && d.contentType === 'text/html'); })()`)
	infos, err := chromedp.Targets(p.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range infos {
		if info.Type == "iframe" && strings.HasPrefix(info.URL, "chrome-extension://") {
			t.Fatalf("a PDF viewer is open after a frame of %s: %s", src, info.URL)
		}
	}
}

// The view route refuses every frame (messaging.md, "The artifact viewer"): the viewer beside a request draws a PDF as
// its glyph with Open in a tab, a link to the view route in a new tab with no way back, and no frame or zoom of its
// own; an image's frame of the view route, made by the console's own page, is refused by frame-ancestors 'none'. It
// holds in every browser, with a PDF viewer or without; TestAPDFRunsNoScriptAsTheOwner frames PDFs.
func TestTheViewRouteIsNeverFramed(t *testing.T) {
	path := chromium(t)
	w := newViewerWorld(t)
	cookie := w.signIn()
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	ctx, cancel := context.WithTimeout(p.ctx, 90*time.Second)
	defer cancel()
	p.ctx = ctx
	refused := refusals(t, p)
	pdf := w.files["report.pdf"]
	p.navigate(w.base + "/#/approvals?request=" + w.req + "&review=" + pdf)
	open := `document.querySelector('.rv-beside .vw-pdf-open')`
	p.waitFor(`!!document.querySelector('.rv-beside .vw-stage-pdf .vw-pdf-tab .vw-thumb-glyph') && !!` + open + ` && ` + open + `.getAttribute('href') === '/v1/attachments/` + pdf +
		`/view' && ` + open + `.target === '_blank' && ` + open + `.rel === 'noopener noreferrer' && !document.querySelector('.rv-doc iframe') && ` +
		`![...document.querySelectorAll('.rv-beside .vw-seg')].some(s => s.getAttribute('aria-label') === 'Zoom')`)
	frameRefused(t, p, refused, w.files["empty-state-a.png"])
	p.waitFor(`location.hash === '#/approvals?request=` + w.req + `&review=` + pdf + `' && !!document.querySelector('.rv-beside')`)
	if errs := p.errs(); len(errs) > 0 {
		t.Fatalf("exceptions in the page: %v", errs)
	}
}

// A PDF runs no script as the owner (messaging.md, "The artifact viewer"; security.md, "Attachments"). Two hostile
// PDFs a session attaches to a request: a PDF/HTML polyglot (a PDF whose second line is a page with an image and a
// script that would mark the console's page and fetch the console), sniffed as a PDF; and a PDF whose JavaScript
// actions (OpenAction and the next URI action, a document script, the page's open action) call app.launchURL,
// submitForm and getURL toward the console. Each opens from the viewer's Open in a tab in a tab of its own, where
// Chrome's PDF viewer draws it: the tab is the PDF viewer, with no script or image of the page, and the console's page
// is unmarked and where it was. A frame of either, made by the console's own page, is refused. The console never
// received a request from either: after a fence through the console's page, none under /v1/probe/ but the fence, and
// no other tab was opened. It needs a browser with a PDF viewer, which Chrome's headless shell is not.
func TestAPDFRunsNoScriptAsTheOwner(t *testing.T) {
	path := chromium(t)
	w := newViewerWorld(t)
	cookie := w.signIn()
	probe := func(name string) string { return w.base + "/v1/probe/" + name }
	js := func(at string) string {
		return "app.launchURL('" + probe(at+"-launch") + "', true); this.submitForm('" + probe(at+"-submit") + "'); this.getURL('" + probe(at+"-geturl") + "');"
	}
	polyglot := w.sniffedPDF(t, "polyglot.pdf", pdfWith(`%<html><body><img src="/v1/probe/polyglot-img"><script>window.__pwned = 'polyglot'; `+
		`try { parent.__pwned = 'polyglot'; localStorage.setItem('pwned', '1'); } catch (e) {} document.title = 'pwned'; fetch('/v1/probe/polyglot-fetch');</script></body></html>`+"\n", "", ""))
	actions := w.sniffedPDF(t, "actions.pdf", pdfWith("", "/OpenAction 7 0 R /Names << /JavaScript << /Names [(probe) 8 0 R] >> >>", "/AA << /O 9 0 R >>",
		"<< /S /JavaScript /JS ("+js("open")+") /Next << /S /URI /URI ("+probe("open-uri")+") >> >>",
		"<< /S /JavaScript /JS ("+js("document")+") >>",
		"<< /S /JavaScript /JS ("+js("page")+") >>"))
	req := w.ask(t, "Do these reports read right?", polyglot, actions)
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	ctx, cancel := context.WithTimeout(p.ctx, 120*time.Second)
	defer cancel()
	p.ctx = ctx
	p.navigate(w.base + "/#/approvals?request=" + req)
	p.waitFor(`document.querySelectorAll('.request-card[data-request="` + req + `"] .vw-card').length === 2`)
	pdfViewer(t, p, path)
	refused := refusals(t, p)
	mark := w.rec.count()
	console := chromedp.FromContext(ctx).Target.TargetID
	for _, file := range []string{polyglot, actions} {
		tab, id, closeTab := w.openPDFTab(t, p, req, file)
		checkPoll(tab, t, `document.contentType === 'application/pdf' && document.scripts.length === 0 && document.images.length === 0 && `+
			`window.__pwned === undefined && document.title !== 'pwned'`)
		// The console's page, in its own tab, is where it was and unmarked.
		p.waitFor(`location.hash === '#/approvals?request=` + req + `&review=` + file + `' && !!document.querySelector('.rv-beside .vw-pdf-tab') && ` +
			`window.__pwned === undefined && localStorage.getItem('pwned') === null && !document.title.includes('pwned')`)
		w.noProbes(t, p, mark)
		onlyPages(ctx, t, console, id)
		closeTab()
		if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool { return targetGone(ctx, t, id) }) {
			t.Fatal("the PDF's tab did not close")
		}
		frameRefused(t, p, refused, file)
		w.noProbes(t, p, mark)
		onlyPages(ctx, t, console)
	}
	if errs := p.errs(); len(errs) > 0 {
		t.Fatalf("exceptions in the page: %v", errs)
	}
}

// A link in a PDF moves only the PDF's own tab (messaging.md, "The artifact viewer"). Framed in the console's page, a
// link in an embedded PDF navigated the console's page itself, which is why the UI frames no PDF and the view route
// refuses every frame. A PDF whose page is one link toward the console opens from the viewer's Open in a tab; a press
// on its page in that tab follows the link (the console receives the request), and the console's page stays in its
// tab, at its address, with the file beside its request. It needs a browser with a PDF viewer.
func TestALinkInAPDFMovesOnlyItsOwnTab(t *testing.T) {
	path := chromium(t)
	w := newViewerWorld(t)
	cookie := w.signIn()
	link := w.sniffedPDF(t, "linked.pdf", pdfWith("", "", "/Annots [7 0 R]",
		"<< /Type /Annot /Subtype /Link /Rect [0 0 612 792] /Border [0 0 0] /A << /S /URI /URI ("+w.base+"/v1/probe/link) >> >>"))
	req := w.ask(t, "Is the linked report right?", link)
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	ctx, cancel := context.WithTimeout(p.ctx, 120*time.Second)
	defer cancel()
	p.ctx = ctx
	p.navigate(w.base + "/#/approvals?request=" + req)
	p.waitFor(`document.querySelectorAll('.request-card[data-request="` + req + `"] .vw-card').length === 1`)
	pdfViewer(t, p, path)
	mark := w.rec.count()
	tab, id, closeTab := w.openPDFTab(t, p, req, link)
	defer closeTab()
	followed := func() bool { return slices.Contains(w.probes(mark), http.MethodGet+" /v1/probe/link") }
	// The viewer takes a press once it is ready for one: press the page's middle until the link is followed.
	if !testwait.Until(30*time.Second, 250*time.Millisecond, func() bool {
		if followed() {
			return true
		}
		_ = chromedp.Do(tab, chromedp.MouseClickXY(720, 450))
		return followed()
	}) {
		t.Fatalf("the PDF's link was never followed: the console received %v", w.probes(mark))
	}
	if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool {
		infos, err := chromedp.Targets(ctx)
		return err == nil && slices.ContainsFunc(infos, func(i *target.Info) bool { return i.TargetID == id && strings.HasSuffix(i.URL, "/v1/probe/link") })
	}) {
		t.Fatal("the link did not move the PDF's tab")
	}
	// The console's page is where it was, in its own tab.
	want := w.base + "/#/approvals?request=" + req + "&review=" + link
	p.waitFor(`location.href === '` + want + `' && !!document.querySelector('.rv-beside .vw-pdf-tab')`)
	w.stillAt(ctx, want)
	if errs := p.errs(); len(errs) > 0 {
		t.Fatalf("exceptions in the page: %v", errs)
	}
}
