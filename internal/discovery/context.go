package discovery

import (
	"math"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// How full a session's context window is (metrics.md, "Context use"). The window and the share are the
// provider's own accounting, and a session whose window is not known has none, never 0%.
const (
	// claudeWindow and claudeLongWindow are the context windows of Claude models, used when the status line
	// has not reported the session's window size.
	claudeWindow     = 200_000
	claudeLongWindow = 1_000_000
	// codexBaselineTokens is the part of Codex's window that its own status line leaves out of both the used
	// tokens and the window: the fixed prompt every request carries.
	codexBaselineTokens = 12_000
)

// claudeLongWindowModels are the models whose context window is 1M without the "[1m]" suffix. Claude Code
// 2.1.332 and 2.1.346 report context_window_size 1000000 for "claude-opus-5-5".
var claudeLongWindowModels = []string{"claude-opus-5-5", "claude-sonnet-5-5"}

// ContextReading is the context window the Claude status line reported for a session.
type ContextReading struct {
	// WindowTokens is context_window_size; 0 when the file did not carry it.
	WindowTokens int64
	// UsedPct is used_percentage, or negative when the file did not carry it.
	UsedPct float64
	// UsedTokens is the input, cache read and cache creation tokens of current_usage, the request the status
	// line last showed; 0 when the file did not carry it.
	UsedTokens int64
	// At is when the status line wrote the file; zero when unknown.
	At time.Time
}

// contextUse is how many tokens a session holds in its context window, of how many, and the share.
type contextUse struct {
	used, window int64
	pct          float64
}

func (c contextUse) known() bool { return c.window > 0 }

// overfull says the sources disagree: more tokens are held than the window has room for. The share is then
// clamped to 100%.
func (c contextUse) overfull() bool { return c.known() && c.used > c.window }

// claudeModelWindow is the context window of a Claude model by its id: 1M for an id marked "[1m]" or of a
// model whose default window is 1M, else 200k. A provider prefix or a date suffix does not change it.
func claudeModelWindow(model string) int64 {
	if strings.Contains(model, "[1m]") {
		return claudeLongWindow
	}
	for _, family := range claudeLongWindowModels {
		if strings.Contains(model, family) {
			return claudeLongWindow
		}
	}
	return claudeWindow
}

// claudeRequest is the newest request of a Claude transcript: its context tokens, when it was written, and the
// session's model.
type claudeRequest struct {
	used  int64
	at    time.Time
	model string
}

// claudeContext derives the context use of a Claude session. The status line drop file is preferred: its
// window size, and its current_usage when the file was written no earlier than the transcript's newest request.
// Otherwise the tokens are the transcript's newest request (its input and cache tokens) and the window the
// model's, or 1M when the session holds more than 200k tokens, which only a 1M window can. A status line
// percentage stands in when there are no tokens. A session with neither tokens nor a percentage has no
// context use.
func claudeContext(req claudeRequest, status *ContextReading) contextUse {
	used, window := req.used, claudeModelWindow(req.model)
	if status != nil && status.WindowTokens > 0 {
		window = status.WindowTokens
	} else if used > window {
		window = claudeLongWindow
	}
	if status != nil && status.UsedTokens > 0 && (used <= 0 || !status.At.Before(req.at)) {
		used = status.UsedTokens
	}
	if used <= 0 {
		if status == nil || status.UsedPct < 0 {
			return contextUse{}
		}
		used = int64(math.Round(status.UsedPct * float64(window) / 100))
	}
	return contextUse{used: used, window: window, pct: clampPct(float64(used) / float64(window) * 100)}
}

// codexContext derives the context use of a Codex thread the way Codex's status line does: the tokens of the
// last request (its total_tokens) against model_context_window, both less the baseline. The tokens shown are
// the raw ones.
func codexContext(info *codex.TokenInfo) contextUse {
	if info == nil || info.ModelContextWindow <= codexBaselineTokens {
		return contextUse{}
	}
	used := info.Last.TotalTokens
	if used <= 0 {
		used = info.Last.InputTokens + info.Last.OutputTokens
	}
	if used <= 0 {
		return contextUse{}
	}
	window := info.ModelContextWindow
	inContext := max(used-codexBaselineTokens, 0)
	return contextUse{used: used, window: window, pct: clampPct(float64(inContext) / float64(window-codexBaselineTokens) * 100)}
}

// clampPct limits a share to 0..100 and keeps two decimals, the precision the store holds.
func clampPct(p float64) float64 {
	return math.Round(min(max(p, 0), 100)*100) / 100
}

// checkContext logs once, while it lasts, a context use whose sources disagree: more tokens than the window
// holds. The share is clamped to 100%, so the console never shows more; the line names the numbers to check.
func (e *Engine) checkContext(r *record) {
	c := r.usageNow.ctx
	if !c.overfull() {
		r.ctxOverLogged = false
		return
	}
	if r.ctxOverLogged {
		return
	}
	r.ctxOverLogged = true
	e.log.Warn("context use holds more tokens than its window; shown as 100%", "lane", r.laneID, "provider", r.provider,
		"model", r.usageNow.model, "used_tokens", c.used, "window_tokens", c.window)
}

// contextMissing says why a session that has lived for ContextUnknownAfter has no context use, "" when it has
// one or the reason is that its files are still being read. Both CLIs report usage, so a reason here is a gap
// in a source to fix; it becomes the warning context_unknown and one log line.
func (e *Engine) contextMissing(r *record) string {
	if r.usageNow.ctx.known() || e.now.Sub(r.firstSeen) < e.iv.ContextUnknownAfter {
		return ""
	}
	if r.provider == protocol.ProviderClaude {
		t := e.transcripts[r.psid]
		switch {
		case r.psid == "":
			return "no provider session is bound"
		case t == nil || t.scan == nil:
			return "no transcript"
		case !t.scan.complete:
			return ""
		}
		return "the transcript has no assistant request, and the status line has no reading"
	}
	if len(r.sess.Threads) == 0 {
		return "no rollout thread"
	}
	th := e.threads[r.sess.Threads[0]]
	switch {
	case th == nil || th.state == nil || th.state.Tokens == nil:
		return "the rollout has no token_count with info"
	case th.state.Tokens.ModelContextWindow <= codexBaselineTokens:
		return "the token_count has no model_context_window"
	}
	return "the token_count has no usage for the last request"
}
