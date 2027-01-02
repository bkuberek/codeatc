package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
)

// The payloads of the event catalog (data-model.md, "Event catalog"), one type per event type. Each
// is the typed form of an event's Data. Payloads that atcd uploads have a Validate method that the
// console runs on receipt: "an uploaded event with an unknown type, or with a missing required
// field, is rejected as invalid". The rule for "required" is the one stated on each Validate.

// JoinGrantCreated is the data of join_grant.created.
type JoinGrantCreated struct {
	MachineName string `json:"machine_name"`
	ExpiresAt   int64  `json:"expires_at"`
}

// MachineRegistered is the data of machine.registered.
type MachineRegistered struct {
	Name        string `json:"name"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	LabdVersion string `json:"labd_version"`
}

// MachineSessionOpened is the data of machine.session_opened.
type MachineSessionOpened struct {
	Epoch       int64  `json:"epoch"`
	Protocol    int    `json:"protocol"`
	LabdVersion string `json:"labd_version"`
}

// MachineReachability is the data of machine.reachable and machine.unreachable.
type MachineReachability struct {
	LastBeatAt int64 `json:"last_beat_at"`
}

// MachineAvailabilityChanged is the data of machine.availability_changed. Reasons holds the capacity
// reasons of the heartbeat report, and is empty when the machine is available.
type MachineAvailabilityChanged struct {
	Available bool     `json:"available"`
	Reasons   []string `json:"reasons"`
}

// Validate refuses an unknown reason and an available machine with reasons.
func (m MachineAvailabilityChanged) Validate() error {
	for _, reason := range m.Reasons {
		if !oneOf(reason, ReasonMemoryLow, ReasonMemoryPressure, ReasonDiskLow, ReasonTmuxMissing) {
			return errors.New("reasons names an unknown reason")
		}
	}
	if m.Available && len(m.Reasons) > 0 {
		return errors.New("an available machine gives no reasons")
	}
	return nil
}

// MachineWorkersAllowedChanged is the data of machine.workers_allowed_changed.
type MachineWorkersAllowedChanged struct {
	AllowWorkers bool `json:"allow_workers"`
}

// MachineWorkerCapChanged is the data of machine.worker_cap_changed: the machine's own cap of workers, nil when
// it went back to the default_worker_cap setting.
type MachineWorkerCapChanged struct {
	WorkerCap *int `json:"worker_cap"`
}

// SessionLaunchRequested is the data of session.launch_requested. Handle and the fields after ApprovalID are proposal
// 0002's: the session's handle, a schedule's launch, the generation a relaunch or resume starts and why, Resume
// here's observed lane, why a coordinator restart that meant to resume started fresh, and the launch options.
type SessionLaunchRequested struct {
	LaunchID          string         `json:"launch_id"`
	Handle            string         `json:"handle,omitempty"`
	Provider          string         `json:"provider"`
	ProjectID         string         `json:"project_id"`
	MachineID         string         `json:"machine_id"`
	Role              string         `json:"role"`
	Mode              string         `json:"mode"`
	Branch            string         `json:"branch,omitempty"`
	IssueRef          string         `json:"issue_ref,omitempty"`
	PromptBytes       int            `json:"prompt_bytes"`
	ApprovalID        string         `json:"approval_id,omitempty"`
	ScheduleID        string         `json:"schedule_id,omitempty"`
	Generation        int            `json:"generation,omitempty"`
	StartReason       string         `json:"start_reason,omitempty"`
	ResumedFromLaneID string         `json:"resumed_from_lane_id,omitempty"`
	ResumeSkipped     string         `json:"resume_skipped,omitempty"`
	ContextPct        *float64       `json:"context_pct,omitempty"`
	AddDirs           []string       `json:"add_dirs,omitempty"`
	CodexConfig       map[string]any `json:"codex_config,omitempty"`
	// Folder and Folders are the launch's folders by slug, the attached ones included (folders.md, "Launches").
	Folder  string   `json:"folder,omitempty"`
	Folders []string `json:"folders,omitempty"`
	// StreamID is the stream of the project the session works for (data-model.md, "Workstreams"), absent for none.
	StreamID string `json:"stream_id,omitempty"`
	// Override is true for the owner's launch over the machine's safeties, and Overridden names the safeties it
	// launched over (terminal.md, "Owner override").
	Override   bool          `json:"override,omitempty"`
	Overridden []LaunchBlock `json:"overridden,omitempty"`
	// Tier is the tier the launch resolved, TierReason the coordinator's reason, and TierOverride the fields the launch
	// set that differ from the tier's entry, named or default_tier (coordinators.md, "Tiers"). TierEffortDropped says
	// the tier's effort was dropped on a machine whose atcd cannot apply one.
	Tier              string   `json:"tier,omitempty"`
	TierReason        string   `json:"tier_reason,omitempty"`
	TierOverride      []string `json:"tier_override,omitempty"`
	TierEffortDropped bool     `json:"tier_effort_dropped,omitempty"`
	// Escalates is the lane of the failed attempt the launch escalates to a higher tier (coordinators.md, "Escalation").
	Escalates string `json:"escalates,omitempty"`
}

// LaunchStarted is the data of session.launch_started, uploaded by atcd when the tmux session exists.
type LaunchStarted struct {
	LaunchID         string `json:"launch_id"`
	PID              int    `json:"pid"`
	ProcessStartedAt int64  `json:"process_started_at"`
	TmuxSocket       string `json:"tmux_socket"`
	TmuxConsole      bool   `json:"tmux_console"`
	TmuxTarget       string `json:"tmux_target"`
	CWD              string `json:"cwd"`
	WorktreePath     string `json:"worktree_path,omitempty"`
	Branch           string `json:"branch,omitempty"`
	CLIVersion       string `json:"cli_version,omitempty"`
	// Warnings carries what a launch survived, such as a failed fetch that fell back to the local base.
	Warnings []string `json:"warnings,omitempty"`
}

// Validate requires the launch, the process and the pane it runs in.
func (l LaunchStarted) Validate() error {
	switch {
	case !ValidULID(l.LaunchID):
		return errors.New("launch_id is a ULID")
	case l.PID < 1 || l.ProcessStartedAt < 1:
		return errors.New("pid and process_started_at name the process")
	case l.TmuxSocket == "" || l.TmuxTarget == "" || l.CWD == "":
		return errors.New("tmux_socket, tmux_target and cwd are required")
	}
	return nil
}

// LaunchFailed is the data of session.launch_failed. Code is one of the Launch* constants.
type LaunchFailed struct {
	LaunchID   string `json:"launch_id"`
	Code       string `json:"code"`
	Detail     string `json:"detail,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	ScreenTail string `json:"screen_tail,omitempty"`
}

