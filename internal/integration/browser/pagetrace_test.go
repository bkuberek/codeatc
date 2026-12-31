//go:build browser

package browser

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/inspector"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// pageTrace keeps what a tab did, from the browser's events: its navigations and lifecycle, the requests that failed
// or are still pending, console errors, exceptions, dialogs and crashes. A wait that times out prints it, so a page
// that never started says why (a script that did not load, a navigation that never committed, a renderer that
// stopped answering) without a rerun. It reads only events, so it works when the page itself no longer answers.
type pageTrace struct {
	mu      sync.Mutex
	start   time.Time
	last    time.Time
	events  []string
	failed  []string
	pending map[network.RequestID]string
}

// pageTraceLimit bounds the events kept; failures are all kept.
const pageTraceLimit = 60

var pageTraces sync.Map // *chromedp.Target → *pageTrace

// tracePage starts the trace of the tab of ctx, once; a later call returns the same trace. Call it before the first
// navigation to see the whole load; poll starts it at the latest on its first wait.
func tracePage(ctx context.Context) (*pageTrace, error) {
	c := chromedp.FromContext(ctx)
	if c == nil {
		return nil, chromedp.ErrInvalidContext
	}
	if c.Target == nil {
		// Listen attaches the tab first.
		if err := chromedp.Listen(ctx, func(any) {}); err != nil {
			return nil, err
		}
	}
	return traceTarget(ctx, c.Target)
}

func traceTarget(ctx context.Context, target *chromedp.Target) (*pageTrace, error) {
	fresh := &pageTrace{start: time.Now(), pending: map[network.RequestID]string{}}
	existing, loaded := pageTraces.LoadOrStore(target, fresh)
	tr := existing.(*pageTrace)
	if loaded {
		return tr, nil
	}
	context.AfterFunc(ctx, func() { pageTraces.Delete(target) })
	if err := chromedp.Listen(ctx, tr.event); err != nil {
		pageTraces.Delete(target)
		return nil, err
	}
	return tr, nil
}

func (tr *pageTrace) note(format string, args ...any) {
	tr.events = append(tr.events, fmt.Sprintf("%.3fs ", time.Since(tr.start).Seconds())+fmt.Sprintf(format, args...))
	if len(tr.events) > pageTraceLimit {
		tr.events = slices.Delete(tr.events, 0, len(tr.events)-pageTraceLimit)
	}
}

func (tr *pageTrace) event(ev any) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.last = time.Now()
	switch e := ev.(type) {
	case *page.EventFrameStartedNavigating:
		tr.note("navigating %s %s", e.NavigationType, e.URL)
	case *page.EventFrameNavigated:
		if e.Frame.ParentID == "" {
			tr.note("navigated %s", e.Frame.URL)
		}
	case *page.EventNavigatedWithinDocument:
		tr.note("navigated within document %s", e.URL)
	case *page.EventLifecycleEvent:
		switch e.Name {
		case "init", "DOMContentLoaded", "load", "networkIdle":
			tr.note("lifecycle %s", e.Name)
		}
	case *page.EventJavascriptDialogOpening:
		tr.note("dialog %s %q", e.Type, e.Message)
	case *network.EventRequestWillBeSent:
		tr.pending[e.RequestID] = string(e.Type) + " " + e.Request.URL
	case *network.EventLoadingFinished:
		delete(tr.pending, e.RequestID)
	case *network.EventLoadingFailed:
		what := tr.pending[e.RequestID]
		delete(tr.pending, e.RequestID)
		if what == "" {
			what = string(e.Type)
		}
		line := fmt.Sprintf("%.3fs %s: %s", time.Since(tr.start).Seconds(), what, e.ErrorText)
		if e.Canceled {
			line += " (canceled)"
		}
		tr.failed = append(tr.failed, line)
	case *network.EventResponseReceived:
		if e.Response.Status >= 400 {
			tr.note("HTTP %d %s", e.Response.Status, e.Response.URL)
		}
	case *cdpruntime.EventExceptionThrown:
		d := e.ExceptionDetails
		text := d.Text
		if d.Exception != nil {
			text += " " + d.Exception.Description
		}
		tr.note("exception %s:%d %s", d.URL, d.LineNumber, text)
	case *cdpruntime.EventConsoleAPICalled:
		if e.Type == cdpruntime.ConsoleAPICalledTypeError || e.Type == cdpruntime.ConsoleAPICalledTypeWarning {
			var b strings.Builder
			for _, a := range e.Args {
				b.WriteString(" " + a.Description + string(a.Value))
			}
			tr.note("console.%s%s", e.Type, b.String())
		}
	case *cdplog.EventEntryAdded:
		if e.Entry.Level == cdplog.EntryLevelError {
			tr.note("log %s %s", e.Entry.Source, e.Entry.Text)
		}
	case *inspector.EventTargetCrashed:
		tr.note("renderer crashed")
	case *inspector.EventDetached:
		tr.note("detached: %s", e.Reason)
	}
}

// String reports the trace: failed and pending requests, then the latest events.
func (tr *pageTrace) String() string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "trace of %.1fs, last event %.1fs ago", time.Since(tr.start).Seconds(), time.Since(tr.last).Seconds())
	if tr.last.IsZero() {
		b.WriteString(" (none)")
	}
	if len(tr.failed) > 0 {
		b.WriteString("\n  failed requests:\n    " + strings.Join(tr.failed, "\n    "))
	}
	if len(tr.pending) > 0 {
		pending := make([]string, 0, len(tr.pending))
		for _, p := range tr.pending {
			pending = append(pending, p)
		}
		slices.Sort(pending)
		b.WriteString("\n  pending requests:\n    " + strings.Join(pending, "\n    "))
	}
	if len(tr.events) > 0 {
		b.WriteString("\n  events:\n    " + strings.Join(tr.events, "\n    "))
	}
	return b.String()
}

// browserSide reads what the browser process knows of the tab, which needs no answer from the page's renderer: its
// navigation history.
func browserSide(parent context.Context) string {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	history, err := chromedp.Run(ctx, chromedp.NavigationEntries())
	if err != nil {
		return "history unavailable: " + err.Error()
	}
	if history.CurrentIndex < 0 || int(history.CurrentIndex) >= len(history.Entries) {
		return fmt.Sprintf("history: %d entries, current %d", len(history.Entries), history.CurrentIndex)
	}
	return fmt.Sprintf("history: %d entries, current %s", len(history.Entries), history.Entries[history.CurrentIndex].URL)
}
