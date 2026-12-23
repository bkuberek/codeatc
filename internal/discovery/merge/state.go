// Package merge joins what discovery read of processes, tmux, the Claude registry and transcripts, and the
// Codex locks and rollouts into sessions, and derives each session's state (session-discovery.md, "Merge
// algorithm" and "State machine"). It is pure: it reads no file and runs no process, so fixtures drive it.
package merge

import (
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The reasons of a state change on entry (session-discovery.md, "State machine").
const (
	ReasonTurnStarted        = "turn_started"
	ReasonAwaitingPermission = "awaiting_permission"
	ReasonAwaitingInput      = "awaiting_input"
	ReasonTurnFinished       = "turn_finished"
	ReasonProcessExited      = "process_exited"
)

// The warnings of a session (session-discovery.md, "Report to the console").
const (
	WarnUntestedVersion = "untested_version"
	WarnFormatDrift     = "format_drift"
	WarnRegistryInvalid = "registry_invalid"
	WarnUnknownStatus   = "unknown_status"
	WarnStateUnknown    = "state_unknown"
	WarnNoRegistry      = "no_registry"
	WarnTmuxMismatch    = "tmux_mismatch"
	WarnOrphanLane      = "orphan_lane"
	WarnContextUnknown  = "context_unknown"
)

// Derived is a state with the reason it is entered and the source that gave it. An empty State means no
// source decided. At is when the source says the state began, zero when it does not say.
type Derived struct {
	State  string
	Reason string
	Source string
	At     time.Time
}

// Decided says whether a source gave a state.
func (d Derived) Decided() bool { return d.State != "" }

// Claude derives the state of a Claude Code session by the rules of "Claude Code derivation": the registry
// status when it is valid, else the tail of the transcript. The warning unknown_status is returned when the
// registry has a status that is missing or not one of the four known, or waiting with a waitingFor not known.
func Claude(reg *claude.Registry, tail *claude.TailState) (d Derived, warnings []string) {
	if reg != nil {
		switch reg.Status {
		case claude.StatusShell:
			// Claude Code 2.1.346 and later write busy while a Bash command of the turn runs, and keep shell while a
			// background shell lives, after the main turn ended: the session waits at its prompt. A foreground
			// command leaves its tool_use as the newest record, so the transcript tells the two apart.
			if tail != nil && tail.State() == claude.StateIdle {
				return Derived{protocol.StateIdle, ReasonTurnFinished, protocol.SourceTranscript, tail.LastAt}, nil
			}
			return Derived{protocol.StateWorking, ReasonTurnStarted, protocol.SourceRegistry, statusTime(reg)}, nil
		case claude.StatusBusy:
			return Derived{protocol.StateWorking, ReasonTurnStarted, protocol.SourceRegistry, statusTime(reg)}, nil
		case claude.StatusWaiting:
			return claudeWaiting(reg, tail)
		case claude.StatusIdle:
			return Derived{protocol.StateIdle, ReasonTurnFinished, protocol.SourceRegistry, statusTime(reg)}, nil
		}
		warnings = append(warnings, WarnUnknownStatus)
	}
	if tail == nil {
		return Derived{}, warnings
	}
	switch tail.State() {
	case claude.StateIdle:
		return Derived{protocol.StateIdle, ReasonTurnFinished, protocol.SourceTranscript, tail.LastAt}, warnings
	case claude.StateWorking:
		return Derived{protocol.StateWorking, ReasonTurnStarted, protocol.SourceTranscript, tail.LastAt}, warnings
	}
	return Derived{}, warnings
}

// waitingReasons maps each waitingFor value that names a person's decision to its reason.
var waitingReasons = map[string]string{
	claude.WaitingPermission: ReasonAwaitingPermission,
	claude.WaitingInput:      ReasonAwaitingInput,
}

// claudeWaiting decides a registry status of waiting. It is waiting_for_input only when waitingFor names a
// person's decision and the main conversation has not finished its turn. Claude Code 2.1.346 also writes waiting,
// with "permission prompt", while the main conversation sits at its prompt and background work (a background
// agent or task) runs; that session is working, as busy is in the same case. A waitingFor that is absent or
// unknown is working too, with the warning unknown_status, so a new value shows up.
func claudeWaiting(reg *claude.Registry, tail *claude.TailState) (Derived, []string) {
	reason, known := waitingReasons[reg.WaitingFor]
	if known && (tail == nil || tail.State() != claude.StateIdle) {
		return Derived{protocol.StateWaitingForInput, reason, protocol.SourceRegistry, statusTime(reg)}, nil
	}
	var warnings []string
	if !known {
		warnings = []string{WarnUnknownStatus}
	}
	return Derived{protocol.StateWorking, ReasonTurnStarted, protocol.SourceRegistry, statusTime(reg)}, warnings
}

// Codex derives the state of a Codex thread from its rollout by the rules of "Codex derivation". The owner
// being gone, and a dormant daemon thread, end the session before this is asked.
func Codex(tail *codex.TailState) Derived {
	if tail == nil {
		return Derived{}
	}
	state, reason := tail.State()
	at := tail.LastTaskAt
	if at.IsZero() {
		at = tail.LastAt
	}
	return Derived{State: state, Reason: reason, Source: protocol.SourceRollout, At: at}
}

// statusTime is when the registry says its status last changed.
func statusTime(reg *claude.Registry) time.Time {
	if reg.StatusUpdatedAt <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(reg.StatusUpdatedAt).UTC()
}
