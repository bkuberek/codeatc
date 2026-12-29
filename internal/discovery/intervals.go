// Package discovery finds every Claude Code and Codex session on a machine and derives its state
// (session-discovery.md). An Engine reads the sources, joins them by process, and reports the sessions as
// the events of the worker protocol. It imports nothing of the daemon or the console link: the daemon
// starts it with Run and hands it what the console answers.
package discovery

import (
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/merge"
)

// Intervals and limits of session-discovery.md ("Polling and file watching", "Resource limits" and the
// rules of the merge). They are constants, not settings, in the first release.
const (
	// NoTranscriptAfter bounds observed sessions with no provider state or transcript.
	NoTranscriptAfter = 10 * time.Minute
	// ProcessScanInterval is how often the process table is read.
	ProcessScanInterval = 3 * time.Second
	// PanesInterval is how often list-panes runs on each live socket.
	PanesInterval = 5 * time.Second
	// ScreenIdleDebounce is the consecutive idle-screen evidence needed to correct
	// a missing provider completion. It is independent of tool duration.
	ScreenIdleDebounce = 30 * time.Second
	// ScreenCaptureTimeout bounds one capture-pane. A capture that runs past it skips the rest of that
	// socket's captures in the cycle, so a wedged tmux server delays a cycle by this much at most.
	ScreenCaptureTimeout = 2 * time.Second
	// SocketEnumInterval is how often the tmux socket directory is read.
	SocketEnumInterval = 30 * time.Second
	// TailWorkingInterval is how often the transcript or rollout of a working or waiting session is
	// stat-ed, and TailIdleInterval that of an idle or starting one.
	TailWorkingInterval = 1 * time.Second
	TailIdleInterval    = 5 * time.Second
	// IndexInterval is how often the Codex session index is stat-ed.
	IndexInterval = 5 * time.Second
	// ReconcileInterval is the full reconcile, which also catches missed file events.
	ReconcileInterval = 30 * time.Second
	// DirPollInterval is how often a watched directory is read where inotify is not in use.
	DirPollInterval = 2 * time.Second
	// StepInterval is how often Run checks what is due; it is finer than every interval above.
	StepInterval = 500 * time.Millisecond

	// NoRegistryAfter is how long a Claude process may lack a registry file before the warning no_registry.
	NoRegistryAfter = 30 * time.Second
	// ContextUnknownAfter is how long a session may live with no context use before the warning context_unknown.
	ContextUnknownAfter = 60 * time.Second
	// NoRolloutAfter is how long a Codex client may lack a thread before session.unbound no_rollout.
	NoRolloutAfter = 30 * time.Second
	// DormantAfter is how long a daemon thread with no client stays a session after its last rollout append.
	DormantAfter = merge.DormantAfter
	// EndedKeep is how long an ended session stays in memory, for the live summary.
	EndedKeep = 24 * time.Hour

	// ActivityCPUStep is the CPU time the owner process and its descendants must use for last_activity_at to
	// advance with no file change.
	ActivityCPUStep = 2 * time.Second
	// ActivityMinGap is the least time between two reports of a change of last_activity_at alone.
	ActivityMinGap = 30 * time.Second
	// RowMinGap is the least time between two reports of one row: discovery deltas are limited to one per
	// row per second.
	RowMinGap = 1 * time.Second
	// UsageSessionMinGap is the least time between two usage.session events of one generation.
	UsageSessionMinGap = 60 * time.Second

	// FirstReadBytes is how much of the end of a file the first read takes.
	FirstReadBytes = 1 << 20
	// ScanBytesPerSecond limits the background scan for token totals, which reads one file at a time.
	ScanBytesPerSecond = 32 << 20
	// MaxLineBytes is the longest transcript or rollout line discovery decodes; a longer one is skipped.
	MaxLineBytes = 8 << 20
	// ReadChunkBytes is the size of one read of a file.
	ReadChunkBytes = 1 << 20
	// MaxCodexTokenLookback is how far back from the end of a rollout the first read goes to find the newest
	// token_count when the last 1 MiB holds none.
	MaxCodexTokenLookback = 8 << 20

	// ChildLimit is how many child processes discovery runs at once (ps, lsof, tmux), ps and lsof
	// with a 10-second timeout (proc.ChildTimeout). Discovery runs them one after another.
	ChildLimit = 2
	// MaxAncestors is how many ancestors of a process are kept.
	MaxAncestors = merge.MaxAncestors

	// OffsetKeep is how long the offset cache keeps an entry for a file that was not modified.
	OffsetKeep = 30 * 24 * time.Hour
	// LaneKeep is how long lanes.json keeps the lane of a process that was not seen.
	LaneKeep = 24 * time.Hour
	// LaunchKeep is how long a noted launch is kept for a process that no live session has.
	LaunchKeep = 24 * time.Hour
	// AbandonedKeep is how long a lane a session gave up is remembered after it was given up, or after the last
	// assignment that named it was ignored.
	AbandonedKeep = 24 * time.Hour
	// SaveInterval is how often the offset cache and lanes are written when they changed.
	SaveInterval = 30 * time.Second
)

// Intervals are the waits of an Engine: the constants above, which a test scales down so that a cycle that
// takes a minute of the spec takes a fraction of a second.
type Intervals struct {
	Step, Process, Panes, Sockets, TailWorking, TailIdle, Index, Reconcile, DirPoll                    time.Duration
	NoRegistryAfter, NoRolloutAfter, ContextUnknownAfter, RowMinGap, ActivityMinGap, UsageMinGap, Save time.Duration
}

// DefaultIntervals returns the intervals of the spec.
func DefaultIntervals() Intervals {
	return Intervals{
		Step: StepInterval, Process: ProcessScanInterval, Panes: PanesInterval, Sockets: SocketEnumInterval,
		TailWorking: TailWorkingInterval, TailIdle: TailIdleInterval, Index: IndexInterval, Reconcile: ReconcileInterval,
		DirPoll: DirPollInterval, NoRegistryAfter: NoRegistryAfter, NoRolloutAfter: NoRolloutAfter, ContextUnknownAfter: ContextUnknownAfter, RowMinGap: RowMinGap,
		ActivityMinGap: ActivityMinGap, UsageMinGap: UsageSessionMinGap, Save: SaveInterval,
	}
}

// Scaled returns the intervals multiplied by factor. A factor of 0 or less leaves them as they are. What the
// spec measures in CPU time or keeps for days (ActivityCPUStep, DormantAfter, EndedKeep, LaneKeep, LaunchKeep, AbandonedKeep,
// OffsetKeep)
// is not an interval of the loop and is never scaled.
func (i Intervals) Scaled(factor float64) Intervals {
	if factor <= 0 {
		return i
	}
	scale := func(d time.Duration) time.Duration { return max(time.Millisecond, time.Duration(float64(d)*factor)) }
	return Intervals{
		Step: scale(i.Step), Process: scale(i.Process), Panes: scale(i.Panes), Sockets: scale(i.Sockets),
		TailWorking: scale(i.TailWorking), TailIdle: scale(i.TailIdle), Index: scale(i.Index), Reconcile: scale(i.Reconcile),
		DirPoll: scale(i.DirPoll), NoRegistryAfter: scale(i.NoRegistryAfter), NoRolloutAfter: scale(i.NoRolloutAfter), ContextUnknownAfter: scale(i.ContextUnknownAfter),
		RowMinGap: scale(i.RowMinGap), ActivityMinGap: scale(i.ActivityMinGap), UsageMinGap: scale(i.UsageMinGap), Save: scale(i.Save),
	}
}
