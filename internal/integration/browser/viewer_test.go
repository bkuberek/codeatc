//go:build browser

package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// viewerWorld is a console with a request whose files are one of each type the artifact viewer shows, and a thread
// to the owner in which a session sent the same image twice (two versions of it).
type viewerWorld struct {
	*world
	asker  store.Session // the session that asks and sends the files
	req    string
	files  map[string]string // file name → attachment ID, the request's
	thread string
	v1, v2 string // the thread's two versions of states.png
}

// put stores a file the asker attached, as the given type, and answers its ID.
func (w *viewerWorld) put(t *testing.T, name, media string, body []byte) string {
	t.Helper()
	a, err := w.st.CreateAttachment(t.Context(), store.NewAttachment{Filename: name, MediaType: media, SizeBytes: int64(len(body)),
		SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), UploadedByKind: store.FromSession, UploadedByID: w.asker.LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.dataDir, "attachments", a.ID), body, 0o600); err != nil {
		t.Fatal(err)
	}
	return a.ID
}

// ask stores a decision the asker puts to the owner with the files given, and answers its ID.
func (w *viewerWorld) ask(t *testing.T, question string, files ...string) string {
	t.Helper()
	id := w.st.NewID()
	if _, err := w.st.CreateRequest(t.Context(), store.NewRequest{ID: id, AskerLaneID: w.asker.LaneID, AskerGeneration: w.asker.Generation,
		Kind: protocol.RequestDecision, Question: question, Options: []string{"Ship it", "Revise"},
		ExpiresAt: w.st.Now().UnixMilli() + 5*time.Hour.Milliseconds(), Attachments: files}); err != nil {
		t.Fatal(err)
	}
	return id
}