// MaxScreenTail is the most bytes of pane text a launch failure carries (terminal.md, "Failure cases").
const MaxScreenTail = 4096

// Validate requires the launch and a known code, and bounds the screen tail.
func (l LaunchFailed) Validate() error {
	switch {
	case !ValidULID(l.LaunchID):
		return errors.New("launch_id is a ULID")
	case !oneOf(l.Code, LaunchExpired, LaunchTmuxMissing, LaunchCLIMissing, LaunchNotLoggedIn, LaunchCheckoutMissing,
		LaunchWorktreeFailed, LaunchExitedAtStart, LaunchSpawnFailed, LaunchLaneBusy, LaunchAddDirMissing,
		LaunchAddDirRefused, LaunchConversationInUse):
		return errors.New("code is not a launch failure code")
	case len(l.ScreenTail) > MaxScreenTail:
		return errors.New("screen_tail is longer than 4096 bytes")
	}
	return nil
}

// SessionDiscovered is the data of the derived event session.discovered.
type SessionDiscovered struct {
	Handle            string     `json:"handle,omitempty"`
	Provider          string     `json:"provider"`
	PID               int        `json:"pid"`
	ProcessStartedAt  int64      `json:"process_started_at"`
	ClientPID         int        `json:"client_pid,omitempty"`
	CWD               string     `json:"cwd,omitempty"`
	TerminalKind      string     `json:"terminal_kind,omitempty"`
	TTY               string     `json:"tty,omitempty"`
	TmuxSocket        string     `json:"tmux_socket,omitempty"`
	TmuxConsole       bool       `json:"tmux_console,omitempty"`
	TmuxTarget        string     `json:"tmux_target,omitempty"`
	ProviderSessionID string     `json:"provider_session_id,omitempty"`
	Title             string     `json:"title,omitempty"`
	Model             string     `json:"model,omitempty"`
	Effort            string     `json:"effort,omitempty"`
	Branch            string     `json:"branch,omitempty"`
	CLIVersion        string     `json:"cli_version,omitempty"`
	Entrypoint        string     `json:"entrypoint,omitempty"`
	Messaging         *Messaging `json:"messaging,omitempty"`
	Warnings          []string   `json:"warnings,omitempty"`
}

