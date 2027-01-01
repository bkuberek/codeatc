package protocol

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Providers.
const (
	ProviderClaude = "claude"
	ProviderCodex  = "codex"
)

// Session kinds (architecture.md, "Sessions and identifiers").
const (
	KindManaged  = "managed"
	KindObserved = "observed"
)

// Session roles.
const (
	RoleDriven      = "driven"
	RoleCoordinator = "coordinator"
	RoleWorker      = "worker"
)

// Session states that atcd reports, and the console's own pending state.
const (
	StatePending         = "pending"
	StateStarting        = "starting"
	StateWorking         = "working"
	StateWaitingForInput = "waiting_for_input"
	StateIdle            = "idle"
	StateEnded           = "ended"
)

// Why a session waits for input (session-discovery.md, "State machine"): a permission prompt, or a question.
const (
	StateReasonAwaitingPermission = "awaiting_permission"
	StateReasonAwaitingInput      = "awaiting_input"
	// StateReasonAwaitingDialog is a dialog Claude Code shows before its first prompt: folder trust, theme, login or an API
	// key (terminal.md, "First-run dialogs"). Nothing is typed at it but an answer.
	StateReasonAwaitingDialog = "awaiting_dialog"
)

// StateReasonCompacting is the reason of a working session that compacts its context (session-discovery.md,
// "Visible prompt fallback"): Claude Code's compaction spinner is its busy status row.
const StateReasonCompacting = "compacting"

// Why a session ended (data-model.md, sessions.end_reason).
const (
	EndExited         = "exited"
	EndDormant        = "dormant"
	EndStopped        = "stopped"
	EndKilled         = "killed"
	EndLaunchFailed   = "launch_failed"
	EndLaunchExpired  = "launch_expired"
	EndProcessGone    = "process_gone"
	EndMachineRevoked = "machine_revoked"
)

// Where a state came from (data-model.md, sessions.state_source).
const (
	SourceRegistry   = "registry"
	SourceTranscript = "transcript"
	SourceRollout    = "rollout"
	SourceProcess    = "process"
	SourceConsole    = "console"
)

// Terminal kinds of a session (data-model.md, sessions.terminal_kind).
const (
	TerminalTmux     = "tmux"
	TerminalSSH      = "ssh"
	TerminalIDE      = "ide"
	TerminalTerminal = "terminal"
	TerminalUnknown  = "unknown"
)

// Launch modes.
const (
	ModeCheckout = "checkout"
	ModeWorktree = "worktree"
	// ModeDirectory runs the session in a directory the launch names, as it is: no clone and no worktree.
	ModeDirectory = "directory"
)

// Stop modes.
const (
	StopGraceful = "graceful"
	StopKill     = "kill"
)

// Provider sign-in states (RopeShift's SignIn.Status).
const (
	SignedIn      = "signed_in"
	SignedOut     = "signed_out"
	SignedUnknown = "unknown"
)

// Memory pressure levels of a resource report.
const (
	PressureNormal   = "normal"
	PressureWarn     = "warn"
	PressureCritical = "critical"
	PressureUnknown  = "unknown"
)

// Reasons a machine is unavailable for workers (worker-protocol.md, "Heartbeat").
const (
	ReasonMemoryLow      = "memory_low"
	ReasonMemoryPressure = "memory_pressure"
	ReasonDiskLow        = "disk_low"
	ReasonTmuxMissing    = "tmux_missing"
)

// Machine warnings a resource report may carry (metrics.md, "Fleet health").
const (
	WarnOTLPUnavailable         = "otlp_unavailable"
	WarnTelemetryContentEnabled = "telemetry_content_enabled"
	WarnWatchDegraded           = "watch_degraded"
	WarnUntestedVersion         = "untested_version"
	// WarnEnvRefused: atcd refuses ~/.config/atcd/env (its group or others can read it, or a line is no KEY=VALUE),
	// so the sign-in checks are unknown and subscription detection waits (terminal.md, "Environment").
	WarnEnvRefused = "env_refused"
)

// How a provider session ID was bound (data-model.md, session.provider_session_bound).
const (
	BindFlag         = "flag"
	BindRegistry     = "registry"
	BindWriterLock   = "writer_lock"
	BindRolloutMatch = "rollout_match"
)

