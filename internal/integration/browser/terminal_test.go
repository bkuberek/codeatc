//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// terminalWorld is the console with a reachable machine beta, whose atcd names the features given, and a managed
// session on it with a pane on the console's tmux server. No atcd attaches: the page keeps trying, and its bars are
// what the test reads.
type terminalWorld struct {
	*world
	beta    store.Machine
	session store.Session
	client  *link.Client

	mu        sync.Mutex
	delivered []protocol.FileDeliveryItem
}

func newTerminalWorld(t *testing.T, features string) *terminalWorld {
	t.Helper()
	w := &terminalWorld{world: newWorld(t)}
	ctx, st := t.Context(), w.st
	grant, err := st.CreateJoinGrant(ctx, store.JoinGrant{ID: st.NewID(), SecretDigest: "s-beta", MachineName: "beta", CreatedBy: "owner",
		ExpiresAt: st.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	credential := strings.Repeat("T", 42) + "E"
	m, err := st.RegisterMachine(ctx, store.Registration{GrantID: grant.ID, SecretDigest: "s-beta", MachineID: st.NewID(), Name: "beta",
		OS: "linux", Arch: "amd64", LabdVersion: "0.4.0", CredentialDigest: protocol.Digest(credential)})
	if err != nil {
		t.Fatal(err)
	}
	manifest := json.RawMessage(`{"hostname":"beta","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":[` + features + `]}`)
	if m, err = st.OpenMachineSession(ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.4.0", Manifest: manifest}); err != nil {
		t.Fatal(err)
	}
	w.beat(m, 40<<30, true)
	w.beta = m
	s, _, err := st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: st.NewID(), MachineID: m.ID, Provider: store.ProviderClaude,
		Role: store.RoleWorker, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	if w.session, _, err = st.ApplyLaunchStarted(ctx, store.LaunchStarted{LaunchID: *s.LaunchID, PID: 4321, ProcessStartedAt: st.Now().UnixMilli(),
		TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "atc-beta-worker-1:@1.%1"}); err != nil {
		t.Fatal(err)
	}
	client, err := link.New(link.ServerLink{URL: w.base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	w.client = client.WithIdentity(m.ID, credential)
	return w
}

// terminalPage is one browser on the terminal page, at a size and in a scheme.
type terminalPage struct {
	t      *testing.T
	ctx    context.Context
	shots  string
	prefix string
	errs   func() []string
}

// openTerminalPage starts a browser at the size and scheme, signs it in, and opens the page at the path.
func (w *terminalWorld) openTerminalPage(t *testing.T, path, size, scheme string, cookie *network.Cookie) *terminalPage {
	t.Helper()
	width, height, mobile := int64(1440), int64(900), false
	if size == "phone" {
		width, height, mobile = 390, 844, true
	}
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox,
		chromedp.WindowSize(int(width), int(height)))
	alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	t.Cleanup(cancelAlloc)
	ctx, cancel := chromedp.NewContext(alloc)
	t.Cleanup(cancel)
	var mu sync.Mutex
	var errs []string
	if _, err := tracePage(ctx); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Listen(ctx, func(ev any) {
		if e, ok := ev.(*cdpruntime.EventExceptionThrown); ok {
			mu.Lock()
			d := e.ExceptionDetails
			text := d.Text
			if d.Exception != nil {
				text += " " + d.Exception.Description
			}
			errs = append(errs, fmt.Sprintf("%s:%d %s", d.URL, d.LineNumber, text))
			mu.Unlock()
		}
	}); err != nil {
		t.Fatal(err)
	}
	emulate := chromedp.EmulateViewport(width, height)
	if mobile {
		emulate = chromedp.EmulateViewport(width, height, chromedp.EmulateMobile, chromedp.EmulateScale(2))
	}
	httpOnly := true
	if err := chromedp.Do(ctx, emulate, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}},
		}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
			Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &terminalPage{t: t, ctx: ctx, shots: shots, prefix: "terminal-" + size + "-" + scheme, errs: func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(errs)
	}}
}

