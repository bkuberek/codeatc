package discovery

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
	labtmux "github.com/bkuberek/codeatc/internal/tmux"
)

func sortStrings(s []string) { sort.Strings(s) }

// Step runs one cycle of discovery: it reads what is due, joins the sources into sessions, and returns the
// events that follow, in order. Run calls it every StepInterval; a test calls it with a clock of its own.
// The returned events have no Seq or ID, because the journal assigns both.
func (e *Engine) Step(ctx context.Context) []protocol.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.publish()
	now := e.cfg.Clock().UTC()
	e.now = now
	e.out = nil
	e.stats.Steps++
	first := !e.started
	e.started = true
	reconcile := first || now.Sub(e.last.reconcile) >= e.iv.Reconcile
	if reconcile {
		e.last.reconcile = now
	}
	e.drainWatch()
	e.applyAssignments()

	tableFresh := e.refreshTable(ctx, first)
	e.complete = false
	if e.table == nil {
		return nil
	}
	e.refreshRegistry(ctx, first, reconcile)
	e.refreshTmux(ctx, first, reconcile)
	claudes, codexes := e.classify(ctx)
	held := e.holdThreads(ctx, reconcile, codexes)
	e.ensureTranscripts(ctx, claudes)
	e.pollTranscripts(ctx, reconcile)
	e.pollThreads(ctx)
	e.pollIndex()
	threads := e.threadInputs(held)
	e.sampleCPU(ctx, tableFresh)
	e.scanUsage()
	e.compose(ctx, claudes, codexes, threads, e.tableErr == nil)
	e.emitWindows()
	e.housekeeping(reconcile)
	e.complete = e.tableErr == nil && e.tmuxSeen
	return e.out
}

func (e *Engine) drainWatch() {
	if e.watcher == nil {
		return
	}
	for _, dir := range e.watcher.Drain() {
		e.dirty[dir] = true
	}
}

// dirPoll is how often a directory is read when no event reports a change: the macOS interval, or the
// reconcile interval where inotify is in use.
func (e *Engine) dirPoll() time.Duration {
	if e.watcher != nil && !e.watcher.Degraded() {
		return e.iv.Reconcile
	}
	return e.iv.DirPoll
}

// refreshTable reads the process table when it is due. It returns whether it read a new one. A read that fails
// (on a loaded machine `ps` can overrun its limit) keeps the previous table and leaves the snapshot incomplete,
// so no session ends on it; the next read waits twice as long as the last wait, up to maxTableBackoff, and the
// failure is logged once per streak.
func (e *Engine) refreshTable(ctx context.Context, first bool) bool {
	if !first && e.table != nil && e.now.Sub(e.last.table) < e.iv.Process {
		return false
	}
	if !first && e.now.Before(e.tableRetry) {
		return false
	}
	e.last.table = e.now
	table, err := e.cfg.Procs.Table(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		e.tableBackoff = min(max(2*e.tableBackoff, e.iv.Process), maxTableBackoff)
		e.tableRetry = e.now.Add(e.tableBackoff)
		if e.tableErr == nil {
			e.log.Warn("process table not read; keeping the last one and trying again", "err", err)
		} else {
			e.log.Debug("process table still not read", "err", err, "retry_in", e.tableBackoff)
		}
		e.tableErr = err
		return false
	}
	if e.tableErr != nil {
		e.log.Info("process table read again")
	}
	e.table, e.tableErr, e.tableBackoff, e.tableRetry = table, nil, 0, time.Time{}
	return true
}

// maxTableBackoff is the longest wait between two attempts to read a process table that keeps failing.
const maxTableBackoff = 30 * time.Second

// refreshRegistry reads ~/.claude/sessions when it is due or reported changed: each <pid>.json is read again
// only when its size or modification time changed. A *.key file is skipped by name and never opened.
func (e *Engine) refreshRegistry(_ context.Context, first, reconcile bool) {
	dir := e.paths.claudeSessions
	if !first && !reconcile && !e.dirty[dir] && e.now.Sub(e.last.registry) < e.dirPoll() {
		return
	}
	delete(e.dirty, dir)
	e.last.registry = e.now
	entries, err := e.cfg.FS.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			e.log.Warn("claude sessions directory not read", "err", err)
		}
		clear(e.regs)
		return
	}
	seen := map[int]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if claude.IsKeyFile(name) {
			continue
		}
		pid, ok := claude.RegistryPID(name)
		if !ok || entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue // removed since the listing
		}
		seen[pid] = true
		if old := e.regs[pid]; old != nil && old.info.Size == info.Size() && old.info.ModTime.Equal(info.ModTime()) {
			continue
		}
		e.regs[pid] = e.readRegistry(filepath.Join(dir, name), FileInfo{Size: info.Size(), ModTime: info.ModTime()})
	}
	for pid := range e.regs {
		if !seen[pid] {
			delete(e.regs, pid)
		}
	}
}

