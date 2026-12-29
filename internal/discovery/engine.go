package discovery

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/discovery/watch"
	"github.com/bkuberek/codeatc/internal/pricing"
	"github.com/bkuberek/codeatc/internal/protocol"
	labtmux "github.com/bkuberek/codeatc/internal/tmux"
)

// Config is what an Engine needs. Only Home is required; every other field has a default that reads the
// real machine, and tests replace the sources.
type Config struct {
	// Home is the home directory: ~/.claude, ~/.codex and ~/.local/state/atcd live under it.
	Home string
	// StateDir holds lanes.json and offsets.json. The default is <Home>/.local/state/atcd.
	StateDir string
	// TmuxTmpDir is TMUX_TMPDIR, empty for /tmp. UID is the user whose socket directory is read.
	TmuxTmpDir string
	UID        int
	// SelfPID is atcd's own process: its children (ps, lsof, `codex --version`) are never sessions.
	SelfPID int

	// Procs reads the process table. Tmux finds the tmux sockets and lists their panes. FS reads files.
	Procs proc.Source
	Tmux  dtmux.Source
	FS    FS
	// TmuxOptions configures the default Tmux.
	TmuxOptions labtmux.Options
	// Clock returns the time; the default is time.Now.
	Clock func() time.Time
	// CodexVersion returns the version of the Codex CLI a process runs, "" when unknown. The default runs
	// `<exe> --version`, cached by the executable's path and modification time.
	CodexVersion func(ctx context.Context, p proc.Proc) string
	// Project resolves a working directory to a project ID, "" for none. The daemon supplies the project
	// registry it received with desired state.
	Project func(cwd string) string
	// Prices is the price table that estimates the API-equivalent cost of a session's counters (usage.session's
	// cost_usd and the live summary's). The default is none: no estimate is reported (metrics.md, "Cost
	// semantics"). The daemon sets pricing.Default().
	Prices *pricing.Table
	// SessionCost returns the cost that Claude's status line reported for a session, which usage.session
	// carries for Claude in place of the estimate. The daemon sets the usage collector's.
	SessionCost func(provider, providerSessionID string) (float64, bool)
	// SessionContext returns the context window that Claude's status line reported for a session, nil when it
	// has none. The daemon sets the usage collector's.
	SessionContext func(provider, providerSessionID string) *ContextReading
	// Logger receives what discovery logs; the default is slog.Default.
	Logger *slog.Logger
	// Scale multiplies every interval of the loop (Intervals), so that a test runs a cycle of the spec in a
	// fraction of the time. Zero means 1, which is what the daemon runs with.
	Scale float64
}

// paths of the sources, under Home.
type paths struct {
	claudeSessions string
	claudeProjects string
	codexLocks     string
	codexSessions  string
	codexIndex     string
	codexDaemon    string
	lanes          string
	offsets        string
	tmuxDir        string
}

// Engine discovers sessions. Run drives it; Step is one cycle of the same work, for tests and for a daemon
// that drives its own loop. An Engine is safe for use by several goroutines, but it runs one Step at a time.
type Engine struct {
	cfg   Config
	log   *slog.Logger
	paths paths
	iv    Intervals

	mu      sync.Mutex
	now     time.Time
	started bool
	out     []protocol.Event
	// watcher is set while Run is running.
	watcher watch.Watcher
	// stepTimes holds when each periodic read last ran.
	last struct {
		table, panes, sockets, registry, reconcile, index, save, scan, cpu time.Time
	}
	dirty        map[string]bool
	forcePanes   bool
	forceHolders bool

	executables proc.ExeCache
	table       *proc.Table
	tableErr    error
	// tableBackoff is the wait after the last failed read of the process table, and tableRetry the time before
	// which no read is tried.
	tableBackoff time.Duration
	tableRetry   time.Time
	sockets      []string
	panes        map[string][]dtmux.Pane
	// screenSkip is the cycle (Stats.Steps) in which a screen capture on a socket timed out.
	screenSkip map[string]int
	paneBy     map[int]dtmux.Pane

	regs        map[int]*regFile
	procInfo    map[string]*procInfo
	holders     map[string][]int
	locksSig    string
	threads     map[string]*threadState
	rollouts    map[string]rolloutLookup
	transcripts map[string]*transcript
	index       codex.Index
	indexTail   tailFile

	fallbackCWD map[int]string

	records map[string]*record
	ended   map[string]*record
	lanes   *laneStore
	offsets *offsetCache
	launch  map[protocol.ProcessKey]notedLaunch
	orphans map[string]bool
	windows map[string]protocol.UsageWindow
	rejects rejectCounter
	stats   Stats

	// socketsListed says tmux's sockets were enumerated once, and tmuxSeen that a whole pass over them (every
	// socket answered, or said it has no server) finished. A snapshot is complete only after both.
	socketsListed, tmuxSeen bool
	// paneErrs holds the last error logged for each socket whose panes could not be listed, and noTmuxLogged
	// that the loss of tmux itself was logged. They keep a standing failure to one line.
	paneErrs     map[string]string
	noTmuxLogged bool
	complete     bool

	// abandoned holds the lanes a session left for the new one the console assigned, with the last time each was
	// given up or named by an assignment that was ignored for it. An answer that was already on its way, or one of
	// a console that keeps repeating an assignment it has not withdrawn yet, may still name one, and it is not taken
	// back. A lane that no assignment named for AbandonedKeep is forgotten (forgetAbandoned).
	abandoned map[string]time.Time

	// published is the Snapshot of the last Step. It is read without the engine's lock, so that a caller that
	// must never wait (the daemon's heartbeat and local socket) never waits for a Step that is running ps.
	published atomic.Pointer[Snapshot]

	// assignMu guards assignQ, the lane assignments that wait for the next Step, for the same reason.
	assignMu sync.Mutex
	assignQ  []protocol.LaneAssignment
}