// ProviderSessionBound is the data of session.provider_session_bound.
type ProviderSessionBound struct {
	Generation        int    `json:"generation"`
	ProviderSessionID string `json:"provider_session_id"`
	Method            string `json:"method"`
}

// Validate requires the generation, the ID and a known method.
func (p ProviderSessionBound) Validate() error {
	switch {
	case p.Generation < 1:
		return errors.New("generation is at least 1")
	case p.ProviderSessionID == "" || len(p.ProviderSessionID) > 256:
		return errors.New("provider_session_id is required")
	case !oneOf(p.Method, BindFlag, BindRegistry, BindWriterLock, BindRolloutMatch):
		return errors.New("method is flag, registry, writer_lock or rollout_match")
	}
	return nil
}

// SessionUnbound is the data of session.unbound.
type SessionUnbound struct {
	Reason     string   `json:"reason"`
	Candidates []string `json:"candidates,omitempty"`
}

// Validate requires a known reason.
func (u SessionUnbound) Validate() error {
	if !oneOf(u.Reason, UnboundNoRollout, UnboundAmbiguous) {
		return errors.New("reason is no_rollout or ambiguous")
	}
	return nil
}

// GenerationStarted is the data of the derived event session.generation_started.
type GenerationStarted struct {
	Generation        int    `json:"generation"`
	StartReason       string `json:"start_reason"`
	ProviderSessionID string `json:"provider_session_id,omitempty"`
	PreviousSessionID string `json:"previous_session_id,omitempty"`
}

// StateChanged is the data of the derived event session.state_changed.
type StateChanged struct {
	From        string `json:"from"`
	To          string `json:"to"`
	Reason      string `json:"reason,omitempty"`
	StateSource string `json:"state_source,omitempty"`
}

// SessionActivity is the data of the derived event session.activity.
type SessionActivity struct {
	LastActivityAt int64    `json:"last_activity_at"`
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	Subagents      int      `json:"subagents,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
}

// StopRequested is the data of session.stop_requested.
type StopRequested struct {
	Mode              string `json:"mode"`
	ObservedConfirmed bool   `json:"observed_confirmed"`
}

// SessionStopped is the data of session.stopped, uploaded by atcd when a stop ran.
type SessionStopped struct {
	Mode      string `json:"mode"`
	EndReason string `json:"end_reason"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Signal    string `json:"signal,omitempty"`
}

// Validate requires a known mode and an end reason a stop can give.
func (s SessionStopped) Validate() error {
	switch {
	case !oneOf(s.Mode, StopGraceful, StopKill):
		return errors.New("mode is graceful or kill")
	case !oneOf(s.EndReason, EndExited, EndStopped, EndKilled):
		return errors.New("end_reason is exited, stopped or killed")
	}
	return nil
}

// SessionUpdated is the data of the row report session.updated: one row, applied and not stored.
type SessionUpdated = SessionRow

// SessionEnded is the data of the row report session.ended: the final row with how the session ended.
type SessionEnded struct {
	SessionRow
	SessionEndInfo
}

// Validate checks the row and the end information.
func (s SessionEnded) Validate() error {
	if err := s.SessionRow.Validate(); err != nil {
		return err
	}
	return s.SessionEndInfo.Validate()
}

// WorktreeRemoved is the data of session.worktree_removed.
type WorktreeRemoved struct {
	Path          string `json:"path"`
	BranchDeleted bool   `json:"branch_deleted"`
}

