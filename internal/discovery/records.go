package discovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// retiredUsage is the last usage of a generation that ended, and what had been reported of it.
type retiredUsage struct {
	generation int
	psid       string
	usage      usageSnap
	sent       usageSnap
	sentSet    bool
}

// pendingFact is a fact about a session whose lane the console has not assigned yet. A fact names its lane,
// so it waits until the assignment arrives.
type pendingFact struct {
	eventType string
	atMs      int64
	laneGen   int
	payload   any
}

// record is what discovery remembers of one session between cycles.
type record struct {
	key      string
	provider string
	headless bool
	proc     proc.Proc
	thread   string

	laneEnvironment proc.LaneEnvironment
	environmentRead bool
	environmentAt   time.Time
	firstSeen       time.Time
	seenAt          time.Time
	endedAt         time.Time
	// unjoinedAt is when the join first left out this session while its process still ran; zero while it is joined.
	unjoinedAt time.Time

	laneID     string
	kind       string
	generation int
	// adopted says the console took the session as an observed one in place of a managed lane it does not know
	// (an assignment that replaces that lane): the pane's lane and the noted launch no longer name its lane.
	adopted bool
	psid    string
	method  string
	// bindPending says the provider session ID bound or changed and its fact is not yet queued.
	bindPending bool

	state        string
	reason       string
	source       string
	stateAt      time.Time
	stateUnknown bool
	// derived says a source has decided the state at least once, so starting is no longer the default.
	derived bool
	screen  screenObservation

	activity time.Time
	cpuBase  time.Duration
	cpuSet   bool

	// sentRow is the last row reported, and cur the row as of the last cycle.
	rowSent bool
	sentRow protocol.SessionRow
	rowAt   time.Time
	cur     protocol.SessionRow
	sess    merge.Session

	untested bool
	version  string
	// ctxLogged says the missing context use of the session was logged, so it is logged once; ctxOverLogged
	// says the same of a context use with more tokens than its window.
	ctxLogged     bool
	ctxOverLogged bool

	usageNow     usageSnap
	usageSent    usageSnap
	usageSentAt  time.Time
	usageSentSet bool
	// retired holds the last counters of the generations that ended since the last cycle.
	retired []retiredUsage
	// reported is the newest usage.session payload emitted or held for the session, cost included.
	reported *protocol.UsageSession

	pending       []pendingFact
	unboundSig    string
	noRolloutSent bool
}

// laneThread is the thread that tells a daemon thread's lane apart from its daemon's other threads.
func (r *record) laneThread() string {
	if r.headless {
		return r.thread
	}
	return ""
}

// startOver makes the session report everything again, for a lane that holds none of it: the row, the provider
// session, and the usage of the generation. What waited to be sent under the lane the session left goes with it.
func (r *record) startOver() {
	r.rowSent = false
	r.pending, r.retired = nil, nil
	r.reported = nil
	r.usageSent, r.usageSentSet = usageSnap{}, false
	if r.psid != "" {
		if r.method == "" {
			r.method = r.sess.Method
		}
		r.bindPending = true
	}
}

// touch advances last_activity_at to t when t is later.
func (r *record) touch(t time.Time) {
	if t.After(r.activity) {
		r.activity = t
	}
}

// summary is the record's entry in the live summary of the relay.
func (e *Engine) summary(r *record) protocol.SummarySession {
	s := protocol.SummarySession{
		LaneID: r.laneID, Generation: r.generation, State: r.state, LastActivityAt: r.activity.UnixMilli(),
		InputTokens: r.usageNow.input, OutputTokens: r.usageNow.output,
		CacheReadTokens: r.usageNow.cacheR, CacheCreationTokens: r.usageNow.cacheC,
	}
	if r.usageNow.context > 0 {
		ctx := r.usageNow.context
		s.ContextTokens = &ctx
	}
	s.CostUSD = e.costOf(r.provider, r.psid, r.usageNow)
	return s
}

func (e *Engine) emit(eventType string, atMs int64, laneID string, generation int, payload any) {
	ev, err := protocol.NewEvent(0, "", eventType, atMs, laneID, generation, payload)
	if err != nil {
		e.log.Error("event not built", "type", eventType, "err", err)
		return
	}
	e.out = append(e.out, ev)
}

