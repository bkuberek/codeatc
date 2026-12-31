package protocol

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The routes of the coordinators feature (coordinators.md, "Tools"; worker-protocol.md, "Coordination"). atcd
// forwards `atc_hosts`, `atc_launch`, `atc_stop`, `atc_command`, `atc_screen`, `atc_answer`, `atc_project` and the owner's kill switches from
// `atc` with its machine credential. The POST routes carry the epoch and the caller in the body, as a send does; the
// GET carries the epoch in the Lab-Epoch header.
const (
	// PatternHosts answers the machines a coordinator can launch on, with their state and headroom.
	PatternHosts = "GET /v1/machines/{id}/hosts"
	// PatternLabLaunch starts a worker for a coordinator, or a session for the owner.
	PatternLabLaunch = "POST /v1/machines/{id}/launches"
	// PatternLabStop stops a worker of the coordinator's project, or any session for the owner.
	PatternLabStop = "POST /v1/machines/{id}/stops"
	// PatternLabCommand types a slash command into an idle worker of the coordinator's project.
	PatternLabCommand = "POST /v1/machines/{id}/commands"
	// PatternLabScreen reads the screen of a worker of the coordinator's project.
	PatternLabScreen = "POST /v1/machines/{id}/screen"
	// PatternLabAnswer answers a question or dialog of a worker of the coordinator's project that waits on input.
	PatternLabAnswer = "POST /v1/machines/{id}/answers"
	// PatternLabProject answers a project's settings and limits.
	PatternLabProject = "POST /v1/machines/{id}/project"
	// PatternLabSwitch flips one of the owner's kill switches.
	PatternLabSwitch = "POST /v1/machines/{id}/switches"
)

// The states of a coordinator's launch request.
const (
	// LabLaunched says the console accepted the launch: the session is pending on its machine.
	LabLaunched = "launched"
	// LabAwaitingApproval says the project is supervised: the launch waits for the owner in the inbox.
	LabAwaitingApproval = "awaiting_approval"
)

// The kill switches (coordinators.md, "Kill switches").
const (
	SwitchPause       = "pause"
	SwitchResume      = "resume"
	SwitchStopWorkers = "stop_workers"
	SwitchHandsOff    = "hands_off"
)

