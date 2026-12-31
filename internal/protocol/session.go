package protocol

import (
	"errors"
	"fmt"
)

// Messaging says how a session can receive messages. For Claude it comes from the registry file; for
// Codex the thread ID is enough for `codex queue`, so only QueueCapable is set.
type Messaging struct {
	SocketPath   string   `json:"socket_path,omitempty"`
	PeerProtocol int      `json:"peer_protocol,omitempty"`
	PeerFeatures []string `json:"peer_features,omitempty"`
	QueueCapable bool     `json:"queue_capable,omitempty"`
	// Inbound is the registry's crossSessionInbound setting of a Claude session when the registry names one:
	// allow, hold or refuse. A session that holds or refuses does not take messages from the socket, so atcd falls
	// back to the next route (messaging.md, "Claude Code").
	Inbound string `json:"cross_session_inbound,omitempty"`
}

// SessionRow is one session in the session discovery field list (session-discovery.md, "Report to the
// console"). It is the data of the row reports session.updated and session.ended, and each element of
// a heartbeat snapshot. LaneID is null for an observed row that has no assignment yet; the console
// assigns one and returns it in the next heartbeat or upload reply.
type SessionRow struct {
	// Identity.
	LaneID            NullString `json:"lane_id"`
	Generation        int        `json:"generation"`
	Provider          string     `json:"provider"`
	Kind              string     `json:"kind"`
	LaunchID          string     `json:"launch_id,omitempty"`
	PID               int        `json:"pid"`
	ProcessStartedAt  int64      `json:"process_started_at"`
	ClientPID         int        `json:"client_pid,omitempty"`
	ProviderSessionID string     `json:"provider_session_id,omitempty"`
	// ReplacesProcess attests a verified managed owner handoff, never a nested session.
	ReplacesProcess *ProcessKey `json:"replaces_process,omitempty"`
	ParentLaneID    string      `json:"parent_lane_id,omitempty"`
	// ProjectID is the project registry ID that the working directory resolves to, when it does.
	ProjectID string `json:"project_id,omitempty"`

	// Place.
	CWD          string `json:"cwd,omitempty"`
	Branch       string `json:"branch,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	TmuxSocket   string `json:"tmux_socket,omitempty"`
	TmuxConsole  bool   `json:"tmux_console,omitempty"`
	TmuxTarget   string `json:"tmux_target,omitempty"`
	TerminalKind string `json:"terminal_kind,omitempty"`
	TTY          string `json:"tty,omitempty"`

	// Description.
	Title      string `json:"title,omitempty"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
	CLIVersion string `json:"cli_version,omitempty"`
	Entrypoint string `json:"entrypoint,omitempty"`

	// Progress.
	State          string `json:"state"`
	StateReason    string `json:"state_reason,omitempty"`
	StateSource    string `json:"state_source,omitempty"`
	StateAt        int64  `json:"state_at"`
	StartedAt      int64  `json:"started_at,omitempty"`
	LastActivityAt int64  `json:"last_activity_at,omitempty"`
	Subagents      int    `json:"subagents,omitempty"`
	// SubagentList is the session's subagents (session-discovery.md, "Subagents").
	SubagentList []Subagent `json:"subagent_list,omitempty"`

	// Health and messaging.
	Warnings  []string   `json:"warnings,omitempty"`
	Messaging *Messaging `json:"messaging,omitempty"`
}

// Validate checks the row as the console checks one it receives. atcd never reports pending, which
// belongs to the console before a launch starts.
func (r SessionRow) Validate() error {
	switch {
	case r.LaneID != "" && !ValidULID(string(r.LaneID)):
		return errors.New("lane_id is null or a ULID")
	case r.Generation < 1:
		return errors.New("generation is at least 1")
	case !ValidProvider(r.Provider):
		return errors.New("provider is claude or codex")
	case !oneOf(r.Kind, KindManaged, KindObserved):
		return errors.New("kind is managed or observed")
	case r.Kind == KindManaged && r.LaneID == "":
		return errors.New("a managed session carries its lane_id")
	case r.PID < 1:
		return errors.New("pid is a process ID")
	case r.ProcessStartedAt < 1:
		return errors.New("process_started_at is epoch milliseconds")
	case !oneOf(r.State, StateStarting, StateWorking, StateWaitingForInput, StateIdle, StateEnded):
		return errors.New("state is starting, working, waiting_for_input, idle or ended")
	case r.StateAt < 1:
		return errors.New("state_at is epoch milliseconds")
	case r.StateSource != "" && !oneOf(r.StateSource, SourceRegistry, SourceTranscript, SourceRollout, SourceProcess):
		return errors.New("state_source is registry, transcript, rollout or process")
	case r.TerminalKind != "" && !oneOf(r.TerminalKind, TerminalTmux, TerminalSSH, TerminalIDE, TerminalTerminal, TerminalUnknown):
		return errors.New("terminal_kind is tmux, ssh, ide, terminal or unknown")
	case r.TmuxConsole && r.TmuxTarget == "":
		return errors.New("tmux_console needs a tmux_target")
	case r.Subagents < 0:
		return errors.New("subagents is not negative")
	case r.ParentLaneID != "" && (!ValidULID(r.ParentLaneID) || r.ParentLaneID == string(r.LaneID) || r.Kind != KindObserved):
		return errors.New("parent_lane_id is a different ULID of an observed session")
	case r.ProjectID != "" && !ValidULID(r.ProjectID):
		return errors.New("project_id is a ULID")
	}
	if previous := r.ReplacesProcess; previous != nil {
		if previous.PID < 1 || previous.ProcessStartedAt < 1 || *previous == r.ProcessKey() ||
			r.Kind != KindManaged || !ValidULID(r.LaunchID) || !r.TmuxConsole || r.State == StateEnded {
			return errors.New("replaces_process needs a distinct valid process key and a live managed console launch")
		}
	}
	for _, w := range r.Warnings {
		if !ValidWarning(w) {
			return errors.New("warnings holds a malformed code")
		}
	}
	return validSubagents(r.SubagentList)
}

// ProcessKey is the identity of an observed session: (pid, process start time). The machine is the
// caller's. The start time guards against PID reuse.
type ProcessKey struct {
	PID              int   `json:"pid"`
	ProcessStartedAt int64 `json:"process_started_at"`
}

// ProcessKey returns the row's process key.
func (r SessionRow) ProcessKey() ProcessKey {
	return ProcessKey{PID: r.PID, ProcessStartedAt: r.ProcessStartedAt}
}

// String renders the key for logs.
func (k ProcessKey) String() string { return fmt.Sprintf("%d@%d", k.PID, k.ProcessStartedAt) }

// SessionEndInfo is how a session ended, in the data of the stored session.ended event and appended
// to the row in the uploaded one.
type SessionEndInfo struct {
	EndReason string `json:"end_reason,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Signal    string `json:"signal,omitempty"`
}

// Validate checks the end reason.
func (e SessionEndInfo) Validate() error {
	if e.EndReason != "" && !oneOf(e.EndReason, EndExited, EndDormant, EndStopped, EndKilled, EndLaunchFailed,
		EndLaunchExpired, EndProcessGone, EndMachineRevoked) {
		return errors.New("end_reason is not one the console knows")
	}
	return nil
}