// Why a Codex session stayed unbound.
const (
	UnboundNoRollout = "no_rollout"
	UnboundAmbiguous = "ambiguous"
)

// Codes of session.launch_failed (data-model.md event catalog).
const (
	LaunchExpired         = "launch_expired"
	LaunchTmuxMissing     = "tmux_missing"
	LaunchCLIMissing      = "cli_missing"
	LaunchNotLoggedIn     = "not_logged_in"
	LaunchCheckoutMissing = "checkout_missing"
	LaunchWorktreeFailed  = "worktree_failed"
	LaunchExitedAtStart   = "exited_at_start"
	LaunchSpawnFailed     = "spawn_failed"
	LaunchLaneBusy        = "lane_busy"
	// LaunchAddDirMissing, LaunchAddDirRefused and LaunchConversationInUse are the preflight's refusals of a launch's
	// add_dirs and of a resumed conversation another live session holds (terminal.md, "Launch flow", step 3).
	LaunchAddDirMissing     = "add_dir_missing"
	LaunchAddDirRefused     = "add_dir_refused"
	LaunchConversationInUse = "conversation_in_use"
)

// Warnings of session.launch_started: what a launch survived (data-model.md event catalog).
const (
	// WarningFetchFailed says the fetch of the base failed and the worktree started from the local base.
	WarningFetchFailed = "fetch_failed"
	// WarningNoticeHookUntrusted says Codex did not trust the message notice hook and atcd skipped its review, so
	// the session runs without the mid-turn notice (terminal.md, "Launch command").
	WarningNoticeHookUntrusted = "notice_hook_untrusted"
	// WarningReadFolderWritable says a Codex session's read folder lies inside its working directory or a directory
	// it may write, so its sandbox cannot keep it from writing the folder; the opening prompt's rule is all there is
	// (folders.md, "Who writes").
	WarningReadFolderWritable = "read_folder_writable"
)

// Why a worktree was kept (data-model.md, session.worktree_kept).
const (
	KeptRetained     = "retained"
	KeptUncommitted  = "uncommitted"
	KeptUnpushed     = "unpushed"
	KeptInUse        = "in_use"
	KeptRemoveFailed = "remove_failed"
)

// Why a generation started (data-model.md, session_generations.start_reason).
const (
	StartInitial    = "initial"
	StartDiscovered = "discovered"
	StartClear      = "clear"
	StartResume     = "resume"
	StartRelaunch   = "relaunch"
)

// Message kinds, states, reasons and delivery routes (data-model.md, messages).
const (
	MessageInstruction = "instruction"
	MessageNotice      = "notice"
	MessageAnswer      = "answer"

	MessageQueued    = "queued"
	MessageAtWorker  = "at_worker"
	MessageHandedOff = "handed_off"
	MessageAdmitted  = "admitted"
	MessageReplied   = "replied"
	MessageRefused   = "refused"
	MessageExpired   = "expired"

	ReasonTimedOut           = "timed_out"
	ReasonGenerationEnded    = "generation_ended"
	ReasonUndeliverable      = "undeliverable"
	ReasonChannelUnavailable = "channel_unavailable"
	// ReasonAttachmentUnavailable says atcd could not fetch a file of the message from the console.
	ReasonAttachmentUnavailable = "attachment_unavailable"

	ViaCodexQueue   = "codex_queue"
	ViaClaudeSocket = "claude_socket"
	ViaClaudeHook   = "claude_hook"
	ViaTmuxKeys     = "tmux_keys"

	FromSession = "session"
	FromOwner   = "owner"
	FromSystem  = "system"
)

// Relay kinds (worker-protocol.md, "On-demand relay WebSocket").
const (
	RelayAttach = "attach"
	RelayPane   = "pane"
	RelayLive   = "live"
	RelayWork   = "work"
	RelayFolder = "folder"
	RelayFiles  = "files"
)

// Usage sources.
const (
	UsageSourceTranscript = "transcript"
	UsageSourceOTel       = "otel"
	UsageSourceCCUsage    = "ccusage"

	WindowSourceStatusline = "statusline"
	WindowSourceCodex      = "codex_token_count"
)