// LabLaunch is what `atc_launch` asks for. Only Provider is required of a coordinator, whose project
// is its own; the owner names the project.
type LabLaunch struct {
	PermissionMode string `json:"permission_mode,omitempty"`
	Queue          bool   `json:"queue,omitempty"`
	TTL            string `json:"ttl,omitempty"`
	// LaunchID makes the request idempotent; the tool makes one per call.
	LaunchID string `json:"launch_id,omitempty"`
	// Machine is a machine's name or ID; empty or MachineAuto asks the console to place a worker
	// (coordinators.md, "Automatic placement").
	Machine  string `json:"machine"`
	Provider string `json:"provider"`
	// Project is a slug or an ID. A coordinator may leave it out, or name its own project.
	Project    string `json:"project,omitempty"`
	IssueRef   string `json:"issue_ref,omitempty"`
	BeadsIssue string `json:"beads_issue,omitempty"`
	// Branch is the worktree's branch, <issue-id>-<slug> in the work cycle.
	Branch string `json:"branch,omitempty"`
	// Prompt is the opening prompt: the task, the acceptance checks and how to report.
	Prompt string `json:"prompt,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Name is the session's name: Claude Code shows it and Remote Control uses it. Default
	// <project>-worker-<issue or lane>.
	Name string `json:"name,omitempty"`
	// Mode is worktree (the default), checkout, or directory, which runs in Directory as it is.
	Mode string `json:"mode,omitempty"`
	// Directory is the working directory of a directory launch: an absolute path on the machine. Naming it
	// implies the mode directory.
	Directory string `json:"directory,omitempty"`
	// Repository is one of the project's repositories, by slug or ID; the project's home repository when absent.
	Repository string `json:"repository,omitempty"`
	// AddDirs and CodexConfig are the typed launch options (terminal.md, "Launch options"). A coordinator's
	// add_dirs lie in its project's checkouts or worktrees on the machine.
	AddDirs     []string    `json:"add_dirs,omitempty"`
	CodexConfig CodexConfig `json:"codex_config,omitempty"`
	// Folder runs the session in one of the project's folders, by slug; Folders gives it folders of the project
	// (folders.md, "Launches").
	Folder  string   `json:"folder,omitempty"`
	Folders []string `json:"folders,omitempty"`
	// Role launches a session of one of the project's on-demand roles, by slug, instead of a worker; ForLane names
	// the session (a lane ID or handle) whose work it serves, which resolves the role's provider other (roles.md,
	// "atc_launch {role}"). With Role, the machine and the provider are the role's unless named.
	Role    string `json:"role,omitempty"`
	ForLane string `json:"for_lane,omitempty"`
	// Stream is a stream of the project, by slug, that the session works for (data-model.md, "Workstreams"): the
	// project's coordinator may name any of its project's streams, or none. With ForLane the session takes the served
	// lane's stream.
	Stream string `json:"stream,omitempty"`
	// Lead launches an on-demand lead of Stream instead of a worker: a session with the coordinator role scoped to the
	// stream (coordinators.md, "Leads"). From a lead at lead_depth 3 it launches a sub-lead into the lead's own stream.
	Lead bool `json:"lead,omitempty"`
	// Override asks to launch over the machine's safeties, which only the owner's browser may: the console refuses
	// it here with 403 forbidden, from a coordinator and from the owner at a shell alike (terminal.md, "Owner
	// override"). It is a field so the refusal is said, not a silent drop of an unknown field.
	Override bool `json:"override,omitempty"`
	// Tier is the tier the launch takes its model and effort from (coordinators.md, "Tiers"): light, standard or deep;
	// a worker launch that names none takes the project's default_tier. TierReason is the coordinator's one line on why.
	Tier       string `json:"tier,omitempty"`
	TierReason string `json:"tier_reason,omitempty"`
	// Escalates names the lane of a failed attempt this launch escalates to a higher tier (coordinators.md,
	// "Escalation"), and Findings what that attempt tried, what failed and the last review's points, which the console
	// puts at the end of the opening prompt.
	Escalates string `json:"escalates,omitempty"`
	Findings  string `json:"findings,omitempty"`
}

// Options are the launch options the request names.
func (l LabLaunch) Options() LaunchOptions {
	return LaunchOptions{AddDirs: l.AddDirs, CodexConfig: l.CodexConfig, Effort: l.Effort}
}

// Validate checks what no console state is needed for.
func (l LabLaunch) Validate() error {
	if err := CheckTier(l.Tier, l.TierReason); err != nil {
		return err
	}
	if err := CheckEscalation(l.Escalates, l.Findings, l.Role); err != nil {
		return err
	}
	if _, err := QueueTTL(l.Queue, l.TTL); err != nil {
		return err
	}
	if l.Machine == MachineAny {
		return errors.New("machine any is not supported; name a machine, or auto to let the console place the worker")
	}
	if l.Queue && l.Override {
		return errors.New("queue and override cannot be combined")
	}
	if _, err := ResolveIssue(l.IssueRef, l.BeadsIssue); err != nil {
		return err
	}
	switch {
	case l.LaunchID != "" && !ValidULID(l.LaunchID):
		return errors.New("launch_id is a ULID")
	case l.Role != "" && !ValidRoleSlug(l.Role):
		return errors.New("role is a slug of one of the project's roles")
	case l.Role != "" && (l.Repository != "" || l.Directory != "" || l.Branch != "" || l.IssueRef != "" || l.BeadsIssue != ""):
		return errors.New("a role's session runs in the role's home: name no repository, directory, branch or issue with role")
	case l.Stream != "" && !ValidStreamSlug(l.Stream) && !ValidULID(l.Stream):
		return errors.New("stream is the slug of one of the project's streams")
	case l.Lead && (l.Role != "" || l.ForLane != ""):
		return errors.New("a lead is a coordinator of its stream: name no role or for_lane with lead")
	case l.Lead && l.Queue:
		return errors.New("a lead is launched now or not at all: lead cannot be queued")
	case l.ForLane != "" && l.Role == "":
		return errors.New("for_lane goes with role")
	case l.ForLane != "" && (len(l.ForLane) > 64 || strings.ContainsAny(l.ForLane, " \t\r\n\x00")):
		return errors.New("for_lane is a lane ID or a handle")
	case (l.Role == "" || l.Provider != "") && !ValidProvider(l.Provider):
		return errors.New("provider is claude or codex")
	case l.Role != "" && l.PermissionMode != "":
		return errors.New("a role's session runs with the project's permission mode: name no permission_mode with role")
	case l.PermissionMode != "" && !ValidPermissionMode(l.Provider, l.PermissionMode):
		return fmt.Errorf("permission_mode %q is not one %s takes", l.PermissionMode, l.Provider)
	case l.Mode != "" && !oneOf(l.Mode, ModeWorktree, ModeCheckout, ModeDirectory):
		return errors.New("mode is worktree, checkout or directory")
	case l.Directory != "" && ValidDirectory(l.Directory) != nil:
		return ValidDirectory(l.Directory)
	case l.Mode == ModeDirectory && l.Directory == "" && l.Folder == "":
		return errors.New("a directory launch names its directory")
	case l.Directory != "" && l.Mode != "" && l.Mode != ModeDirectory:
		return errors.New("a directory is named only with the mode directory")
	case l.Folder != "" && (!ValidRootSlug(l.Folder) || l.Directory != "" || l.Branch != "" || l.Mode != "" && l.Mode != ModeDirectory):
		return errors.New("folder is a folder's slug, and a launch in a folder names no directory, branch or other mode")
	case len(l.Folders) > MaxLaunchFolders:
		return fmt.Errorf("folders names at most %d folders", MaxLaunchFolders)
	}
	for _, slug := range l.Folders {
		if !ValidRootSlug(slug) {
			return fmt.Errorf("folders: %q is not a folder's slug", slug)
		}
	}
	if name := strings.TrimSpace(l.Name); name != "" {
		if err := ValidSessionName(name); err != nil {
			return err
		}
	}
	return ValidateLaunchOptions(l.Options(), l.Provider)
}

// LabLaunchRequest is the body of PatternLabLaunch.
type LabLaunchRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabLaunch
}

// Validate checks the request.
func (r LabLaunchRequest) Validate() error {
	if err := r.caller(); err != nil {
		return err
	}
	return r.LabLaunch.Validate()
}

func (r LabLaunchRequest) caller() error { return validCaller(r.Epoch, r.From) }

func validCaller(epoch int64, from SendFrom) error {
	if epoch < 1 {
		return errors.New("epoch is the session's epoch")
	}
	return from.Validate()
}

// LabLaunchReply says what the console did with a launch request.
type LabLaunchReply struct {
	// Placement says which machine the console placed a launch that named no machine, or auto, on, and why
	// (coordinators.md, "Automatic placement"); empty for a launch that named its machine.
	Placement    string        `json:"placement,omitempty"`
	WorktreePath string        `json:"worktree_path,omitempty"`
	MachineID    string        `json:"machine_id,omitempty"`
	Queued       bool          `json:"queued,omitempty"`
	QueueID      string        `json:"queue_id,omitempty"`
	Position     int           `json:"position,omitempty"`
	Reasons      []LaunchBlock `json:"reasons,omitempty"`
	// Status is launched or awaiting_approval.
	Status     string `json:"status"`
	LaunchID   string `json:"launch_id"`
	LaneID     string `json:"lane_id,omitempty"`
	Handle     string `json:"handle,omitempty"`
	ApprovalID string `json:"approval_id,omitempty"`
	Machine    string `json:"machine"`
	Project    string `json:"project"`
	State      string `json:"state,omitempty"`
	Generation int    `json:"generation,omitempty"`
	// ExpiresAt is when the launch, or the approval, lapses, in epoch milliseconds.
	ExpiresAt int64 `json:"expires_at,omitempty"`
	// Created is false for a repeat of a request the console accepted before.
	Created bool `json:"created"`
}

// LabStop is what `atc_stop` asks for.
type LabStop struct {
	LaneID string `json:"lane_id"`
	// Mode is graceful (the default) or kill.
	Mode string `json:"mode,omitempty"`
	// ObservedConfirmed lets the owner stop a session the console did not launch.
	ObservedConfirmed bool `json:"observed_confirmed,omitempty"`
}

// Validate checks the stop.
func (s LabStop) Validate() error {
	switch {
	case !ValidLaneRef(s.LaneID):
		return errors.New("lane_id is the lane ID or the handle of the session to stop")
	case s.Mode != "" && !oneOf(s.Mode, StopGraceful, StopKill):
		return errors.New("mode is graceful or kill")
	}
	return nil
}

// LabStopRequest is the body of PatternLabStop.
type LabStopRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabStop
}

// Validate checks the request.
func (r LabStopRequest) Validate() error {
	if err := validCaller(r.Epoch, r.From); err != nil {
		return err
	}
	return r.LabStop.Validate()
}

// LabStopReply says what a stop changed.
type LabStopReply struct {
	LaneID    string `json:"lane_id"`
	State     string `json:"state"`
	StopMode  string `json:"stop_mode,omitempty"`
	EndReason string `json:"end_reason,omitempty"`
	Changed   bool   `json:"changed"`
}

// The slash commands atc_command types into a worker (coordinators.md, "How the console applies this"): /compact
// and /clear for Claude Code, /compact and /new for Codex, where /clear is taken as /new.
const (
	CommandCompact = "/compact"
	CommandClear   = "/clear"
	CommandNew     = "/new"
	// CommandRename renames a Claude Code session; its instructions are the new name.
	CommandRename = "/rename"
)

// MaxCommandInstructions bounds the instructions of /compact, in characters.
const MaxCommandInstructions = 1000

// How long a command queued with when_idle waits for its worker's prompt: DefaultCommandTimeout when the request
// names no timeout, from MinCommandTimeout to MaxCommandTimeout when it does.
const (
	DefaultCommandTimeout = 30 * time.Minute
	MinCommandTimeout     = time.Minute
	MaxCommandTimeout     = 24 * time.Hour
)

// LabCommand is what `atc_command` asks for: a slash command typed at a worker's prompt.
type LabCommand struct {
	Clear  bool   `json:"clear,omitempty"`
	LaneID string `json:"lane_id"`
	// Command is /compact, /clear or /new; the leading slash may be left out.
	Command string `json:"command"`
	// Instructions follow /compact on Claude Code: what the summary should keep, one line of at most
	// MaxCommandInstructions characters. For /rename they are the new name (ValidSessionName).
	Instructions string `json:"instructions,omitempty"`
	// WhenIdle queues the command for a worker that is not at its prompt: the worker's atcd types it the moment the
	// worker reaches it, before any message waiting for the worker.
	WhenIdle bool `json:"when_idle,omitempty"`
	// TimeoutMs is how long a command queued with WhenIdle waits, in milliseconds; DefaultCommandTimeout when 0.
	TimeoutMs int64 `json:"timeout_ms,omitempty"`
}

// Timeout is how long a command queued with WhenIdle waits for its worker's prompt.
func (c LabCommand) Timeout() time.Duration {
	if c.TimeoutMs == 0 {
		return DefaultCommandTimeout
	}
	return time.Duration(c.TimeoutMs) * time.Millisecond
}

// commandsAllowed is what a refusal of a command lists.
const commandsAllowed = "the commands are /compact (with optional instructions), /clear and /rename <name> for Claude Code, " +
	"and /compact and /new (or /clear, the same) for Codex"

// name is the command with its leading slash.
func (c LabCommand) name() string {
	name := strings.TrimSpace(c.Command)
	if name != "" && !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	return name
}

// Validate checks what no console state is needed for: the lane, a command of the list, and instructions that
// type as one line.
func (c LabCommand) Validate() error {
	instructions := strings.TrimSpace(c.Instructions)
	if c.Clear {
		if !ValidLaneRef(c.LaneID) {
			return errors.New("lane_id must name a worker")
		}
		if c.Command != "" || c.Instructions != "" || c.WhenIdle || c.TimeoutMs != 0 {
			return errors.New("clear takes no command, instructions, when_idle or timeout")
		}
		return nil
	}
	switch name := c.name(); {
	case !ValidLaneRef(c.LaneID):
		return errors.New("lane_id is the lane ID or the handle of the worker (atc_sessions lists them)")
	case !oneOf(name, CommandCompact, CommandClear, CommandNew, CommandRename):
		return fmt.Errorf("%q is not a command atc_command types: %s", c.Command, commandsAllowed)
	case name == CommandRename && ValidSessionName(instructions) != nil:
		return fmt.Errorf("/rename takes the new name as its instructions: %w", ValidSessionName(instructions))
	case instructions != "" && name != CommandCompact && name != CommandRename:
		return fmt.Errorf("only /compact and /rename take instructions: %s", commandsAllowed)
	case utf8.RuneCountInString(instructions) > MaxCommandInstructions:
		return fmt.Errorf("the instructions are longer than %d characters", MaxCommandInstructions)
	case strings.ContainsFunc(instructions, unicode.IsControl):
		return errors.New("the instructions are one line, with no control character")
	case c.TimeoutMs != 0 && !c.WhenIdle:
		return errors.New("timeout is how long a command queued with when_idle waits: it takes when_idle")
	case c.WhenIdle && name == CommandRename:
		return errors.New("/rename is typed at once, even while the worker works: it takes no when_idle")
	case c.TimeoutMs != 0 && (c.Timeout() < MinCommandTimeout || c.Timeout() > MaxCommandTimeout):
		return fmt.Errorf("timeout is from %s to %s", MinCommandTimeout, MaxCommandTimeout)
	}
	return nil
}

// CommandText is what atc_command types at the prompt of a provider's session, and the command it is: the
// provider's own command (/clear is /new on Codex), with the instructions after /compact on Claude Code. A command
// the provider does not have is an error that lists what each has.
func CommandText(provider string, c LabCommand) (command, text string, err error) {
	if err := c.Validate(); err != nil {
		return "", "", err
	}
	command, instructions := c.name(), strings.TrimSpace(c.Instructions)
	switch provider {
	case ProviderClaude:
		if command == CommandNew {
			return "", "", fmt.Errorf("a Claude Code session has no /new: %s", commandsAllowed)
		}
	case ProviderCodex:
		if command == CommandClear {
			command = CommandNew
		}
		if command == CommandRename {
			return "", "", fmt.Errorf("atc_command does not rename a Codex session: %s", commandsAllowed)
		}
		if instructions != "" {
			return "", "", fmt.Errorf("the /compact of Codex takes no instructions: %s", commandsAllowed)
		}
	default:
		return "", "", fmt.Errorf("atc_command knows no commands of %q: %s", provider, commandsAllowed)
	}
	if instructions != "" {
		return command, command + " " + instructions, nil
	}
	return command, command, nil
}

// LabCommandRequest is the body of PatternLabCommand.
type LabCommandRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabCommand
}

// Validate checks the request.
func (r LabCommandRequest) Validate() error {
	if err := validCaller(r.Epoch, r.From); err != nil {
		return err
	}
	return r.LabCommand.Validate()
}

// LabCommandReply says what atc_command typed.
type LabCommandReply struct {
	Clear   bool   `json:"clear,omitempty"`
	Cleared string `json:"cleared,omitempty"`
	LaneID  string `json:"lane_id"`
	// Handle is the worker's handle (terminal.md, "Session handles", Resolving).
	Handle string `json:"handle,omitempty"`
	// Command is the command typed, without its instructions: /new for /clear on Codex.
	Command string `json:"command"`
	// Generation is the worker's generation the command reached. /clear and /new start the next one.
	Generation int `json:"generation"`
	// Queued is true for a coordinator's command for itself, which the console types once the coordinator is
	// idle, and for one queued with when_idle, which the worker's atcd types once the worker is at its prompt.
	Queued bool `json:"queued,omitempty"`
	// CommandID and ExpiresAt (epoch milliseconds) name a command queued with when_idle and when it is dropped.
	CommandID string `json:"command_id,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	// ReplacedCommandID and ReplacedCommand name the pending command this one replaced, when there was one.
	ReplacedCommandID string `json:"replaced_command_id,omitempty"`
	ReplacedCommand   string `json:"replaced_command,omitempty"`
}