// Validate requires an absolute path.
func (w WorktreeRemoved) Validate() error {
	if len(w.Path) == 0 || w.Path[0] != '/' {
		return errors.New("path is absolute")
	}
	return nil
}

// WorktreeKept is the data of session.worktree_kept.
type WorktreeKept struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// Validate requires an absolute path and a known reason.
func (w WorktreeKept) Validate() error {
	switch {
	case len(w.Path) == 0 || w.Path[0] != '/':
		return errors.New("path is absolute")
	case !oneOf(w.Reason, KeptRetained, KeptUncommitted, KeptUnpushed, KeptInUse, KeptRemoveFailed):
		return errors.New("reason is retained, uncommitted, unpushed, in_use or remove_failed")
	}
	return nil
}

// The causes of session.process_exited (terminal.md, "Exit reports").
const (
	ExitCausePaneDead = "pane_dead"
	ExitCauseTmuxGone = "tmux_gone"
)

// The outcomes of a worktree cleanup in session.process_exited.
const (
	WorktreeOutcomeRemoved = "removed"
	WorktreeOutcomeKept    = "kept"
)

// ProcessExited is the data of session.process_exited: what atcd saw when a managed lane's process ended without a
// stop, after it cleaned the lane's worktree. LaunchID and Generation name the launch whose process ended; the
// generation is the launch's, which a /clear does not change, so the console matches the report to its lane by the
// launch ID.
type ProcessExited struct {
	LaunchID   string           `json:"launch_id"`
	Generation int              `json:"generation"`
	Cause      string           `json:"cause"`
	ExitCode   *int             `json:"exit_code,omitempty"`
	Signal     string           `json:"signal,omitempty"`
	ScreenTail string           `json:"screen_tail,omitempty"`
	Worktree   *WorktreeOutcome `json:"worktree,omitempty"`
}

// WorktreeOutcome is what a cleanup did with a lane's worktree: removed it, or kept it for a reason.
type WorktreeOutcome struct {
	Path    string `json:"path"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// Validate requires a generation and a known cause, at most one of an exit code and a signal, a bounded screen
// tail, and a well-formed worktree outcome.
func (p ProcessExited) Validate() error {
	switch {
	case !ValidULID(p.LaunchID):
		return errors.New("launch_id is a ULID")
	case p.Generation < 1:
		return errors.New("generation is at least 1")
	case !oneOf(p.Cause, ExitCausePaneDead, ExitCauseTmuxGone):
		return errors.New("cause is pane_dead or tmux_gone")
	case p.ExitCode != nil && p.Signal != "":
		return errors.New("exit_code and signal exclude each other")
	case len(p.ScreenTail) > MaxScreenTail:
		return fmt.Errorf("screen_tail is at most %d bytes", MaxScreenTail)
	case len(p.Signal) > 32:
		return errors.New("signal is at most 32 bytes")
	}
	if w := p.Worktree; w != nil {
		switch {
		case len(w.Path) == 0 || w.Path[0] != '/':
			return errors.New("worktree.path is absolute")
		case w.Outcome == WorktreeOutcomeRemoved && w.Reason != "":
			return errors.New("a removed worktree has no reason")
		case w.Outcome == WorktreeOutcomeKept && !oneOf(w.Reason, KeptRetained, KeptUncommitted, KeptUnpushed, KeptInUse, KeptRemoveFailed):
			return errors.New("worktree.reason is retained, uncommitted, unpushed, in_use or remove_failed")
		case !oneOf(w.Outcome, WorktreeOutcomeRemoved, WorktreeOutcomeKept):
			return errors.New("worktree.outcome is removed or kept")
		}
	}
	return nil
}

// MessageChanged is the data of message.changed: the whole message row except Body and Reply, so
// that message retention, not event retention, decides how long text lives.
type MessageChanged struct {
	ID           string     `json:"id"`
	Envelope     int        `json:"envelope"`
	Address      string     `json:"address"`
	BroadcastID  string     `json:"broadcast_id,omitempty"`
	ToLaneID     NullString `json:"to_lane_id"`
	ToGeneration int        `json:"to_generation,omitempty"`
	ThreadID     string     `json:"thread_id"`
	FromKind     string     `json:"from_kind"`
	FromID       string     `json:"from_id"`
	SenderSeq    int64      `json:"sender_seq"`
	ReplyTo      string     `json:"reply_to,omitempty"`
	Kind         string     `json:"kind"`
	CreatedAt    int64      `json:"created_at"`
	StaleAt      int64      `json:"stale_at"`
	ExpiresAt    int64      `json:"expires_at"`
	ReplyBy      int64      `json:"reply_by,omitempty"`
	Traceparent  string     `json:"traceparent,omitempty"`
	State        string     `json:"state"`
	Reason       string     `json:"reason,omitempty"`
	DeliveredVia string     `json:"delivered_via,omitempty"`
	UpdatedAt    int64      `json:"updated_at"`
}

// MessageReport is the data of message.report, uploaded by atcd when a message it holds moves. MessageID
// names the subject; the catalog does not list it, but the envelope has no other place for it.
type MessageReport struct {
	MessageID    string `json:"message_id"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	Reply        string `json:"reply,omitempty"`
	DeliveredVia string `json:"delivered_via,omitempty"`
}

