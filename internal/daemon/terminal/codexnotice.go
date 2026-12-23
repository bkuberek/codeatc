package terminal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The PostToolUse hook that tells a busy Codex worker that atc messages wait for it (terminal.md, "Launch
// command"; messaging.md, "Waiting messages"). Codex delivers a queued message only when the turn ends, so the hook
// runs `atc inbox --codex-hook` after every tool call, and that prints a notice when a message that no notice named
// waits. The hook and the trust Codex asks for it are given to the one process with -c, as the folder trust is:
// nothing is written to ~/.codex.
const (
	// noticeHookTimeout is the hook's timeout in seconds. `atc inbox --codex-hook` gives up on atcd after 2.
	noticeHookTimeout = 5
	// noticeHookKey is the key Codex gives the first PostToolUse hook of the -c layer in hooks.state: the
	// layer's synthetic path, the event, and the indexes of the group and of the handler.
	noticeHookKey = "/<session-flags>/config.toml:post_tool_use:0:0"
)

// minNoticeCodex is the first Codex release whose hook identity, trust key and -c trust layer atcd's hash was
// checked against (0.172.0, here and in the sources of 0.177.0, 0.179.0 and 0.180.0-alpha.22). An older or
// unknown version gets no hook, because a hook Codex does not take as trusted stops the start at "Hooks need
// review".
var minNoticeCodex = [3]int{0, 172, 0}

// codexNotice returns the -c argument that installs the notice hook and trusts it, or nil when the hook is left
// out: no atc binary, a Codex older than minNoticeCodex, or a path a command or a TOML string cannot hold as is.
func codexNotice(atc, codexVersion string) []string {
	if atc == "" || !atLeast(codexVersion, minNoticeCodex) || strings.ContainsFunc(atc, unsafeRune) || strings.Contains(atc, "'") {
		return nil
	}
	command := "'" + atc + "' inbox --codex-hook"
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(command)
	return []string{"-c", `hooks={PostToolUse=[{hooks=[{type="command",command="` + quoted + `",timeout=` +
		strconv.Itoa(noticeHookTimeout) + `}]}],state={"` + noticeHookKey + `"={trusted_hash="` + noticeHookHash(command) + `"}}}`}
}

// unsafeRune is a character the hook's path may not hold: a control character, or one that Codex's JSON and Go's
// would write differently in the hash.
func unsafeRune(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }

// noticeHookHash is the hash Codex trusts the hook by: SHA-256 of the hook's normalized identity (its event, and its
// group with the one handler), as JSON with sorted keys and no spaces. Codex 0.172's
// hooks/src/engine/discovery.rs (hook_hash) and config/src/fingerprint.rs (version_for_toml) compute it; the
// handler's fields that are unset are left out, and async is written.
func noticeHookHash(command string) string {
	identity := map[string]any{
		"event_name": "post_tool_use",
		"hooks": []map[string]any{{
			"async": false, "command": command, "timeout": noticeHookTimeout, "type": "command",
		}},
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(identity)
	sum := sha256.Sum256(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// atLeast says a version such as "0.179.0" is at least floor. A version that does not start with three numbers is
// not.
func atLeast(version string, floor [3]int) bool {
	core, _, _ := strings.Cut(version, "-")
	parts := strings.Split(core, ".")
	if len(parts) < 3 {
		return false
	}
	for i := range 3 {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return false
		}
		if n != floor[i] {
			return n > floor[i]
		}
	}
	return true
}

// What a Codex screen shows at its start (Codex 0.172.0): the dialog that a hook it does not trust raises, and the
// footer of the composer. The composer shows first, idle or working, and the dialog about a second later, over it.
const (
	hookReviewText = "Hooks need review"
	composerText   = "? for shortcuts"
	// hookReviewPoll is how often the screen is read while the start is watched.
	hookReviewPoll = 250 * time.Millisecond
	// hookReviewTries is how many times Escape is pressed on a dialog that stays.
	hookReviewTries = 3
)

// skipHookReview watches the screen of a Codex launch that carries the notice hook, until deadline. When Codex did
// not take the hook as trusted (a release that hashes hooks differently), it stops at "Hooks need review", which no
// one answers in an unattended worker. atcd then presses Escape, which skips the review: the session goes on in the
// same process, its prompt included, and the hook does not run. It returns whether it did, once the composer shows
// again. With quiet above zero it also returns, false, when the composer has shown that long with no dialog.
func (h *Handler) skipHookReview(ctx context.Context, item protocol.LaunchItem, name string, deadline time.Time, quiet time.Duration) bool {
	pressed := 0
	var composerSince time.Time
	for now := h.cfg.Now(); now.Before(deadline); now = h.cfg.Now() {
		screen, err := h.console.Capture(ctx, name)
		if err != nil {
			return pressed > 0 // the pane is gone or unreadable: the start watch reports a process that died
		}
		review, composer := strings.Contains(screen, hookReviewText), strings.Contains(screen, composerText)
		switch {
		case review && pressed < hookReviewTries:
			if pressed == 0 {
				h.cfg.Logger.Warn("codex hook trust did not match; launched without the mid-turn notice", "lane", item.LaneID)
			}
			if err := h.console.Keys(ctx, name, "Escape"); err != nil {
				h.cfg.Logger.Warn("the hook review of a Codex launch could not be skipped", "lane", item.LaneID, "error", err)
			}
			pressed++
		case !review && composer && pressed > 0:
			return true
		case !review && composer:
			if composerSince.IsZero() {
				composerSince = now
			}
			if quiet > 0 && now.Sub(composerSince) >= quiet {
				return false
			}
		}
		if !h.sleep(ctx, hookReviewPoll) {
			break
		}
	}
	return pressed > 0
}