// The lines atc_screen reads from the bottom of a worker's screen: DefaultScreenLines when it names none, at most
// MaxScreenLines.
const (
	DefaultScreenLines = 60
	MaxScreenLines     = 300
)

// LabScreen is what `atc_screen` asks for: the bottom of a worker's terminal screen.
type LabScreen struct {
	LaneID string `json:"lane_id"`
	// Lines is how many lines of the bottom of the screen to read; DefaultScreenLines when 0.
	Lines int `json:"lines,omitempty"`
}

// Validate checks the read.
func (s LabScreen) Validate() error {
	switch {
	case !ValidLaneRef(s.LaneID):
		return errors.New("lane_id is the lane ID or the handle of the worker (atc_sessions lists them)")
	case s.Lines < 0 || s.Lines > MaxScreenLines:
		return fmt.Errorf("lines is a whole number from 1 to %d", MaxScreenLines)
	}
	return nil
}

// LabScreenRequest is the body of PatternLabScreen.
type LabScreenRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabScreen
}

// Validate checks the request.
func (r LabScreenRequest) Validate() error {
	if err := validCaller(r.Epoch, r.From); err != nil {
		return err
	}
	return r.LabScreen.Validate()
}

// LabScreenReply is the bottom of a worker's screen, as plain text, with the state the console reads for it.
type LabScreenReply struct {
	LaneID      string `json:"lane_id"`
	Generation  int    `json:"generation"`
	State       string `json:"state"`
	StateReason string `json:"state_reason,omitempty"`
	// Lines is the text of the last lines of the screen, with no colour or emphasis, and no blank line at its end.
	Lines string `json:"lines"`
}