// Stats counts the work discovery did, so a test can check a cycle against the resource limits.
type Stats struct {
	// Steps is the number of cycles, and FileReads the number of reads of a file range (each one opens the
	// file, reads and closes it). BytesRead is what they read.
	Steps     int
	FileReads int64
	BytesRead int64
	// Lines is the number of transcript, rollout and index lines decoded.
	Lines int64
}

// New returns an Engine and loads lanes.json and the offset cache. An unreadable cache is logged and
// starts empty: a lane is assigned again and a transcript is scanned again, which is safe.
func New(cfg Config) (*Engine, error) {
	if cfg.Home == "" {
		return nil, errors.New("discovery needs the home directory")
	}
	if cfg.StateDir == "" {
		cfg.StateDir = filepath.Join(cfg.Home, ".local", "state", "atcd")
	}
	if cfg.UID == 0 && os.Getuid() != 0 {
		cfg.UID = os.Getuid()
	}
	if cfg.SelfPID == 0 {
		cfg.SelfPID = os.Getpid()
	}
	if cfg.Procs == nil {
		cfg.Procs = proc.Production()
	}
	if cfg.FS == nil {
		cfg.FS = OS{}
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.CodexVersion == nil {
		cfg.CodexVersion = defaultCodexVersion()
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	e := &Engine{
		cfg: cfg, log: cfg.Logger, iv: DefaultIntervals().Scaled(cfg.Scale),
		paths: paths{
			claudeSessions: filepath.Join(cfg.Home, ".claude", "sessions"),
			claudeProjects: filepath.Join(cfg.Home, ".claude", "projects"),
			codexLocks:     filepath.Join(cfg.Home, ".codex", "thread-writer-locks"),
			codexSessions:  filepath.Join(cfg.Home, ".codex", "sessions"),
			codexIndex:     filepath.Join(cfg.Home, ".codex", "session_index.jsonl"),
			codexDaemon:    filepath.Join(cfg.Home, ".codex", "packages", "app-server-daemon"),
			lanes:          filepath.Join(cfg.StateDir, "lanes.json"),
			offsets:        filepath.Join(cfg.StateDir, "offsets.json"),
			tmuxDir:        dtmux.SocketDir(cfg.TmuxTmpDir, cfg.UID),
		},
		dirty: map[string]bool{}, regs: map[int]*regFile{}, procInfo: map[string]*procInfo{}, holders: map[string][]int{},
		threads: map[string]*threadState{}, rollouts: map[string]rolloutLookup{}, transcripts: map[string]*transcript{},
		panes: map[string][]dtmux.Pane{}, paneErrs: map[string]string{}, paneBy: map[int]dtmux.Pane{},
		records: map[string]*record{}, ended: map[string]*record{}, launch: map[protocol.ProcessKey]notedLaunch{},
		orphans: map[string]bool{}, windows: map[string]protocol.UsageWindow{}, abandoned: map[string]time.Time{},
	}
	e.executables.Clock = cfg.Clock
	e.executables.RetryInterval = e.iv.Reconcile
	if e.cfg.Tmux == nil {
		e.cfg.Tmux = dtmux.NewSource(e.paths.tmuxDir, cfg.TmuxOptions)
	}
	e.indexTail.path = e.paths.codexIndex
	var err error
	if e.lanes, err = loadLanes(e.paths.lanes); err != nil {
		e.log.Warn("lanes.json not read; lanes will be assigned again", "err", err)
	}
	if e.offsets, err = loadOffsets(e.paths.offsets); err != nil {
		e.log.Warn("offsets.json not read; transcripts will be scanned again", "err", err)
	}
	return e, nil
}

// Run drives the engine until the context ends: it starts the watcher, runs a Step every Intervals.Step or
// when a watched directory changes, and passes each event to emit in order. Events carry no Seq or ID:
// the journal assigns both. On return it saves lanes.json and the offset cache.
func (e *Engine) Run(ctx context.Context, emit func(protocol.Event)) error {
	dirs := []watch.Dir{{Path: e.paths.claudeSessions, Entries: true}, {Path: e.paths.codexLocks}}
	w, err := watch.New(dirs, e.iv.DirPoll)
	if err != nil {
		e.log.Warn("watching the session directories failed; polling", "err", err)
		w = watch.NewPoll(dirs, e.iv.DirPoll)
	}
	e.mu.Lock()
	e.watcher = w
	e.mu.Unlock()
	defer func() {
		_ = w.Close()
		e.mu.Lock()
		e.watcher = nil
		e.mu.Unlock()
		e.Flush()
	}()

	ticker := time.NewTicker(e.iv.Step)
	defer ticker.Stop()
	for {
		for _, ev := range e.Step(ctx) {
			emit(ev)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-w.Signal():
		}
	}
}

// Flush saves lanes.json and the offset cache. The lane assignments that wait for the next Step go in first: a
// atcd that stops between the console's answer and its next cycle keeps what the console assigned.
func (e *Engine) Flush() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.applyAssignments()
	e.persistScans()
	e.save()
}

func (e *Engine) save() {
	if err := e.lanes.save(); err != nil {
		e.log.Warn("lanes.json not saved", "err", err)
	}
	if err := e.offsets.save(); err != nil {
		e.log.Warn("offsets.json not saved", "err", err)
	}
}

// Launch is what a managed launch tells discovery before the provider writes anything: the process it
// started, the session ID it passed with --session-id for Claude, and the lane.
type Launch struct {
	LaunchID          string
	LaneID            string
	Generation        int
	Provider          string
	ProviderSessionID string
	PID               int
	ProcessStartedAt  int64
}

// notedLaunch is a launch with the time it was noted.
type notedLaunch struct {
	Launch
	at time.Time
}

// NoteLaunch records a managed launch, so a managed Claude session binds with method flag before its
// registry file appears, and the session of its process is managed under the launch's lane whether or not its
// pane was read yet (session-discovery.md, "Merge algorithm"). The launch is kept while the session of its
// process lives; it goes when that session ends, when the console adopts the session in place of the launch's
// lane, and LaunchKeep after it was noted when no live session has the process.
func (e *Engine) NoteLaunch(l Launch) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Startup replays the original pane PID. A persisted native-owner handoff has already superseded it.
	for _, entry := range e.lanes.entries {
		if l.LaunchID != "" && entry.LaunchID == l.LaunchID && entry.ReplacesProcess != nil {
			return
		}
	}
	e.launch[protocol.ProcessKey{PID: l.PID, ProcessStartedAt: l.ProcessStartedAt}] = notedLaunch{Launch: l, at: e.cfg.Clock().UTC()}
}