// known says the console has been told the session's lane by a row, so facts about the session can follow.
// A lane assigned by the console, or read from a tmux session option, is not known to the console until a
// row carries it: the console repeats an assignment until then.
func (r *record) known() bool {
	return r.laneID != "" && r.rowSent && r.sentRow.LaneID == protocol.NullString(r.laneID)
}

// fact emits a fact about a session, or holds it until the console knows the session's lane.
func (e *Engine) fact(r *record, eventType string, atMs int64, generation int, payload any) {
	r.noteReported(eventType, payload)
	if !r.known() {
		r.hold(pendingFact{eventType, atMs, generation, payload})
		return
	}
	e.emit(eventType, atMs, r.laneID, generation, payload)
}

// maxPending bounds the facts a session holds while the console has not answered with a lane.
const maxPending = 128

// hold keeps a fact until the lane is known. A newer usage.session of the same generation replaces an older
// one, because the counters are cumulative, and the oldest fact goes when the queue is full.
func (r *record) hold(f pendingFact) {
	if f.eventType == protocol.EventUsageSession {
		for i := range r.pending {
			if r.pending[i].eventType == f.eventType && r.pending[i].laneGen == f.laneGen {
				r.pending[i] = f
				return
			}
		}
	}
	if len(r.pending) >= maxPending {
		r.pending = r.pending[1:]
	}
	r.pending = append(r.pending, f)
}

// flush emits the facts that waited for the lane, oldest first. A session that ends flushes them whether or
// not a row carried its lane, because the console assigned it.
func (e *Engine) flush(r *record, force bool) {
	if r.laneID == "" || len(r.pending) == 0 || (!force && !r.known()) {
		return
	}
	for _, p := range r.pending {
		e.emit(p.eventType, p.atMs, r.laneID, p.laneGen, p.payload)
		if bound, ok := p.payload.(protocol.ProviderSessionBound); ok {
			e.noteBound(r, bound.Generation, bound.ProviderSessionID)
		}
	}
	r.pending = nil
}

// compose joins the sources into sessions and turns the difference from the last cycle into events.
func (e *Engine) compose(ctx context.Context, claudes []merge.ClaudeInput, codexes []merge.CodexProc, threads []merge.Thread, canEnd bool) {
	for i := range claudes {
		c := &claudes[i]
		sid := ""
		switch {
		case c.Registry != nil:
			sid = c.Registry.SessionID
		case c.TranscriptSessionID != "":
			sid = c.TranscriptSessionID
		}
		if t := e.transcripts[sid]; t != nil && t.tail.primed && sid != "" {
			c.Tail, c.Subagents, c.SubagentList = &t.state, len(t.subs), e.claudeSubagents(t)
		}
	}
	live := map[string]bool{}
	for key, r := range e.records {
		if r.headless {
			live[key] = true
		}
	}
	boundOwners := map[protocol.ProcessKey]bool{}
	for _, entry := range e.lanes.entries {
		if entry.Provider == protocol.ProviderCodex && entry.ProviderSessionID != "" {
			boundOwners[protocol.ProcessKey{PID: entry.PID, ProcessStartedAt: entry.StartedAt}] = true
		}
	}
	sessions := merge.Join(merge.Input{BoundOwners: boundOwners, Now: e.now, Table: e.table, Panes: e.paneBy, Claude: claudes, Codex: codexes, Threads: threads, Live: live})
	e.prepareHandoffs(sessions)
	seen := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		seen[s.Key] = true
		e.apply(ctx, s)
	}
	if !canEnd {
		return
	}
	for _, key := range sortedKeys(e.records) {
		if seen[key] {
			continue
		}
		r := e.records[key]
		if evidence, gone := e.goneEvidence(ctx, r, sessions); gone {
			e.end(r, evidence)
		} else if r.unjoinedAt.IsZero() {
			r.unjoinedAt = e.now
			e.log.Warn("a session's process runs but discovery did not find the session this cycle; it is kept",
				"lane", r.laneID, "kind", r.kind, "provider", r.provider, "pid", r.proc.PID,
				"process_started_at", r.proc.StartedAt(), "why", evidence)
		}
	}
}