func (p *terminalPage) navigate(url string) {
	p.t.Helper()
	if err := chromedp.Do(p.ctx, chromedp.Navigate(url)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *terminalPage) read(js string) string {
	p.t.Helper()
	out, err := chromedp.Run(p.ctx, evaluate[string](js))
	if err != nil {
		p.t.Fatalf("%s: %v", js, err)
	}
	return out
}

func (p *terminalPage) waitFor(js string) {
	p.t.Helper()
	checkPoll(p.ctx, p.t, js)
}

func (p *terminalPage) shoot(name string) {
	if p.shots == "" {
		return
	}
	buf, err := chromedp.Run(p.ctx, chromedp.FullScreenshot(100))
	if err == nil {
		err = os.WriteFile(filepath.Join(p.shots, p.prefix+"-"+name+".png"), buf, 0o644)
	}
	if err != nil {
		p.t.Error(err)
	}
}

// fitted says the terminal's rows fit inside the screen's padding: xterm.js's fit reads the screen's CSS height,
// which must not count the padding, or the last row hides under what follows the screen.
const fitted = `(() => { const box = document.querySelector('.term-screen'), rows = box.querySelector('.xterm-screen');
  return rows.getBoundingClientRect().bottom <= box.getBoundingClientRect().bottom - parseFloat(getComputedStyle(box).paddingBottom) + 0.5; })()`

// keyBar lists the visible buttons of the key bar, in order.
const keyBar = `[...document.querySelectorAll('.term-keys > button')].filter((b) => !b.classList.contains('hidden') && b.offsetParent !== null).map((b) => b.getAttribute('aria-label') || b.textContent).join(',')`

// The terminal page at a desk's and a phone's size, light and dark: Copy is in the key bar at the foot of the page,
// after Enter and before Paste, and not in the top bar; read-only, the key bar keeps Copy alone.
func TestTheTerminalPageInABrowser(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals"`)
	cookie := w.signIn()
	page := w.base + "/terminal?lane=" + w.session.LaneID
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := w.openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.navigate(w.base + "/#/sessions/" + w.session.LaneID)
				p.waitFor(`document.querySelector('.btn-row a[href*="/terminal?lane="]')`)
				if got := p.read(`String(!!document.querySelector('[aria-label="Clear input"]'))`); got != "true" {
					t.Fatal("session page omits enabled Clear input")
				}
				p.shoot("clear-enabled-session")
				p.navigate(page)
				p.waitFor(`document.querySelector('.term-keys') && document.querySelector('.term-title').textContent.includes('beta')`)
				if got := p.read(`String(!!document.querySelector('[aria-label="Clear input"]'))`); got != "true" {
					t.Fatal("terminal page omits enabled Clear input")
				}
				p.shoot("clear-enabled-terminal")
				keys := p.read(keyBar)
				if !strings.Contains(keys, "Enter,Copy,Paste") {
					t.Errorf("the key bar = %s, want Copy then Paste after Enter", keys)
				}
				if got := p.read(`[...document.querySelectorAll('.term-bar button')].map((b) => b.getAttribute('aria-label') || b.textContent).join(',')`); strings.Contains(got, "Copy") {
					t.Errorf("the top bar still has Copy: %s", got)
				}
				// The key bar is at the foot of the page, below the screen.
				if got := p.read(`String(document.querySelector('.term-keys').getBoundingClientRect().top >= document.querySelector('.term-screen').getBoundingClientRect().bottom - 1)`); got != "true" {
					t.Error("the key bar is not below the screen")
				}
				// A phone's key bar scrolls sideways: the shot shows its end, where Copy, Paste and the file buttons are.
				p.read(`String(document.querySelector('.term-keys').scrollLeft = document.querySelector('.term-keys').scrollWidth)`)
				p.shoot("control")

				p.navigate(page + "&ro=1")
				p.waitFor(`document.querySelector('.term-title').textContent.includes('beta') && document.querySelector('.term-keys button:not(.hidden)')`)
				if got := p.read(keyBar); got != "Copy" {
					t.Errorf("read-only, the key bar = %q, want Copy alone", got)
				}
				p.waitFor(`document.querySelector('.term-bar [aria-label="Take control"] .icon-unlock') !== null && document.querySelector('.term-bar [aria-label="Take control"]').title === 'Take control'`)
				p.shoot("read-only")
				if errs := p.errs(); len(errs) > 0 {
					t.Errorf("page errors: %v", errs)
				}
			})
		}
	}
}