// LabAnswer is what `atc_answer` asks for: what to type at a worker that waits on input. It is a pane input
// (PaneInput): text, with Enter after it when Enter is set, or a key sequence, never both. A dialog's choice is a
// key: Down, Up, Enter, Escape, Tab, or a menu's number or letter as the key "1" or "y"; a line of text needs Enter.
type LabAnswer struct {
	LaneID string `json:"lane_id"`
	Text   string `json:"text,omitempty"`
	Key    string `json:"key,omitempty"`
	Enter  bool   `json:"enter,omitempty"`
}

// Input is the pane input the answer types.
func (a LabAnswer) Input() PaneInput { return PaneInput{Text: a.Text, Enter: a.Enter, Key: a.Key} }

// Validate checks the answer with the rules of the owner's pane input.
func (a LabAnswer) Validate() error {
	if !ValidLaneRef(a.LaneID) {
		return errors.New("lane_id is the lane ID or the handle of the worker (atc_sessions lists them)")
	}
	if _, err := a.Input().Action(); err != nil {
		return fmt.Errorf("%w: an answer is a key, or text with enter", err)
	}
	return nil
}

// LabAnswerRequest is the body of PatternLabAnswer.
type LabAnswerRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabAnswer
}

// Validate checks the request.
func (r LabAnswerRequest) Validate() error {
	if err := validCaller(r.Epoch, r.From); err != nil {
		return err
	}
	return r.LabAnswer.Validate()
}

