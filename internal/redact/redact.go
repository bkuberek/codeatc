// Package redact takes what looks like a credential out of text before CodeATC stores or sends it (security.md,
// "Secrets in data"): message bodies, and the last lines of a pane that an exit report carries.
package redact

import (
	"regexp"
	"strings"
)

// redaction is one family of credential formats the console takes out of a message body before it stores it
// (security.md, "Secrets in data"). Agent instructions forbid putting secrets in messages; this is the net under
// that rule, for the formats that have a recognizable shape. A body is never a place to keep a credential, so a
// false positive costs a word of context and a false negative costs a leaked key.
type redaction struct {
	kind string
	re   *regexp.Regexp
	// group is the submatch that holds the secret itself, when the pattern also matches the words around it. 0
	// replaces the whole match.
	group int
	// skip says a match that looks like a credential is none, such as a number that a word like "token_count"
	// is set to.
	skip func(secret string) bool
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// placeholderFormat is what replaces a secret. It can be longer than a short secret, so the size limit of a
// body is checked again after redaction.
const placeholderFormat = "[redacted:%s]"

var redactions = []redaction{
	{kind: "private_key", re: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`)},
	// An END line that no BEGIN line comes before: the text starts inside a key, as the last lines of a pane do
	// when a key longer than the window scrolled its BEGIN line out. The contiguous base64 lines directly above the
	// END line, which are the key body, go with it; prose above them stays. An END line quoted in a sentence has no
	// such lines, so it takes nothing. A body line may carry a short
	// prefix such as a program's echo (`echo: `), and blank lines may lie between, as a pane prints them.
	// Complete blocks are already replaced by the rule above, so any END line left is one of these.
	{kind: "private_key", re: regexp.MustCompile(`(?m)(?:^(?:[A-Za-z0-9_-]{1,16}: ?)?[A-Za-z0-9+/=]*[ \t]*\r?\n)+(?:[A-Za-z0-9_-]{1,16}: ?)?-----END [A-Z ]*PRIVATE KEY-----`)},
	{kind: "anthropic_key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{kind: "openai_key", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{32,}`)},
	{kind: "github_token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,})`)},
	{kind: "gitlab_token", re: regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`)},
	// Every xox<letter>- token: bot, user, app-level, refresh (xoxe-, and xoxe.xoxp- for a rotated user token)
	// and client (xoxc-) tokens.
	{kind: "slack_token", re: regexp.MustCompile(`\bxox[a-z](?:\.xox[a-z])?-[A-Za-z0-9-]{20,}`)},
	{kind: "aws_access_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA)[A-Z0-9]{16}\b`)},
	// No word boundary after the key: its last character can be a hyphen, after which \b fails before a space.
	{kind: "google_api_key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{kind: "stripe_key", re: regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{20,}`)},
	{kind: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{kind: "join_string", re: regexp.MustCompile(`\blab-join-1\.[A-Za-z0-9_-]{16,}`)},
	// The owner token is 64 hexadecimal characters. A machine credential is 43 base64url characters, which no
	// pattern can tell from a long word, so only a join string (which holds one) and a Bearer header are caught.
	{kind: "hex_secret", re: regexp.MustCompile(`\b[0-9a-fA-F]{64}\b`)},
	{kind: "bearer_token", re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/=-]{20,})`), group: 1},
	// A name that holds secret, token, password or credential, or that ends in a key name (api_key, private_key,
	// secret_key, access_key, signing_key, x-api-key, apiKey: key after api, private, ... as a whole segment, never
	// sort_key, keyboard or a bare Key), quoted or not as JSON and YAML write names, then : or =, then the value,
	// quoted or not.
	{kind: "assignment", re: regexp.MustCompile(
		`(?i)\b[a-z0-9_-]*(?:(?:api|private|secret|access|signing|auth|encryption|master|client|license|ssh|session|service)[_-]?key|secret|token|passw(?:or)?d|credential)[a-z0-9_-]*["']?\s*[:=]\s*["']?([^\s"',;]{12,})`), group: 1, skip: allDigits},
}

// Text replaces what looks like a credential with a placeholder naming its kind, and says whether it replaced
// anything. Text with no match comes back as it was.
func Text(body string) (string, bool) {
	out, changed := body, false
	for _, r := range redactions {
		if replaced := r.apply(out); replaced != out {
			out, changed = replaced, true
		}
	}
	return out, changed
}

// apply replaces every match of r in s. When r names a group, only that group's bytes are replaced, by their
// position in the match: the same text can come earlier in the match, as a name that ends with its own value does.
func (r redaction) apply(s string) string {
	matches := r.re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	placeholder := strings.Replace(placeholderFormat, "%s", r.kind, 1)
	var b strings.Builder
	last, replaced := 0, false
	for _, m := range matches {
		start, end := m[0], m[1]
		if r.group != 0 {
			start, end = m[2*r.group], m[2*r.group+1]
			if start < 0 || start == end {
				continue
			}
			secret := s[start:end]
			if strings.HasPrefix(secret, "[redacted:") || (r.skip != nil && r.skip(secret)) {
				continue
			}
		}
		b.WriteString(s[last:start])
		b.WriteString(placeholder)
		last, replaced = end, true
	}
	if !replaced {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}
