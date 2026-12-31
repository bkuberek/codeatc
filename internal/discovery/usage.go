package discovery

import (
	"bytes"
	"errors"
	"slices"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/pricing"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// scan is the background scan of one Claude transcript for its token totals. It reads the file front to
// back, one file at a time, within ScanBytesPerSecond, and then follows its end. The offset cache keeps its
// position and totals across restarts.
type scan struct {
	path  string
	inode uint64
	size  int64
	// off is where the next read starts, and seen is how far the file was examined.
	off  int64
	seen int64
	skip bool
	// complete says the scan has reached the end of the file once, so its totals are the file's.
	complete bool
	acc      *claude.UsageAcc
	// saved is what the offset cache holds of the scan, to write only what changed.
	saved offsetEntry
}

// newScan resumes a scan from the offset cache when the file is the one it describes, else starts at 0.
func (e *Engine) newScan(path string, info FileInfo) *scan {
	if cached := e.offsets.lookup(path, info); cached != nil {
		return &scan{
			path: path, inode: info.Inode, size: info.Size, off: cached.Offset, seen: cached.Offset, complete: cached.Complete,
			acc: claude.Restore(cached.Totals, cached.Context, cached.Model, cached.Recent), saved: *cached,
		}
	}
	return &scan{path: path, inode: info.Inode, size: info.Size, acc: &claude.UsageAcc{}}
}

// reset starts the scan again for a file that was replaced.
func (s *scan) reset(info FileInfo) {
	*s = scan{path: s.path, inode: info.Inode, size: info.Size, acc: &claude.UsageAcc{}}
}

var assistantWord = []byte(`"assistant"`)

// scanBudget is how many bytes one Step may scan: ScanBytesPerSecond over the time since the last Step, at
// least 1 MiB so a Step with an unchanged clock still moves, and at most what one StepInterval allows.
func (e *Engine) scanBudget() int64 {
	dt := e.now.Sub(e.last.scan)
	e.last.scan = e.now
	most := int64(ScanBytesPerSecond) * int64(e.iv.Step) / int64(1e9)
	if dt <= 0 || dt > e.iv.Step*4 {
		return most
	}
	return min(most, max(1<<20, int64(dt.Seconds()*ScanBytesPerSecond)))
}

// scanUsage spends the scan budget on the transcripts that have unread bytes, one file at a time.
func (e *Engine) scanUsage() {
	budget := e.scanBudget()
	var todo []*scan
	for _, sid := range sortedKeys(e.transcripts) {
		t := e.transcripts[sid]
		if t.scan != nil {
			todo = append(todo, t.scan)
		}
		for _, path := range sortedKeys(t.subs) {
			todo = append(todo, t.subs[path].scan)
		}
	}
	slices.SortStableFunc(todo, func(a, b *scan) int {
		switch {
		case a.complete == b.complete:
			return 0
		case !a.complete:
			return -1
		}
		return 1
	})
	for _, s := range todo {
		if budget <= 0 {
			return
		}
		if s.size < s.off {
			s.reset(FileInfo{Size: s.size, Inode: s.inode})
		}
		if s.seen >= s.size {
			continue
		}
		budget -= e.scanFile(s, budget)
	}
}

func (e *Engine) scanFile(s *scan, budget int64) int64 {
	to := min(s.size, s.off+budget)
	res, err := readLines(e.cfg.FS, s.path, s.off, to, s.skip, func(line []byte) {
		// Only assistant lines carry usage; the word is cheap to find and tolerant of spacing, and most lines
		// of a transcript are other records, which a full decode would only skip.
		if !bytes.Contains(line, assistantWord) {
			return
		}
		e.stats.Lines++
		parsed, err := claude.ParseLine(line)
		if err != nil {
			e.rejects.add("transcript", rejectReasonClaude(err), e.now)
			return
		}
		s.acc.Add(parsed)
	})
	e.stats.FileReads++
	e.stats.BytesRead += res.Bytes
	if err != nil {
		e.log.Warn("transcript scan failed", "path", s.path, "err", err)
		return 0
	}
	s.off, s.skip, s.seen = res.Next, res.Discarding, to
	if to >= s.size {
		s.complete = true
	}
	return max(res.Bytes, 1)
}

func rejectReasonClaude(err error) string {
	var rej *claude.Rejection
	if errors.As(err, &rej) {
		return string(rej.Reason)
	}
	return "unreadable"
}

// putScan writes the position and totals of a scan to the offset cache when they changed.
func (e *Engine) putScan(s *scan) {
	if s == nil || s.path == "" {
		return
	}
	entry := offsetEntry{
		Path: s.path, Inode: s.inode, Size: s.size, Offset: s.off, Complete: s.complete,
		Totals: s.acc.Totals, Context: s.acc.Context, Model: s.acc.Model,
	}
	if msgs := s.acc.Messages(); len(msgs) > PersistedRecent {
		entry.Recent = msgs[len(msgs)-PersistedRecent:]
	} else {
		entry.Recent = msgs
	}
	if info, err := e.cfg.FS.Stat(s.path); err == nil {
		entry.ModTime = info.ModTime.Unix()
	}
	if entry.Offset == s.saved.Offset && entry.Inode == s.saved.Inode && entry.Totals == s.saved.Totals && entry.Complete == s.saved.Complete {
		return
	}
	s.saved = entry
	e.offsets.put(&entry)
}

// persistScans saves every live scan to the offset cache.
func (e *Engine) persistScans() {
	for _, t := range e.transcripts {
		e.putScan(t.scan)
		for _, sub := range t.subs {
			e.putScan(sub.scan)
		}
	}
}

// usageSnap is the cumulative counters of a session generation, as discovery reports them.
type usageSnap struct {
	ok       bool
	complete bool
	model    string
	input    int64
	output   int64
	cacheR   int64
	cacheC   int64
	reasons  int64
	context  int64
	// ctx is how full the context window is; the zero value is unknown.
	ctx  contextUse
	cost sessionCost
}

// usageOf totals the usage a session's files show. A Claude session's totals are complete once its scans
// reached the end of each file; a Codex thread's totals are its newest token_count.
func (e *Engine) usageOf(r *record) usageSnap {
	if r.provider == protocol.ProviderClaude {
		t := e.transcripts[r.psid]
		if t == nil || t.scan == nil {
			return usageSnap{}
		}
		u := usageSnap{ok: true, complete: t.scan.complete, model: t.scan.acc.Model, context: t.scan.acc.Context}
		if u.model == "" {
			u.model = t.state.Model
		}
		var status *ContextReading
		if e.cfg.SessionContext != nil {
			status = e.cfg.SessionContext(r.provider, r.psid)
		}
		u.ctx = claudeContext(claudeRequest{used: u.context, at: t.state.LastAssistant.Timestamp, model: u.model}, status)
		total := t.scan.acc.Totals
		for _, sub := range t.subs {
			total = total.Add(sub.scan.acc.Totals)
			u.complete = u.complete && sub.scan.complete
		}
		u.input, u.output, u.cacheR, u.cacheC = total.Input, total.Output, total.CacheRead, total.CacheCreation
		return u
	}
	var total codex.Usage
	u := usageSnap{complete: true}
	for i, id := range r.sess.Threads {
		th := e.threads[id]
		if th == nil || th.state == nil || th.state.Tokens == nil {
			continue
		}
		u.ok = true
		total = total.Add(codex.UsageOf(th.state.Tokens.Total))
		if i == 0 {
			u.context = th.state.Tokens.Last.InputTokens
			u.model = th.state.Model
			u.ctx = codexContext(th.state.Tokens)
		}
	}
	u.input, u.output, u.cacheR, u.cacheC, u.reasons = total.Input, total.Output, total.CacheRead, total.CacheCreation, total.Reasoning
	return u
}

// sessionCost is comparable by value; an empty source means the estimate is unknown.
type sessionCost struct {
	usd    float64
	source string
}

// withCost selects the estimate before comparing a generation with its last report.
func (e *Engine) withCost(provider, psid string, u usageSnap) usageSnap {
	u.cost = e.sessionCostOf(provider, psid, u)
	return u
}

// usagePayload builds the usage.session event data of a generation, with its cost when there is one.
func usagePayload(provider string, u usageSnap, generation int) protocol.UsageSession {
	p := u.payload(generation)
	p.Provider = provider
	if u.cost.source != "" {
		p.CostUSD = &u.cost.usd
	}
	return p
}

// costOf is the API-equivalent estimate of a session's counters: the status line's figure for a Claude session
// that has one, and the price table's otherwise. A model the table does not list has none, which is nil and
// never 0 (metrics.md, "Cost semantics").
func (e *Engine) costOf(provider, psid string, u usageSnap) *float64 {
	cost := e.sessionCostOf(provider, psid, u)
	if cost.source == "" {
		return nil
	}
	return &cost.usd
}

func (e *Engine) sessionCostOf(provider, psid string, u usageSnap) sessionCost {
	if !u.ok {
		return sessionCost{}
	}
	if provider == protocol.ProviderClaude && e.cfg.SessionCost != nil {
		if usd, ok := e.cfg.SessionCost(provider, psid); ok {
			return sessionCost{usd: usd, source: "statusline"}
		}
	}
	if e.cfg.Prices == nil || u.model == "" {
		return sessionCost{}
	}
	cost, ok := e.cfg.Prices.Cost(provider, u.model, pricing.Tokens{Input: u.input, Output: u.output, CacheRead: u.cacheR, CacheCreation: u.cacheC})
	if !ok {
		return sessionCost{}
	}
	return sessionCost{usd: cost, source: "price_table"}
}

// payload builds the usage.session event data of a generation.
func (u usageSnap) payload(generation int) protocol.UsageSession {
	ctx := u.context
	p := protocol.UsageSession{
		Generation: generation, Model: u.model, InputTokens: u.input, OutputTokens: u.output, CacheReadTokens: u.cacheR,
		CacheCreationTokens: u.cacheC, ReasoningTokens: u.reasons, Source: protocol.UsageSourceTranscript,
	}
	if u.context > 0 {
		p.ContextTokens = &ctx
	}
	if u.ctx.known() {
		used, window, pct := u.ctx.used, u.ctx.window, u.ctx.pct
		p.ContextUsedTokens, p.ContextWindowTokens, p.ContextPct = &used, &window, &pct
	}
	return p
}

// emitWindows reports the newest reading of each Codex rate-limit window, when it changed. A window is
// named by its duration, and a window a plan does not have is not reported, never reported as 0%.
func (e *Engine) emitWindows() {
	type reading struct {
		window protocol.UsageWindow
		at     int64
	}
	best := map[string]reading{}
	for _, id := range sortedKeys(e.threads) {
		th := e.threads[id]
		if th.heldAt != e.now || th.state == nil || th.state.Limits == nil {
			continue
		}
		limits, at := th.state.Limits, th.state.LimitsAt.UnixMilli()
		for _, w := range limits.Windows() {
			name := protocol.WindowNameFor(w.WindowMinutes)
			r := reading{at: at, window: protocol.UsageWindow{
				Provider: protocol.ProviderCodex, WindowName: name, UsedPct: w.UsedPercent, ResetsAt: w.ResetsAt * 1000,
				WindowMinutes: w.WindowMinutes, PlanType: limits.PlanType, Source: protocol.WindowSourceCodex,
			}}
			if r.window.Validate() != nil {
				continue
			}
			if old, ok := best[name]; !ok || r.at > old.at {
				best[name] = r
			}
		}
	}
	for _, name := range sortedKeys(best) {
		r := best[name]
		if prev, ok := e.windows[name]; ok && prev == r.window {
			continue
		}
		e.windows[name] = r.window
		e.emit(protocol.EventUsageWindow, r.at, "", 0, r.window)
	}
}
