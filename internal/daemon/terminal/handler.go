package terminal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// maxLaunches is how many launches atcd handles at once (terminal.md, "Launch flow").
const maxLaunches = 2

// The keys under which desired-state items are recorded in the journal (worker-protocol.md, "Desired state").
func launchKey(launchID string) string { return "launch:" + launchID }

// worktreeAddedKey records that a launch added its worktree, with addedWithBranch when it made the branch too and
// addedOnBranch when the branch was there, so a retry after an atcd restart knows the worktree is its own
// (terminal.md, "Launch flow").
func worktreeAddedKey(launchID string) string { return "worktree_added:" + launchID }

const (
	addedWithBranch = "new_branch"
	addedOnBranch   = "branch"
)

func stopKey(laneID string, generation int) string {
	return fmt.Sprintf("stop:%s:%d", laneID, generation)
}
func relayKey(relayID string) string { return "relay:" + relayID }
func removalKey(w protocol.WorktreeRemoval) string {
	return fmt.Sprintf("worktree:%s:%d", w.LaneID, w.RequestedAt)
}

// Handler applies the terminal items of desired state: launches, stops, relays, worktree removals and tmux renames.
// It is a daemon.DesiredHandler and a daemon.Binder, and is safe for concurrent use.
type Handler struct {
	executables proc.ExeCache
	shells      shellLedger

	cfg Config

	host    daemon.HandlerHost
	ctx     context.Context
	console *consoles
	tmuxEnv []string
	ledger  *ledger

	wg sync.WaitGroup

	mu       sync.Mutex
	inflight map[string]bool
	// launching counts, for each lane, the launches of it in progress, from the start of the launch to its end: an
	// owner's worktree removal of the lane is refused meanwhile (terminal.md, "Worktrees").
	launching map[string]int
	// starting holds, for each lane whose launch is still in its start watch, that launch's ID: the start watch alone
	// reports a CLI that dies then, as exited_at_start, and the upkeep leaves the lane alone until it is over.
	starting map[string]string
	cwdLocks map[string]chan struct{}
	bound    bool
	// renameWanted is the tmux name each lane has in the newest snapshot's tmux_renames, and renameMu serializes the
	// renames themselves.
	renameWanted map[string]protocol.TmuxRenameItem
	renameMu     sync.Mutex

	// worktreeMu serializes worktree removals: the end of a session, the daily sweep and the owner's request can
	// ask for the same one.
	worktreeMu sync.Mutex
	// worktreePaths serializes what runs against the worktree at one path: a removal, and the add of a launch.
	worktreePaths keyLocks
	// laneCleanups serializes, for each lane, a managed stop, a start watch that reports the CLI dead, and a retry of
	// a pending child cleanup, so a lane's cleanup never runs twice at once.
	laneCleanups keyLocks
	// watchLocked, when set by a test, runs in a start watch that found the pane dead, once it holds the lane's
	// cleanup lock and before it checks whether the launch is still its to report.
	watchLocked func(laneID string)
	// watchReports, when set by a test, runs in a start watch that holds the lane's cleanup lock and has found the
	// launch still its to report, right before it reports the CLI dead.
	watchReports func(laneID string)
	// removalLocking, when set by a test, runs in an owner's worktree removal before it takes the removal locks.
	removalLocking func(laneID string)
	// worktreeReused, when set by a test, runs in a launch that found its worktree already there, once it decided to
	// reuse it.
	worktreeReused func(laneID string)
	// stopClosing, when set by a test, runs in a stop after it reported the end and closed the tmux session, with
	// phase "close" before it closes the stopped launch's entry and "closed" once it did.
	stopClosing func(laneID, phase string)
	// childSignal replaces the signal a child cleanup sends, for tests that must not signal real processes.
	childSignal func(int, syscall.Signal) error
	// exitFailing holds the lanes whose exit report the journal refused, so a refusal that lasts is logged once.
	// Only the upkeep's goroutine touches it.
	exitFailing map[string]bool

	slots chan struct{}
}

var _ daemon.Binder = (*Handler)(nil)

// New returns a handler. It does nothing until the daemon binds it.
func New(cfg Config) *Handler {
	cfg = cfg.withDefaults()
	return &Handler{
		cfg: cfg, inflight: map[string]bool{}, launching: map[string]int{}, starting: map[string]string{}, cwdLocks: map[string]chan struct{}{},
		slots: make(chan struct{}, maxLaunches),
	}
}

