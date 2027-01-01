package terminal

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// maxScreenTailLines is how many lines of a dead pane a launch failure reports.
const maxScreenTailLines = 40

// launch applies one launch item (terminal.md, "Launch flow"). It stops at the first failure and reports it as
// session.launch_failed, and every outcome is recorded in the journal so that the item is never started twice.
func (h *Handler) launch(item protocol.LaunchItem) {
	ctx := h.ctx
	// An owner's removal of the lane's worktree is refused until the launch is over (terminal.md, "Worktrees").
	defer h.beginLaunch(item.LaneID)()
	if h.cfg.Now().UnixMilli() >= item.ExpiresAt {
		h.failLaunch(item, fail(protocol.LaunchExpired, "the launch expired before atcd started it"))
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	case <-ctx.Done():
		return
	}
	if h.cfg.Now().UnixMilli() >= item.ExpiresAt {
		h.failLaunch(item, fail(protocol.LaunchExpired, "the launch expired while it waited for a free slot"))
		return
	}
	if h.tmuxMissing() {
		h.failLaunch(item, fail(protocol.LaunchTmuxMissing, "tmux is not installed on this machine"))
		return
	}

	lane, failed := h.checkLane(ctx, item)
	switch {
	case failed != nil:
		h.failLaunch(item, failed)
		return
	case lane.state == laneOurs:
		h.reportRecovered(ctx, item, lane.session)
		return
	}
	name := lane.name

	provider := h.cfg.Prober.Provider(ctx, item.Provider)
	switch {
	case !provider.Present:
		h.failLaunch(item, fail(protocol.LaunchCLIMissing, "%s is not on this machine's PATH", item.Provider))
		return
	case provider.SignIn == protocol.SignedOut:
		h.failLaunch(item, fail(protocol.LaunchNotLoggedIn, "%s is signed out on this machine", item.Provider))
		return
	}
	addDirs, failed := h.resolveAddDirs(item)
	if failed != nil {
		h.failLaunch(item, failed)
		return
	}
	workdir, folders, readOnly, failed := h.resolveFolders(item)
	if failed != nil {
		h.failLaunch(item, failed)
		return
	}
	addDirs = append(addDirs, folders...)
	if workdir != "" {
		// The session starts in the folder's real path, which the check passed, so a link changed since points
		// nowhere new.
		item.Directory = workdir
	}
	if failed := h.checkConversation(item); failed != nil {
		h.failLaunch(item, failed)
		return
	}

	vars, err := h.launchEnvironment(ctx, item, h.host.MachineName())
	if err != nil {
		h.failLaunch(item, fail(protocol.LaunchSpawnFailed, "the environment of the session cannot be built: %v", err))
		return
	}
	ws, failed := h.prepareWorkspace(ctx, item)
	if failed != nil {
		h.failLaunch(item, failed)
		return
	}

	if item.Provider == protocol.ProviderCodex {
		// One Codex launch at a time per working directory, until its thread is bound or the wait is over, so that
		// a rollout that appears can only be this launch's.
		release, ok := h.lockDirectory(ctx, ws.dir)
		if !ok {
			return
		}
		ws.readOnly = readOnly
		h.openAndReport(ctx, item, name, ws, vars, provider.Path, provider.Version, addDirs, release)
		return
	}
	h.openAndReport(ctx, item, name, ws, vars, provider.Path, provider.Version, addDirs, func() {})
}

type laneState int

const (
	laneFree laneState = iota
	laneOurs
)

// laneCheck is what step 2 of the launch flow finds: a session of this launch that atcd made before it crashed
// (laneOurs, with that session), or a free lane and the name its session takes.
type laneCheck struct {
	state   laneState
	session tmux.SessionInfo
	name    string
}

