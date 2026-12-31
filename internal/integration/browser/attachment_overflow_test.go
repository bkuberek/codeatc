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

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Long text must scroll inside the shared preview, without widening its card or page.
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
					if err := chromedp.Do(ctx, navigate, poll(`location.hash === `+jsString(view.path)), poll(`!!document.querySelector('pre.file-text') && document.fonts.status === 'loaded' && document.getAnimations().every(a => a.playState !== 'running')`)); err != nil {
						t.Fatal(err)
					}
					geometry, err := chromedp.Run(ctx, evaluate[string](`JSON.stringify((() => {
      const preview = document.querySelector('pre.file-text'), card = preview.closest('.message');
      return {page:document.documentElement.scrollWidth, viewport:innerWidth, preview:preview.getBoundingClientRect().right, card:card.getBoundingClientRect().right,file:preview.closest(".file").getBoundingClientRect().right,scroll:preview.scrollWidth,client:preview.clientWidth,overflow:getComputedStyle(preview).overflowX};
     })())`))
					if err != nil {
						t.Fatal(err)
					}
					if size == "phone" {
						ok, err := chromedp.Run(ctx, evaluate[bool](`innerWidth === 390`))
						if err != nil || !ok {
							t.Fatalf("phone viewport widened: %s (%v)", geometry, err)
						}
					}
					ok, err := chromedp.Run(ctx, evaluate[bool](`(() => {
      const preview = document.querySelector('pre.file-text'), card = preview.closest('.message'), file = preview.closest('.file');
      return document.documentElement.scrollWidth <= innerWidth && preview.getBoundingClientRect().right <= card.getBoundingClientRect().right && file.getBoundingClientRect().right <= card.getBoundingClientRect().right && (innerWidth > 390 || preview.scrollWidth > preview.clientWidth) && getComputedStyle(preview).overflowX === 'auto';
     })()`))
					if err != nil || !ok {
						t.Fatalf("%s overflow: %s (%v)", view.name, geometry, err)
					}
					if size == "phone" {
						if err := chromedp.Do(ctx, poll(`(() => {
 const preview = document.querySelector('pre.file-text');
 preview.scrollLeft = 100;
 return preview.scrollLeft > 0 && document.documentElement.scrollWidth <= innerWidth;
 })()`)); err != nil {
							t.Fatal(err)
						}
						if _, err := chromedp.Run(ctx, evaluate[any](`document.querySelector('pre.file-text').scrollLeft = 0`)); err != nil {
							t.Fatal(err)
						}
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
				}
			})
		}
	}
}