// LabAnswerReply says an answer reached the worker's pane.
type LabAnswerReply struct {
	LaneID string `json:"lane_id"`
	// Generation is the worker's generation the answer reached.
	Generation int `json:"generation"`
}

// LabProjectRequest is the body of PatternLabProject. Project is a slug or an ID; a coordinator may leave it out.
type LabProjectRequest struct {
	Epoch   int64    `json:"epoch"`
	From    SendFrom `json:"from"`
	Project string   `json:"project,omitempty"`
}

// Validate checks the request.
func (r LabProjectRequest) Validate() error { return validCaller(r.Epoch, r.From) }

// LabSwitch flips one kill switch. Project names the project of pause, resume and stop_workers; On says which way
// hands_off goes.
type LabSwitch struct {
	Switch  string `json:"switch"`
	Project string `json:"project,omitempty"`
	On      *bool  `json:"on,omitempty"`
}

// Validate checks the switch.
func (s LabSwitch) Validate() error {
	switch s.Switch {
	case SwitchPause, SwitchResume, SwitchStopWorkers:
		if strings.TrimSpace(s.Project) == "" {
			return errors.New("pause, resume and stop_workers name a project")
		}
	case SwitchHandsOff:
		if s.On == nil {
			return errors.New("hands_off says on (true) or off (false)")
		}
	default:
		return errors.New("switch is pause, resume, stop_workers or hands_off")
	}
	return nil
}