// checkLane is step 2 of the launch flow. It lists the console's sessions once and finds the lane's by @lab_lane,
// never by computing a name: a session of this lane that this launch made is picked up again (atcd crashed between
// creating it and reporting it), one of a previous generation whose pane is dead is closed, and one whose pane is
// alive refuses the launch with lane_busy. For a free lane it names the new session item.TmuxSessionOf(), or the
// fallback `atc-<handle>-<the lane's last 6 characters>` when a session of another lane (an ended lane's dead pane,
// kept 10 minutes) holds that name.
func (h *Handler) checkLane(ctx context.Context, item protocol.LaunchItem) (laneCheck, *failure) {
	sessions, err := h.listSessions(ctx)
	switch {
	case errors.Is(err, tmux.ErrNotFound):
		// No server runs, so no session holds anything.
		return laneCheck{name: item.TmuxSessionOf()}, nil
	case err != nil:
		return laneCheck{}, fail(protocol.LaunchSpawnFailed, "tmux cannot list its sessions: %v", err)
	}
	var others []tmux.SessionInfo
	for _, s := range sessions {
		if s.Lane == item.LaneID && s.Launch == item.LaunchID {
			return laneCheck{state: laneOurs, session: s}, nil
		}
	}
	for _, s := range sessions {
		if s.Lane != item.LaneID {
			others = append(others, s)
			continue
		}
		pane, err := h.console.Pane(ctx, s.ID)
		switch {
		case err != nil && !errors.Is(err, tmux.ErrNotFound):
			return laneCheck{}, fail(protocol.LaunchSpawnFailed, "the pane of the lane cannot be read: %v", err)
		case err == nil && !pane.Dead:
			return laneCheck{}, fail(protocol.LaunchLaneBusy, "a session of this lane is running for another launch")
		}
		if err := h.console.Close(ctx, s.ID); err != nil {
			return laneCheck{}, fail(protocol.LaunchSpawnFailed, "the old session of the lane cannot be closed: %v", err)
		}
	}
	name := item.TmuxSessionOf()
	if holds(others, name) {
		name = fallbackName(item)
	}
	return laneCheck{name: name}, nil
}

// holds says whether a session of the list has this name.
func holds(sessions []tmux.SessionInfo, name string) bool {
	for _, s := range sessions {
		if s.Name == name {
			return true
		}
	}
	return false
}

// fallbackName is the name a launch's session takes when another lane's session holds the one the item gives:
// `atc-<handle>-<the lane's last 6 characters in lowercase>`. An item stored before handles names no handle, and
// its fallback is the old name with the suffix.
func fallbackName(item protocol.LaunchItem) string {
	if item.Handle != "" {
		return protocol.TmuxFallbackName(item.Handle, item.LaneID)
	}
	return item.TmuxSessionOf() + "-" + protocol.LaneSuffix(item.LaneID)
}

// lockDirectory takes the Codex launch lock of a working directory.
func (h *Handler) lockDirectory(ctx context.Context, dir string) (release func(), ok bool) {
	h.mu.Lock()
	ch := h.cwdLocks[dir]
	if ch == nil {
		ch = make(chan struct{}, 1)
		h.cwdLocks[dir] = ch
	}
	h.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, true
	case <-ctx.Done():
		return nil, false
	}
}

