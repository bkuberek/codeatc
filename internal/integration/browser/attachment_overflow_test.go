//go:build browser

package browser

import (
	"context"
	"crypto/sha256"
	"fmt"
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

// A file's tile stays inside its message card, and opened in the artifact viewer its long lines scroll inside the
// viewer, without widening the page.
func TestAttachmentPreviewOverflow(t *testing.T) {
	browser := chromium(t)
	w := newFilesWorld(t)
	w.seed()
	ctx := t.Context()
	pid := 5454
	started := time.Now().UnixMilli()
	sender, _, err := w.st.DiscoverSession(ctx, store.Discovered{MachineID: w.machine.ID, ProjectID: w.project.ID,
		Provider: store.ProviderClaude, State: store.StateIdle, StateSource: store.StateSourceRegistry,
		PID: &pid, ProcessStartedAt: &started, CWD: w.checkout, ProviderSessionID: "attachment-overflow"})
	if err != nil {
		t.Fatal(err)
	}
	var msg store.Message
	if err := w.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSession, sender.LaneID)
		if err != nil {
			return err
		}
		msg, _, err = tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSession,
			FromID: sender.LaneID, SenderSeq: seq, Kind: store.MsgNotice, Body: "Review the example configuration."})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	content := strings.Repeat(`setting = "`+strings.Repeat("a", 138)+"\"\n", 13)
	attachment, err := w.st.CreateAttachment(ctx, store.NewAttachment{Filename: "example.toml", MediaType: "text/plain",
		SizeBytes: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content))), UploadedByKind: store.FromSession, UploadedByID: sender.LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.AttachToMessage(ctx, []string{attachment.ID}, store.FromSession, sender.LaneID, msg.ID); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(w.dataDir, "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, attachment.ID), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cookie := w.signIn()
	for _, size := range []string{"phone", "desk"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"/"+scheme, func(t *testing.T) {
				p := (&terminalWorld{world: w.world}).openTerminalPage(t, browser, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				ctx, cancel := context.WithTimeout(p.ctx, 90*time.Second)
				defer cancel()
				for _, view := range []struct{ name, path string }{{"inbox", "#/inbox"}, {"thread", "#/threads/" + msg.ThreadID}} {
					navigate := chromedp.Navigate(w.base + "/" + view.path)
					if view.name == "thread" {
						navigate = chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
							_, err := evaluate[any](`__browserClick(document.querySelector('.message footer a[href^="#/threads/"]'))`)(ctx, target)
							return err
						})
					}
					if err := chromedp.Do(ctx, navigate, poll(`location.hash === `+jsString(view.path)), poll(`!!document.querySelector('.message .vw-card') && document.fonts.status === 'loaded' && document.getAnimations().every(a => a.playState !== 'running')`)); err != nil {
						t.Fatal(err)
					}
					// The file's tile stays inside its message card, and the page does not widen.
					ok, err := chromedp.Run(ctx, evaluate[bool](`(() => {
      const tile = document.querySelector('.message .vw-card'), card = tile.closest('.message');
      return document.documentElement.scrollWidth <= innerWidth && tile.getBoundingClientRect().right <= card.getBoundingClientRect().right;
     })()`))
					if err != nil || !ok {
						t.Fatalf("%s: the tile leaves its card (%v)", view.name, err)
					}
					if size == "phone" {
						ok, err := chromedp.Run(ctx, evaluate[bool](`innerWidth === 390`))
						if err != nil || !ok {
							t.Fatalf("phone viewport widened (%v)", err)
						}
					}
					// Opened, the long lines scroll inside the viewer's lines, never the viewer or the page.
					if _, err := chromedp.Run(ctx, evaluate[any](`__browserClick(document.querySelector('.message .vw-card'))`)); err != nil {
						t.Fatal(err)
					}
					if err := chromedp.Do(ctx, poll(`document.querySelectorAll('dialog.vw-lightbox .vw-lines .vw-line').length === 13 && document.getAnimations().every(a => a.playState !== 'running')`)); err != nil {
						t.Fatal(err)
					}
					geometry, err := chromedp.Run(ctx, evaluate[string](`JSON.stringify((() => {
      const lines = document.querySelector('dialog.vw-lightbox .vw-lines'), box = lines.closest('dialog');
      return {page:document.documentElement.scrollWidth, viewport:innerWidth, lines:lines.getBoundingClientRect().right, dialog:box.getBoundingClientRect().right, scroll:lines.scrollWidth, client:lines.clientWidth, overflow:getComputedStyle(lines).overflowX};
     })())`))
					if err != nil {
						t.Fatal(err)
					}
					ok, err = chromedp.Run(ctx, evaluate[bool](`(() => {
      const lines = document.querySelector('dialog.vw-lightbox .vw-lines'), box = lines.closest('dialog');
      return document.documentElement.scrollWidth <= innerWidth && lines.getBoundingClientRect().right <= box.getBoundingClientRect().right + 0.5 && box.getBoundingClientRect().right <= innerWidth + 0.5 && lines.scrollWidth > lines.clientWidth && getComputedStyle(lines).overflowX === 'auto';
     })()`))
					if err != nil || !ok {
						t.Fatalf("%s overflow: %s (%v)", view.name, geometry, err)
					}
					if err := chromedp.Do(ctx, poll(`(() => {
 const lines = document.querySelector('dialog.vw-lightbox .vw-lines');
 lines.scrollLeft = 100;
 return lines.scrollLeft > 0 && document.documentElement.scrollWidth <= innerWidth;
 })()`)); err != nil {
						t.Fatal(err)
					}
					if shots := os.Getenv(EnvShots); shots != "" {
						if err := os.MkdirAll(shots, 0o755); err != nil {
							t.Fatal(err)
						}
						png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(shots, "g23-"+view.name+"-"+size+"-"+scheme+".png"), png, 0o644); err != nil {
							t.Fatal(err)
						}
					}
					if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape), chromedp.WaitNotPresent(chromedp.CSS("dialog.vw-lightbox"))); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}