// LabSwitchRequest is the body of PatternLabSwitch. Only the owner flips a switch.
type LabSwitchRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	LabSwitch
}

// Validate checks the request.
func (r LabSwitchRequest) Validate() error {
	if err := validCaller(r.Epoch, r.From); err != nil {
		return err
	}
	return r.LabSwitch.Validate()
}

// Switches is the state of the kill switches after a change.
type Switches struct {
	HandsOff bool            `json:"hands_off"`
	Projects []ProjectSwitch `json:"projects"`
	// StoppedLanes are the workers a stop_workers asked to stop.
	StoppedLanes []string `json:"stopped_lanes,omitempty"`
}

// ProjectSwitch is one project's switch.
type ProjectSwitch struct {
	Slug   string `json:"slug"`
	Paused bool   `json:"paused"`
}

// Hosts is the answer of PatternHosts: what `atc_hosts` shows.
type Hosts struct {
	Hosts    []Host `json:"hosts"`
	HandsOff bool   `json:"hands_off"`
}

// Host is one machine as a coordinator picks it.
type Host struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Status is reachable or unreachable.
	Status            string `json:"status"`
	CapacityAvailable bool   `json:"capacity_available"`
	// AllowWorkers is the owner's mark that coordinators may launch here (laptops stay unmarked).
	AllowWorkers         bool    `json:"allow_workers"`
	MemoryPressure       string  `json:"memory_pressure,omitempty"`
	MemoryAvailableBytes int64   `json:"memory_available_bytes,omitempty"`
	Load1                float64 `json:"load_1"`
	Cores                int     `json:"cores,omitempty"`
	LiveSessions         int     `json:"live_sessions"`
	Workers              int     `json:"workers"`
	WorkerCap            int     `json:"worker_cap"`
	// CapCounted is the machine's live managed sessions its cap counts: workers and role sessions.
	CapCounted int `json:"cap_counted"`
	// FairShare is the machine's share of the cap-counted sessions of the pool (the reachable machines marked for
	// workers), in proportion to its cap; 0 outside the pool. OverFairShare is CapCounted at least one above it
	// (coordinators.md, "Automatic placement").
	FairShare     float64   `json:"fair_share"`
	OverFairShare bool      `json:"over_fair_share"`
	Providers     []HostCLI `json:"providers"`
	// Worktrees is how many worktrees the machine keeps below its worktree root and their size, from its last report;
	// absent before one carries them.
	Worktrees *WorktreeUsage `json:"worktrees,omitempty"`
	// Blocked lists why a coordinator's launch on this machine would be refused now, whatever the project; empty
	// when it would pass the machine's limits. A project's own limits are in atc_project.
	Blocked []string `json:"blocked"`
}

