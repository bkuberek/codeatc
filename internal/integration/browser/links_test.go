//go:build browser

package browser

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// TestMessageLinksOpenInANewTab proves that a URL in a message's body is an anchor with target=_blank and
// rel="noopener noreferrer" in both themes (console-api.md, "Links in messages"): a bare URL without its trailing
// period, a www. host with https, a markdown link, and the whole URL in the title; a URL in a code span, javascript:
// and data: stay text, and HTML-looking text makes no element. With ATC_BROWSER_SHOTS set it keeps a screenshot of each.
func TestMessageLinksOpenInANewTab(t *testing.T) {
	path := chromium(t)
	w := newWorld(t)
	ctx0 := t.Context()
	body := "Plan: https://example.com/plan?x=1&y=2. Docs at www.example.org/docs, and [the tracker](https://example.net/issues/7).\n" +
		"Not links: `https://example.com/code`, javascript:alert(1), [bad](javascript:alert(2)), [data](data:text/html,hi).\n" +
		"Inert: <script>window.pwned=1</script> <img src=x onerror=\"window.pwned=2\">\n" +
		"Long: https://example.com/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var thread string
	if err := w.st.InTx(ctx0, func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		m, _, err := tx.CreateMessage(ctx, store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: store.SystemActor.ID,
			SenderSeq: seq, Kind: store.MsgNotice, Body: body})
		thread = m.ThreadID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	shots := os.Getenv(EnvShots)
	if shots != "" {
		if err := os.MkdirAll(shots, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cookie := w.signIn()
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(path), chromedp.NoSandbox, chromedp.WindowSize(900, 700))
			alloc, cancelAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
			defer cancelAlloc()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			httpOnly := true
			if err := chromedp.Do(ctx,
				chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
						Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}},
					})
					return err
				}),
				chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
					_, err := cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: cookie.Name, Value: cookie.Value, URL: w.base,
						Path: "/", HTTPOnly: &httpOnly, SameSite: network.CookieSameSiteStrict})
					return err
				}),
				chromedp.Navigate(w.base+"/#/threads/"+thread),
				chromedp.WaitVisible(chromedp.CSS(".message .body a")),
			); err != nil {
				t.Fatal(err)
			}
			js := `JSON.stringify({
				links: [...document.querySelectorAll('.message .body a')].map((a) => ({href: a.href, text: a.textContent, target: a.getAttribute('target'), rel: a.getAttribute('rel'), title: a.title, color: getComputedStyle(a).color})),
				elements: document.querySelectorAll('.message .body script, .message .body img, .message .body b').length,
				pwned: String(window.pwned),
				text: document.querySelector('.message .body').textContent,
				fits: document.querySelector('.message .body').scrollWidth <= document.querySelector('.message .body').clientWidth + 1,
			})`
			raw, err := chromedp.Run(ctx, evaluate[string](js))
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Links       []struct{ Href, Text, Target, Rel, Title, Color string }
				Elements    int
				Pwned, Text string
				Fits        bool
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			want := []struct{ href, text string }{
				{"https://example.com/plan?x=1&y=2", "https://example.com/plan?x=1&y=2"},
				{"https://www.example.org/docs", "www.example.org/docs"},
				{"https://example.net/issues/7", "the tracker (example.net)"},
			}
			if len(got.Links) != len(want)+1 {
				t.Fatalf("%d links, want %d (three, and the long URL): %+v", len(got.Links), len(want)+1, got.Links)
			}
			for i, l := range got.Links {
				if l.Target != "_blank" || l.Rel != "noopener noreferrer" || l.Title != l.Href {
					t.Errorf("link %d = target %q rel %q title %q, want _blank, noopener noreferrer, its URL", i, l.Target, l.Rel, l.Title)
				}
				if i < len(want) && (l.Href != want[i].href || l.Text != want[i].text) {
					t.Errorf("link %d = %q %q, want %q %q", i, l.Href, l.Text, want[i].href, want[i].text)
				}
			}
			if got.Elements != 0 || got.Pwned != "undefined" {
				t.Errorf("HTML-looking text made %d elements and pwned=%s", got.Elements, got.Pwned)
			}
			if !got.Fits {
				t.Error("the long URL does not wrap: the body scrolls sideways")
			}
			if shots != "" {
				time.Sleep(200 * time.Millisecond)
				buf, err := chromedp.Run(ctx, chromedp.Screenshot(chromedp.CSS("article.message")))
				if err == nil {
					err = os.WriteFile(filepath.Join(shots, "message-links-"+scheme+".png"), buf, 0o644)
				}
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
}
