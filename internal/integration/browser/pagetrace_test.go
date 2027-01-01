//go:build browser

package browser

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/debugger"
	"github.com/chromedp/cdproto/inspector"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/systeminfo"
	"github.com/chromedp/chromedp"
)

// pageTrace keeps what a tab did, from the browser's events: its navigations and lifecycle, the requests that failed
// or are still pending, console errors, exceptions, dialogs and crashes. A wait that times out prints it, so a page
// that never started says why (a script that did not load, a navigation that never committed, a renderer that
// stopped answering) without a rerun. It reads only events, so it works when the page itself no longer answers. It also
// enables the page's Debugger, so that a wait whose page no longer answers can pause it and report the stack it is
// stuck in (stuck): Debugger.pause interrupts running JavaScript, but Debugger.enable waits for the page's thread.
type pageTrace struct {
	mu        sync.Mutex
	start     time.Time
	last      time.Time
	events    []string
	failed    []string
	pending   map[network.RequestID]string
	scripts   map[cdp.ScriptID]string // the URL of each script with one, for the frames of stuck
	debugging bool                    // the page's Debugger is on, which stuck needs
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
	fresh := &pageTrace{start: time.Now(), pending: map[network.RequestID]string{}, scripts: map[cdp.ScriptID]string{}}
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
	// The Debugger is enabled without waiting: a page that already does not answer must not hold the trace, or the wait
	// that starts it.
	go tr.enableDebugger(ctx, target)
	return tr, nil
}

// enableDebugger enables the page's Debugger and notes that it is on, giving up after a minute.
func (tr *pageTrace) enableDebugger(ctx context.Context, target *chromedp.Target) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if _, err := cdp.Call(ctx, target, debugger.Enable, debugger.EnableParams{}); err == nil {
		tr.mu.Lock()
		tr.debugging = true
		tr.mu.Unlock()
	}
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
	// The Debugger's events are the trace's own (every evaluation is a script): they say nothing of what the page did.
	switch e := ev.(type) {
	case *debugger.EventScriptParsed:
		if e.URL != "" {
			tr.scripts[e.ScriptID] = e.URL
		}
		return
	case *debugger.EventScriptFailedToParse, *debugger.EventPaused, *debugger.EventResumed:
		return
	}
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

// stuckFrames and stuckLocals bound what stuck reports: the innermost frames, and the local values of the first few.
const stuckFrames, stuckLocals = 12, 3

