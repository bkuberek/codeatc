package terminal

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The states of a ledger entry: a session whose process runs, one whose process ended and whose pane is kept for
// the owner to read, and one whose tmux session is closed and that only has a worktree left to clean.
const (
	stateLive   = "live"
	stateDead   = "dead"
	stateClosed = "closed"
)

// The states of an entry's worktree.
const (
	worktreeNone    = ""
	worktreePresent = "present"
	worktreeKept    = "kept"
)

// entry is what atcd remembers of one managed launch: enough to find its pane after a restart, to end it when the
// machine rebooted, to clean its worktree up, and to report an end nobody asked for. It holds no secret: the
// environment of a launch is never kept, and the pane's lines of an exit report are redacted before they are written.
type entry struct {
	Scope            string                `json:"scope,omitempty"`
	Children         []protocol.ProcessKey `json:"children,omitempty"`
	KeepWorktree     bool                  `json:"keep_worktree,omitempty"`
	LaneID           string                `json:"lane_id"`
	LaunchID         string                `json:"launch_id"`
	Generation       int                   `json:"generation"`
	Provider         string                `json:"provider"`
	Project          string                `json:"project,omitempty"`
	ProjectID        string                `json:"project_id,omitempty"`
	PID              int                   `json:"pid"`
	ProcessStartedAt int64                 `json:"process_started_at"`
	StartedAt        int64                 `json:"started_at"`
	CWD              string                `json:"cwd"`
	TmuxSocket       string                `json:"tmux_socket,omitempty"`
	TmuxTarget       string                `json:"tmux_target,omitempty"`
	CLIVersion       string                `json:"cli_version,omitempty"`
	State            string                `json:"state"`
	// CleanupPending says a stop signaled the launch and its child cleanup has not succeeded yet: upkeep holds the
	// exit report and the worktree until a retry succeeds (terminal.md, "Stop").
	CleanupPending bool `json:"cleanup_pending,omitempty"`
	// EarlierCleanups are the pending child cleanups of the lane's earlier launches, kept when a new launch replaced
	// their entry: upkeep retries them, and the entry is never forgotten while it holds one (terminal.md, "Stop").
	EarlierCleanups []earlierCleanup `json:"earlier_cleanups,omitempty"`
	// FailedAtStart says the start watch journaled the launch's end as session.launch_failed with exited_at_start: a
	// stop that comes after it writes no second account of that end (terminal.md, "Exit reports").
	FailedAtStart bool `json:"failed_at_start,omitempty"`
	// ExitReported says the upkeep retired the entry with a session.process_exited report (journaled, or held in PendingExit
	// until it is): a stop that comes after it writes no second account of that end (terminal.md, "Exit reports").
	ExitReported bool `json:"exit_reported,omitempty"`
	// DeadAt is when atcd saw the pane dead, in epoch milliseconds.
	DeadAt int64 `json:"dead_at,omitempty"`
	// Checkout, WorktreePath and Branch say where the worktree came from. Worktree is "present" until a cleanup
	// removes it and "kept" after one that did not.
	Checkout     string `json:"checkout,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Worktree     string `json:"worktree,omitempty"`
	// PendingExit is the exit report of a process that ended without a stop, kept until it is journaled (terminal.md,
	// "Exit reports"). An entry that holds one is never forgotten.
	PendingExit *pendingExit `json:"pending_exit,omitempty"`
}

// pendingExit is an exit report waiting to be journaled. ID is the event's ID, chosen once when the exit was seen,
// so that a report journaled before atcd stopped is not journaled again as another event. WorktreeDone says the
// worktree cleanup ran and Report carries its outcome.
type pendingExit struct {
	ID           string                 `json:"id"`
	At           int64                  `json:"at"`
	Report       protocol.ProcessExited `json:"report"`
	WorktreeDone bool                   `json:"worktree_done,omitempty"`
}

// earlierCleanup is what a child cleanup needs of a launch whose entry a new launch of the lane replaced: its
// identity, its generation (the markers its children carry), its scope and its retained children.
type earlierCleanup struct {
	LaunchID         string                `json:"launch_id"`
	Generation       int                   `json:"generation"`
	PID              int                   `json:"pid"`
	ProcessStartedAt int64                 `json:"process_started_at"`
	Scope            string                `json:"scope,omitempty"`
	Children         []protocol.ProcessKey `json:"children,omitempty"`
}

// maxEarlierCleanups bounds the earlier launches' pending cleanups an entry keeps; put drops the oldest beyond it, and
// logs them (terminal.md, "Stop").
const maxEarlierCleanups = 8

// entry is the earlier launch's cleanup as the lane's entry it was, with the cleanup pending.
func (c earlierCleanup) entry(laneID string) entry {
	return entry{
		LaneID: laneID, LaunchID: c.LaunchID, Generation: c.Generation, PID: c.PID, ProcessStartedAt: c.ProcessStartedAt,
		Scope: c.Scope, Children: slices.Clone(c.Children), CleanupPending: true, State: stateClosed,
	}
}

// ledgerVersion is the format of launches.json.
const ledgerVersion = 1

type ledgerFile struct {
	Version int      `json:"version"`
	Entries []*entry `json:"entries"`
}

// ledger is launches.json in the state directory: the managed sessions this atcd started. A launch is recorded
// before it is reported and an entry leaves when nothing is left to do for it. It is safe for concurrent use.
type ledger struct {
	path string
	// logger, when set, hears of the earlier cleanups put drops beyond maxEarlierCleanups.
	logger *slog.Logger

	mu      sync.Mutex
	entries map[string]*entry
}

// openLedger reads the ledger. A file that is not there is an empty ledger; one that cannot be read is moved aside
// and an empty one starts, because atcd must run whatever its ledger holds: the sessions are still in tmux and
// discovery reports them.
func openLedger(path string) (*ledger, error) {
	l := &ledger{path: path, entries: map[string]*entry{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var file ledgerFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != ledgerVersion {
		aside := fmt.Sprintf("%s.unreadable-%d", path, time.Now().Unix())
		if renameErr := os.Rename(path, aside); renameErr != nil {
			return nil, fmt.Errorf("move the unreadable ledger %s aside: %w", path, renameErr)
		}
		return l, fmt.Errorf("the ledger %s could not be read and was moved to %s: starting with an empty one", path, aside)
	}
	for _, e := range file.Entries {
		if e != nil && e.LaneID != "" {
			l.entries[e.LaneID] = e
		}
	}
	return l, nil
}

// save writes the ledger as a temporary file beside it and renames it, so a crash leaves the old one.
// The caller holds the lock.
func (l *ledger) save() error {
	file := ledgerFile{Version: ledgerVersion, Entries: make([]*entry, 0, len(l.entries))}
	for _, e := range l.entries {
		file.Entries = append(file.Entries, e)
	}
	slices.SortFunc(file.Entries, func(a, b *entry) int {
		switch {
		case a.StartedAt != b.StartedAt:
			return int(a.StartedAt - b.StartedAt)
		case a.LaneID < b.LaneID:
			return -1
		case a.LaneID > b.LaneID:
			return 1
		}
		return 0
	})
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), ".launches-*")
	if err != nil {
		return fmt.Errorf("write the ledger: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write the ledger: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write the ledger: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write the ledger: %w", err)
	}
	return os.Rename(tmp.Name(), l.path)
}

// put records an entry, replacing the lane's earlier one. What the earlier entry still has to do is kept: see
// keepUnfinished.
func (l *ledger) put(e entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if old, ok := l.entries[e.LaneID]; ok {
		for _, c := range keepUnfinished(old, &e) {
			if l.logger != nil {
				l.logger.Error("the lane holds too many earlier launches' pending child cleanups; the oldest is dropped",
					"lane", e.LaneID, "launch", c.LaunchID, "kept", maxEarlierCleanups)
			}
		}
	}
	l.entries[e.LaneID] = &e
	return l.save()
}

// keepUnfinished carries into e, the lane's new entry, what its old entry has not finished: an exit report not yet
// journaled, and a child cleanup that is pending. A rewrite of the same launch keeps its scope, its retained children
// and its pending mark; a new launch keeps the old launch's pending cleanup in EarlierCleanups (terminal.md, "Stop").
// EarlierCleanups runs from the oldest launch to the newest, and keeps at most maxEarlierCleanups: it returns those it
// dropped, the oldest.
func keepUnfinished(old *entry, e *entry) (dropped []earlierCleanup) {
	if old.PendingExit != nil && e.PendingExit == nil {
		pending := *old.PendingExit
		e.PendingExit = &pending
	}
	earlier := slices.Clone(e.EarlierCleanups)
	carry := func(c earlierCleanup) {
		if c.LaunchID == e.LaunchID || slices.ContainsFunc(earlier, func(k earlierCleanup) bool { return k.LaunchID == c.LaunchID }) {
			return
		}
		if c.Scope == e.Scope {
			// Never the new launch's own scope: stopping it as a unit would end the new launch.
			c.Scope = ""
		}
		earlier = append(earlier, c)
	}
	for _, c := range old.EarlierCleanups {
		c.Children = slices.Clone(c.Children)
		carry(c)
	}
	if old.LaunchID == e.LaunchID {
		e.Scope = cmp.Or(e.Scope, old.Scope)
		e.Children = mergeChildren(old.Children, e.Children)
		e.CleanupPending = e.CleanupPending || old.CleanupPending
	} else if old.CleanupPending {
		carry(earlierCleanup{
			LaunchID: old.LaunchID, Generation: old.Generation, PID: old.PID, ProcessStartedAt: old.ProcessStartedAt,
			Scope: old.Scope, Children: slices.Clone(old.Children),
		})
	}
	if over := len(earlier) - maxEarlierCleanups; over > 0 {
		dropped = slices.Clone(earlier[:over])
		earlier = earlier[over:]
	}
	e.EarlierCleanups = earlier
	if len(e.EarlierCleanups) == 0 {
		e.EarlierCleanups = nil
	}
	return dropped
}

// mergeChildren is the retained children of a launch from two records of it, each once, at most maxRecordedChildren.
// a, the older record, comes first: its children may have been reparented, so ancestry cannot find them again, and
// they are the last ones the bound drops.
func mergeChildren(a, b []protocol.ProcessKey) []protocol.ProcessKey {
	out := slices.Clone(a)
	for _, child := range b {
		if len(out) >= maxRecordedChildren {
			break
		}
		if !slices.Contains(out, child) {
			out = append(out, child)
		}
	}
	return out
}

// get returns a copy of a lane's entry.
func (l *ledger) get(laneID string) (entry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[laneID]
	if !ok {
		return entry{}, false
	}
	return e.clone(), true
}

// clone copies an entry with the exit report it holds, so a copy shares nothing with the ledger.
func (e *entry) clone() entry {
	out := *e
	out.Children = slices.Clone(e.Children)
	if e.EarlierCleanups != nil {
		out.EarlierCleanups = make([]earlierCleanup, len(e.EarlierCleanups))
		for i, c := range e.EarlierCleanups {
			c.Children = slices.Clone(c.Children)
			out.EarlierCleanups[i] = c
		}
	}
	if e.PendingExit != nil {
		pending := *e.PendingExit
		out.PendingExit = &pending
	}
	return out
}

// update changes a lane's entry. It reports whether there is one.
func (l *ledger) update(laneID string, change func(*entry)) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[laneID]
	if !ok {
		return false, nil
	}
	change(e)
	return true, l.save()
}

// modify changes a lane's entry and writes launches.json only when change reports that it changed something.
func (l *ledger) modify(laneID string, change func(*entry) bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[laneID]
	if !ok || !change(e) {
		return nil
	}
	return l.save()
}

// retire changes a lane's entry only while it is the live entry of the launch: it reports false, and changes nothing,
// when the entry is gone, belongs to another launch or is no longer live. The upkeep decides on a copy read before it
// listed the panes, and meanwhile the start watch may have reported the launch dead, or a stop closed it; this is
// where the two decisions meet, under the ledger's lock, so a launch is retired once.
func (l *ledger) retire(laneID, launchID string, change func(*entry)) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[laneID]
	if !ok || e.LaunchID != launchID || e.State != stateLive {
		return false, nil
	}
	change(e)
	return true, l.save()
}

// closeIf marks the lane's entry closed only while it is the entry of the launch: a relaunch of the lane replaces
// the entry (put), and an upkeep pass or a stop that read the earlier launch's entry must not end the relaunch's. It
// reports whether it changed the entry.
func (l *ledger) closeIf(laneID, launchID string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[laneID]
	if !ok || e.LaunchID != launchID {
		return false, nil
	}
	e.State = stateClosed
	return true, l.save()
}

// forget drops the lane's entry, which has nothing left to do, while it is the entry of the launch: a relaunch's entry
// that replaced it meanwhile stays. One that holds an earlier launch's pending child cleanup stays until the cleanup
// succeeds.
func (l *ledger) forget(laneID, launchID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.entries[laneID]; !ok || e.LaunchID != launchID || len(e.EarlierCleanups) > 0 {
		return nil
	}
	delete(l.entries, laneID)
	return l.save()
}

// all returns copies of every entry, oldest first.
func (l *ledger) all() []entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]entry, 0, len(l.entries))
	for _, e := range l.entries {
		out = append(out, e.clone())
	}
	slices.SortFunc(out, func(a, b entry) int {
		if a.StartedAt != b.StartedAt {
			return int(a.StartedAt - b.StartedAt)
		}
		switch {
		case a.LaneID < b.LaneID:
			return -1
		case a.LaneID > b.LaneID:
			return 1
		}
		return 0
	})
	return out
}

// active says whether any entry still needs a look: a process that runs, a pane that is kept, or a worktree to clean.
func (l *ledger) active() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries) > 0
}