// The evidence that a session left out by the join has ended (session-discovery.md, "Merge algorithm", step 9).
const (
	evidenceAbsent   = "process_absent"
	evidencePIDReuse = "pid_reused"
	evidenceExec     = "exec"
	evidenceWrapper  = "wrapper"
	evidenceDormant  = "dormant"
)

// goneEvidence says whether a session that the join left out has ended, and on what evidence. A session ends only on
// positive evidence that its own process is gone: absent from a process table read whole and from a probe of its PID,
// a PID that runs with another start time, a process that no longer runs the provider, or a Codex launcher that
// discovery now omits for its bound native child. A daemon thread ends when it is dormant, its process running on. When
// it returns false, the string says why the session is kept, for the log.
func (e *Engine) goneEvidence(ctx context.Context, r *record, sessions []merge.Session) (string, bool) {
	if r.headless {
		return evidenceDormant, true
	}
	cur, inTable := e.table.Get(r.proc.PID)
	if !inTable {
		prober, ok := e.cfg.Procs.(proc.Prober)
		if !ok {
			return evidenceAbsent, true
		}
		probed, err := prober.Probe(ctx, r.proc.PID)
		switch {
		case errors.Is(err, proc.ErrGone):
			return evidenceAbsent, true
		case err != nil:
			return "the process is not in the table and its probe failed: " + err.Error(), false
		}
		cur = probed
	}
	if cur.StartedAt() != r.proc.StartedAt() {
		return evidencePIDReuse, true
	}
	if !runsProvider(r.provider, cur.Comm) {
		return evidenceExec, true
	}
	if r.provider == protocol.ProviderCodex {
		for _, s := range sessions {
			if s.Provider == protocol.ProviderCodex && !s.Headless && s.ProviderSessionID != "" && e.table.LauncherPath(r.proc.PID, s.Proc.PID) {
				return evidenceWrapper, true
			}
		}
	}
	return "its process runs with the same start time", false
}

// runsProvider says whether a process's comm is still one of the provider's (session-discovery.md, "Process
// identification").
func runsProvider(provider, comm string) bool {
	if provider == protocol.ProviderCodex {
		return comm == "codex"
	}
	return comm == "claude" || comm == "node"
}

func (e *Engine) newRecord(s merge.Session) *record {
	r := &record{
		key: s.Key, provider: s.Provider, headless: s.Headless, proc: s.Proc, thread: s.ThreadID,
		firstSeen: e.now, kind: protocol.KindObserved, generation: 1,
	}
	if s.Pane != nil && s.Pane.Managed() && protocol.ValidULID(s.Pane.Lane) {
		r.laneID, r.kind = s.Pane.Lane, protocol.KindManaged
		if g, err := strconv.Atoi(s.Pane.Generation); err == nil && g >= 1 {
			r.generation = g
		}
	}
	// The launch noted for the process gives its lane, whether or not the pane was read before the session was
	// first seen.
	if launch, ok := e.launchOf(r); ok {
		r.laneID, r.kind = launch.LaneID, protocol.KindManaged
		if launch.Generation >= 1 {
			r.generation = launch.Generation
		}
	}
	entry := e.lanes.touch(s.Provider, s.Proc.PID, s.Proc.StartedAt(), r.laneThread(), e.now)
	switch {
	case entry.LaneID == "" || entry.LaneID == r.laneID:
		// The entry has nothing to say about the lane.
	case r.kind == protocol.KindObserved || entry.Adopted:
		// A lane the console assigned to an observed session is the session's. So is the lane that replaced a
		// managed lane the console does not know: the session stays observed under it after a restart of atcd.
		r.laneID, r.kind, r.adopted = entry.LaneID, protocol.KindObserved, entry.Adopted
	default:
		// The entry holds a lane this managed session does not have: the lane of its pane or launch replaces it.
		entry.LaneID, entry.Generation, entry.ProviderSessionID, entry.Adopted = r.laneID, r.generation, "", false
		e.lanes.dirty = true
	}
	if entry.Generation > r.generation {
		r.generation = entry.Generation
	}
	r.psid = entry.ProviderSessionID
	return r
}

// launchOf returns the launch noted for the session's process, when it names a lane the session has not given up.
func (e *Engine) launchOf(r *record) (Launch, bool) {
	if r.headless {
		return Launch{}, false
	}
	launch, ok := e.launch[protocol.ProcessKey{PID: r.proc.PID, ProcessStartedAt: r.proc.StartedAt()}]
	if _, given := e.abandoned[launch.LaneID]; !ok || !protocol.ValidULID(launch.LaneID) || given {
		return Launch{}, false
	}
	return launch.Launch, true
}

