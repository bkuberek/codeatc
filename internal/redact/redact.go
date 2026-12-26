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
	{kind: "anthropic_key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{kind: "openai_key", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{32,}`)},
	{kind: "github_token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,})`)},
	{kind: "gitlab_token", re: regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`)},
	{kind: "slack_token", re: regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{20,}`)},
	{kind: "aws_access_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA)[A-Z0-9]{16}\b`)},
	{kind: "google_api_key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{kind: "stripe_key", re: regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{20,}`)},
	{kind: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{kind: "join_string", re: regexp.MustCompile(`\blab-join-1\.[A-Za-z0-9_-]{16,}`)},
	// The owner token is 64 hexadecimal characters. A machine credential is 43 base64url characters, which no
	// pattern can tell from a long word, so only a join string (which holds one) and a Bearer header are caught.
	{kind: "hex_secret", re: regexp.MustCompile(`\b[0-9a-fA-F]{64}\b`)},
	{kind: "bearer_token", re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/=-]{20,})`), group: 1},
	{kind: "assignment", re: regexp.MustCompile(
		`(?i)\b(?:[a-z0-9_-]*(?:api[_-]?key|secret|token|passw(?:or)?d|credential|private[_-]?key)[a-z0-9_-]*)\s*[:=]\s*["']?([^\s"',;]{12,})`), group: 1, skip: allDigits},
}

// Text replaces what looks like a credential with a placeholder naming its kind, and says whether it replaced
// anything. Text with no match comes back as it was.
func Text(body string) (string, bool) {
	out, changed := body, false
	for _, r := range redactions {
		if !r.re.MatchString(out) {
			continue
		}
		replaced := r.re.ReplaceAllStringFunc(out, func(match string) string {
			placeholder := strings.Replace(placeholderFormat, "%s", r.kind, 1)
			if r.group == 0 {
				return placeholder
			}
			sub := r.re.FindStringSubmatch(match)
			if len(sub) <= r.group || sub[r.group] == "" || strings.HasPrefix(sub[r.group], "[redacted:") ||
				(r.skip != nil && r.skip(sub[r.group])) {
				return match
			}
			return strings.Replace(match, sub[r.group], placeholder, 1)
		})
		if replaced != out {
			out, changed = replaced, true
		}
	}
	return out, changed
}
