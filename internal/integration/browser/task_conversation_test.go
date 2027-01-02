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
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestTaskConversationDeepLink(t *testing.T) {
	browser := chromium(t)
	w := newWorkWorld(t)
	w.seed(t.TempDir())
	sessions, err := w.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: w.project.ID})
	if err != nil {
		t.Fatal(err)
	}
	sender := sessions[0]
	root, _, err := w.st.CreateMessage(t.Context(), store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: sender.LaneID, SenderSeq: 1, Kind: store.MsgNotice, Body: "Storage measured for raw events\nThe cost report is ready for review.", Item: "A5-work"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := w.st.CreateAttachment(t.Context(), store.NewAttachment{Filename: "storage.pdf", MediaType: "application/pdf", SizeBytes: 141, SHA256: strings.Repeat("ab", 32), UploadedByKind: store.FromSession, UploadedByID: sender.LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.AttachToMessage(t.Context(), []string{a.ID}, store.FromSession, sender.LaneID, root.ID); err != nil {
		t.Fatal(err)
	}
	requestID := w.st.NewID()
	if _, err := w.st.CreateRequest(t.Context(), store.NewRequest{ID: requestID, AskerLaneID: sender.LaneID, AskerGeneration: sender.Generation, ProjectID: w.project.ID, Item: "A5-work", Kind: "decision", Question: "Which retention window should raw events have?", Options: []string{"30 days", "90 days"}, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	relay, stop := context.WithCancel(t.Context())
	defer stop()
	w.labd(relay)
	cookie := w.signIn()
	for _, scheme := range []string{"light", "dark"} {
		for _, size := range []struct {
			name          string
			width, height int64
		}{{"desk", 1440, 900}, {"phone", 390, 844}} {
			t.Run(size.name+"-"+scheme, func(t *testing.T) {
				opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(browser), chromedp.NoSandbox)
				alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
				defer stopAlloc()
				ctx, stopBrowser := chromedp.NewContext(alloc)
				defer stopBrowser()
				ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
				defer cancel()
				httpOnly := true
				if err := chromedp.Do(ctx, chromedp.EmulateViewport(size.width, size.height), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					if _, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}}); err != nil {
						return err
					}
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base, Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}), chromedp.Navigate(w.base+"/#/projects/"+w.project.ID+"/work?item=A5-work")); err != nil {
					t.Fatal(err)
				}
				wait := bindPoll(ctx, t)
				wait(`document.querySelector('dialog.work-sheet[open] .task-conversation .task-thread') && document.querySelector('.task-conversation .task-decision') && document.querySelector('.task-file-card')`)
				wait(`document.querySelector('.task-conversation').innerText.includes('1 decision · 1 thread · 1 file')`)
				wait(`document.querySelector('.work-sheet-head').innerText.includes('Work view') && document.querySelector('.work-sheet .md table') && !document.querySelector('.work-detail-body').innerText.includes('could not be read')`)
				wait(`document.fonts.status === 'loaded' && document.getAnimations().every(a => a.playState !== 'running')`)
				overflow, err := chromedp.Run(ctx, evaluate[bool](`document.documentElement.scrollWidth > innerWidth || document.querySelector('.work-sheet').scrollWidth > document.querySelector('.work-sheet').clientWidth`))
				if err != nil || overflow {
					t.Fatalf("overflow=%v err=%v", overflow, err)
				}
				if shots := os.Getenv(EnvShots); shots != "" {
					if err := os.MkdirAll(shots, 0o755); err != nil {
						t.Fatal(err)
					}
					png, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(shots, "task-"+size.name+"-"+scheme+".png"), png, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if err := chromedp.Do(ctx, chromedp.Click(".task-file-card")); err != nil {
					t.Fatal(err)
				}
				wait(`document.querySelector('dialog.task-file-viewer[open]')`)
				if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](`document.querySelector('.task-file-viewer').close()`)); err != nil {
					t.Fatal(err)
				}
				if err := chromedp.Do(ctx, chromedp.Click(".task-decision")); err != nil {
					t.Fatal(err)
				}
				decisionHash := "#/approvals?request=" + requestID
				if size.name == "phone" {
					decisionHash = "#/approvals/" + requestID
				}
				wait(`location.hash === '` + decisionHash + `' && !document.querySelector('dialog.work-sheet')`)
				wait(`document.querySelector('.apv-decision .task-chip')`)
				chipSelector := ".apv-decision .task-chip"
				if size.name == "desk" {
					chipSelector = ".apv-row .task-chip"
					wait(`document.querySelector('.apv-row .task-chip').textContent === 'A5-work'`)
				}
				if err := chromedp.Do(ctx, chromedp.Click(chipSelector)); err != nil {
					t.Fatal(err)
				}
				wait(`document.querySelector('dialog.work-sheet[open] .task-thread')`)
				if err := chromedp.Do(ctx, chromedp.Navigate(w.base+"/#/inbox")); err != nil {
					t.Fatal(err)
				}
				wait(`document.querySelector('.message .task-chip')`)
				if err := chromedp.Do(ctx, chromedp.Click(".message .task-chip")); err != nil {
					t.Fatal(err)
				}
				wait(`document.querySelector('dialog.work-sheet[open] .task-thread')`)
			})
		}
	}
}
