// Copied from RopeShift internal/lanes/telemetry.go at a830cb4 (the ropeshift.* attribute names).

package otel

// The labels that atcd puts on every data point it aggregates or forwards (metrics.md, "Labels"). atcd sets
// every one of them, and a value the CLI sent for one of these keys is overwritten. The ropeshift.* names
// follow RopeShift so a later integration keeps them.
const (
	// LabelHostName is the machine's name. It always comes from atcd, never from the CLI.
	LabelHostName = "host.name"
	// LabelWorker is the machine whose atcd reports the session, equal to LabelHostName.
	LabelWorker = "ropeshift.worker"
	// LabelProject is the project registry name, or "unassigned".
	LabelProject = "ropeshift.project"
	// LabelLaneID is the lane ULID.
	LabelLaneID = "ropeshift.lane.id"
	// LabelGeneration is the generation within the lane.
	LabelGeneration = "ropeshift.generation"
	// LabelSessionID is the provider session ID: Claude's session.id, or Codex's conversation.id.
	LabelSessionID = "session.id"
	// LabelProvider is claude or codex.
	LabelProvider = "lab.provider"
	// LabelKind is managed or observed.
	LabelKind = "lab.kind"
	// LabelRole is driven, coordinator or worker.
	LabelRole = "lab.role"
)

// LabelKeys lists the labels, in the order of the spec's table.
func LabelKeys() []string {
	return []string{
		LabelHostName, LabelWorker, LabelProject, LabelLaneID, LabelGeneration, LabelSessionID,
		LabelProvider, LabelKind, LabelRole,
	}
}

// The attributes the CLIs send that the join and the rollups read.
const (
	// AttrSessionID is Claude Code's session ID on its metrics and events.
	AttrSessionID = "session.id"
	// AttrConversationID is Codex's thread ID on its log events. Codex's metrics carry none.
	AttrConversationID = "conversation.id"
	// AttrModel is the model of a data point.
	AttrModel = "model"
	// AttrTokenType is the `type` attribute of claude_code.token.usage.
	AttrTokenType = "type"
	// AttrEventName is the event name when a log record carries it as an attribute.
	AttrEventName = "event.name"
)

// The values of AttrTokenType in claude_code.token.usage, and the names they map to in usage rows.
const (
	TokenInput         = "input"
	TokenOutput        = "output"
	TokenCacheRead     = "cacheRead"
	TokenCacheCreation = "cacheCreation"
)

// The Claude Code metrics the rollups use (metrics.md, "Claude Code"). Docs: https://code.claude.com/docs/en/monitoring-usage.
const (
	MetricClaudeSessionCount     = "claude_code.session.count"
	MetricClaudeTokenUsage       = "claude_code.token.usage"
	MetricClaudeCostUsage        = "claude_code.cost.usage"
	MetricClaudeActiveTime       = "claude_code.active_time.total"
	MetricClaudeLinesOfCode      = "claude_code.lines_of_code.count"
	MetricClaudeCommitCount      = "claude_code.commit.count"
	MetricClaudePullRequests     = "claude_code.pull_request.count"
	MetricClaudeEditToolDecision = "claude_code.code_edit_tool.decision"
)

// The Claude Code events the rollups use.
const (
	EventClaudeUserPrompt = "claude_code.user_prompt"
	EventClaudeAPIRequest = "claude_code.api_request"
	EventClaudeToolResult = "claude_code.tool_result"
	EventClaudeAPIError   = "claude_code.api_error"
)

// The Codex metrics the rollups use, named in codex-rs/otel/src/metrics/names.rs.
const (
	MetricCodexTurnTokenUsage = "codex.turn.token_usage"
	MetricCodexTurnCost       = "codex.turn.cost_microusd"
	MetricCodexTurnDuration   = "codex.turn.e2e_duration_ms"
	MetricCodexTurnTTFT       = "codex.turn.ttft.duration_ms"
	MetricCodexToolCall       = "codex.tool.call"
	MetricCodexToolCallTime   = "codex.tool.call.duration_ms"
)

// The Codex events the rollups use.
const (
	EventCodexConversationStarts = "codex.conversation_starts"
	EventCodexAPIRequest         = "codex.api_request"
	EventCodexSSEEvent           = "codex.sse_event"
	EventCodexUserPrompt         = "codex.user_prompt"
	EventCodexToolDecision       = "codex.tool_decision"
	EventCodexToolResult         = "codex.tool_result"
)

// Name prefixes of the two providers' metrics and events.
const (
	PrefixClaude = "claude_code."
	PrefixCodex  = "codex."
)

// The attributes the receiver deletes before it aggregates or forwards anything (metrics.md, "Redaction").
const (
	// The identity attributes. Claude Code's records carry user.email, user.id, user.account_id,
	// user.account_uuid and organization.id, and the whole of both namespaces is identity, so the receiver
	// deletes every key in them, which is a superset of the four the spec names.
	AttrUserEmail       = "user.email"
	AttrUserAccountUUID = "user.account_uuid"
	AttrUserAccountID   = "user.account_id"
	AttrOrganizationID  = "organization.id"
	PrefixUser          = "user."
	PrefixOrganization  = "organization."

	// The content attributes of log records. Codex logs tool arguments and an output preview on
	// codex.tool_result whatever log_user_prompt says (codex-rs/otel/src/tool_result.rs).
	AttrPrompt           = "prompt"
	AttrArguments        = "arguments"
	AttrOutput           = "output"
	AttrLastAgentMessage = "last_agent_message"
	// SuffixBody marks every attribute whose name ends in _body.
	SuffixBody = "_body"

	// AttrPromptLength and AttrSuccess are kept.
	AttrPromptLength = "prompt_length"
	AttrSuccess      = "success"
)