// followLaunch puts a session whose process has a noted launch on the launch's managed lane. A session with no lane
// takes it. A session that holds another lane, one the console assigned while discovery had not yet seen the
// launch, reports under the launch's lane from then on, as a new session of it, and the lane it leaves is not taken
// back. A session the console adopted in place of a managed lane it does not know keeps its lane.
func (e *Engine) followLaunch(r *record) {
	launch, ok := e.launchOf(r)
	if !ok || r.adopted || (r.laneID == launch.LaneID && r.kind == protocol.KindManaged) {
		return
	}
	entry := e.lanes.touch(r.provider, r.proc.PID, r.proc.StartedAt(), r.laneThread(), e.cfgNow())
	switch left := r.laneID; {
	case left == "":
		r.generation = max(r.generation, launch.Generation)
	case left != launch.LaneID:
		e.abandon(left)
		r.generation = max(launch.Generation, 1)
		r.startOver()
		entry.Generation, entry.ProviderSessionID = r.generation, ""
		e.log.Info("a managed launch took a session from the lane the console had assigned to it",
			"pid", r.proc.PID, "left", left, "lane", launch.LaneID)
	}
	r.laneID, r.kind = launch.LaneID, protocol.KindManaged
	entry.LaneID, entry.Adopted = launch.LaneID, false
	e.lanes.dirty = true
}

// apply folds one session of this cycle into its record and emits what changed.
func (e *Engine) apply(ctx context.Context, s merge.Session) {
	r := e.records[s.Key]
	if r == nil {
		r = e.newRecord(s)
		e.records[s.Key] = r
	}
	if !r.unjoinedAt.IsZero() {
		e.log.Info("discovery found a session it had left out again", "lane", r.laneID, "pid", r.proc.PID,
			"left_out_for", e.now.Sub(r.unjoinedAt).String())
		r.unjoinedAt = time.Time{}
	}
	r.sess, r.seenAt = s, e.now
	e.followLaunch(r)
	e.lanes.touch(s.Provider, s.Proc.PID, s.Proc.StartedAt(), r.laneThread(), e.now)
	if !r.environmentRead && (r.environmentAt.IsZero() || e.now.Sub(r.environmentAt) >= e.iv.Process) {
		r.environmentAt = e.now
		if reader, ok := e.cfg.Procs.(proc.LaneEnvironmentSource); ok {
			if env, err := reader.LaneEnvironment(ctx, s.Proc.PID); err == nil {
				r.laneEnvironment, r.environmentRead = env, true
			}
		}
	}
	e.updateBinding(r, s)
	// Activity is read first: the visible prompt fallback refuses an idle correction while it advances.
	e.updateActivity(r, s)
	s.State = e.screenState(ctx, r, s)
	e.updateState(r, s)
	e.markWorking(r)

	r.version = e.versionOf(ctx, s)
	r.untested = r.version != "" && !Tested(s.Provider, r.version)
	r.usageNow = e.usageOf(r)
	e.checkContext(r)
	row := e.buildRow(r, s)
	e.rememberOwner(r, &row)
	r.cur = row

	e.emitRow(r, row)
	e.flush(r, false)
	e.deferRetired(r)
	e.emitRetired(r)
	e.emitBinding(r)
	e.emitUnbound(r, s)
	e.emitUsage(r, false)
}

// updateBinding handles the provider session ID: a first ID binds, and a different ID under the same
// process key starts the next generation, after the old generation's final usage.
func (e *Engine) updateBinding(r *record, s merge.Session) {
	psid := s.ProviderSessionID
	if psid == "" || psid == r.psid {
		return
	}
	if r.psid != "" {
		// The old generation's last counters are read before its transcript is dropped, and reported after
		// the row that tells the console the next generation began.
		r.usageNow = e.usageOf(r)
		r.retired = append(r.retired, retiredUsage{r.generation, r.psid, r.usageNow, r.usageSent, r.usageSentSet})
		r.generation++
		r.usageSent, r.usageSentSet = usageSnap{}, false
	}
	r.psid, r.method, r.bindPending = psid, s.Method, true
}