// openAndReport is steps 5 to 8: it creates the tmux session, reports session.launch_started, binds the provider
// session ID and watches the pane for a process that dies at once. releaseBind is called when the Codex
// binding is over, and at once for any other launch.
func (h *Handler) openAndReport(ctx context.Context, item protocol.LaunchItem, name string, ws workspace, vars *variables, cli, cliVersion string, addDirs []string, releaseBind func()) {
	handedOver := false
	defer func() {
		if !handedOver {
			releaseBind()
		}
	}()

	sessionID := ""
	switch {
	case item.Provider == protocol.ProviderClaude && item.ResumeProviderSessionID != "":
		sessionID = item.ResumeProviderSessionID
	case item.Provider == protocol.ProviderClaude:
		var err error
		if sessionID, err = uuid4(rand.Read); err != nil {
			h.failSpawn(ctx, item, ws, fail(protocol.LaunchSpawnFailed, "no random session ID: %v", err))
			return
		}
	}
	prompt, err := h.promptArgument(item.LaunchID, item.Prompt)
	if err != nil {
		h.failSpawn(ctx, item, ws, fail(protocol.LaunchSpawnFailed, "%v", err))
		return
	}
	var notice []string
	if item.Provider == protocol.ProviderCodex {
		atc, _ := h.cfg.Prober.Lookup("atc")
		notice = codexNotice(atc, cliVersion)
		// A workspace-write sandbox outside a read folder keeps its writable roots off the read folders. A read-only
		// sandbox writes nothing, and danger-full-access and bypass have no sandbox to narrow.
		if protocol.CodexWorkspaceWrite(item.PermissionMode) && (item.Folder == nil || item.Folder.Write) {
			narrow, warnings := codexReadOnlyFolders(h.codexConfig(vars), vars.values["TMPDIR"], ws.dir, addDirs, ws.readOnly)
			notice = append(narrow, notice...)
			ws.warnings = append(ws.warnings, warnings...)
		}
	}
	args, err := launchArguments(item, sessionID, prompt, ws.dir, addDirs, notice)
	if err != nil {
		h.failSpawn(ctx, item, ws, fail(protocol.LaunchSpawnFailed, "%v", err))
		return
	}
	command, removeEnv, err := paneCommand(h.host.Paths().Dir, vars, cli, args)
	if err != nil {
		h.failLaunch(item, fail(protocol.LaunchSpawnFailed, "%v", err))
		return
	}
	spec := tmux.PaneSpec{
		Name: name, Window: item.Provider, Dir: ws.dir, Command: command,
		Options: []tmux.Option{
			{Key: tmux.OptionLane, Value: item.LaneID},
			{Key: tmux.OptionLaunch, Value: item.LaunchID},
			{Key: tmux.OptionGeneration, Value: fmt.Sprint(item.Generation)},
		},
	}
	open := func() error {
		return h.withRecovery(ctx, func() error { _, err := h.console.Open(ctx, spec); return err })
	}
	err = open()
	if errors.Is(err, tmux.ErrDuplicate) && spec.Name != fallbackName(item) {
		// A session of another lane took the name between the listing and the call: take the fallback.
		spec.Name = fallbackName(item)
		err = open()
	}
	if err != nil {
		// The env file is removed here: a pane that did start is failed below and never needs it.
		removeEnv()
		// tmux may have made the session before the error (a set-option after new-session failed), so the worktree
		// goes only when no session of the launch is there.
		h.failOpened(ctx, item, ws, spec.Name, fail(protocol.LaunchSpawnFailed, "tmux could not start the session: %s", scrub(err.Error())))
		return
	}
	name = spec.Name
	launchedAt := h.cfg.Now()

	facts, failed := h.paneFacts(ctx, name)
	if failed != nil {
		if err := h.console.Close(ctx, name); err != nil {
			h.cfg.Logger.Warn("the session of a failed launch could not be closed", "lane", item.LaneID, "error", err)
			h.failOpened(ctx, item, ws, name, failed)
			return
		}
		h.failSpawn(ctx, item, ws, failed)
		return
	}
	// From here the session is addressed by its ID, which a rename of its name does not change.
	if pane, err := h.console.Pane(ctx, facts.session); err == nil && pane.Dead {
		h.reportDeadAtStart(ctx, item, ws, facts, cliVersion)
		return
	}

	if h.cfg.Discovery != nil {
		h.cfg.Discovery.NoteLaunch(Launch{
			LaunchID: item.LaunchID,
			LaneID:   item.LaneID, Generation: item.Generation, Provider: item.Provider,
			ProviderSessionID: sessionID, PID: facts.pid, ProcessStartedAt: facts.startedAt,
		})
	}
	if len(notice) > 0 {
		deadline := launchedAt.Add(h.cfg.Timing.CodexHookWait)
		if h.skipHookReview(ctx, item, name, deadline, h.cfg.Timing.CodexHookQuiet) {
			ws.warnings = append(ws.warnings, protocol.WarningNoticeHookUntrusted)
		} else {
			// A dialog that shows later than the quiet wait is skipped all the same, and only logged.
			h.wg.Add(1)
			go func() {
				defer h.wg.Done()
				h.skipHookReview(ctx, item, name, deadline, 0)
			}()
		}
	}
	started := h.startedEvent(item, ws, facts, cliVersion)
	// The start watch is recorded before the entry goes live in launches.json, so no upkeep finds the entry live and
	// outside its watch: a CLI that dies in the watch is the watch's to report, as exited_at_start, and never also an
	// exit report (terminal.md, "Exit reports").
	watched := h.startWatching(item.LaneID, item.LaunchID)
	if err := h.ledger.put(h.entryFor(item, ws, facts, cliVersion)); err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
	}
	if !h.emit(protocol.EventSessionLaunchStarted, item.LaneID, item.Generation, started) {
		watched()
		return
	}
	h.markApplied(launchKey(item.LaunchID), "started")
	h.cfg.Logger.Info("launched", "lane", item.LaneID, "provider", item.Provider, "pid", facts.pid, "mode", item.Mode)

	switch item.Provider {
	case protocol.ProviderClaude:
		h.emit(protocol.EventSessionProviderSessionBound, item.LaneID, item.Generation, protocol.ProviderSessionBound{
			Generation: item.Generation, ProviderSessionID: sessionID, Method: protocol.BindFlag,
		})
		// After the launch is reported, so a dialog it waits on is reported after it.
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			h.watchClaudeDialogs(ctx, item, ws, facts.session, launchedAt.Add(h.cfg.Timing.ClaudeDialogWait))
		}()
	case protocol.ProviderCodex:
		handedOver = true
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			defer releaseBind()
			h.bindCodex(ctx, item, facts, ws.dir, launchedAt)
		}()
	}
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		defer watched()
		h.watchStart(ctx, item, ws, facts, cliVersion)
	}()
}