// abandon gives a lane up: an assignment that names it is ignored from now on, and a launch noted for it is
// forgotten, because its session no longer has the lane.
func (e *Engine) abandon(laneID string) {
	e.abandoned[laneID] = e.cfgNow()
	for key, l := range e.launch {
		if l.LaneID == laneID {
			delete(e.launch, key)
		}
	}
}

// forgetStaleLaunches drops the launches noted more than LaunchKeep ago for a process that no live session has:
// a launch that failed, or whose process discovery never saw as a session. The caller holds the lock.
func (e *Engine) forgetStaleLaunches() {
	for key, l := range e.launch {
		if e.now.Sub(l.at) > LaunchKeep && !e.hasRecordOf(key) {
			delete(e.launch, key)
		}
	}
}

// forgetAbandoned drops the lanes given up more than AbandonedKeep ago that no assignment named since. An
// assignment that names one refreshes it (assign), so a console that keeps repeating an assignment it has not
// withdrawn keeps the lane given up for as long as it does; once it stops, no answer older than a day can still be
// on its way. The caller holds the lock.
func (e *Engine) forgetAbandoned() {
	for lane, at := range e.abandoned {
		if e.now.Sub(at) > AbandonedKeep {
			delete(e.abandoned, lane)
		}
	}
}

// hasRecordOf says a live session runs in the process.
func (e *Engine) hasRecordOf(key protocol.ProcessKey) bool {
	for _, r := range e.records {
		if r.proc.PID == key.PID && r.proc.StartedAt() == key.ProcessStartedAt {
			return true
		}
	}
	return false
}