// MessageWaiting is the data of message.waiting, uploaded by atcd once for a message it cannot type yet for a reason
// the sender and the owner should know (messaging.md, "Delivery by provider"). It holds no text of the message.
type MessageWaiting struct {
	MessageID string `json:"message_id"`
	Reason    string `json:"reason"`
	// NewDraft marks the first message to wait for this unsent input: no other message to the session was already
	// waiting for it. The owner is told once per such input; each sender is told of its own message.
	NewDraft bool `json:"new_draft,omitempty"`
}

// WaitingInputNotEmpty is why a message waits when the tmux route finds unsent text in the session's input: typing
// the message after it and pressing Enter would submit both.
const WaitingInputNotEmpty = "input_not_empty"

// MessageClosed is the data of message.marked_answered and message.dismissed: the owner closed a message of the
// inbox without a reply, because it was answered elsewhere or needs no answer. The message moved to replied, which
// its message.changed says.
type MessageClosed struct {
	ThreadID string `json:"thread_id"`
	// FromID is the session that sent the message.
	FromID string `json:"from_id"`
}

// MaxMessageBody is the largest message body, and the console's limit for a reply atcd reports.
const MaxMessageBody = 8192

// Validate requires the message and a state atcd can report.
func (m MessageReport) Validate() error {
	switch {
	case !ValidULID(m.MessageID):
		return errors.New("message_id is a ULID")
	case !oneOf(m.State, MessageAtWorker, MessageHandedOff, MessageAdmitted, MessageReplied, MessageRefused, MessageExpired):
		return errors.New("state is not one atcd reports")
	case m.Reason != "" && !oneOf(m.Reason, ReasonTimedOut, ReasonGenerationEnded, ReasonUndeliverable, ReasonChannelUnavailable, ReasonAttachmentUnavailable):
		return errors.New("reason is not one the console knows")
	case m.DeliveredVia != "" && !oneOf(m.DeliveredVia, ViaCodexQueue, ViaClaudeSocket, ViaClaudeHook, ViaTmuxKeys):
		return errors.New("delivered_via is not one the console knows")
	case len(m.Reply) > MaxMessageBody:
		return errors.New("reply is longer than 8192 bytes")
	}
	return nil
}

// SessionRoleChanged is the data of session.role_changed: the owner adopted a session as a project's coordinator,
// or the console let an adopted coordinator go.
type SessionRoleChanged struct {
	From      string `json:"from"`
	To        string `json:"to"`
	ProjectID string `json:"project_id,omitempty"`
	// StreamID is the stream a session adopted as a stream's coordinator takes (slice W3b of proposal 0012).
	StreamID string `json:"stream_id,omitempty"`
}

// CommandSent is the data of session.command_sent: a coordinator typed a slash command at its worker's prompt
// (atc_command). It names the command, never the instructions, which it counts only by their size.
type CommandSent struct {
	Command           string `json:"command"`
	Generation        int    `json:"generation"`
	InstructionsBytes int    `json:"instructions_bytes"`
}