// stuck reports what the page's thread is doing when the page no longer answers: it pauses the page (Debugger.pause is
// dispatched while JavaScript runs), reads the stack with each frame's script, line and column and the innermost frames'
// local values, and resumes it. A page that does not pause within its time runs no JavaScript: it is in layout, in a
// synchronous call to the browser, or gone. It needs the Debugger the trace enabled.
func (tr *pageTrace) stuck(parent context.Context, target *chromedp.Target) string {
	if !tr.debuggerOn() {
		return "page thread: its Debugger never came on, so it cannot be paused"
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	paused := make(chan *debugger.EventPaused, 1)
	if err := chromedp.Listen(ctx, func(ev any) {
		if e, ok := ev.(*debugger.EventPaused); ok {
			select {
			case paused <- e:
			default:
			}
		}
	}); err != nil {
		return "page thread: " + err.Error()
	}
	// The pause's reply comes only once the page has paused, so it is not waited for: the event says so.
	go func() { _, _ = cdp.Call(ctx, target, debugger.Pause, cdp.Empty{}) }()
	var e *debugger.EventPaused
	select {
	case e = <-paused:
	case <-time.After(3 * time.Second):
		// The pause stays asked for until the next statement runs; turning the Debugger off and on again drops it, once the
		// thread is free, so the page does not stop later.
		go func() {
			later, stop := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
			defer stop()
			_, _ = cdp.Call(later, target, debugger.Disable, cdp.Empty{})
			tr.enableDebugger(later, target)
		}()
		return "page thread: no JavaScript to pause in 3s (layout, a synchronous call, or a renderer that is gone); " + processCPU(parent)
	}
	defer func() { _, _ = cdp.Call(ctx, target, debugger.Resume, debugger.ResumeParams{}) }()
	var b strings.Builder
	b.WriteString("page thread paused in:")
	for i, f := range e.CallFrames {
		if i == stuckFrames {
			fmt.Fprintf(&b, "\n    … %d more frames", len(e.CallFrames)-i)
			break
		}
		name := f.FunctionName
		if name == "" {
			name = "(anonymous)"
		}
		tr.mu.Lock()
		script := tr.scripts[f.Location.ScriptID]
		tr.mu.Unlock()
		column := int64(0)
		if f.Location.ColumnNumber != nil {
			column = *f.Location.ColumnNumber
		}
		fmt.Fprintf(&b, "\n    %s %s:%d:%d", name, script, f.Location.LineNumber+1, column+1)
		if i < stuckLocals {
			if locals := frameLocals(ctx, target, f); locals != "" {
				b.WriteString(" " + locals)
			}
		}
	}
	return b.String()
}

// frameLocals lists a paused frame's local and block variables with their values, each cut to 60 characters.
func frameLocals(ctx context.Context, target *chromedp.Target, f *debugger.CallFrame) string {
	own := true
	var vars []string
	for _, scope := range f.ScopeChain {
		if scope.Type != debugger.ScopeTypeLocal && scope.Type != debugger.ScopeTypeBlock || scope.Object == nil || scope.Object.ObjectID == "" {
			continue
		}
		props, err := cdp.Call(ctx, target, cdpruntime.GetProperties, cdpruntime.GetPropertiesParams{ObjectID: scope.Object.ObjectID, OwnProperties: &own})
		if err != nil {
			continue
		}
		for _, p := range props.Result {
			if p.Value == nil || p.Name == "this" {
				continue
			}
			v := p.Value.Description
			switch {
			case p.Value.UnserializableValue != "":
				v = string(p.Value.UnserializableValue)
			case len(p.Value.Value) > 0:
				v = string(p.Value.Value)
			case v == "":
				v = string(p.Value.Type)
			}
			if r := []rune(v); len(r) > 60 {
				v = string(r[:60]) + "…"
			}
			vars = append(vars, p.Name+"="+v)
		}
	}
	if len(vars) == 0 {
		return ""
	}
	return "{" + strings.Join(vars, ", ") + "}"
}

// debuggerOn says whether the page's Debugger is on (stuck needs it).
func (tr *pageTrace) debuggerOn() bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.debugging
}

// processCPU reports the share of a CPU each process of the browser used over one second, which the browser answers
// without the page: a busy renderer computes (layout, or a loop outside JavaScript), an idle one waits (a synchronous
// call, or messages that never reach it).
func processCPU(parent context.Context) string {
	c := chromedp.FromContext(parent)
	if c == nil || c.Browser == nil {
		return "processes: no browser"
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	first, err := cdp.Call(ctx, c.Browser, systeminfo.GetProcessInfo, cdp.Empty{})
	if err != nil {
		return "processes: " + err.Error()
	}
	start := time.Now()
	select {
	case <-time.After(time.Second):
	case <-ctx.Done():
		return "processes: " + ctx.Err().Error()
	}
	second, err := cdp.Call(ctx, c.Browser, systeminfo.GetProcessInfo, cdp.Empty{})
	if err != nil {
		return "processes: " + err.Error()
	}
	elapsed := time.Since(start).Seconds()
	before := map[int64]float64{}
	for _, p := range first.ProcessInfo {
		before[p.ID] = p.CPUTime
	}
	parts := make([]string, 0, len(second.ProcessInfo))
	for _, p := range second.ProcessInfo {
		parts = append(parts, fmt.Sprintf("%s %d %.0f%%", p.Type, p.ID, 100*(p.CPUTime-before[p.ID])/elapsed))
	}
	slices.Sort(parts)
	return "CPU over 1s: " + strings.Join(parts, ", ")
}