// ValidPermissionMode says whether mode is an allowed permission mode for the provider (terminal.md, "Launch
// command").
func ValidPermissionMode(provider, mode string) bool {
	switch provider {
	case ProviderClaude:
		_, ok := claudePermissionRank[mode]
		return ok || mode == claudePlanMode
	case ProviderCodex:
		_, ok := codexPermissionOf(mode)
		return ok
	}
	return false
}

// CodePermissionModeUnsupported refuses a launch with a permission mode the machine's atcd does not take: one that needs
// FeatureAllPermissionModes, to an atcd that does not name it.
const CodePermissionModeUnsupported = "permission_mode_unsupported"

// basicPermissionModes are the permission modes every atcd takes; any other needs an atcd that names
// FeatureAllPermissionModes.
var basicPermissionModes = map[string][]string{
	ProviderClaude: {"default", "acceptEdits", "plan", "bypassPermissions"},
	ProviderCodex:  {"default", "full_auto", "bypass"},
}

// PermissionModeNeedsFeature says whether a launch with the permission mode needs an atcd that names
// FeatureAllPermissionModes (worker-protocol.md, "Open a session and negotiate"): every mode but Claude's default,
// acceptEdits, plan and bypassPermissions and Codex's default, full_auto and bypass.
func PermissionModeNeedsFeature(provider, mode string) bool {
	return !slices.Contains(basicPermissionModes[provider], mode)
}

// claudePermissionRank orders Claude Code's permission modes from the narrowest (terminal.md, "Permission order"):
// every mode but plan, which is within only itself, auto and bypassPermissions. default is the CLI's own default,
// manual.
var claudePermissionRank = map[string]int{"dontAsk": 0, "manual": 1, "default": 1, "acceptEdits": 2, "auto": 3, "bypassPermissions": 4}

// claudePlanMode is the Claude mode that has no place in the rank: where auto mode is available, plan mode also runs
// the commands the auto mode classifier approves, so it is wider than every mode below auto and narrower than none.
const claudePlanMode = "plan"

// claudeWithin says whether Claude's mode requested allows no more than the project's. plan is within itself, auto and
// bypassPermissions, and nothing but plan is within plan.
func claudeWithin(requested, project string) bool {
	if requested == claudePlanMode || project == claudePlanMode {
		if requested == project {
			return true
		}
		p, ok := claudePermissionRank[project]
		return requested == claudePlanMode && ok && p >= claudePermissionRank["auto"]
	}
	r, okRequested := claudePermissionRank[requested]
	p, okProject := claudePermissionRank[project]
	return okRequested && okProject && r <= p
}

// Codex's sandboxes and approval policies, each ranked from the narrowest (terminal.md, "Permission order"). Automatic
// review (approve_for_me) ranks 1 among the approval policies, and bypass, which has neither, 3 in both.
var (
	codexSandboxRank  = map[string]int{"read-only": 0, "workspace-write": 1, "danger-full-access": 2}
	codexApprovalRank = map[string]int{"on-request": 0, "never": 2}
)

// codexPermission is a Codex permission mode as the ranks of its sandbox and of its approval policy. narrows says a
// launch in a folder it may not write runs it with the read-only sandbox.
type codexPermission struct {
	sandbox, approval int
	narrows           bool
}

// codexPermissionOf reads a Codex permission mode: an alias, or a <sandbox>:<approval> pair. default is the CLI's own
// default in a folder it trusts, as atcd's launches are: workspace-write with on-request approvals.
func codexPermissionOf(mode string) (codexPermission, bool) {
	switch mode {
	case "default":
		return codexPermission{sandbox: 1, approval: 0, narrows: true}, true
	case "full_auto":
		return codexPermission{sandbox: 1, approval: 2, narrows: true}, true
	case "approve_for_me":
		return codexPermission{sandbox: 1, approval: 1}, true
	case "bypass":
		return codexPermission{sandbox: 3, approval: 3}, true
	}
	sandbox, approval, pair := strings.Cut(mode, ":")
	s, knownSandbox := codexSandboxRank[sandbox]
	a, knownApproval := codexApprovalRank[approval]
	if !pair || !knownSandbox || !knownApproval {
		return codexPermission{}, false
	}
	return codexPermission{sandbox: s, approval: a, narrows: sandbox != "danger-full-access"}, true
}