// AssignLanes records the lane IDs the console assigned to observed sessions, from a heartbeat or an
// upload answer. Each assignment names a process key. The sessions carry the lane from the next Step on.
// It never waits for a Step that is running: the assignments are applied at the start of the next one. The
// console repeats an assignment until a row carries it, so one that arrives twice changes nothing. An
// assignment never moves a managed session, unless it replaces the session's lane.
func (e *Engine) AssignLanes(assignments []protocol.LaneAssignment) {
	var valid []protocol.LaneAssignment
	for _, a := range assignments {
		if a.Validate() == nil {
			valid = append(valid, a)
		}
	}
	if len(valid) == 0 {
		return
	}
	e.assignMu.Lock()
	e.assignQ = append(e.assignQ, valid...)
	e.assignMu.Unlock()
}

// applyAssignments gives the queued lane assignments to the sessions they name. The caller holds the lock.
func (e *Engine) applyAssignments() {
	e.assignMu.Lock()
	queued := e.assignQ
	e.assignQ = nil
	e.assignMu.Unlock()
	for _, a := range queued {
		e.assign(a)
	}
}

// assign gives the lane the console assigned to the session it names (worker-protocol.md, "Heartbeat"). A session
// with no lane takes it, and adopts the lane's generation when that is higher than its own.
//
// A session that has another lane takes it too, because the console is the authority: it assigns a new lane to a
// process whose lane it ended (the snapshot lacked the session, in error) or never stored, since a lane that
// ended never comes back. The session then reports as a new one under the new lane, with its row, its provider
// session and its usage sent again, because the console holds none of them for that lane. The lane it left is
// never taken back: the console repeats an assignment until a row carries it, and an answer that was already on its
// way can still name the old one.
//
// A managed session never takes another lane, except when the assignment replaces its lane: then the console does
// not know that lane, and adopts the process as an observed session. A session whose process has a noted launch
// is managed under the launch's lane before any assignment is read, so an assignment that raced the launch gives it
// nothing.
func (e *Engine) assign(a protocol.LaneAssignment) {
	if _, ok := e.abandoned[a.LaneID]; ok {
		// The console still names the lane: keep it given up for another AbandonedKeep.
		e.abandoned[a.LaneID] = e.cfgNow()
		return
	}
	// Records are found by process key. A daemon thread that runs with no client shares its daemon's
	// process key with the others of the daemon; the first one without a lane takes the assignment.
	var match *record
	var ofProcess []*record
	for _, key := range sortedKeys(e.records) {
		r := e.records[key]
		if r.proc.PID != a.PID || r.proc.StartedAt() != a.ProcessStartedAt {
			continue
		}
		ofProcess = append(ofProcess, r)
		if match == nil && r.laneID == "" {
			match = r
		}
	}
	if match == nil && len(ofProcess) == 1 && !ofProcess[0].headless && ofProcess[0].laneID != a.LaneID {
		match = ofProcess[0]
	}
	if match == nil {
		// The session is not live now, or has the lane it is told; keep the lane for when atcd sees the process
		// again.
		entry := e.lanes.get(a.PID, a.ProcessStartedAt, "")
		if entry != nil && entry.LaneID == "" {
			entry.LaneID, entry.Adopted = a.LaneID, a.Replaces != ""
			e.lanes.dirty = true
		}
		return
	}
	e.followLaunch(match)
	switch {
	case match.laneID == a.LaneID:
		return
	case match.kind == protocol.KindManaged && a.Replaces != match.laneID:
		e.log.Debug("a managed session keeps its lane; the assignment is ignored",
			"pid", match.proc.PID, "lane", match.laneID, "assigned", a.LaneID)
		return
	}
	entry := e.lanes.touch(match.provider, match.proc.PID, match.proc.StartedAt(), match.laneThread(), e.cfgNow())
	if left := match.laneID; left != "" {
		e.abandon(left)
		match.generation = a.Generation
		match.startOver()
		if entry != nil {
			entry.Generation, entry.ProviderSessionID = a.Generation, ""
		}
		e.log.Warn("the console assigned a new lane to a session; it is reported under the new lane",
			"pid", match.proc.PID, "left", left, "lane", a.LaneID)
	} else if a.Generation > match.generation {
		match.generation = a.Generation
	}
	match.laneID = a.LaneID
	match.adopted = match.adopted || a.Replaces != ""
	if match.kind == protocol.KindManaged {
		// The console does not know the managed lane (its database lost it) and adopted the session as an
		// observed one: it reports as observed from now on, and lanes.json keeps the lane over the pane's.
		match.kind = protocol.KindObserved
		e.log.Warn("the console adopted a managed session it does not know as an observed one",
			"pid", match.proc.PID, "lane", a.LaneID)
	}
	if entry != nil {
		entry.LaneID, entry.Adopted = a.LaneID, match.adopted
		e.lanes.dirty = true
	}
}

