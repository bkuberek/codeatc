//go:build browser

package browser

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// waitPredicate starts a fresh poll after navigation replaces its execution
// context. The same deadline covers every attempt.
func waitPredicate(ctx context.Context, expression string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		err := chromedp.Do(ctx, chromedp.Poll[chromedp.Void](expression, chromedp.WithPollingTimeout(0)))
		if !navigationContextError(err) {
			return err
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func navigationContextError(err error) bool {
	var protocolError *cdproto.Error
	if !errors.As(err, &protocolError) || protocolError.Code != -32000 {
		return false
	}
	switch protocolError.Message {
	case "Cannot find context with specified id", "Execution context was destroyed.", "Inspected target navigated or closed":
		return true
	default:
		return false
	}
}

// reloadPage subscribes before the trigger: hash navigation from the old app
// must not be mistaken for completion of the new document's load.
func reloadPage(ctx context.Context, t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_, err := chromedp.Run(ctx, chromedp.WaitEvent(page.LoadEventFired, nil,
		chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
			_, err := cdp.Call(ctx, target, page.Reload, page.ReloadParams{})
			return err
		})))
	if err != nil {
		t.Fatal(err)
	}
	if err := waitPredicate(ctx, `document.readyState === 'complete'`, 60*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestNavigationContextError(t *testing.T) {
	for _, tc := range []struct {
		message string
		code    int64
		retry   bool
	}{
		{"Cannot find context with specified id", -32000, true},
		{"Execution context was destroyed.", -32000, true},
		{"Inspected target navigated or closed", -32000, true},
		{"Cannot find context with specified id", -32602, false},
		{"Could not find node with given id", -32000, false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			if got := navigationContextError(&cdproto.Error{Code: tc.code, Message: tc.message}); got != tc.retry {
				t.Fatalf("retry = %v, want %v", got, tc.retry)
			}
		})
	}
	if navigationContextError(nil) || navigationContextError(context.Canceled) {
		t.Fatal("retried a non-protocol error")
	}
}

// A predicate already polling in the old document must resume in the new one.
func TestBrowserWaitAcrossNavigation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><title>Navigation wait</title><p>Ready</p>`))
	}))
	defer server.Close()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(chromium(t)), chromedp.NoSandbox)
	alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer stopAlloc()
	ctx, stop := chromedp.NewContext(alloc)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := chromedp.Do(ctx, chromedp.Navigate(server.URL+"/before")); err != nil {
		t.Fatal(err)
	}
	if err := waitPredicate(ctx, `location.pathname === '/after' || (location.replace('/after'), false)`, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](`window.oldDocument = true`)); err != nil {
		t.Fatal(err)
	}
	reloadPage(ctx, t)
	if err := waitPredicate(ctx, `typeof window.oldDocument === 'undefined' && location.pathname === '/after'`, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := waitPredicate(ctx, `false`, 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("false predicate: %v", err)
	}
	if err := waitPredicate(ctx, `missingBrowserWaitFunction()`, time.Second); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("JavaScript error: %v", err)
	}
}