// CompactionQueued is the data of session.compaction_queued: the console queued /compact for a coordinator between
// tasks (coordinators.md, "Compaction"). It counts the instructions, never their text.
type CompactionQueued struct {
	Command           string `json:"command"`
	Generation        int    `json:"generation"`
	InstructionsBytes int    `json:"instructions_bytes"`
	ContextUsedTokens int64  `json:"context_used_tokens"`
	ThresholdTokens   int64  `json:"threshold_tokens"`
	TriggerLaneID     string `json:"trigger_lane_id"`
	TriggerReason     string `json:"trigger_reason"`
}

// WorkChanged is the data of session.work_changed: a session's atc_progress changed what it says about its work
// (work.md, "atc_progress"). It counts the note, never its text, and carries the steps when the session has any.
type WorkChanged struct {
	Item      string `json:"item"`
	State     string `json:"state"`
	NoteBytes int    `json:"note_bytes"`
	Done      *int   `json:"done,omitempty"`
	Total     *int   `json:"total,omitempty"`
}

// CommandQueued is the data of session.command_queued: a coordinator queued a slash command for its worker's
// prompt (atc_command with when_idle). It counts the instructions, never their text.
type CommandQueued struct {
	CommandID         string `json:"command_id"`
	Command           string `json:"command"`
	Generation        int    `json:"generation"`
	InstructionsBytes int    `json:"instructions_bytes"`
	ExpiresAt         int64  `json:"expires_at"`
	ReplacedCommandID string `json:"replaced_command_id,omitempty"`
}

// CommandReplaced is the data of session.command_replaced: a newer command took a pending one's place.
type CommandReplaced struct {
	CommandID  string `json:"command_id"`
	Command    string `json:"command"`
	ReplacedBy string `json:"replaced_by"`
}

// CommandTyped is the data of session.command_typed: atcd typed a pending command at its worker's prompt.
type CommandTyped struct {
	CommandID  string `json:"command_id"`
	Command    string `json:"command"`
	Generation int    `json:"generation"`
}

// CommandFailed reports an unconfirmed submission, without command instructions.
type CommandFailed struct{ CommandTyped }

// Validate requires the command's ID and a command of the list.
func (c CommandTyped) Validate() error {
	switch {
	case !ValidULID(c.CommandID):
		return errors.New("command_id is the pending command's ULID")
	case !oneOf(c.Command, CommandCompact, CommandClear, CommandNew):
		return errors.New("command is /compact, /clear or /new")
	case c.Generation < 1:
		return errors.New("generation is the lane's")
	}
	return nil
}

// Why a pending command waits while its worker's machine could type it (session.command_waiting). The screen's
// reasons are tmux's CommandPromptCode values.
const (
	CommandWaitingNotAtPrompt   = "not_at_prompt"
	CommandWaitingTurnRunning   = "turn_running"
	CommandWaitingInputNotEmpty = "input_not_empty"
	CommandWaitingHistorySearch = "history_search"
	CommandWaitingUnrecognized  = "prompt_unrecognized"
	CommandWaitingNoPane        = "no_pane"
)

// CommandWaiting is the data of session.command_waiting: atcd says why a pending command it holds is not typed yet,
// each time the reason changes (coordinators.md, "Commands when idle"). State is the worker's discovered state with
// not_at_prompt, empty otherwise. It holds no text of the command.
type CommandWaiting struct {
	CommandID string `json:"command_id"`
	Reason    string `json:"reason"`
	State     string `json:"state,omitempty"`
}

// Validate requires the command's ID and a reason of the list.
func (c CommandWaiting) Validate() error {
	switch {
	case !ValidULID(c.CommandID):
		return errors.New("command_id is the pending command's ULID")
	case !oneOf(c.Reason, CommandWaitingNotAtPrompt, CommandWaitingTurnRunning, CommandWaitingInputNotEmpty,
		CommandWaitingHistorySearch, CommandWaitingUnrecognized, CommandWaitingNoPane):
		return errors.New("reason is not one atcd reports")
	case c.Reason == CommandWaitingNotAtPrompt && c.State == "":
		return errors.New("state names the worker's state")
	case c.State != "" && c.Reason != CommandWaitingNotAtPrompt:
		return errors.New("state comes only with not_at_prompt")
	case c.State != "" && !oneOf(c.State, StateStarting, StateWorking, StateWaitingForInput, StateIdle):
		return errors.New("state is not a live session state")
	}
	return nil
}

