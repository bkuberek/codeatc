//go:build browser
package browser
import (
 "context"
 "os"
 "testing"
 "time"
 "github.com/chromedp/chromedp"
)
func TestCI4ChromeStable(t *testing.T) {
 path := os.Getenv("ATC_BROWSER_PATH")
 if path == "" { t.Fatal("Chrome path missing") }
 alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(path), chromedp.NoSandbox)...)
 defer stopAlloc()
 ctx, stop := chromedp.NewContext(alloc)
 defer stop()
 ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
 defer cancel()
 if _, err := chromedp.Run(ctx, chromedp.Navigate("about:blank")); err != nil { t.Fatal(err) }
}
