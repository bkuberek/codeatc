//go:build browser

package browser

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/testwait"
)

func TestWorkSummaryRefreshSetting(t *testing.T) {
	path := chromium(t)
	for _, size := range []string{"desk", "phone"} {
		for _, scheme := range []string{"light", "dark"} {
			t.Run(size+"-"+scheme, func(t *testing.T) {
				w := newWorld(t)
				cookie := w.signIn()
				p := (&terminalWorld{world: w}).openTerminalPage(t, path, size, scheme, &network.Cookie{Name: cookie.Name, Value: cookie.Value})
				p.prefix = "summary-" + size + "-" + scheme
				p.navigate(w.base + "/#/settings")
				const box = `document.querySelector('[data-focus-key="auto-work-summaries"]')`
				p.waitFor(box + `?.checked===true`)
				p.read(`(()=>{const b=` + box + `; b.scrollIntoView({block:'center'}); return 'ok'})()`)
				p.waitFor(`document.documentElement.scrollWidth<=innerWidth && document.fonts.status==='loaded'`)
				if p.shots != "" {
					png, err := chromedp.Run(p.ctx, chromedp.CaptureScreenshot())
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(p.shots, p.prefix+"-setting.png"), png, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				p.read(`(()=>{const b=` + box + `; b.click(); b.closest('.panel').querySelector('button.btn.primary').click(); return 'ok'})()`)
				if !testwait.Until(10*time.Second, 10*time.Millisecond, func() bool {
					settings, err := w.st.GetSettings(t.Context())
					return err == nil && !settings.WorkSummariesAutoRefresh
				}) {
					t.Fatal("setting did not save")
				}
				p.waitFor(box + `?.checked===false`)
				p.do(chromedp.Reload())
				p.waitFor(box + `?.checked===false`)
				settings, err := w.st.GetSettings(t.Context())
				if err != nil || settings.WorkSummariesAutoRefresh {
					t.Fatalf("setting did not persist: %v", err)
				}
			})
		}
	}
}