// noteBound records in lanes.json the generation and provider session ID whose fact was reported, so a
// restart of atcd neither reports the binding again nor mistakes a /clear that happened meanwhile for none.
func (e *Engine) noteBound(r *record, generation int, psid string) {
	if entry := e.lanes.get(r.proc.PID, r.proc.StartedAt(), r.laneThread()); entry != nil {
		entry.Generation, entry.ProviderSessionID = generation, psid
		e.lanes.dirty = true
	}
}

func (e *Engine) emitBinding(r *record) {
	if !r.bindPending {
		return
	}
	r.bindPending = false
	e.fact(r, protocol.EventSessionProviderSessionBound, e.now.UnixMilli(), r.generation, protocol.ProviderSessionBound{
		Generation: r.generation, ProviderSessionID: r.psid, Method: r.method,
	})
	if r.known() {
		e.noteBound(r, r.generation, r.psid)
	}
}

// emitUnbound reports a Codex client that cannot be bound: ambiguous at once, no_rollout after 30 seconds.
func (e *Engine) emitUnbound(r *record, s merge.Session) {
	switch {
	case s.Unbound != nil:
		sig := s.Unbound.Reason + ":" + joinStrings(s.Unbound.Candidates)
		if sig == r.unboundSig {
			return
		}
		r.unboundSig = sig
		e.fact(r, protocol.EventSessionUnbound, e.now.UnixMilli(), r.generation, protocol.SessionUnbound{Reason: s.Unbound.Reason, Candidates: s.Unbound.Candidates})
	case s.NoRollout && s.Provider == protocol.ProviderCodex && !r.noRolloutSent && e.now.Sub(r.firstSeen) >= e.iv.NoRolloutAfter:
		r.noRolloutSent = true
		e.fact(r, protocol.EventSessionUnbound, e.now.UnixMilli(), r.generation, protocol.SessionUnbound{Reason: protocol.UnboundNoRollout})
	case s.Unbound == nil && !s.NoRollout:
		r.unboundSig = "" // bound now: a later loss of the binding reports again
	}
}

func joinStrings(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ","
		}
		out += v
	}
	return out
}

// updateState applies the derived state. When no source decides, the session keeps its last state and gets
// the warning state_unknown; a session that never had a state stays starting.
func (e *Engine) updateState(r *record, s merge.Session) {
	d := s.State
	r.stateUnknown = false
	if !d.Decided() {
		switch {
		case r.state == "":
			r.state, r.reason, r.source, r.stateAt = protocol.StateStarting, "", protocol.SourceProcess, e.now
		case r.reason == protocol.StateReasonAwaitingDialog:
			// A first-run dialog was answered before the provider wrote anything: the session starts again.
			r.derived = false
			r.state, r.reason, r.source, r.stateAt = protocol.StateStarting, "", protocol.SourceProcess, laterThan(e.now, r.stateAt)
		case r.state == protocol.StateStarting && r.kind == protocol.KindObserved && e.now.Sub(s.Proc.Start) >= NoTranscriptAfter && !e.hasTranscript(r, s):
			r.state, r.reason, r.source, r.stateAt = protocol.StateIdle, "no_transcript", protocol.SourceProcess, e.now
		case r.derived:
			r.stateUnknown = true
		}
		return
	}
	r.derived = true
	if r.state == d.State {
		if r.reason == "no_transcript" {
			r.stateAt = e.now
		}
		if (r.reason == protocol.StateReasonCompacting) != (d.Reason == protocol.StateReasonCompacting) {
			// Compaction starting or ending is news the console keeps as a state change (worker-protocol.md, Row
			// rules), dated after the state it replaces.
			r.stateAt = laterThan(e.now, r.stateAt)
		}
		r.reason, r.source = d.Reason, d.Source
		return
	}
	at := d.At
	if at.IsZero() || at.After(e.now) {
		at = e.now
	}
	if r.state == "" {
		// First sight: the source dates the state, and a state older than the process cannot be.
		if at.Before(s.Proc.Start) {
			at = s.Proc.Start
		}
	} else if !at.After(r.stateAt) {
		// A state is dated after the one it replaces, whatever its source says. The console keeps the state with
		// the newest state_at, and `starting` is dated by the cycle that first saw the process, which can be
		// later than the registry file that decides the state a moment after.
		at = r.stateAt.Add(time.Millisecond)
	}
	r.state, r.reason, r.source, r.stateAt = d.State, d.Reason, d.Source, at
}