func (e *Engine) readRegistry(path string, info FileInfo) *regFile {
	rf := &regFile{info: info}
	data, err := e.readRange(path, 0, claude.MaxRegistryBytes+1)
	if err != nil {
		rf.info = FileInfo{} // read again next time
		return rf
	}
	reg, err := claude.ParseRegistry(data)
	if err != nil {
		var rej *claude.Rejection
		reason := "unreadable"
		if errors.As(err, &rej) {
			reason = string(rej.Reason)
		}
		e.rejects.add("registry", reason, e.now)
		rf.rejected = true
		return rf
	}
	rf.reg = &reg
	return rf
}

// readRange is the one place the engine reads a file range, so the counters see every read.
func (e *Engine) readRange(path string, off int64, n int) ([]byte, error) {
	data, err := e.cfg.FS.ReadRange(path, off, n)
	e.stats.FileReads++
	e.stats.BytesRead += int64(len(data))
	return data, err
}

// refreshTmux enumerates the sockets every 30 seconds and lists the panes of each live one every 5 seconds,
// and at once when a new session process appeared. A socket that answers "no server" is skipped and never
// deleted; a socket that fails to answer keeps its last panes.
func (e *Engine) refreshTmux(ctx context.Context, first, reconcile bool) {
	if first || reconcile || e.now.Sub(e.last.sockets) >= e.iv.Sockets {
		e.last.sockets = e.now
		sockets, err := e.cfg.Tmux.Sockets(ctx)
		if err != nil {
			e.log.Warn("tmux sockets not listed", "err", err)
		} else {
			e.sockets, e.socketsListed = sockets, true
			for path := range e.panes {
				if !slices.Contains(sockets, path) {
					delete(e.panes, path)
					delete(e.paneErrs, path)
				}
			}
		}
	}
	if !first && !e.forcePanes && e.now.Sub(e.last.panes) < e.iv.Panes {
		return
	}
	e.forcePanes = false
	e.last.panes = e.now
	passed := e.socketsListed
	noTmux := false
	for _, socket := range e.sockets {
		panes, err := e.cfg.Tmux.ListPanes(ctx, socket)
		switch {
		case errors.Is(err, dtmux.ErrNoServer):
			delete(e.panes, socket)
			delete(e.paneErrs, socket)
		case errors.Is(err, labtmux.ErrNoTmux):
			noTmux, passed = true, false
		case err != nil:
			e.warnPanes(socket, err)
			passed = false
		default:
			e.panes[socket] = panes
			delete(e.paneErrs, socket)
		}
	}
	e.warnNoTmux(noTmux)
	// Every pane is a way to tell a managed session from an observed one, so the machine has not been seen
	// until one whole pass over tmux went through. Later failures keep the last panes, as before.
	e.tmuxSeen = e.tmuxSeen || passed
	e.paneBy = map[int]dtmux.Pane{}
	for _, socket := range e.sockets {
		for _, pane := range e.panes[socket] {
			if _, taken := e.paneBy[pane.PID]; !pane.Dead && !taken {
				e.paneBy[pane.PID] = pane
			}
		}
	}
}

// warnPanes logs a socket whose panes were not listed once, and again only when the error changes, so that a
// socket that stays broken does not fill the log every cycle.
func (e *Engine) warnPanes(socket string, err error) {
	if e.paneErrs[socket] == err.Error() {
		return
	}
	e.paneErrs[socket] = err.Error()
	e.log.Warn("tmux panes not listed", "socket", filepath.Base(socket), "err", err)
}

// warnNoTmux logs once, whatever the number of sockets, that tmux cannot be found, and once more after tmux
// was found again and is lost again. Discovery then has no panes, so it cannot tell a managed session from an
// observed one, and it never takes the machine for seen (Snapshot is not complete).
func (e *Engine) warnNoTmux(missing bool) {
	switch {
	case !missing:
		e.noTmuxLogged = false
	case !e.noTmuxLogged:
		e.noTmuxLogged = true
		e.log.Warn("tmux was not found on PATH or in the usual tool directories: discovery cannot map panes to sessions",
			"err", labtmux.ErrNoTmux)
	}
}

func procKey(p proc.Proc) string {
	return strings.Join([]string{itoa(p.PID), itoa64(p.StartedAt())}, "@")
}

// matchRegistry returns the valid registry file of a process whose start time matches, or reports that a
// file for the PID exists and was rejected.
func (e *Engine) matchRegistry(p proc.Proc) (reg *claude.Registry, invalid bool) {
	rf := e.regs[p.PID]
	switch {
	case rf == nil:
		return nil, false
	case rf.rejected:
		return nil, true
	case rf.reg != nil && proc.SameStart(rf.reg.ProcStart, p):
		return rf.reg, false
	}
	return nil, false // a stale file: its process is gone and the PID was reused
}

