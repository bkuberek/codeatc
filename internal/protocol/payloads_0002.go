package protocol

import "errors"

// The payloads of the events proposal 0002 adds (data-model.md, "Event catalog"): a handle's change, owner requests,
// machine terminals and schedules. Release A2 writes the first three; A3 writes the schedules'.

// SessionHandleChanged is the data of session.handle_changed: the owner renamed a session's handle.
type SessionHandleChanged struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// RequestAttachmentRef is a file of a request as its events record it: never a file name or a path.
type RequestAttachmentRef struct {
	ID        string `json:"id"`
	MediaType string `json:"media_type"`
	SizeBytes int64  `json:"size_bytes"`
}

// RequestCreated is the data of request.created. It records sizes, never the question, the detail or an option.
type RequestCreated struct {
	Kind              string `json:"kind"`
	AskerLaneID       string `json:"asker_lane_id"`
	ProjectID         string `json:"project_id,omitempty"`
	To                string `json:"to"`
	CoordinatorLaneID string `json:"coordinator_lane_id,omitempty"`
	OptionCount       int    `json:"option_count"`
	QuestionBytes     int    `json:"question_bytes"`
	DetailBytes       int    `json:"detail_bytes"`
	// ItemBytes is the size of the tracker item the request names (work.md, "Owner requests on an item"), never the item.
	ItemBytes   int                    `json:"item_bytes,omitempty"`
	Attachments []RequestAttachmentRef `json:"attachments,omitempty"`
	ExpiresAt   int64                  `json:"expires_at"`
	Redacted    bool                   `json:"redacted"`
}

// RequestEscalated is the data of request.escalated.
type RequestEscalated struct {
	Reason    string `json:"reason"`
	NoteBytes int    `json:"note_bytes"`
}

// RequestAnswered is the data of request.answered.
type RequestAnswered struct {
	OptionIndex  int    `json:"option_index"`
	CommentBytes int    `json:"comment_bytes"`
	FromState    string `json:"from_state"`
	// Source is where the owner answered: absent for any other answer, "notification" for a button of a
	// Web Push alert.
	Source string `json:"source,omitempty"`
}

// RequestExpired is the data of request.expired.
type RequestExpired struct {
	FromState string `json:"from_state"`
}

// RequestCanceled is the data of request.canceled.
type RequestCanceled struct {
	Reason    string `json:"reason"`
	FromState string `json:"from_state"`
}

// Codes of terminal.open_failed (terminal.md, "Machine terminals").
const (
	TerminalOpenExpired  = "open_expired"
	TerminalTmuxMissing  = "tmux_missing"
	TerminalCWDMissing   = "cwd_missing"
	TerminalShellMissing = "shell_missing"
	TerminalSpawnFailed  = "spawn_failed"
)

// Why a terminal closed (data-model.md, terminals.close_reason, as terminal.closed reports it).
const (
	TerminalClosedByOwner  = "closed"
	TerminalExited         = "exited"
	TerminalIdle           = "idle"
	TerminalProcessGone    = "process_gone"
	TerminalMachineRevoked = "machine_revoked"
)

// TerminalEvent is implemented by the payloads of the terminal events, whose subject is the terminal they name.
type TerminalEvent interface {
	TerminalRef() string
}

// TerminalOpenRequested is the data of terminal.open_requested.
type TerminalOpenRequested struct {
	TerminalID string `json:"terminal_id"`
	MachineID  string `json:"machine_id"`
	CWD        string `json:"cwd,omitempty"`
}

// TerminalOpened is the data of terminal.opened, uploaded by atcd when the terminal's shell runs.
type TerminalOpened struct {
	TerminalID       string `json:"terminal_id"`
	PID              int    `json:"pid"`
	ProcessStartedAt int64  `json:"process_started_at"`
	TmuxTarget       string `json:"tmux_target"`
	Shell            string `json:"shell"`
	CWD              string `json:"cwd"`
}

// TerminalRef is the terminal the event is about.
func (t TerminalOpened) TerminalRef() string { return t.TerminalID }

// Validate requires the terminal, its process and its pane.
func (t TerminalOpened) Validate() error {
	switch {
	case !ValidULID(t.TerminalID):
		return errors.New("terminal_id is a ULID")
	case t.PID < 1 || t.ProcessStartedAt < 1:
		return errors.New("pid and process_started_at name the shell's process")
	case t.TmuxTarget == "" || t.Shell == "" || t.CWD == "":
		return errors.New("tmux_target, shell and cwd are required")
	}
	return nil
}

// TerminalOpenFailed is the data of terminal.open_failed.
type TerminalOpenFailed struct {
	TerminalID string `json:"terminal_id"`
	Code       string `json:"code"`
	Detail     string `json:"detail,omitempty"`
}

// TerminalRef is the terminal the event is about.
func (t TerminalOpenFailed) TerminalRef() string { return t.TerminalID }

// Validate requires the terminal and a known code.
func (t TerminalOpenFailed) Validate() error {
	switch {
	case !ValidULID(t.TerminalID):
		return errors.New("terminal_id is a ULID")
	case !oneOf(t.Code, TerminalOpenExpired, TerminalTmuxMissing, TerminalCWDMissing, TerminalShellMissing, TerminalSpawnFailed):
		return errors.New("code is not a terminal open failure code")
	}
	return nil
}

// TerminalCloseRequested is the data of terminal.close_requested.
type TerminalCloseRequested struct {
	TerminalID string `json:"terminal_id"`
}

// TerminalClosed is the data of terminal.closed.
type TerminalClosed struct {
	TerminalID string `json:"terminal_id"`
	Reason     string `json:"reason"`
}

// TerminalRef is the terminal the event is about.
func (t TerminalClosed) TerminalRef() string { return t.TerminalID }

// Validate requires the terminal and a known reason.
func (t TerminalClosed) Validate() error {
	switch {
	case !ValidULID(t.TerminalID):
		return errors.New("terminal_id is a ULID")
	case !oneOf(t.Reason, TerminalClosedByOwner, TerminalExited, TerminalIdle, TerminalProcessGone, TerminalMachineRevoked):
		return errors.New("reason is not a reason a terminal closes for")
	}
	return nil
}

// ScheduleChanges is the data of schedule.created and schedule.updated: the changed fields with their new values,
// with an action's body or prompt as its size only.
type ScheduleChanges map[string]any

// ScheduleToggled is the data of schedule.paused and schedule.resumed. Reason is set only when the system paused it
// (project_archived, machine_revoked, lane_deleted).
type ScheduleToggled struct {
	Reason string `json:"reason,omitempty"`
}

// ScheduleDeleted is the data of schedule.deleted.
type ScheduleDeleted struct {
	Name string `json:"name"`
}

// ScheduleFired is the data of schedule.fired: one run of a schedule.
type ScheduleFired struct {
	RunID      string   `json:"run_id"`
	Trigger    string   `json:"trigger"`
	DueAt      int64    `json:"due_at"`
	LateMs     int64    `json:"late_ms"`
	Action     string   `json:"action"`
	Outcome    string   `json:"outcome"`
	Reason     string   `json:"reason,omitempty"`
	LaneID     string   `json:"lane_id,omitempty"`
	LaunchID   string   `json:"launch_id,omitempty"`
	MessageIDs []string `json:"message_ids,omitempty"`
	Missed     int      `json:"missed,omitempty"`
}