// paneInfo is what atcd learns of a pane it created.
type paneInfo struct {
	pid       int
	startedAt int64
	socket    string
	target    string
	// session is the ID of the pane's tmux session, which stays the same when the session is renamed.
	session string
}

// paneFacts reads the pane of a session, given by its name or its ID: its process, when that process started (from
// the process table that discovery reads, so both agree on the process key), the full path of the socket, the tmux
// target and the session's ID.
func (h *Handler) paneFacts(ctx context.Context, session string) (paneInfo, *failure) {
	panes, err := h.console.ListPanes(ctx)
	if err != nil {
		return paneInfo{}, fail(protocol.LaunchSpawnFailed, "the pane of the new session cannot be read: %v", err)
	}
	var info paneInfo
	found := false
	for _, p := range panes {
		if p.Session == session || p.SessionID == session {
			info.pid, info.target, info.session, found = p.PID, p.Target(), p.SessionID, true
			break
		}
	}
	if !found {
		return paneInfo{}, fail(protocol.LaunchSpawnFailed, "tmux has no pane for the new session")
	}
	if info.socket, err = h.console.SocketPath(ctx); err != nil {
		return paneInfo{}, fail(protocol.LaunchSpawnFailed, "the tmux socket path cannot be read: %v", err)
	}
	info.startedAt = h.processStart(ctx, info.pid)
	return info, nil
}

// processStart returns when a process started, as the process table of discovery says. A process that is not in
// the table yet is looked for again a few times, and one that never appears (it died already) starts "now".
func (h *Handler) processStart(ctx context.Context, pid int) int64 {
	for attempt := 0; attempt < 5; attempt++ {
		if table, err := h.cfg.Procs.Table(ctx); err == nil {
			if p, ok := table.Get(pid); ok {
				return p.StartedAt()
			}
		}
		if !h.sleep(ctx, 100*time.Millisecond) {
			break
		}
	}
	return h.cfg.Now().UnixMilli()
}

func (h *Handler) startedEvent(item protocol.LaunchItem, ws workspace, facts paneInfo, cliVersion string) protocol.LaunchStarted {
	return protocol.LaunchStarted{
		LaunchID: item.LaunchID, PID: facts.pid, ProcessStartedAt: facts.startedAt, TmuxSocket: facts.socket,
		TmuxConsole: true, TmuxTarget: facts.target, CWD: ws.dir, WorktreePath: ws.worktreePath, Branch: ws.branch,
		CLIVersion: cliVersion, Warnings: ws.warnings,
	}
}