// classify decides which processes are sessions (session-discovery.md, "Process identification").
func (e *Engine) classify(ctx context.Context) ([]merge.ClaudeInput, []merge.CodexProc) {
	var claudes []merge.ClaudeInput
	var codexes []merge.CodexProc
	registered := map[int]bool{}
	var candidates []proc.Proc
	for _, p := range e.table.All() {
		if p.PID == e.cfg.SelfPID || p.PPID == e.cfg.SelfPID {
			continue
		}
		switch p.Comm {
		case "claude":
			candidates = append(candidates, p)
		case "node":
			// A Node.js process is Claude Code when a registry file names it.
			if reg, _ := e.matchRegistry(p); reg != nil {
				candidates = append(candidates, p)
			}
		}
	}
	for _, p := range candidates {
		if reg, _ := e.matchRegistry(p); reg != nil {
			registered[p.PID] = true
		}
	}
	liveKeys := map[string]bool{}
	for _, p := range candidates {
		reg, invalid := e.matchRegistry(p)
		if reg == nil && !invalid && hasRegisteredAncestor(e.table, p, registered) {
			continue // a helper of a session, not a session
		}
		in := merge.ClaudeInput{Proc: p, Registry: reg, RegistryInvalid: invalid}
		if launch, ok := e.launch[protocol.ProcessKey{PID: p.PID, ProcessStartedAt: p.StartedAt()}]; ok && reg == nil {
			in.FlagSessionID = launch.ProviderSessionID
		}
		claudes = append(claudes, in)
		liveKeys[procKey(p)] = true
	}
	for _, p := range e.table.All() {
		if p.Comm != "codex" || p.PID == e.cfg.SelfPID || p.PPID == e.cfg.SelfPID {
			continue
		}
		info := e.codexInfo(ctx, p)
		if info == nil {
			continue
		}
		codexes = append(codexes, merge.CodexProc{Proc: p, Flags: info.flags, Cwd: info.cwd, Daemon: info.daemon})
		liveKeys[procKey(p)] = true
	}
	for key := range liveKeys {
		if _, known := e.procInfo[key]; !known {
			e.procInfo[key] = &procInfo{}
			e.forcePanes = true
		}
	}
	for key := range e.procInfo {
		if !liveKeys[key] {
			delete(e.procInfo, key)
		}
	}
	return claudes, codexes
}

func hasRegisteredAncestor(table *proc.Table, p proc.Proc, registered map[int]bool) bool {
	for _, a := range table.Ancestors(p.PID, MaxAncestors) {
		if registered[a.PID] {
			return true
		}
	}
	return false
}

// codexInfo returns what discovery knows of a Codex process: its flags, whether it is the daemon, and for a
// TUI of the shared daemon its working directory. A new process costs one ps (macOS) or a /proc read.
func (e *Engine) codexInfo(ctx context.Context, p proc.Proc) *procInfo {
	key := procKey(p)
	info := e.procInfo[key]
	if info == nil {
		info = &procInfo{}
		e.procInfo[key] = info
		e.forcePanes, e.forceHolders = true, true
	}
	if info.flags == nil {
		flags, err := e.cfg.Procs.Flags(ctx, p.PID)
		if err != nil {
			if !errors.Is(err, proc.ErrGone) {
				e.log.Warn("codex flags not read", "pid", p.PID, "err", err)
			}
			return nil
		}
		info.flags = append([]string{}, flags...)
	}
	// ps names a Codex TUI by the name it was started with, so its path is read once from the program text.
	if info.exe == "" {
		info.exe = p.Exe
	}
	if info.exe == "" && !info.exeGone && (info.exeTried.IsZero() || e.now.Sub(info.exeTried) >= e.iv.Reconcile) {
		info.exeTried = e.now
		exe, err := e.cfg.Procs.Exe(ctx, p.PID)
		switch {
		case err == nil:
			info.exe = exe
		case errors.Is(err, proc.ErrGone):
			info.exeGone = true // the process has no readable program text: asking again will not change that
		}
	}
	info.daemon = slices.Contains(info.flags, "--listen") || (info.exe != "" && strings.HasPrefix(info.exe, e.paths.codexDaemon+"/"))
	if !info.daemon && !slices.Contains(info.flags, "--no-daemon") && info.cwd == "" &&
		(info.cwdTried.IsZero() || e.now.Sub(info.cwdTried) >= e.iv.Reconcile) {
		info.cwdTried = e.now
		if cwd, err := e.cfg.Procs.Cwd(ctx, p.PID); err == nil {
			info.cwd = cwd
		}
	}
	return info
}