// Why a pending command expired (session.command_expired).
const (
	CommandExpiredTimeout           = "timeout"
	CommandExpiredLaneEnded         = "lane_ended"
	CommandExpiredGenerationChanged = "generation_changed"
	CommandExpiredRoleChanged       = "role_changed"
)

// CommandExpired is the data of session.command_expired: a pending command was dropped untyped.
type CommandExpired struct {
	CommandID string `json:"command_id"`
	Command   string `json:"command"`
	Reason    string `json:"reason"`
}

// AnswerSent is the data of session.answer_sent: a coordinator answered a question or dialog of its worker
// (atc_answer). It names the key and counts the text, never the text itself, which may be a secret the coordinator
// was asked for.
type AnswerSent struct {
	Generation int    `json:"generation"`
	Key        string `json:"key,omitempty"`
	TextBytes  int    `json:"text_bytes"`
	Enter      bool   `json:"enter"`
}

// ProjectChanges is the data of project.created and project.updated: the changed columns with their new values.
type ProjectChanges map[string]any

// FolderChanges is the data of folder.created, folder.updated and folder.deleted: folder_id, slug and the fields
// folders.md, "Events" names.
type FolderChanges map[string]any

// RoleChanges is the data of role.created, role.updated and role.deleted: role_id, slug and the fields that changed
// (roles.md, "Events").
type RoleChanges map[string]any

// ProjectAutonomyChanged is the data of project.autonomy_changed.
type ProjectAutonomyChanged struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ProjectWorkersStopped is the data of project.workers_stopped.
type ProjectWorkersStopped struct {
	LaneIDs []string `json:"lane_ids"`
}

