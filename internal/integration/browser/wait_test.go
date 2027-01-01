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
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/bkuberek/codeatc/internal/testwait"
)

var pollSequence atomic.Uint64

// pollGuardKey holds on a context how long a wait lasts before it fails (withPollGuard); pollGuard answers it, 30
// seconds when none is set.
type pollGuardKey struct{}

func withPollGuard(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, pollGuardKey{}, d)
}

func pollGuard(ctx context.Context) time.Duration {
	if d, ok := ctx.Value(pollGuardKey{}).(time.Duration); ok {
		return d
	}
	return 30 * time.Second
}

// poll waits for an app signal, when supplied, before the DOM predicate. One
// guard covers both phases and every execution-context replacement.
func poll(expression string, signals ...string) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(parent context.Context, target *chromedp.Target) error {
		// The trace explains a wait that times out; a page opener may have started it before the first navigation.
		trace, err := traceTarget(parent, target)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(parent, pollGuard(parent))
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
				// A page that does not answer is stuck: its stack says where.
				if stateErr != nil {
					state = fmt.Sprintf("%s (diagnostic unavailable: %s)", state, stateErr.Error())
					state += "\n  " + trace.stuck(parent, target)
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

// A page whose thread no longer answers fails a wait with the stack it is stuck in: the function, its script and line,
// and its local values. A page blocked outside JavaScript, here in a synchronous request that the server holds, says
// that no JavaScript runs. Either way the page is resumed and answers again.
func TestBrowserWaitReportsAStuckPage(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hold":
			select {
			case <-release:
			case <-r.Context().Done():
			}
		case "/stuck.js":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte("function spinForever(limit) {\n  const label = 'spin';\n  let turns = 0;\n  while (turns >= 0 && label) turns = (turns + 1) % limit;\n}\n" +
				"function holdTheThread() { const xhr = new XMLHttpRequest(); xhr.open('GET', '/hold', false); xhr.send(); window.held = true; }\n"))
		default:
			_, _ = w.Write([]byte(`<!doctype html><title>Stuck</title><script src="/stuck.js"></script><p>Ready</p>`))
		}
	}))
	defer server.Close()
	defer close(release)
	opts := append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(chromium(t)), chromedp.NoSandbox)
	alloc, stopAlloc := chromedp.NewExecAllocator(t.Context(), opts...)
	defer stopAlloc()
	ctx, stop := chromedp.NewContext(alloc)
	defer stop()
	trace, err := tracePage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(server.URL+"/")); err != nil {
		t.Fatal(err)
	}
	checkPoll(ctx, t, `typeof spinForever === 'function'`)
	// The trace turns the Debugger on without waiting; the page answered the wait above, so the reply is on its way.
	if !testwait.Until(10*time.Second, 10*time.Millisecond, trace.debuggerOn) {
		t.Fatal("the trace never turned the page's Debugger on")
	}
	short := withPollGuard(ctx, 2*time.Second)

	// The thread spins in spinForever once the wait has started; the wait reports it and resumes the page, which spins on.
	err = chromedp.Do(short, poll(`window.spun || (window.spun = true, setTimeout(() => spinForever(1000), 0)), false`))
	if err == nil {
		t.Fatal("a spinning page passed the wait")
	}
	for _, want := range []string{"diagnostic unavailable", "page thread paused in:", "spinForever " + server.URL + "/stuck.js:4:", `label="spin"`, "limit=1000"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in diagnostic: %v", want, err)
		}
	}

	// Ending the script (Runtime.terminateExecution interrupts it) frees the thread, which answers again; the page then
	// holds it in a synchronous request, where no JavaScript runs.
	if err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, cdpruntime.TerminateExecution, cdp.Empty{})
		return err
	})); err != nil {
		t.Fatal(err)
	}
	checkPoll(ctx, t, `window.spun === true`)
	err = chromedp.Do(short, poll(`window.holding || (window.holding = true, setTimeout(holdTheThread, 0)), false`))
	// It also says what each of the browser's processes did meanwhile: the held renderer waits.
	if err == nil || !strings.Contains(err.Error(), "page thread: no JavaScript to pause") || !strings.Contains(err.Error(), "CPU over 1s: ") ||
		!strings.Contains(err.Error(), "renderer ") {
		t.Fatalf("a page held in a synchronous request: %v", err)
	}
	release <- struct{}{}
	checkPoll(ctx, t, `window.held === true`)
}