// SetOrphans names the managed lanes that the console does not know, which carry the warning orphan_lane.
// The console tells the daemon through its answers to the rows atcd reports.
func (e *Engine) SetOrphans(laneIDs []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.orphans = map[string]bool{}
	for _, id := range laneIDs {
		e.orphans[id] = true
	}
}

func (e *Engine) cfgNow() time.Time {
	if !e.now.IsZero() {
		return e.now
	}
	return e.cfg.Clock().UTC()
}

// Stats returns the work counters.
func (e *Engine) Stats() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats
}

// ParseRejects returns the records discovery refused, by source and reason: the counter
// atcd.parse_rejects{source,reason}.
func (e *Engine) ParseRejects() Rejects {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := Rejects{}
	for key, n := range e.rejects.totals {
		if out[key[0]] == nil {
			out[key[0]] = map[string]int64{}
		}
		out[key[0]][key[1]] = n
	}
	return out
}

// Snapshot is the live view of the machine's sessions: the rows of the heartbeat snapshot, the counters of
// the live summary, and the machine's health.
type Snapshot struct {
	At time.Time
	// Complete says discovery has seen the whole machine: the process table was read and is not stale, and
	// tmux's sockets and panes were read in one whole pass. Until it is true Rows may lack sessions, and a
	// consumer that takes a session missing from Rows for an ended one must wait. It is false again while the
	// process table cannot be read.
	Complete bool
	// Rows is one row per live session, in key order. LaneID is null for an observed row with no assignment.
	Rows []protocol.SessionRow
	// Ended holds the rows of sessions that ended in the last 24 hours.
	Ended []protocol.SessionRow
	// Summary is one entry per live session that has a lane, with its state and counters, for the relay's
	// summary frame.
	Summary []protocol.SummarySession
	// Warnings are the machine warnings discovery raises: watch_degraded, and untested_version when a live
	// session runs a CLI version the fixtures do not cover.
	Warnings []string
	// ParseRejects1h counts the records refused in the last hour (the heartbeat's parse_rejects_1h).
	ParseRejects1h int
	// SessionsRunning counts the live sessions that are not ended.
	SessionsRunning int
}

// Snapshot returns the state as of the last Step. It never waits for a Step that is running, and its slices are
// shared with later answers, so a caller must not change them.
func (e *Engine) Snapshot() Snapshot {
	if snap := e.published.Load(); snap != nil {
		return *snap
	}
	return Snapshot{}
}

// publish builds the Snapshot of the cycle that just ended and makes it the one Snapshot returns. The caller
// holds the lock.
func (e *Engine) publish() {
	snap := Snapshot{At: e.now, Complete: e.complete, ParseRejects1h: e.rejects.lastHour(e.now)}
	untested := false
	for _, key := range sortedKeys(e.records) {
		r := e.records[key]
		snap.Rows = append(snap.Rows, r.cur)
		snap.SessionsRunning++
		if r.untested {
			untested = true
		}
		if r.cur.LaneID != "" {
			snap.Summary = append(snap.Summary, e.summary(r))
		}
	}
	for _, key := range sortedKeys(e.ended) {
		snap.Ended = append(snap.Ended, e.ended[key].cur)
	}
	if e.watcher != nil && e.watcher.Degraded() {
		snap.Warnings = append(snap.Warnings, protocol.WarnWatchDegraded)
	}
	if untested {
		snap.Warnings = append(snap.Warnings, protocol.WarnUntestedVersion)
	}
	e.published.Store(&snap)
}

// regFile is a registry file as last read.
type regFile struct {
	info     FileInfo
	reg      *claude.Registry
	rejected bool
}

// procInfo is what discovery learned of a Codex process, cached by process key.
type procInfo struct {
	flags    []string
	daemon   bool
	exe      string
	cwd      string
	cwdTried time.Time
	version  string
	verTried time.Time
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return keys
}