// atcd stands in for beta's atcd: it reads desired state, fetches each file delivery's files over the link as atcd
// does (so the machine route answers them), checks their sizes, and reports the paths typed. It heartbeats, so the
// machine stays reachable.
func (w *terminalWorld) atcd(ctx context.Context) {
	done := map[string]bool{}
	var seq int64
	go func() {
		beat := time.Now()
		for ctx.Err() == nil {
			if time.Since(beat) > 2*time.Second {
				_, _ = w.client.Heartbeat(ctx, protocol.HeartbeatRequest{Epoch: w.beta.Epoch, Protocol: protocol.Version, Nonce: protocol.NewULID()})
				beat = time.Now()
			}
			d, err := w.client.Desired(ctx, w.beta.Epoch, 0)
			for _, item := range d.FileDeliveries {
				if err != nil || done[item.DeliveryID] {
					continue
				}
				var total int64
				fetched := true
				for _, f := range item.Files {
					var buf strings.Builder
					if w.client.DownloadAttachment(ctx, w.beta.Epoch, f.ID, &buf, protocol.MaxAttachmentBytes) != nil || int64(buf.Len()) != f.SizeBytes {
						fetched = false
					}
					total += f.SizeBytes
				}
				if !fetched {
					continue
				}
				seq++
				ev, err := protocol.NewEvent(seq, protocol.NewULID(), protocol.EventTerminalFilesDelivered, time.Now().UnixMilli(), item.LaneID, item.Generation,
					protocol.TerminalFilesDelivered{DeliveryID: item.DeliveryID, FileCount: len(item.Files), TotalBytes: total})
				if err != nil {
					continue
				}
				if reply, err := w.client.Upload(ctx, protocol.UploadRequest{Epoch: w.beta.Epoch, Events: []protocol.Event{ev}}); err != nil || len(reply.Rejected) > 0 {
					seq--
					continue
				}
				done[item.DeliveryID] = true
				w.mu.Lock()
				w.delivered = append(w.delivered, item)
				w.mu.Unlock()
			}
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
}

// deliveries is how many file deliveries the stand-in atcd has reported typed.
func (w *terminalWorld) deliveries() []protocol.FileDeliveryItem {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.delivered)
}

// pngFile writes a small PNG for the file inputs.
func pngFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	data := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), make([]byte, 200)...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// transfer is the script of a DataTransfer that holds a PNG and a markdown file, as a paste or a drop carries them.
const transfer = `(() => { const dt = new DataTransfer();
  dt.items.add(new File([new Uint8Array([0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a,0,0,0,13,0x49,0x48,0x44,0x52,1,2,3])], 'pasted.png', {type: 'image/png'}));
  dt.items.add(new File(['# Notes\n'], 'notes.md', {type: 'text/markdown'}));
  return dt; })()`