// inReadFolder is the mode as atcd runs it in a folder the session may not write.
func (c codexPermission) inReadFolder() codexPermission {
	if c.narrows {
		c.sandbox = codexSandboxRank["read-only"]
	}
	return c
}

// CodexNarrowsToReadOnly says whether a Codex launch in a folder it may not write runs its permission mode with the
// read-only sandbox (folders.md, "Who writes"): default, full_auto and every read-only or workspace-write pair take
// --sandbox read-only and keep their approval policy. bypass and the danger-full-access pairs have no sandbox to
// narrow, and approve_for_me's --approve-for-me takes no --sandbox.
func CodexNarrowsToReadOnly(mode string) bool {
	c, ok := codexPermissionOf(mode)
	return ok && c.narrows
}

// CodexWorkspaceWrite says whether a Codex permission mode runs the workspace-write sandbox, whose writable roots atcd
// keeps off the folders a session may not write (folders.md, "Who writes"): default (unless the CLI's configuration
// chooses another sandbox), full_auto, approve_for_me and the workspace-write pairs.
func CodexWorkspaceWrite(mode string) bool {
	c, ok := codexPermissionOf(mode)
	return ok && c.sandbox == codexSandboxRank["workspace-write"]
}

// PermissionModeWithin says whether a launch with the permission mode requested allows no more than one with the
// project's mode, for the provider (terminal.md, "Permission order"). A Claude mode is within another when it ranks no
// higher, except plan, which is within only plan, auto and bypassPermissions. A Codex mode is within another when
// neither its sandbox nor its approval policy is wider, so of two pairs neither may be within the other. readFolder says the
// launch runs in a folder it may not write: both modes are compared as atcd runs them there. A mode the provider does
// not take is within nothing, and holds nothing.
func PermissionModeWithin(provider, requested, project string, readFolder bool) bool {
	switch provider {
	case ProviderClaude:
		return claudeWithin(requested, project)
	case ProviderCodex:
		r, okRequested := codexPermissionOf(requested)
		p, okProject := codexPermissionOf(project)
		if !okRequested || !okProject {
			return false
		}
		if readFolder {
			r, p = r.inReadFolder(), p.inReadFolder()
		}
		return r.sandbox <= p.sandbox && r.approval <= p.approval
	}
	return false
}

// ValidProvider says whether p is a provider.
func ValidProvider(p string) bool { return p == ProviderClaude || p == ProviderCodex }

var (
	machineNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	windowNamePattern  = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	warningPattern     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

// ValidMachineName says whether name is a short host name the console accepts.
func ValidMachineName(name string) bool { return machineNamePattern.MatchString(name) }

// MachineNameOfHost is the machine name of a host name, as atcd join takes it by default: lowercase, the first label,
// with anything that is no letter, digit or hyphen turned into a hyphen, and at most 32 characters. The result may
// still not be a valid machine name (one that starts with a digit, say).
func MachineNameOfHost(host string) string {
	name, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(host)), ".")
	name = strings.Trim(notInMachineName.ReplaceAllString(name, "-"), "-")
	if len(name) > 32 {
		name = strings.TrimRight(name[:32], "-")
	}
	return name
}

var notInMachineName = regexp.MustCompile(`[^a-z0-9-]+`)

// NameTaken is the refusal of a join whose machine name a live machine holds, which atcd join and setup both give.
func NameTaken(name string) string {
	return fmt.Sprintf("another machine holds the name %q: revoke it in the console first", name)
}

// ValidWindowName says whether name is a subscription window name (provider_windows.window_name).
func ValidWindowName(name string) bool { return windowNamePattern.MatchString(name) }

// ValidWarning says whether w has the shape of a warning code. The set of codes grows with the
// CLI versions atcd knows, so only the shape is checked.
func ValidWarning(w string) bool { return warningPattern.MatchString(w) }

func oneOf(value string, allowed ...string) bool { return slices.Contains(allowed, value) }
