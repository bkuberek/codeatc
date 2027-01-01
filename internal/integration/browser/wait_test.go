//go:build browser

package browser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

var pollSequence atomic.Uint64

// poll waits for an app signal, when supplied, before the DOM predicate. One
// guard covers both phases and every execution-context replacement.
func poll(expression string, signals ...string) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(parent context.Context, target *chromedp.Target) error {
		// The trace explains a wait that times out; a page opener may have started it before the first navigation.
		trace, err := traceTarget(parent, target)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		key := fmt.Sprintf("poll%d", pollSequence.Add(1))
		conditions := append(append([]string{}, signals...), expression)
		for phase := 0; phase < len(conditions); {
			condition := conditions[phase]
			// Retain the value and exception in the page, so a failure explains what
			// happened without evaluating a potentially side-effecting predicate twice.
			script := `(() => { ` + buttonRuntimeJS + ` const state = (window.__browserPollValues ||= {})["` + key + `"] ||= {}; if (state.done) return true; try { const value = (` + condition + `); state.last = String(value); return Boolean(value); } catch (error) { state.last = String(error); if (document.readyState !== 'complete') return false; throw error; } })()`
			attempt, stopAttempt := context.WithCancel(ctx)
			var navigated atomic.Bool
			if err := chromedp.Listen(attempt, func(event any) {
				if event, ok := event.(*page.EventFrameNavigated); ok && event.Frame.ParentID == "" {
					navigated.Store(true)
					stopAttempt()
				}
			}); err != nil {
				stopAttempt()
				return err
			}
			err := chromedp.Do(attempt, chromedp.Poll[chromedp.Void](script, chromedp.WithPollingTimeout(0)))
			stopAttempt()
			if err == nil {
				phase++
				continue
			}
			if !navigated.Load() && !navigationContextError(err) || ctx.Err() != nil {
				diagnostic, stop := context.WithTimeout(parent, 2*time.Second)
				defer stop()
				state, stateErr := chromedp.Run(diagnostic, evaluate[string](`JSON.stringify({hash:location.hash,last:window.__browserPollValues?.["`+key+`"]?.last,ready:document.readyState,live:window.LabLive?.status(),current:document.querySelector('.settings-nav [aria-current]')?.textContent,scroll:scrollY,kept:window.keptScroll,dialogs:[...document.querySelectorAll('dialog[open]')].map(d=>d.innerText.slice(0,1500)),panels:[...document.querySelectorAll('.project-settings-form .panel')].map(p=>({id:p.id,top:p.getBoundingClientRect().top})),dom:(document.querySelector('main')||document.body)?.innerText.slice(0,4000)})`))
				// A canceled protocol call can leave its page-side RAF loop alive.
				// Stop that loop without overwriting another wait's diagnostic.
				_, _ = chromedp.Run(diagnostic, evaluate[any](`if (window.__browserPollValues?.["`+key+`"]) window.__browserPollValues["`+key+`"].done = true`))
				if stateErr != nil {
					state = fmt.Sprintf("%s (diagnostic unavailable: %s)", state, stateErr.Error())
				}
				return fmt.Errorf("condition %s (target %s): %w; page: %s; %s; %s", condition, expression, err, state, browserSide(parent), trace)
			}
			// Signals observed in the previous document do not establish readiness
			// in the replacement document. Start both phases again.
			phase = 0
			timer := time.NewTimer(10 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		return nil
	})
}

func checkPoll(ctx context.Context, t *testing.T, expression string, signals ...string) {
	t.Helper()
	if err := chromedp.Do(ctx, poll(expression, signals...)); err != nil {
		t.Fatal(err)
	}
}

func bindPoll(ctx context.Context, t *testing.T) func(string) {
	return func(expression string) { t.Helper(); checkPoll(ctx, t, expression) }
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
	if err := chromedp.Do(ctx, poll(`document.readyState === 'complete'`)); err != nil {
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
	if err := chromedp.Do(ctx, chromedp.Navigate(server.URL+"/before")); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Do(ctx, poll(`location.pathname === '/after' ? window.documentSignal === true : (window.navigationStarted || (window.navigationStarted = true, location.replace('/after')), false)`, `(window.documentSignal = true)`)); err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Run(ctx, evaluate[any](`window.oldDocument = true`)); err != nil {
		t.Fatal(err)
	}
	reloadPage(ctx, t)
	if err := chromedp.Do(ctx, poll(`typeof window.oldDocument === 'undefined' && location.pathname === '/after'`)); err != nil {
		t.Fatal(err)
	}
	short, stopShort := context.WithCancel(ctx)
	stopShort()
	if err := chromedp.Do(short, poll(`false`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("false predicate: %v", err)
	}
	if err := chromedp.Do(ctx, poll(`missingBrowserWaitFunction()`)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("JavaScript error: %v", err)
	} else {
		for _, want := range []string{"missingBrowserWaitFunction", `"hash":""`, `"last":"ReferenceError:`, `"dom":"Ready"`} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("missing %q in diagnostic: %v", want, err)
			}
		}
	}
	// The target must not run before its signal, even if the target is truthy.
	if err := chromedp.Do(ctx, poll(`window.signalWasRead === true`, `(window.signalWasRead = true)`)); err != nil {
		t.Fatal(err)
	}
}

// A predicate that reads document.body while a replacement document is still loading throws a TypeError that says
// nothing about the page: the wait polls again. The same error in a loaded document, and a script error in any
// document, still fail with their message.
func TestBrowserWaitWhileTheDocumentLoads(t *testing.T) {
	seen := make(chan struct{})
	var seenOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/seen":
			seenOnce.Do(func() { close(seen) })
		case "/after":
			// The head is sent and flushed; the body follows once the predicate has run against the empty document.
			_, _ = w.Write([]byte(`<!doctype html><title>Loading</title>`))
			w.(http.Flusher).Flush()
			select {
			case <-seen:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`<p>Ready</p>`))
		default:
			_, _ = w.Write([]byte(`<!doctype html><title>Before</title><p>Before</p>`))
		}
	}))
	defer server.Close()
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(chromium(t)), chromedp.NoSandbox)
	alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer stopAlloc()
	ctx, stop := chromedp.NewContext(alloc)
	defer stop()
	if err := chromedp.Do(ctx, chromedp.Navigate(server.URL+"/before")); err != nil {
		t.Fatal(err)
	}
	// In /after the body is null until /seen is answered; the request marks that the predicate ran in that state.
	if err := chromedp.Do(ctx, poll(`location.pathname === '/after' ? (document.body ?? (fetch('/seen'), null)).textContent.includes('Ready') : (window.navigationStarted || (window.navigationStarted = true, location.replace('/after')), false)`)); err != nil {
		t.Fatalf("wait during a load: %v", err)
	}
	select {
	case <-seen:
	default:
		t.Fatal("the predicate never ran against the loading document")
	}
	// A loaded document has no excuse: a missing element fails at once, with its message.
	err := chromedp.Do(ctx, poll(`document.querySelector('.missing').textContent`))
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "TypeError") {
		t.Fatalf("loaded document: %v", err)
	}
}