// updateActivity advances last_activity_at from the registry, the records of the session's files, and any
// growth of them since the first read.
func (e *Engine) updateActivity(r *record, s merge.Session) {
	if r.activity.IsZero() {
		r.touch(s.Proc.Start)
	}
	r.touch(s.LastRecordAt)
	if reg := s.Registry; reg != nil {
		r.touch(millis(reg.UpdatedAt))
		r.touch(millis(reg.StatusUpdatedAt))
	}
	if s.Provider == protocol.ProviderClaude {
		if t := e.transcripts[r.psid]; t != nil {
			r.touch(t.grewAt)
		}
	}
	for _, id := range s.Threads {
		if th := e.threads[id]; th != nil {
			r.touch(th.grewAt)
		}
	}
	if r.activity.After(e.now) {
		r.activity = e.now
	}
}

func millis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// markWorking tells the files of a session how often to be polled.
func (e *Engine) markWorking(r *record) {
	working := r.state == protocol.StateWorking || r.state == protocol.StateWaitingForInput
	if t := e.transcripts[r.psid]; t != nil && r.provider == protocol.ProviderClaude {
		t.working = working
	}
	for _, id := range r.sess.Threads {
		if th := e.threads[id]; th != nil {
			th.working = working
		}
	}
}

// versionOf returns the CLI version a session runs: the registry's for Claude, and for Codex what
// `<exe> --version` says of the process that stands for the session.
func (e *Engine) versionOf(ctx context.Context, s merge.Session) string {
	if s.Provider == protocol.ProviderClaude {
		return s.CLIVersion
	}
	info := e.procInfo[procKey(s.Proc)]
	if info == nil {
		return ""
	}
	if info.version == "" && (info.verTried.IsZero() || e.now.Sub(info.verTried) >= e.iv.Reconcile) {
		info.verTried = e.now
		withExe := s.Proc
		if withExe.Exe == "" {
			withExe.Exe = info.exe
		}
		info.version = e.cfg.CodexVersion(ctx, withExe)
	}
	return info.version
}

// warnings lists the warnings of a session, sorted.
func (e *Engine) warnings(r *record, s merge.Session) []string {
	set := map[string]bool{}
	for _, w := range s.Warnings {
		set[w] = true
	}
	if s.NoRegistry && e.now.Sub(r.firstSeen) >= e.iv.NoRegistryAfter {
		set[merge.WarnNoRegistry] = true
	}
	if r.untested {
		set[merge.WarnUntestedVersion] = true
	}
	if r.stateUnknown {
		set[merge.WarnStateUnknown] = true
	}
	if r.kind == protocol.KindManaged && e.orphans[r.laneID] {
		set[merge.WarnOrphanLane] = true
	}
	if e.formatDrift(r, s) {
		set[merge.WarnFormatDrift] = true
	}
	if why := e.contextMissing(r); why != "" {
		set[merge.WarnContextUnknown] = true
		if !r.ctxLogged {
			r.ctxLogged = true
			e.log.Warn("no context use for a live session", "lane", r.laneID, "provider", r.provider, "reason", why)
		}
	} else if r.usageNow.ctx.known() {
		r.ctxLogged = false
	}
	out := make([]string, 0, len(set))
	for w := range set {
		out = append(out, w)
	}
	slices.Sort(out)
	return out
}

// formatDrift applies the rule that more than half of the records of a session's file were refused.
func (e *Engine) formatDrift(r *record, s merge.Session) bool {
	if s.Provider == protocol.ProviderClaude {
		t := e.transcripts[r.psid]
		return t != nil && drifting(t.state.Lines, t.state.Rejected)
	}
	if len(s.Threads) == 0 {
		return false
	}
	th := e.threads[s.Threads[0]]
	return th != nil && th.state != nil && drifting(th.state.Lines, th.state.Rejected)
}