// holdThreads finds the threads that live Codex processes hold, by their thread-writer locks, and returns
// the holder of each. The holder of each lock comes from one lsof (macOS) or the /proc/<pid>/fd of Codex
// processes (Linux), run only for a new Codex process, after the lock directory changed, and in the full
// reconcile.
func (e *Engine) holdThreads(ctx context.Context, reconcile bool, codexes []merge.CodexProc) map[string]int {
	dir := e.paths.codexLocks
	if e.watcher == nil || e.watcher.Degraded() {
		if info, err := e.cfg.FS.Stat(dir); err == nil {
			sig := info.ModTime.Format(time.RFC3339Nano) + "/" + itoa64(info.Size)
			if sig != e.locksSig {
				e.locksSig, e.forceHolders = sig, true
			}
		}
	}
	if e.dirty[dir] {
		delete(e.dirty, dir)
		e.forceHolders = true
	}
	pids := make([]int, 0, len(codexes))
	isCodex := map[int]bool{}
	for _, c := range codexes {
		pids = append(pids, c.Proc.PID)
		isCodex[c.Proc.PID] = true
	}
	if reconcile || e.forceHolders {
		e.forceHolders = false
		holders := map[string][]int{}
		if len(pids) > 0 {
			var err error
			if holders, err = e.cfg.Procs.OpenFiles(ctx, pids, dir); err != nil {
				e.log.Warn("lock holders not read", "err", err)
				holders = e.holders
			}
		}
		e.holders = holders
	}

	held := map[string]int{}
	for path, owners := range e.holders {
		id, ok := codex.LockThread(filepath.Base(path))
		if !ok {
			continue
		}
		for _, pid := range owners {
			if isCodex[pid] {
				held[id] = pid
				break
			}
		}
	}
	for _, id := range sortedKeys(held) {
		th := e.thread(id)
		th.heldAt = e.now
		th.holder = held[id]
	}
	for id, th := range e.threads {
		if _, ok := held[id]; !ok && e.now.Sub(th.heldAt) > 2*time.Minute {
			delete(e.threads, id)
		}
	}
	return held
}

// threadInputs lists the held threads whose rollout has been read, for the join.
func (e *Engine) threadInputs(held map[string]int) []merge.Thread {
	var threads []merge.Thread
	for _, id := range sortedKeys(held) {
		if th := e.threads[id]; th != nil && th.state != nil {
			threads = append(threads, merge.Thread{ID: id, Holder: held[id], Meta: th.meta, Tail: th.state, Name: e.index.Name(id)})
		}
	}
	return threads
}

// sampleCPU adds the CPU time of each working session's process and its descendants, and advances the
// session's last_activity_at when they used ActivityCPUStep more than at the last advance. It runs with
// the process scan and reads only the processes of sessions that are working or waiting.
func (e *Engine) sampleCPU(ctx context.Context, tableFresh bool) {
	if !tableFresh {
		return
	}
	var pids []int
	owners := map[string][]int{}
	for _, key := range sortedKeys(e.records) {
		r := e.records[key]
		if r.state != protocol.StateWorking && r.state != protocol.StateWaitingForInput {
			continue
		}
		set := append([]int{r.proc.PID}, e.table.Descendants(r.proc.PID)...)
		owners[key] = set
		pids = append(pids, set...)
	}
	if len(pids) == 0 {
		return
	}
	slices.Sort(pids)
	pids = slices.Compact(pids)
	times, err := e.cfg.Procs.CPU(ctx, pids)
	if err != nil {
		e.log.Warn("cpu time not read", "err", err)
		return
	}
	for key, set := range owners {
		var total time.Duration
		for _, pid := range set {
			total += times[pid]
		}
		r := e.records[key]
		switch {
		case !r.cpuSet || total < r.cpuBase:
			r.cpuBase, r.cpuSet = total, true
		case total-r.cpuBase >= ActivityCPUStep:
			r.cpuBase = total
			r.touch(e.now)
		}
	}
}

// housekeeping saves the caches, ages out ended sessions and drops transcripts nobody uses.
func (e *Engine) housekeeping(reconcile bool) {
	for key, r := range e.ended {
		if e.now.Sub(r.endedAt) >= EndedKeep {
			delete(e.ended, key)
		}
	}
	e.forgetStaleLaunches()
	e.forgetAbandoned()
	if reconcile {
		e.lanes.prune(e.now)
		e.offsets.prune(e.cfg.FS, e.now)
	}
	if e.last.save.IsZero() || e.now.Sub(e.last.save) >= e.iv.Save {
		e.last.save = e.now
		e.persistScans()
		e.save()
	}
}