// The terminal page's files at a desk's and a phone's size, light and dark: Add photo with the file picker, an image
// pasted into the page and files dropped on the screen each go up, the stand-in atcd fetches them, and the page says
// they were typed. A paste of text sends nothing. An atcd without terminal_files turns the buttons off with the reason.
func TestTheTerminalPagesFilesInABrowser(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals","terminal_files"`)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	w.atcd(ctx)
	cookie := w.signIn()
	photo := pngFile(t, "IMG_0042.png")
	page := w.base + "/terminal?lane=" + w.session.LaneID
	note := `document.querySelector('.term-files').textContent`
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				p := w.openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "terminal-files-" + size + "-" + scheme
				p.navigate(page)
				p.waitFor(`document.querySelector('.term-title').textContent.includes('beta')`)
				p.waitFor(`[...document.querySelectorAll('.term-keys button')].some((b) => (b.getAttribute('aria-label') || b.textContent) === 'Add photo' && !b.disabled)`)
				if keys := p.read(keyBar); !strings.HasPrefix(keys, "Esc,") || !strings.HasSuffix(keys, "Enter,Copy,Paste,Add photo,Add file") {
					t.Errorf("the key bar = %s", keys)
				}
				before := len(w.deliveries())
				p.waitFor(fitted)

				// Add photo: the phone's camera or library, here the file picker.
				if err := chromedp.Do(p.ctx, chromedp.SetUploadFiles(chromedp.CSS(`input[type=file][accept="image/*"]`), []string{photo})); err != nil {
					t.Fatal(err)
				}
				p.waitFor(note + `.startsWith('Typed 1 path.')`)
				// The line of the files takes its room from the screen: the terminal is refitted above it.
				p.waitFor(fitted + ` && document.querySelector('.term-screen').getBoundingClientRect().bottom <= document.querySelector('.term-files').getBoundingClientRect().top + 0.5`)
				p.read(`String(document.querySelector('.term-keys').scrollLeft = document.querySelector('.term-keys').scrollWidth)`)
				p.shoot("photo-typed")

				// A pasted image and its note, then the same dropped on the screen.
				p.read(`String(document.dispatchEvent(new ClipboardEvent('paste', {clipboardData: ` + transfer + `, bubbles: true, cancelable: true})))`)
				p.waitFor(`window.lastNote !== ` + note + ` && ` + note + `.startsWith('Typed 2 paths.')`)
				p.read(`String(window.lastNote = ` + note + ` + ' (paste)')`)
				p.read(`String(document.querySelector('.term-screen').dispatchEvent(new DragEvent('drop', {dataTransfer: ` + transfer + `, bubbles: true, cancelable: true})))`)
				deadline := time.Now().Add(15 * time.Second)
				for len(w.deliveries()) < before+3 && time.Now().Before(deadline) {
					time.Sleep(100 * time.Millisecond)
				}
				got := w.deliveries()[before:]
				if len(got) != 3 || len(got[0].Files) != 1 || got[0].Files[0].Filename != "IMG_0042.png" || len(got[1].Files) != 2 ||
					got[1].Files[0].MediaType != protocol.MediaPNG || got[1].Files[1].MediaType != protocol.MediaMarkdown || len(got[2].Files) != 2 {
					t.Fatalf("the deliveries = %+v", got)
				}
				for _, d := range got {
					if d.LaneID != w.session.LaneID || !d.TmuxConsole || d.TmuxTarget != "atc-beta-worker-1:@1.%1" {
						t.Errorf("a delivery's pane = %+v", d)
					}
				}
				p.waitFor(note + `.startsWith('Typed 2 paths.')`)
				p.shoot("dropped")

				// A paste of text is text: nothing goes up.
				p.read(`String(document.dispatchEvent(new ClipboardEvent('paste', {clipboardData: (() => { const dt = new DataTransfer(); dt.setData('text/plain', 'hello'); return dt; })(), bubbles: true, cancelable: true})))`)
				time.Sleep(1500 * time.Millisecond)
				if n := len(w.deliveries()); n != before+3 {
					t.Errorf("a paste of text sent files: %d deliveries", n-before)
				}
				// Too many files are refused in the page, before anything goes up.
				p.read(`String(document.querySelector('.term-screen').dispatchEvent(new DragEvent('drop', {dataTransfer: (() => { const dt = new DataTransfer(); for (let i = 0; i < 6; i++) dt.items.add(new File(['x'], i + '.txt', {type: 'text/plain'})); return dt; })(), bubbles: true, cancelable: true})))`)
				p.waitFor(note + `.includes('at most 5 files')`)
				p.shoot("too-many")

				// Read-only, the buttons hide and a drop sends nothing.
				p.navigate(page + "&ro=1")
				p.waitFor(`document.querySelector('.term-title').textContent.includes('beta') && document.querySelector('.term-keys button:not(.hidden)')`)
				if got := p.read(keyBar); got != "Copy" {
					t.Errorf("read-only, the key bar = %q", got)
				}
				p.read(`String(document.querySelector('.term-screen').dispatchEvent(new DragEvent('drop', {dataTransfer: ` + transfer + `, bubbles: true, cancelable: true})))`)
				time.Sleep(1500 * time.Millisecond)
				if n := len(w.deliveries()); n != before+3 {
					t.Error("a read-only page sent files")
				}
				if errs := p.errs(); len(errs) > 0 {
					t.Errorf("page errors: %v", errs)
				}
			})
		}
	}

	// An atcd that does not name terminal_files: the buttons are off, and their title says why.
	if _, err := w.st.OpenMachineSession(t.Context(), w.beta.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.3.0",
		Manifest: json.RawMessage(`{"hostname":"beta","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":["terminals"]}`)}); err != nil {
		t.Fatal(err)
	}
	p := w.openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.prefix = "terminal-files-desk-light"
	p.navigate(page)
	p.waitFor(`[...document.querySelectorAll('.term-keys button')].some((b) => (b.getAttribute('aria-label') || b.textContent) === 'Add file' && b.title.includes('upgrade'))`)
	if got := p.read(`String([...document.querySelectorAll('.term-keys button')].filter((b) => (b.getAttribute('aria-label') || b.textContent).startsWith('Add ')).every((b) => b.disabled))`); got != "true" {
		t.Error("the buttons are on for an atcd without terminal_files")
	}
	p.shoot("unsupported")
}