func (e *Engine) buildRow(r *record, s merge.Session) protocol.SessionRow {
	row := protocol.SessionRow{
		LaneID: protocol.NullString(r.laneID), Generation: r.generation, Provider: s.Provider, Kind: r.kind,
		PID: s.Proc.PID, ProcessStartedAt: s.Proc.StartedAt(), ClientPID: s.ClientPID, ProviderSessionID: r.psid,
		CWD: s.CWD, Branch: s.Branch, TerminalKind: s.TerminalKind, TTY: s.TTY,
		Title: s.Title, Model: s.Model, Effort: s.Effort, CLIVersion: r.version, Entrypoint: s.Entrypoint,
		State: r.state, StateReason: r.reason, StateSource: r.source, StateAt: r.stateAt.UnixMilli(),
		StartedAt: s.Proc.StartedAt(), LastActivityAt: r.activity.UnixMilli(), Subagents: s.Subagents, SubagentList: s.SubagentList,
		Warnings: e.warnings(r, s), Messaging: s.Messaging,
	}
	if parent := r.laneEnvironment.LaneID; r.kind == protocol.KindObserved && protocol.ValidULID(parent) && parent != r.laneID {
		row.ParentLaneID = parent
	}
	if row.Model == "" {
		row.Model = r.usageNow.model
	}
	if !s.StartedAt.IsZero() {
		row.StartedAt = s.StartedAt.UnixMilli()
	}
	if pane := s.Pane; pane != nil {
		row.TmuxSocket, row.TmuxConsole, row.TmuxTarget = pane.SocketPath, pane.Console(), pane.Target()
		if r.kind == protocol.KindManaged && protocol.ValidULID(pane.Launch) {
			row.LaunchID = pane.Launch
		}
	}
	if r.kind != protocol.KindManaged && e.cfg.Project != nil {
		if id := e.cfg.Project(s.CWD); protocol.ValidULID(id) {
			row.ProjectID = id
		}
	}
	return row
}

// emitRow reports the row when it changed. A change of last_activity_at alone is reported at most once per
// ActivityMinGap, and any other change at most once per RowMinGap.
func (e *Engine) emitRow(r *record, row protocol.SessionRow) {
	send := func() {
		e.emit(protocol.EventSessionUpdated, e.now.UnixMilli(), r.laneID, laneGen(r), row)
		r.sentRow, r.rowSent, r.rowAt = row, true, e.now
	}
	if !r.rowSent {
		send()
		return
	}
	a, b := row, r.sentRow
	activityChanged := a.LastActivityAt != b.LastActivityAt || !reflect.DeepEqual(a.SubagentList, b.SubagentList)
	a.LastActivityAt, b.LastActivityAt = 0, 0
	// A subagent's last activity is compared as the row's own is (session-discovery.md, "Subagents").
	a.SubagentList, b.SubagentList = merge.SubagentsQuiet(a.SubagentList), merge.SubagentsQuiet(b.SubagentList)
	switch {
	case !reflect.DeepEqual(a, b):
		if e.now.Sub(r.rowAt) >= e.iv.RowMinGap {
			send()
		}
	case activityChanged && e.now.Sub(r.rowAt) >= e.iv.ActivityMinGap:
		send()
	}
}

// laneGen is the generation an event of a lane carries: none while the lane is unassigned.
func laneGen(r *record) int {
	if r.laneID == "" {
		return 0
	}
	return r.generation
}

// usageDue says whether counters are to be reported: they are complete, they changed since the last report
// and, unless the generation ended, a minute passed since it.
func (e *Engine) usageDue(u, sent usageSnap, sentSet bool, sentAt time.Time, final bool) bool {
	switch {
	case !u.ok || !u.complete:
		return false
	case sentSet && u == sent:
		return false
	case !sentSet && u.input+u.output+u.cacheR+u.cacheC+u.reasons == 0:
		return false
	case !final && sentSet && e.now.Sub(sentAt) < e.iv.UsageMinGap:
		return false
	}
	return true
}

// emitUsage reports the cumulative counters of the session's generation: at most once per minute while they
// change, and once more when the generation ends. Totals that are still being scanned are not reported.
func (e *Engine) emitUsage(r *record, final bool) {
	u := e.withCost(r.provider, r.psid, r.usageNow)
	if !e.usageDue(u, r.usageSent, r.usageSentSet, r.usageSentAt, final) {
		return
	}
	e.fact(r, protocol.EventUsageSession, e.now.UnixMilli(), r.generation, usagePayload(r.provider, u, r.generation))
	r.usageSent, r.usageSentAt, r.usageSentSet = u, e.now, true
}

