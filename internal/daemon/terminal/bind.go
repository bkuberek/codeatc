package terminal

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// rolloutHeadLimit is how much of a rollout's first line atcd reads: session_meta carries the whole prompt
// context of a thread, which can be long, and only its id and cwd are wanted.
const rolloutHeadLimit = 1 << 20

// rolloutSlack is how long before the launch a rollout may have been created and still count as this launch's.
const rolloutSlack = 2 * time.Second

// bindCodex finds the thread of a managed Codex launch and reports it (terminal.md, "Capture the provider session
// ID"). A `--no-daemon` process owns its thread, so it holds the thread's writer lock; failing that, the rollout
// that was created for the launch's working directory is the thread. It polls every CodexPoll for up to CodexBind,
// and then reports session.unbound: the lane keeps running without a provider ID, and discovery binds it later if
// a match appears.
func (h *Handler) bindCodex(ctx context.Context, item protocol.LaunchItem, facts paneInfo, cwd string, launchedAt time.Time) {
	deadline := launchedAt.Add(h.cfg.Timing.CodexBind)
	var candidates []string
	for {
		if id, ok := h.threadByLock(ctx, facts.pid); ok {
			h.reportBound(item, id, protocol.BindWriterLock)
			return
		}
		candidates = h.rolloutCandidates(launchedAt.Add(-rolloutSlack), cwd)
		if len(candidates) == 1 {
			// Codex takes the writer lock as it writes the rollout, and the lock is the stronger proof: the rollout
			// that is there now may mean the lock is too, a moment after the look for it.
			if id, ok := h.threadByLock(ctx, facts.pid); ok {
				h.reportBound(item, id, protocol.BindWriterLock)
				return
			}
			h.reportBound(item, candidates[0], protocol.BindRolloutMatch)
			return
		}
		if !h.cfg.Now().Before(deadline) || !h.processAlive(ctx, facts) {
			break
		}
		if !h.sleep(ctx, h.cfg.Timing.CodexPoll) {
			return
		}
	}
	unbound := protocol.SessionUnbound{Reason: protocol.UnboundNoRollout}
	if len(candidates) > 1 {
		unbound = protocol.SessionUnbound{Reason: protocol.UnboundAmbiguous, Candidates: candidates}
	}
	h.cfg.Logger.Warn("the Codex thread of a launch was not found", "lane", item.LaneID, "reason", unbound.Reason, "candidates", len(candidates))
	h.emit(protocol.EventSessionUnbound, item.LaneID, item.Generation, unbound)
}

func (h *Handler) reportBound(item protocol.LaunchItem, threadID, method string) {
	h.emit(protocol.EventSessionProviderSessionBound, item.LaneID, item.Generation, protocol.ProviderSessionBound{
		Generation: item.Generation, ProviderSessionID: threadID, Method: method,
	})
}

// processAlive says whether the launch's process still runs, so a CLI that died stops the polling.
func (h *Handler) processAlive(ctx context.Context, facts paneInfo) bool {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return true
	}
	p, ok := table.Get(facts.pid)
	return ok && sameStart(p.StartedAt(), facts.startedAt)
}

// sameStart compares two start times that may come from clocks of different resolution.
func sameStart(a, b int64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d <= 2000
}

// threadByLock is step 1: the pane's process, or one of its descendants, holds exactly one thread-writer lock open.
func (h *Handler) threadByLock(ctx context.Context, pid int) (string, bool) {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return "", false
	}
	pids := append([]int{pid}, table.Descendants(pid)...)
	// lsof and /proc name a file by its real path, so the directory is looked for by its real path too.
	held, err := h.cfg.Procs.OpenFiles(ctx, pids, resolvePath(filepath.Join(h.cfg.CodexHome, "thread-writer-locks")))
	if err != nil {
		return "", false
	}
	var threads []string
	for file := range held {
		if id, ok := codex.LockThread(filepath.Base(file)); ok && !slices.Contains(threads, id) {
			threads = append(threads, id)
		}
	}
	if len(threads) != 1 {
		return "", false
	}
	return threads[0], true
}

// rolloutCandidates is step 2: the threads whose rollout was created since `since` for the launch's working
// directory. Codex names the day's directory by its own clock, so the days around the launch in both local time and
// UTC are looked at.
func (h *Handler) rolloutCandidates(since time.Time, cwd string) []string {
	want := resolvePath(cwd)
	root := filepath.Join(h.cfg.CodexHome, "sessions")
	var found []string
	for _, day := range rolloutDays(since, h.cfg.Now()) {
		files, err := os.ReadDir(filepath.Join(root, day))
		if err != nil {
			continue
		}
		for _, f := range files {
			thread, ok := codex.RolloutThread(f.Name())
			if !ok || slices.Contains(found, thread) {
				continue
			}
			if rolloutIsFor(filepath.Join(root, day, f.Name()), want, since) {
				found = append(found, thread)
			}
		}
	}
	slices.Sort(found)
	return found
}

// rolloutDays lists the YYYY/MM/DD directories from one time to another, in local time and in UTC, with an hour
// of margin on each side. It looks at the start of the window, at every twelfth hour after it, and at its end, so
// a window that crosses midnight, or starts less than an hour after it, includes the new day.
func rolloutDays(from, to time.Time) []string {
	var days []string
	add := func(t time.Time) {
		day := t.Format("2006/01/02")
		if !slices.Contains(days, day) {
			days = append(days, day)
		}
	}
	end := to.Add(time.Hour)
	for t := from.Add(-time.Hour); ; t = t.Add(12 * time.Hour) {
		if t.After(end) {
			t = end
		}
		add(t.Local())
		add(t.UTC())
		if !t.Before(end) {
			return days
		}
	}
}

// rolloutIsFor reads a rollout's first line and says whether it is a thread created since `since` in cwd.
func rolloutIsFor(path, cwd string, since time.Time) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	line, err := bufio.NewReaderSize(io.LimitReader(file, rolloutHeadLimit), 64<<10).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	parsed, err := codex.ParseLine([]byte(strings.TrimSpace(string(line))))
	if err != nil || parsed.Kind != codex.KindMeta || parsed.Meta == nil {
		return false
	}
	if parsed.Meta.CWD == "" || resolvePath(parsed.Meta.CWD) != cwd {
		return false
	}
	return parsed.Timestamp.IsZero() || !parsed.Timestamp.Before(since)
}