// socketSpy wraps the page's WebSocket before it loads: window.sockets holds every socket the page opened, a socket
// opened while window.blockSockets is true goes to a port where nothing listens (so it fails, as a reconnect does
// while the network is down), and window.typed holds what the page sent, as text.
const socketSpy = `(() => { const WS = window.WebSocket; window.sockets = []; window.blockSockets = false; window.typed = [];
  const Spy = function (url, protocols) {
    const ws = new WS(window.blockSockets ? 'ws://127.0.0.1:9/' : url, protocols);
    const send = ws.send.bind(ws);
    ws.send = (data) => { window.typed.push(typeof data === 'string' ? data : new TextDecoder().decode(data)); send(data); };
    window.sockets.push(ws);
    return ws;
  };
  Spy.prototype = WS.prototype;
  Object.assign(Spy, {CONNECTING: 0, OPEN: 1, CLOSING: 2, CLOSED: 3});
  window.WebSocket = Spy; })()`

// The compose line on a phone while the socket reconnects: a line sent then is kept in the line, nothing is typed,
// and a toast says the line was not sent (a phone hides the top bar's status), instead of clearing a line that went nowhere. Once the page is attached
// again the same line sends, its text then its Enter, and the line is cleared. Light and dark.
func TestTheTerminalComposeLineKeepsALineWhileReconnecting(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals"`)
	cookie := w.signIn()
	for _, scheme := range []string{"light", "dark"} {
		t.Run("phone-"+scheme, func(t *testing.T) {
			p := w.openTerminalPage(t, path, "phone", scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "terminal-compose-phone-" + scheme
			if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(390, 844, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(2)),
				chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: socketSpy})
					return err
				})); err != nil {
				t.Fatal(err)
			}
			p.navigate(w.base + "/terminal?lane=" + w.session.LaneID)
			const status = `document.querySelector('.term-status').textContent`
			if err := chromedp.Do(p.ctx, poll(`document.querySelector('.term-compose-input') && `+status+` === 'Attached'`)); err != nil {
				t.Fatalf("%v; page errors: %v; html: %.600s", err, p.errs(), p.read(`document.documentElement.outerHTML`))
			}

			// The socket drops (the page hears 1006, as when the network goes; the real socket is closed quietly, since its
			// closing handshake would wait on a relay that has no atcd), and every reconnect fails until the test lets one through.
			p.read(`(() => { window.blockSockets = true; const ws = window.sockets[window.sockets.length - 1], dropped = ws.onclose;
  ws.onclose = null; ws.close(); dropped({code: 1006}); return ''; })()`)
			p.waitFor(status + `.startsWith('Connection lost.')`)
			// Every toast the page shows from here on, to count a note after it has gone.
			p.read(`(() => { window.typed = []; window.notes = 1; window.toasted = [];
  new MutationObserver((records) => records.forEach((r) => r.addedNodes.forEach((n) => { if (n.classList && n.classList.contains('toast')) window.toasted.push(n.textContent); })))
    .observe(document.body, {childList: true, subtree: true}); return ''; })()`)
			notSent := `window.toasted.filter((t) => t.startsWith('Not connected: the line was not sent.')).length >= window.notes`
			line := `document.querySelector('.term-compose-input').value`
			p.read(`(() => { document.querySelector('.term-compose-input').value = 'run the tests';
  document.querySelector('.term-compose button').click(); return ''; })()`)
			// Send acts at once: the line is kept (or was cleared) by the time the click returns.
			if got := p.read(line); got != "run the tests" {
				t.Errorf("the compose line = %q after Send while reconnecting, want the line kept", got)
			}
			p.waitFor(notSent)
			p.shoot("kept")
			// Enter on the line does the same.
			p.read(`(() => { window.notes = 2; document.querySelector('.term-compose-input').dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true})); return ''; })()`)
			if got := p.read(line); got != "run the tests" {
				t.Errorf("the compose line = %q after Enter while reconnecting, want the line kept", got)
			}
			p.waitFor(notSent)
			if got := p.read(`JSON.stringify(window.typed)`); got != "[]" {
				t.Errorf("typed while reconnecting: %s", got)
			}

			// Attached again, the line sends: its text, then its Enter, and the line is cleared.
			p.read(`String(window.blockSockets = false)`)
			p.waitFor(status + ` === 'Attached'`)
			p.read(`(() => { window.typed = []; document.querySelector('.term-compose button').click(); return ''; })()`)
			p.waitFor(`window.typed.join('').includes('run the tests') && window.typed[window.typed.length - 1] === '\r'`)
			if got := p.read(line); got != "" {
				t.Errorf("the compose line = %q after a send while attached, want it cleared", got)
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Errorf("page errors: %v", errs)
			}
		})
	}
}