// HostCLI is one provider on a machine: the CLI and its subscription windows on the machine's login.
type HostCLI struct {
	SubscriptionID   string       `json:"subscription_id,omitempty"`
	SubscriptionName string       `json:"subscription_name,omitempty"`
	Provider         string       `json:"provider"`
	Present          bool         `json:"present"`
	Version          string       `json:"version,omitempty"`
	SignIn           string       `json:"sign_in"`
	Windows          []HostWindow `json:"windows"`
}

// HostWindow is one subscription window's newest reading.
type HostWindow struct {
	Window string `json:"window"`
	// UsedPct is null when the reading is past its reset, and HeadroomPct is 100 minus it.
	UsedPct     *float64 `json:"used_pct"`
	HeadroomPct *float64 `json:"headroom_pct"`
	Freshness   string   `json:"freshness"`
	ResetsAt    int64    `json:"resets_at,omitempty"`
	ObservedAt  int64    `json:"observed_at"`
	// EvenPct is the window's pace: where use would be now on an even pace through the window, 1 − (resets_at −
	// now) / window, as a percentage (coordinators.md, "Budget guard"). Null when the reading has no reset time or
	// length, or is past its reset.
	EvenPct *float64 `json:"even_pct"`
}

// ProjectSettings is the answer of PatternLabProject: a project's settings and limits as `atc_project` shows them,
// and what the project uses of them now.
type ProjectSettings struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
	// RepoURL and DefaultBranch are the home repository's, which a launch takes when it names none.
	RepoURL       string `json:"repo_url"`
	DefaultBranch string `json:"default_branch"`
	// Repositories are every repository of the project, the home one first; atc_launch names one by its slug.
	Repositories []ProjectRepository `json:"repositories"`
	// Folders are the project's folders by slug (folders.md); atc_launch names them in folder and folders.
	Folders []ProjectFolder `json:"folders"`
	// Roles are the project's roles by slug, with their addresses and live sessions (roles.md, "Routes"); atc_launch
	// names an on-demand one in role.
	Roles []ProjectRole `json:"roles"`
	// Streams are the project's streams in their order (data-model.md, "Workstreams"); atc_launch names one in stream.
	Streams       []ProjectStream `json:"streams"`
	TrackerKind   string          `json:"tracker_kind"`
	TrackerRef    string          `json:"tracker_ref"`
	MemoryKind    string          `json:"memory_kind"`
	MemoryRef     string          `json:"memory_ref"`
	BeadsDatabase string          `json:"beads_database,omitempty"`
	EngramProject string          `json:"engram_project,omitempty"`
	// Autonomy is manual, supervised or autonomous.
	Autonomy string `json:"autonomy"`
	Paused   bool   `json:"paused"`
	HandsOff bool   `json:"hands_off"`
	// MergePolicy is owner or coordinator_after_review.
	MergePolicy string `json:"merge_policy"`
	// ReviewPolicy selects reviewer_role, coordinator_chooses or other_provider.
	ReviewPolicy string             `json:"review_policy"`
	Coordinator  ProjectCoordinator `json:"coordinator"`
	Limits       ProjectLimits      `json:"limits"`
	// Tiers are the project's tiers and order of work (coordinators.md, "Tiers").
	Tiers ProjectTiers `json:"tiers"`
	// LiveWorkers and LaunchesLastHour are what the project uses of its limits now; PendingApprovals waits for the
	// owner.
	LiveWorkers      int `json:"live_workers"`
	LaunchesLastHour int `json:"launches_last_hour"`
	PendingApprovals int `json:"pending_approvals"`
	// LiveLeads counts the project's live on-demand leads, sub-leads included, against max_leads.
	LiveLeads int `json:"live_leads"`
}

// ProjectStream is one stream of a project as atc_project shows it: its scope, paths, notes file (a path in one of
// the project's repositories or folders), lead and the address its workers report to.
type ProjectStream struct {
	Slug       string   `json:"slug"`
	Name       string   `json:"name"`
	ScopeKind  string   `json:"scope_kind"`
	ScopeRef   string   `json:"scope_ref,omitempty"`
	Paths      []string `json:"paths"`
	NotesRoot  string   `json:"notes_root,omitempty"`
	NotesPath  string   `json:"notes_path,omitempty"`
	MaxWorkers *int     `json:"max_workers"`
	Lead       string   `json:"lead"`
	Address    string   `json:"address"`
	Broadcast  string   `json:"broadcast"`
}

// ProjectFolder is one folder of a project as atc_project shows it, with its paths by machine name.
type ProjectFolder struct {
	Slug        string            `json:"slug"`
	Name        string            `json:"name"`
	Purpose     string            `json:"purpose"`
	Description string            `json:"description"`
	Access      string            `json:"access"`
	Attach      string            `json:"attach"`
	GitPush     bool              `json:"git_push"`
	Paths       map[string]string `json:"paths"`
}