// ApprovalRequested is the data of approval.requested. Kind is launch or relaunch; a relaunch also names the lane,
// the generation that ended and whether it resumes.
type ApprovalRequested struct {
	Kind       string `json:"kind,omitempty"`
	LaunchID   string `json:"launch_id"`
	ProjectID  string `json:"project_id"`
	Provider   string `json:"provider"`
	MachineID  string `json:"machine_id"`
	IssueRef   string `json:"issue_ref,omitempty"`
	LaneID     string `json:"lane_id,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Resume     bool   `json:"resume,omitempty"`
}

// ApprovalDecided is the data of approval.decided.
type ApprovalDecided struct {
	State           string `json:"state"`
	Note            string `json:"note,omitempty"`
	ResultingLaneID string `json:"resulting_lane_id,omitempty"`
}

// ApprovalClosed is the data of approval.expired and approval.canceled.
type ApprovalClosed struct {
	Reason string `json:"reason"`
}

// HandsOffChanged is the data of console.hands_off_changed.
type HandsOffChanged struct {
	On bool `json:"on"`
}

// SettingsChanged is the data of console.settings_changed: each runtime setting that changed with its new value,
// null for a reset.
type SettingsChanged struct {
	Changed map[string]any `json:"changed"`
}

// NoData is the data of events that carry none: join_grant.revoked, machine.revoked, project.paused and
// project.resumed.
type NoData struct{}

// UnmarshalJSON also reads events recorded before migration 0011.
func (e *SessionLaunchRequested) UnmarshalJSON(data []byte) error {
	type current SessionLaunchRequested
	var value struct {
		*current
		OldIssue string `json:"beads_issue"`
	}
	value.current = (*current)(e)
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if e.IssueRef == "" {
		e.IssueRef = value.OldIssue
	}
	return nil
}

// UnmarshalJSON also reads events recorded before migration 0011.
func (e *ApprovalRequested) UnmarshalJSON(data []byte) error {
	type current ApprovalRequested
	var value struct {
		*current
		OldIssue string `json:"beads_issue"`
	}
	value.current = (*current)(e)
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if e.IssueRef == "" {
		e.IssueRef = value.OldIssue
	}
	return nil
}

// MachineWorktreeRootChanged records an owner override; nil restores inheritance.
type MachineWorktreeRootChanged struct {
	WorktreeRoot *string `json:"worktree_root"`
}

// The dialogs a launch can stop at before its first prompt (terminal.md, "First-run dialogs"), and why atcd left one
// for the owner or the coordinator to answer.
const (
	DialogTrust  = "trust"
	DialogTheme  = "theme"
	DialogLogin  = "login"
	DialogAPIKey = "api_key"
	// DialogAutoMode is Claude Code's "Make auto mode your default permission mode?", which atcd declines with Escape,
	// keeping the launch's own mode, when the console's answer_first_run_dialogs setting is on.
	DialogAutoMode = "auto_mode"
	// DialogBypass is Claude Code's Bypass Permissions mode warning, which atcd accepts for a launch the console
	// runs in bypassPermissions, and declines for any other, when answer_first_run_dialogs is on.
	DialogBypass = "bypass"
	// DialogUnknown is a dialog atcd does not read: Claude Code's prompt never showed by the end of the watch.
	DialogUnknown = "unknown"

	// DialogTrustOff: the project's "Trust the project's own worktrees automatically" is off, or the console that
	// sent the launch does not know it.
	DialogTrustOff = "trust_off"
	// DialogOutsideProject: the dialog names a directory other than the launch's own worktree or checkout.
	DialogOutsideProject = "outside_project"
	// DialogUnanswered: atcd answered the dialog (trust, auto mode, bypass) and it stayed.
	DialogUnanswered = "unanswered"
	// DialogAnswersOff: the console's "atcd answers Claude's first-run dialogs to match the console's permission mode"
	// is off, or the console that sent the launch does not know it.
	DialogAnswersOff = "answers_off"
	// DialogModeChanged: atcd declined the auto mode offer, and the prompt then showed auto mode, not the mode the console
	// gave the launch.
	DialogModeChanged = "mode_changed"
	// DialogNotAnswered: atcd never answers this dialog (theme, login, API key).
	DialogNotAnswered = "not_answered"
	// DialogNotRecognized: atcd does not know the dialog, and never answers it.
	DialogNotRecognized = "not_recognized"
)

// DialogWaiting (session.dialog_waiting) says a launch stopped at a dialog before its first prompt that atcd did not
// answer, once per launch: the console tells the owner and the coordinator that launched it.
type DialogWaiting struct {
	LaunchID   string `json:"launch_id"`
	Generation int    `json:"generation"`
	Dialog     string `json:"dialog"`
	Cause      string `json:"cause"`
}

// Validate requires the launch, its generation, and a known dialog and cause.
func (p DialogWaiting) Validate() error {
	switch {
	case !ValidULID(p.LaunchID):
		return errors.New("launch_id is a ULID")
	case p.Generation < 1:
		return errors.New("generation is at least 1")
	case !oneOf(p.Dialog, DialogTrust, DialogTheme, DialogLogin, DialogAPIKey, DialogAutoMode, DialogBypass, DialogUnknown):
		return errors.New("dialog is trust, theme, login, api_key, auto_mode, bypass or unknown")
	case !oneOf(p.Cause, dialogCauses(p.Dialog)...):
		return fmt.Errorf("%s is not a cause of the %s dialog", p.Cause, p.Dialog)
	}
	return nil
}

// dialogCauses are the causes a dialog can be left for: the trust dialog's three, an
// unknown dialog not_recognized, and every other one not_answered. The auto mode and bypass dialogs take
// answers_off and unanswered, and the auto mode offer also mode_changed.
func dialogCauses(dialog string) []string {
	switch dialog {
	case DialogTrust:
		return []string{DialogTrustOff, DialogOutsideProject, DialogUnanswered}
	case DialogAutoMode:
		return []string{DialogAnswersOff, DialogUnanswered, DialogModeChanged}
	case DialogBypass:
		return []string{DialogAnswersOff, DialogUnanswered}
	case DialogUnknown:
		return []string{DialogNotRecognized}
	}
	return []string{DialogNotAnswered}
}