// Bind takes the daemon's host, opens the ledger and the tmux adapter, brings back the console's tmux socket if
// macOS deleted it, removes the pane environment files an earlier atcd left, ends the managed lanes of a machine
// that rebooted, and starts the upkeep of panes and worktrees. The context ends when atcd stops.
func (h *Handler) Bind(ctx context.Context, host daemon.HandlerHost) error {
	h.host, h.ctx = host, ctx
	led, err := openLedger(filepath.Join(host.Paths().Dir, "launches.json"))
	if led == nil {
		return err
	}
	if err != nil {
		h.cfg.Logger.Warn("launches.json", "error", err)
	}
	led.logger = h.cfg.Logger
	h.ledger = led
	if h.cfg.Discovery != nil {
		for _, entry := range led.all() {
			if entry.State == stateLive {
				h.cfg.Discovery.NoteLaunch(Launch{LaunchID: entry.LaunchID, LaneID: entry.LaneID, Generation: entry.Generation, Provider: entry.Provider, PID: entry.PID, ProcessStartedAt: entry.ProcessStartedAt})
			}
		}
	}
	h.sweepPaneEnv()
	if err := h.loadShells(); err != nil {
		return err
	}

	h.tmuxEnv = h.baseEnvironment(ctx, false).list()
	if h.cfg.TmuxTmpDir != "" {
		h.tmuxEnv = append(h.tmuxEnv, "TMUX_TMPDIR="+h.cfg.TmuxTmpDir)
	}
	if path, ok := h.cfg.Prober.Lookup(tmux.Binary); ok {
		console, err := tmux.NewConsole(tmux.Options{Env: h.tmuxEnv, Binary: path, SocketName: h.cfg.SocketName})
		if err != nil {
			h.cfg.Logger.Warn("tmux cannot be used: launches fail with tmux_missing", "error", err)
		} else {
			h.console = &consoles{Console: console}
			if h.cfg.LegacySocketName != "" {
				if legacy, err := tmux.NewConsole(tmux.Options{Env: h.tmuxEnv, Binary: path, SocketName: h.cfg.LegacySocketName}); err == nil {
					h.console.legacy = legacy
				}
			}
		}
	} else {
		h.cfg.Logger.Warn("tmux is not on this machine: launches fail with tmux_missing")
	}

	h.mu.Lock()
	h.bound = true
	h.mu.Unlock()
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.upkeep(ctx)
	}()
	return nil
}

// Wait returns when everything the handler started has ended.
func (h *Handler) Wait() { h.wg.Wait() }

// Apply starts every item of a snapshot that is new. Each item is applied once: the journal holds the outcome of
// the ones that finished, and a set in memory holds the ones in progress. The work itself runs in goroutines,
// because the daemon reads its next snapshot on the loop that calls Apply.
func (h *Handler) Apply(_ context.Context, desired protocol.DesiredState) error {
	h.mu.Lock()
	bound := h.bound
	h.mu.Unlock()
	if !bound {
		return errors.New("the terminal handler is not bound to the daemon yet")
	}
	for _, item := range desired.Terminals {
		h.spawn("terminal:"+item.TerminalID, func() { h.openShell(item) })
	}
	for _, item := range desired.TerminalCloses {
		h.spawn("terminal_close:"+item.TerminalID, func() { h.closeShell(item.TerminalID) })
	}
	for _, item := range desired.Messages {
		if err := h.invalidateIdle(item.LaneID, item.Generation); err != nil {
			return err
		}
	}
	for _, item := range desired.Commands {
		if err := h.invalidateIdle(item.LaneID, item.Generation); err != nil {
			return err
		}
	}
	for _, item := range desired.Stops {
		h.spawn(stopKey(item.LaneID, item.Generation), func() { h.stop(item) })
	}
	for _, item := range desired.Relays {
		if item.Kind == protocol.RelayAttach || item.Kind == protocol.RelayPane {
			h.spawn(relayKey(item.RelayID), func() { h.openRelay(item) })
		}
	}
	// The owner's files from the terminal page are typed while the machine takes no launches too.
	for _, item := range desired.FileDeliveries {
		h.spawn(filesKey(item.DeliveryID), func() { h.deliverFiles(item) })
	}
	for _, item := range desired.WorktreeRemovals {
		h.spawn(removalKey(item), func() { h.removeRequested(item) })
	}
	// Renames apply while the machine takes no launches too. Only the newest snapshot's names are wanted.
	h.wantRenames(desired.TmuxRenames)
	for _, item := range desired.TmuxRenames {
		h.spawn(renameKey(item.LaneID, item.RequestedAt), func() { h.rename(item) })
	}
	// atcd still applies stops, messages and relays while the machine takes no launches. The owner's launch over the
	// machine's safeties (owner_override) is taken then too: the owner chose it over no capacity or the worker cap,
	// and the launch flow's preflight still refuses what cannot work (terminal.md, "Owner override").
	for _, item := range desired.Launches {
		if desired.AcceptLaunches || item.OwnerOverride {
			h.spawn(launchKey(item.LaunchID), func() { h.launch(item) })
		}
	}
	return nil
}

