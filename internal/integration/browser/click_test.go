//go:build browser

package browser

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// Keep scripted activation in the same browser task as target resolution. This
// adds a test namespace only; it does not replace any DOM or application method.
const buttonRuntimeJS = `void (globalThis.__browserClick ||= function (target, optional, interact) {
  const element = typeof target === 'string' ? document.querySelector(target) : target;
  if (!element) { if (optional) return; throw new Error('Click target is missing'); }
  if (!element.isConnected) throw new Error('Click target is detached');
  if (interact) {
    if (element.disabled || !element.getClientRects().length) return false;
    element.scrollIntoView({block:'center',behavior:'instant'});
    const r = element.getBoundingClientRect();
    if (!element.contains(document.elementFromPoint(r.x+r.width/2,r.y+r.height/2))) return false;
    element.focus({preventScroll:true});
    if (!element.isConnected) return false;
    element.click();
    return true;
  }
  return element.click();
});
`

// evaluate installs the shared activation helper without changing the script's
// scope, return value, promise options, or user-activation policy.
func evaluate[T any](expression string, options ...chromedp.EvaluateOption) chromedp.Action[T] {
	if strings.Contains(expression, "__browserClick") {
		expression = buttonRuntimeJS + expression
	}
	return chromedp.Evaluate[T](expression, options...)
}

// clickButton waits for a visible, enabled, hittable control and activates the
// current element atomically. No protocol node ID survives a live refresh.
func clickButton(selector string, signals ...string) chromedp.Action[chromedp.Void] {
	return poll(`__browserClick(`+jsString(selector)+`, true, true)`, signals...)
}

// Native gestures remain native where the browser's own security behavior is
// under test: sandboxed-frame navigation and the Fullscreen API.
func nativeButtonClick(selector string, options ...chromedp.QueryOption) chromedp.Action[chromedp.Void] {
	return chromedp.Click(chromedp.CSS(selector), options...)
}

func nativeButtonClickAt(x, y float64) chromedp.Action[chromedp.Void] {
	return chromedp.MouseClickXY(x, y)
}

func TestAtomicButtonClickUsesTheCurrentElement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><button id="action">Continue</button>`))
	}))
	defer server.Close()
	options := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(chromium(t)), chromedp.NoSandbox)
	allocator, stopAllocator := chromedp.NewExecAllocator(t.Context(), options...)
	defer stopAllocator()
	ctx, stop := chromedp.NewContext(allocator)
	defer stop()
	if err := chromedp.Do(ctx, chromedp.Navigate(server.URL)); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, evaluate[any](`
  window.oldClicks=0; window.currentClicks=0;
  const old=document.querySelector('#action'); old.onclick=()=>window.oldClicks++;
  const current=old.cloneNode(true); current.disabled=true;
  current.onclick=()=>window.currentClicks++;
  old.replaceWith(current);
  requestAnimationFrame(()=>{ current.disabled=false; window.viewSettled=true; });
 `)); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Do(ctx, clickButton("#action", `window.viewSettled === true`)); err != nil {
		t.Fatal(err)
	}
	state, err := chromedp.Run(ctx, evaluate[struct {
		Old, Current int
		Focused      bool
	}](`({Old:window.oldClicks,Current:window.currentClicks,Focused:document.activeElement===document.querySelector('#action')})`))
	if err != nil || state.Old != 0 || state.Current != 1 || !state.Focused {
		t.Fatalf("activation: %+v, %v", state, err)
	}
	untouched, err := chromedp.Run(ctx, evaluate[any](`var sharedClickScope='kept'; function unusedClick(){ __browserClick(document.querySelector('#action')); }`))
	if err != nil || untouched != nil {
		t.Fatalf("declaration result: %v, %v", untouched, err)
	}
	scope, err := chromedp.Run(ctx, evaluate[string](`sharedClickScope`))
	if err != nil || scope != "kept" {
		t.Fatalf("script scope: %q, %v", scope, err)
	}
	optional, err := chromedp.Run(ctx, evaluate[string](`String(__browserClick(document.querySelector('#missing'), true))`))
	if err != nil || optional != "undefined" {
		t.Fatalf("optional activation: %q, %v", optional, err)
	}
}