// inputSpy holds the pane view's input requests in the page until the test settles them: window.inputs has each
// request's body, and window.settle(status, body) answers the oldest one still out.
const inputSpy = `(() => { const real = window.fetch; window.inputs = []; const out = [];
  window.fetch = (url, init) => {
    if (!String(url).includes('/input')) return real(url, init);
    window.inputs.push(init && init.body);
    return new Promise((done) => out.push(done));
  };
  window.settle = (status, body) => { out.shift()(new Response(body || null, {status, headers: body ? {'Content-Type': 'application/json'} : {}})); return ''; }; })()`

// The pane view at a desk's and a phone's size: a double tap on Send (or Enter, then Send) while the first send is out
// types the text once, Send is off until the console answers, a failed send keeps the text and says why, and a send
// that went clears it.
func TestThePaneViewSendsALineOnce(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals"`)
	cookie := w.signIn()
	for _, size := range []string{"desk", "phone"} {
		t.Run(size, func(t *testing.T) {
			p := w.openTerminalPage(t, path, size, "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
			p.prefix = "pane-send-" + size
			if err := chromedp.Do(p.ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: inputSpy})
				return err
			})); err != nil {
				t.Fatal(err)
			}
			p.navigate(w.base + "/#/sessions/" + w.session.LaneID + "/pane")
			p.waitFor(`document.querySelector('form.pane-input') && document.querySelector('h1').textContent.includes('beta')`)
			field := `document.querySelector('.pane-input input')`
			sendOff := `String(document.querySelector('.pane-input button[type=submit]').disabled)`
			p.read(`(() => { ` + field + `.value = 'git push --force'; const b = document.querySelector('.pane-input button[type=submit]');
  document.querySelector('.pane-input').requestSubmit(b); b.click(); document.querySelector('.pane-input').requestSubmit(); return ''; })()`)
			if got := p.read(`JSON.stringify(window.inputs)`); got != `["{\"text\":\"git push --force\",\"enter\":true}"]` {
				t.Errorf("sent while the first send was out: %s, want the text once", got)
			}
			if got := p.read(sendOff); got != "true" {
				t.Errorf("Send disabled = %s while the send is out, want true", got)
			}
			p.shoot("sending")

			// The console refuses it: the text stays, Send is on again, and the toast says why.
			p.read(`window.settle(503, JSON.stringify({error: {code: 'unavailable', message: 'The pane is busy.'}}))`)
			p.waitFor(sendOff + ` === 'false' && [...document.querySelectorAll('.toast')].some((t) => t.textContent.includes('The pane is busy.'))`)
			if got := p.read(field + `.value`); got != "git push --force" {
				t.Errorf("the field = %q after a failed send, want the text kept", got)
			}

			// Sent again, and it goes: the field is cleared.
			p.read(`(() => { document.querySelector('.pane-input').requestSubmit(); return ''; })()`)
			p.waitFor(`window.inputs.length === 2`)
			p.read(`window.settle(204)`)
			p.waitFor(field + `.value === '' && ` + sendOff + ` === 'false'`)
			if got := p.read(`String(window.inputs.length)`); got != "2" {
				t.Errorf("%s sends, want 2", got)
			}
			if errs := p.errs(); len(errs) > 0 {
				t.Errorf("page errors: %v", errs)
			}
		})
	}
}