// emitRetired reports the final usage of each generation that ended.
func (e *Engine) emitRetired(r *record) {
	for _, rt := range r.retired {
		u := e.withCost(r.provider, rt.psid, rt.usage)
		if e.usageDue(u, rt.sent, rt.sentSet, time.Time{}, true) {
			e.fact(r, protocol.EventUsageSession, e.now.UnixMilli(), rt.generation, usagePayload(r.provider, u, rt.generation))
		}
	}
	r.retired = nil
}

// end reports a session whose process key is gone: its final usage, then the row with state ended. It logs the end
// at info level with its evidence.
func (e *Engine) end(r *record, evidence string) {
	reason := protocol.EndProcessGone
	if cur, alive := e.table.Get(r.proc.PID); r.headless && alive && cur.StartedAt() == r.proc.StartedAt() {
		reason = protocol.EndDormant
	} else if r.headless {
		evidence = evidenceAbsent
	}
	e.log.Info("session ended", "lane", r.laneID, "kind", r.kind, "provider", r.provider, "pid", r.proc.PID,
		"process_started_at", r.proc.StartedAt(), "end_reason", reason, "evidence", evidence)
	e.flush(r, true)
	r.usageNow = e.usageOf(r)
	e.deferRetired(r)
	e.emitRetired(r)
	if r.provider == protocol.ProviderClaude && r.psid != "" && e.usageScanPending(r.psid) {
		e.deferUsage(r, r.generation, r.psid, r.usageSent, r.usageSentSet)
	} else {
		e.emitUsage(r, true)
	}
	row := r.cur
	row.LaneID = protocol.NullString(r.laneID)
	row.ReplacesProcess = nil
	row.SubagentList = merge.FinishedSubagents(row.SubagentList)
	row.State, row.StateReason, row.StateSource, row.StateAt = protocol.StateEnded, merge.ReasonProcessExited, protocol.SourceProcess, e.now.UnixMilli()
	e.emit(protocol.EventSessionEnded, e.now.UnixMilli(), r.laneID, laneGen(r), protocol.SessionEnded{
		SessionRow: row, SessionEndInfo: protocol.SessionEndInfo{EndReason: reason},
	})
	r.cur, r.endedAt, r.pending = row, e.now, nil
	e.ended[r.key] = r
	delete(e.records, r.key)
	if !r.headless {
		// The process is gone, and so is what its launch told discovery. A daemon thread shares its daemon's
		// process key, which no launch names.
		delete(e.launch, protocol.ProcessKey{PID: r.proc.PID, ProcessStartedAt: r.proc.StartedAt()})
	}
}

// defaultCodexVersion returns the CodexVersion that runs `<exe> --version` and caches the answer by the
// executable's path and modification time, so a new Codex release is read once.
func defaultCodexVersion() func(ctx context.Context, p proc.Proc) string {
	var mu sync.Mutex
	cache := map[string]string{}
	return func(ctx context.Context, p proc.Proc) string {
		if p.Exe == "" || !strings.HasPrefix(filepath.Base(p.Exe), "codex") {
			return ""
		}
		info, err := os.Stat(p.Exe)
		if err != nil {
			return ""
		}
		key := p.Exe + "@" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
		mu.Lock()
		cached, ok := cache[key]
		mu.Unlock()
		if ok {
			return cached
		}
		out, err := proc.ExecRunner(ctx, nil, p.Exe, "--version")
		if err != nil {
			return ""
		}
		version := ParseVersion(string(out))
		mu.Lock()
		cache[key] = version
		mu.Unlock()
		return version
	}
}

func (e *Engine) hasTranscript(r *record, s merge.Session) bool {
	if r.provider == protocol.ProviderClaude {
		t := e.transcripts[r.psid]
		return t != nil && t.path != ""
	}
	return len(s.Threads) != 0
}

// laterThan is now, or a millisecond after the state it replaces when that is dated later: the console keeps the
// state with the newest state_at.
func laterThan(now, replaced time.Time) time.Time {
	if !now.After(replaced) {
		return replaced.Add(time.Millisecond)
	}
	return now
}