// spawn runs work for an item unless the journal records its outcome or the same item is in progress.
func (h *Handler) spawn(key string, work func()) {
	h.mu.Lock()
	if h.inflight[key] {
		h.mu.Unlock()
		return
	}
	h.inflight[key] = true
	h.mu.Unlock()
	if _, applied, err := h.host.Applied(h.ctx, key); err != nil || applied {
		if err != nil && h.ctx.Err() == nil {
			h.cfg.Logger.Error("the journal cannot say whether an item was applied", "key", key, "error", err)
		}
		h.release(key)
		return
	}
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		defer h.release(key)
		work()
	}()
}

// stopping says whether a stop of the lane is being carried out, whatever generation it names, so that upkeep leaves
// its pane alone. A stop item carries the lane's current generation, which a /clear raises, while the upkeep knows the
// generation of the launch.
func (h *Handler) stopping(laneID string) bool {
	prefix := "stop:" + laneID + ":"
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, running := range h.inflight {
		if running && strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// startWatching records that a launch is in its start watch, and returns the function that ends that.
func (h *Handler) startWatching(laneID, launchID string) func() {
	h.mu.Lock()
	h.starting[laneID] = launchID
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		if h.starting[laneID] == launchID {
			delete(h.starting, laneID)
		}
		h.mu.Unlock()
	}
}

// inStartWatch says whether the launch is still in its start watch.
func (h *Handler) inStartWatch(laneID, launchID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return launchID != "" && h.starting[laneID] == launchID
}

func (h *Handler) release(key string) {
	h.mu.Lock()
	delete(h.inflight, key)
	h.mu.Unlock()
}

// markApplied records the outcome of an item. A failure is logged: the item is applied again after a restart,
// which every step of the flows tolerates.
func (h *Handler) markApplied(key, outcome string) {
	if err := h.host.MarkApplied(h.ctx, key, outcome); err != nil && h.ctx.Err() == nil {
		h.cfg.Logger.Error("the outcome of an item could not be recorded", "key", key, "error", err)
	}
}

// emit journals an event about a lane, and logs a failure: an event the console would reject is a bug here, and
// is never allowed to stop the flow it describes.
func (h *Handler) emit(eventType, laneID string, generation int, data any) bool {
	_, err := h.host.Emit(h.ctx, daemon.EventSpec{Type: eventType, LaneID: laneID, Generation: generation, Data: data})
	if err != nil {
		if h.ctx.Err() == nil {
			h.cfg.Logger.Error("an event could not be journaled", "type", eventType, "lane", laneID, "error", err)
		}
		return false
	}
	return true
}

// tmuxMissing says no console adapter exists: tmux is not on the machine.
func (h *Handler) tmuxMissing() bool { return h.console == nil }

// observer returns the adapter for a server that is not the console's, addressed by its socket path.
func (h *Handler) observer(socket string) (*tmux.Observer, error) {
	path, ok := h.cfg.Prober.Lookup(tmux.Binary)
	if !ok {
		return nil, tmux.ErrNoTmux
	}
	return tmux.NewObserver(socket, tmux.Options{Env: h.tmuxEnv, Binary: path})
}

// sessionOfTarget returns the session part of a tmux target such as `lab-01jf2:@1.%1`.
func sessionOfTarget(target string) string {
	session, _, _ := strings.Cut(target, ":")
	return session
}

// sleep waits for d, and says whether the handler is still running.
func (h *Handler) sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (h *Handler) invalidateIdle(lane string, generation int) error {
	if guard, ok := h.host.(interface {
		InvalidateIdleStop(context.Context, string, int) error
	}); ok {
		return guard.InvalidateIdleStop(h.ctx, lane, generation)
	}
	return nil
}

func (h *Handler) idleStopAllowed(item protocol.StopItem) bool {
	if item.IdleStateAt == 0 {
		return true
	}
	guard, ok := h.host.(interface {
		IdleStopAllowed(context.Context, string, int, int64) bool
	})
	return ok && guard.IdleStopAllowed(h.ctx, item.LaneID, item.Generation, item.IdleStateAt)
}

// beginLaunch notes a launch of the lane in progress, until the function it returns is called.
func (h *Handler) beginLaunch(laneID string) (end func()) {
	h.mu.Lock()
	h.launching[laneID]++
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.launching[laneID]--; h.launching[laneID] <= 0 {
			delete(h.launching, laneID)
		}
	}
}

// launchInProgress says whether a launch of the lane is in progress.
func (h *Handler) launchInProgress(laneID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.launching[laneID] > 0
}