// Lines queued when the socket drops come back into the compose line in the order they were sent when
// the socket drops before their turn (X138), not reversed.
func TestTheTerminalComposeLineRestoresQueuedLinesInOrder(t *testing.T) {
	path := chromium(t)
	w := newTerminalWorld(t, `"terminals"`)
	cookie := w.signIn()
	p := w.openTerminalPage(t, path, "phone", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	if err := chromedp.Do(p.ctx, chromedp.EmulateViewport(390, 844, chromedp.EmulateMobile, chromedp.EmulateTouch, chromedp.EmulateScale(2)),
		chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: socketSpy})
			return err
		})); err != nil {
		t.Fatal(err)
	}
	p.navigate(w.base + "/terminal?lane=" + w.session.LaneID)
	const status = `document.querySelector('.term-status').textContent`
	if err := chromedp.Do(p.ctx, poll(`document.querySelector('.term-compose-input') && `+status+` === 'Attached'`)); err != nil {
		t.Fatalf("%v; page errors: %v", err, p.errs())
	}
	// Three lines go in one task and queue; the socket drops
	// in the same task, before the first one's turn.
	p.read(`(() => { window.blockSockets = true; const input = document.querySelector('.term-compose-input'), send = document.querySelector('.term-compose button');
  for (const text of ['first', 'second', 'third']) { input.value = text; send.click(); }
  const ws = window.sockets[window.sockets.length - 1], dropped = ws.onclose; ws.onclose = null; ws.close(); dropped({code: 1006}); return ''; })()`)
	p.waitFor(`document.querySelector('.term-compose-input').value === 'first\nsecond\nthird'`)
	if errs := p.errs(); len(errs) > 0 {
		t.Errorf("page errors: %v", errs)
	}
}
