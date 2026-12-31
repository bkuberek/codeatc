package protocol

import (
	"errors"
	"fmt"
)

// UsageSession is the data of usage.session: cumulative counters of one session generation. atcd sends
// it at most once every 60 seconds while the counters change, and once when the generation ends. Cost
// is an API-equivalent estimate, never billing; it is absent when the model's price is unknown. Provider is the
// session's, so that atcd can tag the counters with that provider's login; the console labels the row with the provider
// of the session it names, and an older atcd leaves it out.
type UsageSession struct {
	Provider            string   `json:"provider,omitempty"`
	SubscriptionKey     string   `json:"subscription_key,omitempty"`
	PlanType            string   `json:"plan_type,omitempty"`
	Generation          int      `json:"generation"`
	Model               string   `json:"model,omitempty"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	ReasoningTokens     int64    `json:"reasoning_tokens"`
	ContextTokens       *int64   `json:"context_tokens,omitempty"`
	CostUSD             *float64 `json:"cost_usd,omitempty"`
	Source              string   `json:"source"`
	// ContextUsedTokens, ContextWindowTokens and ContextPct are how full the session's context window is, as the
	// provider counts it (metrics.md, "Context use"). All three are absent when the window is unknown, and never 0.
	ContextUsedTokens   *int64   `json:"context_used_tokens,omitempty"`
	ContextWindowTokens *int64   `json:"context_window_tokens,omitempty"`
	ContextPct          *float64 `json:"context_pct,omitempty"`
}

// Validate requires the generation, non-negative counters, a known source, and a known provider when there is one.
func (u UsageSession) Validate() error {
	if err := ValidateSubscription(u.SubscriptionKey, u.PlanType); err != nil {
		return err
	}
	switch {
	case u.Provider != "" && !ValidProvider(u.Provider):
		return errors.New("provider is claude or codex")
	case u.Generation < 1:
		return errors.New("generation is at least 1")
	case u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadTokens < 0 || u.CacheCreationTokens < 0 || u.ReasoningTokens < 0:
		return errors.New("token counters are not negative")
	case u.ContextTokens != nil && *u.ContextTokens < 0:
		return errors.New("context_tokens is not negative")
	case u.CostUSD != nil && *u.CostUSD < 0:
		return errors.New("cost_usd is not negative")
	case u.ContextUsedTokens != nil && *u.ContextUsedTokens < 0:
		return errors.New("context_used_tokens is not negative")
	case u.ContextWindowTokens != nil && *u.ContextWindowTokens <= 0:
		return errors.New("context_window_tokens is positive")
	case u.ContextPct != nil && (*u.ContextPct < 0 || *u.ContextPct > 100):
		return errors.New("context_pct is from 0 to 100")
	case !oneOf(u.Source, UsageSourceTranscript, UsageSourceOTel, UsageSourceCCUsage):
		return errors.New("source is transcript, otel or ccusage")
	}
	return nil
}

// UsageWindow is the data of usage.window: one subscription window reading. The event's occurred_at is
// the reading's observed_at. Times in the payload are epoch milliseconds; atcd converts the epoch
// seconds and RFC 3339 strings its sources carry. A window that is absent from a source is not
// reported, never reported as 0%.
type UsageWindow struct {
	SubscriptionKey string  `json:"subscription_key,omitempty"`
	Provider        string  `json:"provider"`
	WindowName      string  `json:"window_name"`
	UsedPct         float64 `json:"used_pct"`
	ResetsAt        int64   `json:"resets_at,omitempty"`
	WindowMinutes   int     `json:"window_minutes,omitempty"`
	PlanType        string  `json:"plan_type,omitempty"`
	Source          string  `json:"source"`
}

// Validate requires the provider, the window name, a percentage from 0 to 100 and a known source.
func (u UsageWindow) Validate() error {
	if err := ValidateSubscription(u.SubscriptionKey, u.PlanType); err != nil {
		return err
	}
	switch {
	case !ValidProvider(u.Provider):
		return errors.New("provider is claude or codex")
	case !ValidWindowName(u.WindowName):
		return errors.New("window_name is 1 to 32 lowercase letters, digits or underscores")
	case u.UsedPct < 0 || u.UsedPct > 100:
		return errors.New("used_pct is from 0 to 100")
	case u.ResetsAt < 0 || u.WindowMinutes < 0:
		return errors.New("resets_at and window_minutes are not negative")
	case !oneOf(u.Source, WindowSourceStatusline, WindowSourceCodex):
		return errors.New("source is statusline or codex_token_count")
	}
	return nil
}

// WindowNameFor names a window by its duration in minutes, never by its position in the source
// (metrics.md, "Window names").
func WindowNameFor(minutes int) string {
	switch minutes {
	case 300:
		return "five_hour"
	case 10080:
		return "weekly"
	}
	return fmt.Sprintf("m%d", minutes)
}

// The keys of UsageMinute.Detail that the console charts read (data-model.md, "Usage snapshots"). Values
// are numbers, or objects of numbers for the by-key counters.
const (
	DetailLinesAdded     = "lines_added"
	DetailLinesRemoved   = "lines_removed"
	DetailCommits        = "commits"
	DetailPullRequests   = "pull_requests"
	DetailEditAccepted   = "edit_accepted"
	DetailEditRejected   = "edit_rejected"
	DetailToolCalls      = "tool_calls"
	DetailErrorsByStatus = "errors_by_status"
	DetailRequestMsSum   = "request_ms_sum"
	DetailTurnMsSum      = "turn_ms_sum"
	DetailTTFTMsSum      = "ttft_ms_sum"
	// DetailTurnCount and DetailTTFTCount are the numbers of turns and first tokens behind DetailTurnMsSum and
	// DetailTTFTMsSum, so the console can show averages (metrics.md, "Console charts").
	DetailTurnCount = "turn_count"
	DetailTTFTCount = "ttft_count"
)

// UsageMinute is the data of usage.minute: one rollup per session, model and UTC minute. Alternatively
// it is a dropped marker, {"dropped": true, "minute_at": ...}, that replaces a rollup atcd discarded
// from its journal; the marker keeps the rollup's seq and ID so the sequence stays gapless.
type UsageMinute struct {
	SubscriptionKey     string         `json:"subscription_key,omitempty"`
	PlanType            string         `json:"plan_type,omitempty"`
	MinuteAt            int64          `json:"minute_at"`
	Dropped             bool           `json:"dropped,omitempty"`
	Provider            string         `json:"provider,omitempty"`
	ProviderSessionID   string         `json:"provider_session_id,omitempty"`
	Generation          int            `json:"generation,omitempty"`
	ProjectID           string         `json:"project_id,omitempty"`
	Model               string         `json:"model,omitempty"`
	InputTokens         int64          `json:"input_tokens,omitempty"`
	OutputTokens        int64          `json:"output_tokens,omitempty"`
	CacheReadTokens     int64          `json:"cache_read_tokens,omitempty"`
	CacheCreationTokens int64          `json:"cache_creation_tokens,omitempty"`
	ReasoningTokens     int64          `json:"reasoning_tokens,omitempty"`
	CostUSD             *float64       `json:"cost_usd,omitempty"`
	ActiveMs            int64          `json:"active_ms,omitempty"`
	RequestCount        int            `json:"request_count,omitempty"`
	ErrorCount          int            `json:"error_count,omitempty"`
	Detail              map[string]any `json:"detail,omitempty"`
}

// minuteMs is the length of the rollup bucket.
const minuteMs = 60_000

// Validate requires a minute boundary, and for a rollup a provider; a marker holds nothing else.
func (u UsageMinute) Validate() error {
	if err := ValidateSubscription(u.SubscriptionKey, u.PlanType); err != nil {
		return err
	}
	if u.MinuteAt < 1 || u.MinuteAt%minuteMs != 0 {
		return errors.New("minute_at is the start of a UTC minute in epoch milliseconds")
	}
	if u.Dropped {
		if !u.onlyMarker() {
			return errors.New("a dropped marker holds only dropped and minute_at")
		}
		return nil
	}
	switch {
	case !ValidProvider(u.Provider):
		return errors.New("provider is claude or codex")
	case u.Generation < 0:
		return errors.New("generation is not negative")
	case u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadTokens < 0 || u.CacheCreationTokens < 0 || u.ReasoningTokens < 0:
		return errors.New("token counters are not negative")
	case u.ActiveMs < 0 || u.RequestCount < 0 || u.ErrorCount < 0:
		return errors.New("active_ms, request_count and error_count are not negative")
	case u.CostUSD != nil && *u.CostUSD < 0:
		return errors.New("cost_usd is not negative")
	}
	return nil
}

// onlyMarker says whether every field but the marker's own is empty.
func (u UsageMinute) onlyMarker() bool {
	return u.SubscriptionKey == "" && u.PlanType == "" && u.Provider == "" && u.ProviderSessionID == "" && u.Generation == 0 && u.ProjectID == "" && u.Model == "" &&
		u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 && u.CacheCreationTokens == 0 &&
		u.ReasoningTokens == 0 && u.CostUSD == nil && u.ActiveMs == 0 && u.RequestCount == 0 && u.ErrorCount == 0 &&
		len(u.Detail) == 0
}