// ProjectRole is one role of a project as atc_project shows it.
type ProjectRole struct {
	// Tier is the tier the role is bound to, empty when none (roles.md, "Tiers").
	Tier                string               `json:"tier,omitempty"`
	MachineChoice       string               `json:"machine_choice"`
	Machine             string               `json:"machine"`
	Slug                string               `json:"slug"`
	Name                string               `json:"name"`
	Description         string               `json:"description,omitempty"`
	Address             string               `json:"address"`
	Lifecycle           string               `json:"lifecycle"`
	Home                string               `json:"home"`
	Provider            string               `json:"provider"`
	MaxSessions         int                  `json:"max_sessions"`
	CoordinatorMayStart bool                 `json:"coordinator_may_start"`
	CoordinatorChooses  bool                 `json:"coordinator_chooses"`
	Model               string               `json:"model"`
	Effort              string               `json:"effort,omitempty"`
	Reviews             bool                 `json:"reviews,omitempty"`
	Sessions            []ProjectRoleSession `json:"sessions"`
}

// ProjectRoleSession is a live session of a role.
type ProjectRoleSession struct {
	LaneID  string `json:"lane_id"`
	Handle  string `json:"handle"`
	State   string `json:"state"`
	Machine string `json:"machine"`
}

// ProjectRepository is one repository of a project as atc_project shows it.
type ProjectRepository struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	RepoURL       string `json:"repo_url"`
	DefaultBranch string `json:"default_branch"`
	Home          bool   `json:"home"`
	// Checkouts are the paths the owner set for the repository on a machine, as the owner's API lists them; a machine
	// with none takes the default below its home. Never null.
	Checkouts []ProjectCheckout `json:"checkouts"`
}

// ProjectCheckout is a repository's checkout path on one machine, by the machine's name.
type ProjectCheckout struct {
	Machine string `json:"machine"`
	Path    string `json:"path"`
}

// ProjectCoordinator is the project's coordinator setting and its current session.
type ProjectCoordinator struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Machine  string `json:"machine,omitempty"`
	LaneID   string `json:"lane_id,omitempty"`
	Address  string `json:"address"`
}

// ProjectLimits are the limits every coordinator launch is checked against (coordinators.md, "Limits").
type ProjectLimits struct {
	MaxWorkers                  int            `json:"max_workers"`
	Machines                    []string       `json:"machines"`
	SubscriptionCeilingPct      int            `json:"subscription_ceiling_pct"`
	StopIdleWorkersAfterMinutes int            `json:"stop_idle_workers_after_minutes"`
	LaunchesPerHour             int            `json:"launches_per_hour"`
	MemoryFloorBytes            int64          `json:"memory_floor_bytes"`
	WorkersPerMachine           map[string]int `json:"workers_per_machine"`
	// LeadsAllowed, LeadDepth, MaxLeads and MaxLeadsPerStream bind atc_launch {lead} (coordinators.md, "Leads").
	LeadsAllowed      bool `json:"leads_allowed"`
	LeadDepth         int  `json:"lead_depth"`
	MaxLeads          int  `json:"max_leads"`
	MaxLeadsPerStream int  `json:"max_leads_per_stream"`
}

// ResolveIssue accepts the previous release's spelling until v0.3.0.
func ResolveIssue(ref, old string) (string, error) {
	if ref == "" {
		return old, nil
	}
	if old != "" && old != ref {
		return "", Invalid("issue_ref and beads_issue must agree")
	}
	return ref, nil
}

// WithIssueAliases writes both names after validation for mixed-version fleets.
func (l LabLaunch) WithIssueAliases() LabLaunch {
	if l.IssueRef == "" {
		l.IssueRef = l.BeadsIssue
	}
	if l.BeadsIssue == "" {
		l.BeadsIssue = l.IssueRef
	}
	return l
}

// MachineAuto is the machine of a launch that asks the console to place it (coordinators.md, "Automatic
// placement"): the same as naming none.
const MachineAuto = "auto"

// MachineAny is the machine a launch may not name: reserved for a later any-machine mode, refused as invalid.
const MachineAny = "any"

// ReservedMachineName says whether name is a word a launch uses instead of a machine (auto, any), so no new machine
// takes it; a machine that already has one keeps it (coordinators.md, "Automatic placement").
func ReservedMachineName(name string) bool { return name == MachineAuto || name == MachineAny }

// ReservedMachineNameMessage is the refusal of a reserved machine name.
const ReservedMachineNameMessage = "auto and any are reserved: a launch names them to let the console choose the machine; choose another name"

// AutoMachine reports whether a launch's machine asks for automatic placement.
func AutoMachine(machine string) bool {
	machine = strings.TrimSpace(machine)
	return machine == "" || machine == MachineAuto
}