// mockPNG draws a small invented screen: a white card with a search field and rows, the rows' count telling the
// variants apart.
func mockPNG(t *testing.T, rows int, accent color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 420))
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	fill(0, 0, 640, 420, color.RGBA{242, 244, 248, 255})
	fill(40, 30, 600, 390, color.RGBA{255, 255, 255, 255})
	fill(70, 60, 300, 76, color.RGBA{30, 36, 50, 255})
	fill(70, 100, 570, 140, accent)
	fill(73, 103, 567, 137, color.RGBA{255, 255, 255, 255})
	for i := 0; i < rows; i++ {
		fill(70, 170+i*40, 90, 190+i*40, color.RGBA{45, 190, 160, 255})
		fill(104, 174+i*40, 380-i*20, 186+i*40, color.RGBA{200, 206, 218, 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// minimalPDF is a one-page PDF that says its text.
func minimalPDF(text string) []byte {
	stream := "BT /F1 24 Tf 60 700 Td (" + text + ") Tj ET"
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream), "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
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
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return []byte(b.String())
}

const viewerLog = "2027-01-01T16:02:11Z backfill start window=2026-12-30T00:00Z..2026-12-31T06:00Z\n" +
	"2027-01-01T16:02:12Z hours=30 stations=412 rows_est=51.2M\n" +
	"2027-01-01T16:14:40Z hour 01/30 done rows=1.71M dur=12m28s\n" +
	"2027-01-01T16:26:03Z hour 02/30 done rows=1.69M dur=11m23s\n" +
	"2027-01-01T16:37:51Z hour 03/30 done rows=1.70M dur=11m48s\n" +
	"2027-01-01T17:12:02Z eta=4h44m rate=1.70M/h errors=0 " + "-------------------------------------------------------------------------------- wide\n"

const viewerSpec = "### Empty state of the station picker\n\nA search that finds nothing shows **one of two designs**.\n\n" +
	"| Variant | Height | Recent stations |\n|---|---|---|\n| A | the popover's | 3 |\n| B | taller | none |\n\n- Say *station*, not *match*.\n- Keep the code in mono.\n"

const viewerHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Picker</title><style>body{font:16px system-ui;margin:24px}input{width:100%;padding:8px}</style></head>` +
	`<body><h1 id="title">Pick a station</h1><input placeholder="Search"><script>document.getElementById('title').dataset.ran='1'</script></body></html>`

func newViewerWorld(t *testing.T) *viewerWorld {
	t.Helper()
	w := &viewerWorld{world: newWorld(t), files: map[string]string{}}
	ctx := t.Context()
	now := w.st.Now().UnixMilli()
	pid := 4343
	asker, _, err := w.st.DiscoverSession(ctx, store.Discovered{MachineID: w.machineID(t), Provider: store.ProviderClaude, State: store.StateIdle,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &now, CWD: "/home/user/example", ProviderSessionID: "viewer"})
	if err != nil {
		t.Fatal(err)
	}
	w.asker = asker
	if err := os.MkdirAll(filepath.Join(w.dataDir, "attachments"), 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(name, media string, body []byte) string { return w.put(t, name, media, body) }
	var ids []string
	for _, f := range []struct {
		name, media string
		body        []byte
	}{
		{"empty-state-a.png", protocol.MediaPNG, mockPNG(t, 3, color.RGBA{37, 99, 235, 255})},
		{"empty-state.md", protocol.MediaMarkdown, []byte(viewerSpec)},
		{"report.pdf", protocol.MediaPDF, minimalPDF("Retention report")},
		{"backfill.log", protocol.MediaPlainText, []byte(viewerLog)},
		{"picker.html", protocol.MediaHTML, []byte(viewerHTML)},
	} {
		w.files[f.name] = put(f.name, f.media, f.body)
		ids = append(ids, w.files[f.name])
	}
	w.req = w.st.NewID()
	if _, err := w.st.CreateRequest(ctx, store.NewRequest{ID: w.req, AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
		Kind: protocol.RequestDecision, Question: "Which empty state should the station picker ship with?",
		Detail:  "A search that finds nothing shows one of two designs. Both are attached with the spec.",
		Options: []string{"Variant A · inline hint", "Variant B · illustrated", "Neither: revise"}, ExpiresAt: now + 5*time.Hour.Milliseconds(), Attachments: ids}); err != nil {
		t.Fatal(err)
	}
	// A thread in which the session sends the same design twice, a minute apart: two versions of one file.
	send := func(body, reply string, file string) store.Message {
		var msg store.Message
		if err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
			seq, err := tx.NextSenderSeq(ctx, store.FromSession, asker.LaneID)
			if err != nil {
				return err
			}
			msg, _, err = tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSession,
				FromID: asker.LaneID, SenderSeq: seq, Kind: store.MsgNotice, Body: body, ThreadID: reply, ReplyTo: reply})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.st.AttachToMessage(ctx, []string{file}, store.FromSession, asker.LaneID, msg.ID); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	w.v1 = put("states.png", protocol.MediaPNG, mockPNG(t, 2, color.RGBA{37, 99, 235, 255}))
	first := send("The loading state, first pass.", "", w.v1)
	w.v2 = put("states.png", protocol.MediaPNG, mockPNG(t, 5, color.RGBA{234, 88, 12, 255}))
	send("Second pass: skeleton rows instead of bars.", first.ID, w.v2)
	w.thread = first.ThreadID
	return w
}

// machineID is the machine the world's seed registered.
func (w *viewerWorld) machineID(t *testing.T) string {
	t.Helper()
	machines, err := w.st.ListMachines(t.Context(), false)
	if err != nil || len(machines) == 0 {
		t.Fatalf("machines = %v (%v)", machines, err)
	}
	return machines[0].ID
}

// The artifact viewer at a desk's and a phone's size, light and dark (proposal 0016, slice S3; messaging.md, "The
// artifact viewer"): a request's files are tiles; on a desk a tile opens the file beside the question, with the
// request's card as the rail, Fit and 100%, full screen, and every type drawn its own way (an image, a markdown
// document, a log's numbered lines, a PDF as its glyph with Open in a tab to the view route and no frame, a
// prototype in its sandboxed frame at a phone's width); a thread's file sent twice opens over the page with v1 and v2
// side by side. On a phone a tile opens the review page, whose Answer… bar answers the request from a sheet.
func TestTheArtifactViewer(t *testing.T) {
	path := chromium(t)
	w := newViewerWorld(t)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"/"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "viewer-" + size + "-" + scheme
				ctx, cancel := context.WithTimeout(p.ctx, 120*time.Second)
				defer cancel()
				p.ctx = ctx
				click := func(js string) {
					t.Helper()
					if _, err := chromedp.Run(ctx, evaluate[any](`__browserClick(`+js+`)`)); err != nil {
						t.Fatalf("click %s: %v", js, err)
					}
				}
				settled := `document.fonts.status === 'loaded' && document.getAnimations().every(a => a.playState !== 'running')`
				tile := func(name string) string {
					return `document.querySelector('.request-card[data-request="` + w.req + `"] .vw-card[data-file="` + w.files[name] + `"]')`
				}
				p.navigate(w.base + "/#/approvals?request=" + w.req)
				p.waitFor(tile("picker.html") + ` !== null && document.querySelectorAll('.request-card[data-request="` + w.req + `"] .vw-card').length === 5`)
				p.waitFor(`document.documentElement.scrollWidth <= innerWidth && ` + settled)
				p.shoot("approvals")

				if size == "phone" {
					click(tile("empty-state-a.png"))
					p.waitFor(`location.hash === '#/approvals/` + w.req + `/review/` + w.files["empty-state-a.png"] + `'`)
					p.waitFor(`(() => { const i = document.querySelector('.rv-page .vw-surface img'); return !!i && i.complete && i.naturalWidth === 640; })()`)
					p.waitFor(`document.querySelector('.rv-answer').textContent === 'Answer…' && !document.querySelector('.rv-answer').disabled && ` + settled)
					// The bar sits at the foot of the screen, above the tab bar, and the page does not scroll sideways.
					p.waitFor(`(() => { const b = document.querySelector('.rv-answer-bar').getBoundingClientRect(), tabs = document.querySelector('.tabbar'); return b.bottom <= (tabs ? tabs.getBoundingClientRect().top + 1 : innerHeight) && b.bottom > innerHeight - 200 && document.documentElement.scrollWidth <= innerWidth; })()`)
					p.shoot("review")
					click(`document.querySelector('.rv-answer')`)
					p.waitFor(`!!document.querySelector('dialog.rv-sheet-dialog[open] .req-option') && document.querySelectorAll('dialog.rv-sheet-dialog .vw-card').length === 0 && ` + settled)
					p.shoot("answer-sheet")
					if scheme == "dark" {
						// The last run answers: the sheet closes and the bar says how the request ended.
						click(`document.querySelector('dialog.rv-sheet-dialog .req-option[data-option="0"]')`)
						p.waitFor(`!document.querySelector('dialog.rv-sheet-dialog') && document.querySelector('.rv-answer').disabled && document.querySelector('.rv-answer').textContent === 'Answered: Variant A · inline hint'`)
						got, err := w.st.GetRequest(t.Context(), w.req)
						if err != nil || got.State != protocol.RequestStateAnswered {
							t.Fatalf("after the sheet's answer the request is %s (%v)", got.State, err)
						}
					} else {
						if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
							t.Fatal(err)
						}
						p.waitFor(`!document.querySelector('dialog.rv-sheet-dialog')`)
					}
				} else {
					click(tile("empty-state-a.png"))
					p.waitFor(`location.hash === '#/approvals?request=` + w.req + `&review=` + w.files["empty-state-a.png"] + `'`)
					p.waitFor(`(() => { const i = document.querySelector('.rv-beside .vw-surface img'); return !!i && i.complete && i.naturalWidth === 640; })()`)
					// The rail is the request's card with its options; the viewer takes the rest of the frame.
					p.waitFor(`document.querySelectorAll('.rv-rail .request-card .req-option').length === 3 && document.querySelector('.rv-doc').getBoundingClientRect().width > document.querySelector('.rv-rail').getBoundingClientRect().width && ` + settled)
					p.shoot("beside-image")
					click(`[...document.querySelectorAll('.rv-beside .vw-seg-btn')].find(b => b.textContent === '100%')`)
					p.waitFor(`document.querySelector('.rv-beside .vw-stage').classList.contains('zoom-100') && document.querySelector('.rv-beside .vw-surface img').getBoundingClientRect().width === 640`)
					click(`document.querySelector('.rv-beside .vw-bar [aria-label="Full screen"]')`)
					p.waitFor(`document.querySelector('.rv-beside').classList.contains('full') && Math.round(document.querySelector('.rv-beside').getBoundingClientRect().width) === innerWidth`)
					if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
						t.Fatal(err)
					}
					p.waitFor(`!document.querySelector('.rv-beside').classList.contains('full') && !!document.querySelector('.rv-beside .vw-bar [aria-label="Full screen"]')`)

					click(`document.querySelector('.rv-rail .vw-card[data-file="` + w.files["empty-state.md"] + `"]')`)
					p.waitFor(`!!document.querySelector('.rv-beside .vw-doc .md table') && document.querySelector('.rv-beside .vw-doc .md strong').textContent === 'one of two designs' && ` + settled)
					p.shoot("beside-markdown")

					click(`document.querySelector('.rv-rail .vw-card[data-file="` + w.files["backfill.log"] + `"]')`)
					p.waitFor(`document.querySelectorAll('.rv-beside .vw-lines .vw-line').length === 6 && document.querySelector('.rv-beside .vw-ln').textContent === '1'`)
					// A long line scrolls inside the lines, not the page.
					p.waitFor(`(() => { const l = document.querySelector('.rv-beside .vw-lines'); return l.scrollWidth >= l.clientWidth && document.documentElement.scrollWidth <= innerWidth && l.getBoundingClientRect().right <= document.querySelector('.rv-doc').getBoundingClientRect().right + 1; })() && ` + settled)
					p.shoot("beside-log")

					click(`document.querySelector('.rv-rail .vw-card[data-file="` + w.files["report.pdf"] + `"]')`)
					pdf := `document.querySelector('.rv-beside .vw-pdf-open')`
					p.waitFor(`!!` + pdf + ` && ` + pdf + `.getAttribute('href') === '/v1/attachments/` + w.files["report.pdf"] + `/view' && ` + pdf + `.target === '_blank' && ` +
						`!document.querySelector('.rv-doc iframe') && !!document.querySelector('.rv-beside .vw-pdf-tab .vw-thumb-glyph') && ` + settled)
					// Open in a tab opens the view route, which no page may frame.
					head, err := chromedp.Run(ctx, evaluate[string](`fetch(`+pdf+`.getAttribute('href')).then(r => r.status + ' ' + r.headers.get('content-type') + ' ' + r.headers.get('content-security-policy'))`, chromedp.EvalAwaitPromise))
					if want := "200 application/pdf sandbox; default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'"; err != nil || head != want {
						t.Fatalf("the PDF's view = %q (%v), want %q", head, err, want)
					}
					p.shoot("beside-pdf")

					click(`document.querySelector('.rv-rail .vw-card[data-file="` + w.files["picker.html"] + `"]')`)
					frame := `document.querySelector('.rv-beside iframe.vw-html')`
					p.waitFor(`!!` + frame + ` && ` + frame + `.getAttribute('sandbox') === 'allow-scripts' && ` + frame + `.getAttribute('src') === '/v1/attachments/` + w.files["picker.html"] + `/artifact'`)
					click(`[...document.querySelectorAll('.rv-beside .vw-seg-btn')].find(b => b.textContent === 'Phone')`)
					p.waitFor(`!!document.querySelector('.rv-beside .vw-device-phone') && Math.round(document.querySelector('.rv-beside iframe.vw-html').getBoundingClientRect().width) === 390 && ` + settled)
					p.shoot("beside-html")

					click(`document.querySelector('.rv-beside .vw-bar [aria-label="Close"]')`)
					p.waitFor(`location.hash === '#/approvals?request=` + w.req + `' && !document.querySelector('.rv-beside') && !!` + tile("picker.html"))
				}

				// A thread's file sent twice is one tile per message; either opens the viewer with v1 and v2, and
				// Compare shows them side by side.
				p.navigate(w.base + "/#/threads/" + w.thread)
				v2 := `document.querySelector('.message .vw-card[data-file="` + w.v2 + `"]')`
				p.waitFor(`!!` + v2 + ` && ` + v2 + `.querySelector('.vw-ver').textContent === 'v2 of 2' && ` + settled)
				click(v2)
				p.waitFor(`!!document.querySelector('dialog.vw-lightbox[open] .vw-surface img') && [...document.querySelectorAll('dialog.vw-lightbox .vw-seg[aria-label="Versions"] .vw-seg-btn')].map(b => b.textContent).join() === 'v1,v2'`)
				click(`[...document.querySelectorAll('dialog.vw-lightbox .vw-chip')].find(b => b.textContent === 'Compare')`)
				p.waitFor(`(() => { const f = document.querySelectorAll('dialog.vw-lightbox .vw-compare figure'); return f.length === 2 && f[0].querySelector('figcaption').textContent.startsWith('v1') && f[1].classList.contains('current') && [...f].every(x => { const i = x.querySelector('img'); return i.complete && i.naturalWidth === 640; }); })() && ` + settled)
				p.waitFor(`(() => { const d = document.querySelector('dialog.vw-lightbox').getBoundingClientRect(); return d.width <= innerWidth && d.height <= innerHeight; })()`)
				p.shoot("lightbox-compare")
				click(`[...document.querySelectorAll('dialog.vw-lightbox .vw-seg-btn')].find(b => b.textContent === 'v1')`)
				p.waitFor(`document.querySelector('dialog.vw-lightbox .vw-surface img').getAttribute('src') === '/v1/attachments/` + w.v1 + `' && document.querySelector('dialog.vw-lightbox .vw-viewer').dataset.file === '` + w.v1 + `'`)
				if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
					t.Fatal(err)
				}
				p.waitFor(`!document.querySelector('dialog.vw-lightbox')`)
				if errs := p.errs(); len(errs) > 0 {
					t.Fatalf("exceptions in the page: %v", errs)
				}
			})
		}
	}
}