func (h *Handler) entryFor(item protocol.LaunchItem, ws workspace, facts paneInfo, cliVersion string) entry {
	e := entry{
		LaneID: item.LaneID, LaunchID: item.LaunchID, Generation: item.Generation, Provider: item.Provider,
		Project: item.Project.Slug, ProjectID: item.Project.ID, PID: facts.pid, ProcessStartedAt: facts.startedAt,
		StartedAt: h.cfg.Now().UnixMilli(), CWD: ws.dir, TmuxSocket: facts.socket, TmuxTarget: facts.target,
		CLIVersion: cliVersion, State: stateLive, Checkout: ws.checkout,
		Scope: h.cfg.Scopes.Pane(facts.pid),
	}
	if ws.worktreePath != "" {
		e.WorktreePath, e.Branch, e.Worktree = ws.worktreePath, ws.branch, worktreePresent
	}
	return e
}

// reportRecovered reports a launch whose session atcd finds in tmux with this launch's @lab_launch and no outcome
// in the journal: atcd crashed between creating the session and reporting it (terminal.md, "Launch flow", step 2).
// The provider session ID is not known any more, so discovery binds it from the provider's own files.
func (h *Handler) reportRecovered(ctx context.Context, item protocol.LaunchItem, found tmux.SessionInfo) {
	facts, failed := h.paneFacts(ctx, found.ID)
	if failed != nil {
		h.failLaunch(item, failed)
		return
	}
	provider := h.cfg.Prober.Provider(ctx, item.Provider)
	ws := workspace{dir: item.Project.CheckoutPath, checkout: item.Project.CheckoutPath}
	if item.Mode == protocol.ModeDirectory {
		ws.dir, ws.checkout = item.Directory, item.Directory
	}
	if item.Worktree != nil {
		ws.dir, ws.worktreePath, ws.branch = item.Worktree.Path, item.Worktree.Path, item.Worktree.Branch
	}
	if pane, err := h.console.Pane(ctx, facts.session); err == nil && pane.Dead {
		h.reportDeadAtStart(ctx, item, ws, facts, provider.Version)
		return
	}
	if h.cfg.Discovery != nil {
		h.cfg.Discovery.NoteLaunch(Launch{
			LaunchID: item.LaunchID,
			LaneID:   item.LaneID, Generation: item.Generation, Provider: item.Provider,
			PID: facts.pid, ProcessStartedAt: facts.startedAt,
		})
	}
	if err := h.ledger.put(h.entryFor(item, ws, facts, provider.Version)); err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
	}
	if h.emit(protocol.EventSessionLaunchStarted, item.LaneID, item.Generation, h.startedEvent(item, ws, facts, provider.Version)) {
		h.markApplied(launchKey(item.LaunchID), "started")
		h.cfg.Logger.Info("picked up a launch that was created before atcd restarted", "lane", item.LaneID, "pid", facts.pid)
	}
}

// watchStart reads the pane at 2, 5, 15 and 30 seconds for a process that died at once (step 8). It reads the
// session by its ID, so a rename of the session meanwhile does not look like a session that was closed.
func (h *Handler) watchStart(ctx context.Context, item protocol.LaunchItem, ws workspace, facts paneInfo, cliVersion string) {
	var waited time.Duration
	for _, at := range h.cfg.Timing.StartWatch {
		if !h.sleep(ctx, at-waited) {
			return
		}
		waited = at
		pane, err := h.console.Pane(ctx, facts.session)
		switch {
		case errors.Is(err, tmux.ErrNotFound):
			return // the session is closed: a stop got there first
		case err != nil:
			continue
		case pane.Dead:
			h.watchFoundDead(ctx, item, ws, facts, cliVersion)
			return
		}
	}
}

// watchFoundDead reports the dead pane the start watch found, unless a stop of the lane is running or has ended it:
// the stop signaled the process and reports how it ended (terminal.md, "Stop"). The lane's cleanup lock makes the
// watch wait for a stop that holds it, and the checks under the lock see that stop. A stop releases the lock before
// it closes the session and the entry, so a watch that wakes after the stop returned finds the entry no longer this
// launch's live one, or the session gone, and reports nothing.
func (h *Handler) watchFoundDead(ctx context.Context, item protocol.LaunchItem, ws workspace, facts paneInfo, cliVersion string) {
	unlock := h.laneCleanups.lock(item.LaneID)
	defer unlock()
	if h.watchLocked != nil {
		h.watchLocked(item.LaneID)
	}
	if h.stopping(item.LaneID) {
		return
	}
	if e, ok := h.ledger.get(item.LaneID); !ok || e.LaunchID != item.LaunchID || e.State != stateLive {
		return
	}
	if _, err := h.console.Pane(ctx, facts.session); errors.Is(err, tmux.ErrNotFound) {
		return
	}
	if h.watchReports != nil {
		h.watchReports(item.LaneID)
	}
	h.reportDeadAtStartLocked(ctx, item, ws, facts, cliVersion)
}

