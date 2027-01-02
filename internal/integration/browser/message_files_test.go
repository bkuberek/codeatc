//go:build browser

package browser

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestMessageFileDrawer(t *testing.T) {
	browser := chromium(t)
	w := newFilesWorld(t)
	w.seed()
	ctx0 := t.Context()
	pid := 5454
	started := time.Now().UnixMilli()
	sender, _, err := w.st.DiscoverSession(ctx0, store.Discovered{MachineID: w.machine.ID, ProjectID: w.project.ID,
		Provider: store.ProviderClaude, State: store.StateIdle, StateSource: store.StateSourceRegistry,
		PID: &pid, ProcessStartedAt: &started, CWD: filepath.Join(w.checkout, "docs"), ProviderSessionID: "message-files"})
	if err != nil {
		t.Fatal(err)
	}
	content := "# Message plan\n\n" + strings.Repeat("Paragraph above the anchor.\n\n", 60) + "## Owner inbox!\n\n**Rendered file** and [next](next.md).\n" + strings.Repeat("Paragraph below the anchor.\n\n", 40)
	for name, body := range map[string]string{"drawer.md": content, "next.md": "# Next file\n\nBack returns to the plan."} {
		if err := os.WriteFile(filepath.Join(w.checkout, "docs", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var msg store.Message
	err = w.st.InTx(ctx0, func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSession, sender.LaneID)
		if err != nil {
			return err
		}
		msg, _, err = tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSession,
			FromID: sender.LaneID, SenderSeq: seq, Kind: store.MsgNotice,
			Body: "[plan](./drawer.md#owner-inbox) and [missing](./missing.md)"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Attachment source differs from cwd: its ../ link must be relative to docs/proposals.
	source := filepath.Join(w.checkout, "docs", "proposals", "proposal.md")
	attachmentDir := filepath.Join(w.dataDir, "attachments")
	if err := os.MkdirAll(attachmentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	attachment, err := w.st.CreateAttachment(ctx0, store.NewAttachment{Filename: "proposal.md", MediaType: protocol.MediaMarkdown,
		SizeBytes: int64(len("[attached plan](../drawer.md#owner-inbox)")), SHA256: strings.Repeat("ab", 32), UploadedByKind: store.FromSession, UploadedByID: sender.LaneID, SourcePath: &source})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.AttachToMessage(ctx0, []string{attachment.ID}, store.FromSession, sender.LaneID, msg.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attachmentDir, attachment.ID), []byte("[attached plan](../drawer.md#owner-inbox)"), 0o600); err != nil {
		t.Fatal(err)
	}
	relayCtx, stop := context.WithCancel(ctx0)
	defer stop()
	w.labd(relayCtx)
	cookie := w.signIn()
	for _, size := range []struct {
		name          string
		width, height int64
	}{{"desk", 1440, 1000}, {"phone", 390, 844}} {
		t.Run(size.name, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(browser), chromedp.NoSandbox)
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			ctx, timeout := context.WithTimeout(ctx, 90*time.Second)
			defer timeout()
			eval := func(js string) {
				t.Helper()
				if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := evaluate[any](js)(ctx, tg)
					return err
				})); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(selector string) {
				t.Helper()
				checkPoll(ctx, t, `!!document.querySelector(`+jsString(selector)+`) && document.querySelector(`+jsString(selector)+`).getClientRects().length > 0 && getComputedStyle(document.querySelector(`+jsString(selector)+`)).visibility !== 'hidden'`)
			}
			check := func(js string) {
				t.Helper()
				ok, err := chromedp.Run(ctx, evaluate[bool](js))
				if err != nil || !ok {
					t.Fatalf("condition failed: %s (%v)", js, err)
				}
			}
			httpOnly := true
			if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
				return err
			}), chromedp.Navigate(w.base+"/#/inbox")); err != nil {
				t.Fatal(err)
			}
			wait(".message .body .md-file")
			eval(`__browserClick(document.querySelectorAll('.message .body .md-file')[1])`)
			wait(".message .body .file-not-found")
			eval(`document.querySelector('.message .body .md-file').scrollIntoView(); window.messageScroll = window.scrollY; __browserClick(document.querySelector('.message .body .md-file'))`)
			wait("dialog.file-drawer .md strong")
			// Wait for anchor positioning by a condition, rather than an elapsed time.
			if err := chromedp.Do(ctx, poll(`document.querySelector('.file-drawer-body').scrollTop > 500`)); err != nil {
				t.Fatal(err)
			}
			check(`document.querySelector('dialog.file-drawer #user-content-owner-inbox').textContent === 'Owner inbox!' && location.hash === '#/inbox'`)
			if err := chromedp.Do(ctx, poll(`document.getAnimations().every(a => a.playState !== 'running')`)); err != nil {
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
				if err := os.WriteFile(filepath.Join(shots, "message-file-drawer-"+size.name+".png"), png, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			eval(`window.drawerScroll = document.querySelector('.file-drawer-body').scrollTop; __browserClick(document.querySelector('dialog .md-file'))`)
			wait("dialog #user-content-next-file")
			eval(`__browserClick(document.querySelector('.drawer-back'))`)
			wait("dialog #user-content-owner-inbox")
			check(`Math.abs(document.querySelector('.file-drawer-body').scrollTop - window.drawerScroll) < 2`)
			eval(`__browserClick(document.querySelector('.drawer-close'))`)
			if err := chromedp.Do(ctx, chromedp.WaitNotPresent(chromedp.CSS("dialog.file-drawer"))); err != nil {
				t.Fatal(err)
			}
			check(`!document.querySelector('dialog.file-drawer') && Math.abs(window.scrollY - window.messageScroll) < 2`)
			// The attached markdown file is a tile; the artifact viewer renders it, and its links open the drawer from there
			// against the sender's directory (viewer.js, files.md "Links").
			wait(".attachments .vw-card")
			eval(`__browserClick(document.querySelector('.attachments .vw-card'))`)
			wait("dialog.vw-lightbox .vw-doc .md-file")
			eval(`__browserClick(document.querySelector('dialog.vw-lightbox .vw-doc .md-file'))`)
			wait("dialog.file-drawer #user-content-owner-inbox")
			check(`document.querySelector('dialog.file-drawer h2').textContent === 'drawer.md'`)
			if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape), chromedp.WaitNotPresent(chromedp.CSS("dialog.file-drawer"))); err != nil {
				t.Fatal(err)
			}
			if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape), chromedp.WaitNotPresent(chromedp.CSS("dialog.vw-lightbox"))); err != nil {
				t.Fatal(err)
			}
		})
	}
}