// reportDeadAtStart reports a CLI that exited at once: its exit status and the last lines of its screen. The dead
// pane stays for DeadPaneKept so the owner can read it in the pane view, and then atcd closes the session.
func (h *Handler) reportDeadAtStart(ctx context.Context, item protocol.LaunchItem, ws workspace, facts paneInfo, cliVersion string) {
	unlock := h.laneCleanups.lock(item.LaneID)
	defer unlock()
	h.reportDeadAtStartLocked(ctx, item, ws, facts, cliVersion)
}

// reportDeadAtStartLocked is reportDeadAtStart for a caller that holds the lane's cleanup lock.
func (h *Handler) reportDeadAtStartLocked(ctx context.Context, item protocol.LaunchItem, ws workspace, facts paneInfo, cliVersion string) {
	failed := protocol.LaunchFailed{LaunchID: item.LaunchID, Code: protocol.LaunchExitedAtStart}
	if pane, err := h.console.Pane(ctx, facts.session); err == nil {
		switch {
		case pane.Exit.Signal != "":
			failed.Detail = fmt.Sprintf("the %s process was ended by %s", item.Provider, pane.Exit.Signal)
		default:
			code := pane.Exit.Code
			failed.ExitCode = &code
			failed.Detail = fmt.Sprintf("the %s process exited with status %d", item.Provider, code)
		}
	}
	if tail, err := h.console.Tail(ctx, facts.session, maxScreenTailLines); err == nil {
		failed.ScreenTail = exitTail(tail)
	}
	e := h.entryFor(item, ws, facts, cliVersion)
	if old, ok := h.ledger.get(item.LaneID); ok && old.LaunchID == item.LaunchID {
		// A stop during the watch recorded the scope, the children and a pending cleanup: they outlive the pane.
		e.Scope, e.Children, e.CleanupPending = old.Scope, old.Children, old.CleanupPending
	}
	e.State, e.DeadAt = stateDead, h.cfg.Now().UnixMilli()
	if err := h.ledger.put(e); err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
	}
	if h.emit(protocol.EventSessionLaunchFailed, item.LaneID, item.Generation, failed) {
		h.markApplied(launchKey(item.LaunchID), "failed:"+protocol.LaunchExitedAtStart)
		// Under the lane's cleanup lock, so a stop that waits for it reads the mark and reports no second end.
		if _, err := h.ledger.update(item.LaneID, func(e *entry) {
			if e.LaunchID == item.LaunchID {
				e.FailedAtStart = true
			}
		}); err != nil {
			h.cfg.Logger.Error("launches.json could not be written", "error", err)
		}
	}
	h.cfg.Logger.Warn("the CLI exited at start", "lane", item.LaneID, "provider", item.Provider)
	// A child cleanup a failed stop left pending holds the worktree; the upkeep retries it (terminal.md, "Stop").
	if h.finishCleanupLocked(ctx, e) {
		h.cleanWorktree(ctx, item.LaneID, e.LaunchID)
	}
}

// failLaunch reports a launch that failed before it had a process, and records the outcome.
func (h *Handler) failLaunch(item protocol.LaunchItem, f *failure) {
	h.cfg.Logger.Warn("launch failed", "lane", item.LaneID, "launch", item.LaunchID, "code", f.code, "detail", f.detail)
	failed := protocol.LaunchFailed{LaunchID: item.LaunchID, Code: f.code, Detail: truncate(f.detail, stderrLimit)}
	if h.emit(protocol.EventSessionLaunchFailed, item.LaneID, item.Generation, failed) {
		h.markApplied(launchKey(item.LaunchID), "failed:"+f.code)
	}
}
