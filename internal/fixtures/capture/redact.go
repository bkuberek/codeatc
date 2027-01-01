// Package capture is the Go port of the interim Python tool of spike S2: `atcd fixtures capture`, which
// copies the files of one session, redacts them by allowlist, and writes a fixture case
// (session-discovery.md, "Test fixtures"). Only allowlisted keys keep their values; every other string
// becomes "<redacted>". IDs become deterministic fake UUIDs from an HMAC whose random key is discarded
// after the capture, so joins across the files of a case still work.
package capture

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

// Placeholder replaces every string the allowlist does not keep.
const Placeholder = "<redacted>"

// keepStringKeys are the keys whose string values are kept as they are.
var keepStringKeys = set(
	"type", "status", "kind", "entrypoint", "pidDomain", "nameSource", "version", "cli_version", "source", "originator", "model", "effort",
	"stop_reason", "role", "peerFeatures", "plan_type", "waitingFor", "subtype", "level", "start_reason", "end_reason", "reasoning_effort",
	"approval_policy", "sandbox_policy", "mode", "service_tier", "limit_id", "limit_name",
)

// keepSubtrees are the keys under which short identifier strings are kept: usage and rate-limit fields.
var keepSubtrees = set("usage", "rate_limits", "total_token_usage", "last_token_usage", "info")

// forbiddenKeys are the keys whose strings never survive, whatever they hold.
var forbiddenKeys = set("text", "content", "prompt", "arguments", "output", "last_agent_message", "base_instructions", "input", "thinking", "signature", "message_text")

var idKeys = set(
	"id", "sessionId", "uuid", "parentUuid", "requestId", "thread_id", "turn_id", "parent_thread_id", "client_id", "leafUuid", "promptId",
	"logicalParentUuid", "tool_use_id", "call_id", "agentId", "bridgeSessionId", "conversation_id",
)

var pathKeys = set("cwd", "messagingSocketPath", "path", "file_path", "transcript_path", "agent_path", "workdir", "rollout_path", "cwd_path")

// timeMsKeys and timeSecKeys hold numbers that are times, in epoch milliseconds and seconds, whole or
// fractional. They shift by the one constant of a capture, digit for digit (shiftNumber): a time left as it was
// gives away the capture date and, next to a shifted ISO time, the shift. Claude Code 2.1.353 added
// sessionSince and formerNames[].until to the registry after a /clear, and a transcript's queued messages
// carry sentAtMs. started_at and completed_at are the seconds of a Codex task, and create_time the fractional
// seconds of a Codex message's metadata; the interim tool left them as they were. The redaction check refuses
// a number that looks like an epoch time under any other key (check.go).
var (
	timeMsKeys  = set("startedAt", "updatedAt", "statusUpdatedAt", "nameSince", "sessionSince", "until", "completed_at_ms", "started_at_ms", "sentAtMs")
	timeSecKeys = set("resets_at", "started_at", "completed_at", "create_time")
)

var (
	uuidRe       = regexp.MustCompile(`\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	prefixedIDRe = regexp.MustCompile(`\b(msg|req|toolu|call|resp|rs|fc|session)_[A-Za-z0-9]{8,}\b`)
	isoRe        = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)
	safeTokenRe  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)
	tmuxTargetRe = regexp.MustCompile(`^(.*):(@\d+)\.(%\d+)$`)
)

// systemDirs are path components that name no one: they stay in a redacted path.
var systemDirs = set("", "tmp", "private", "var", "opt", "usr", "cc-socks", "folders", "run", "user", "proc")

// keptSockets are tmux socket names that identify nothing and that the discovery rules depend on.
var keptSockets = set("default", "codeatc", "lab-console", "lab-console-pilot")

func set(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, i := range items {
		m[i] = true
	}
	return m
}

// Redactor redacts the files of one capture run. Its key is random unless the caller gives one, and it is
// never written anywhere.
type Redactor struct {
	key     []byte
	home    string
	shiftMs int64
	tokens  map[string]string
}

// NewRedactor returns a redactor for a home directory. A nil key means a random one. Times shift by
// shiftDays days, which keeps the weekday and the time of day.
func NewRedactor(key []byte, home string, shiftDays int) (*Redactor, error) {
	if key == nil {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("random key: %w", err)
		}
	}
	return &Redactor{key: key, home: strings.TrimRight(home, "/"), shiftMs: int64(shiftDays) * 86_400_000, tokens: map[string]string{}}, nil
}

func (r *Redactor) mac(value string) string {
	h := hmac.New(sha256.New, r.key)
	h.Write([]byte(value))
	return hex.EncodeToString(h.Sum(nil))
}

// FakeUUID returns the deterministic fake UUID of a value.
func (r *Redactor) FakeUUID(value string) string {
	h := r.mac(value)
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

// FakeULID returns the deterministic fake ULID of a value, for a lane or launch ID.
func (r *Redactor) FakeULID(value string) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	sum, _ := hex.DecodeString(r.mac("ulid:" + value))
	out := make([]byte, 26)
	for i := range out {
		out[i] = alphabet[int(sum[i%len(sum)])&31]
	}
	out[0] = alphabet[int(sum[0])&7]
	return string(out)
}

func (r *Redactor) pathToken(component string) string {
	if t, ok := r.tokens[component]; ok {
		return t
	}
	t := "p" + r.mac("path:" + component)[:6]
	r.tokens[component] = t
	return t
}

// Path redacts a path: the home directory becomes /home/user, a path component becomes a token of its own,
// and the names of system directories and numbered files stay. A number of eight digits or more, such as the
// session number of a scratch directory, becomes a fake number of the same length.
func (r *Redactor) Path(value string) string {
	switch {
	case r.home != "" && (value == r.home || strings.HasPrefix(value, r.home+"/")):
		rest := strings.Trim(strings.TrimPrefix(value, r.home), "/")
		parts := []string{"/home/user"}
		for _, c := range strings.Split(rest, "/") {
			if c != "" {
				parts = append(parts, r.pathToken(c))
			}
		}
		return strings.Join(parts, "/")
	case strings.HasPrefix(value, "/"):
		var out []string
		for _, c := range strings.Split(value, "/")[1:] {
			stem, ext, hasExt := strings.Cut(c, ".")
			switch {
			case isDigits(stem) && len(stem) >= longNumber:
				if hasExt {
					out = append(out, r.fakeDigits(stem)+"."+ext)
				} else {
					out = append(out, r.fakeDigits(stem))
				}
			case systemDirs[c] || isDigits(c) || (hasExt && isDigits(stem)):
				out = append(out, c)
			default:
				out = append(out, r.pathToken(c))
			}
		}
		return "/" + strings.Join(out, "/")
	}
	return Placeholder
}

// longNumber is the length from which an all-digit path component is a number of its own, such as the session
// number of a scratch directory under /tmp, rather than a PID, a UID or a terminal: those have at most seven digits
// and stay, because discovery reads them.
const longNumber = 8

// fakeDigits returns the deterministic fake of a long number: as many digits, the first not zero.
func (r *Redactor) fakeDigits(digits string) string {
	sum := r.mac("digits:" + digits)
	out := make([]byte, len(digits))
	for i := range out {
		out[i] = '0' + byte(int(sum[i%len(sum)])%10)
	}
	if out[0] == '0' {
		out[0] = '1'
	}
	return string(out)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// shiftTime moves a time by the capture's constant.
func (r *Redactor) shiftTime(t time.Time) time.Time {
	return t.Add(time.Duration(r.shiftMs) * time.Millisecond)
}

func (r *Redactor) shiftISO(value string) string {
	t, err := time.Parse(time.RFC3339Nano, strings.Replace(value, "Z", "+00:00", 1))
	if err != nil {
		return Placeholder
	}
	return r.shiftTime(t).UTC().Format("2006-01-02T15:04:05.000Z")
}

// ShiftLstart shifts an lstart string; one that does not parse becomes the placeholder.
func (r *Redactor) ShiftLstart(value string) string {
	t, err := proc.ParseLstart(value)
	if err != nil {
		return Placeholder
	}
	return proc.FormatLstart(r.shiftTime(t))
}

// TmuxTarget redacts a registry's tmux field, `<session>:@<window>.%<pane>`: the session name becomes a token.
func (r *Redactor) TmuxTarget(value string) string {
	m := tmuxTargetRe.FindStringSubmatch(value)
	if m == nil {
		return Placeholder
	}
	return r.SessionName(m[1]) + ":" + m[2] + "." + m[3]
}

// SessionName redacts a tmux session name. A managed session's name, `atc-<lane>`, keeps its shape with a fake lane.
func (r *Redactor) SessionName(name string) string {
	for _, prefix := range []string{"atc-", "lab-"} {
		if lane, ok := strings.CutPrefix(name, prefix); ok && len(lane) == 26 {
			return prefix + strings.ToLower(r.FakeULID(strings.ToUpper(lane)))
		}
	}
	return r.pathToken("tmux:" + name)
}

// SocketName redacts the name of a tmux socket, keeping the ones that discovery's rules name.
func (r *Redactor) SocketName(name string) string {
	if keptSockets[name] {
		return name
	}
	return r.pathToken("sock:" + name)
}

func (r *Redactor) redactString(key, value string) string {
	if key == "pidDomain" && strings.HasPrefix(value, "linux:") {
		// linux:<machine-id>:pid:[<pid namespace inode>]
		parts := strings.SplitN(value, ":", 3)
		if len(parts) != 3 {
			return Placeholder
		}
		return "linux:" + r.mac("machine:" + parts[1])[:32] + ":" + parts[2]
	}
	if keepStringKeys[key] {
		return value
	}
	whole := func(re *regexp.Regexp) bool {
		loc := re.FindStringIndex(value)
		return loc != nil && loc[0] == 0 && loc[1] == len(value)
	}
	switch {
	case idKeys[key] || whole(uuidRe) || whole(prefixedIDRe):
		if whole(uuidRe) {
			return r.FakeUUID(value)
		}
		if whole(prefixedIDRe) {
			return prefixedIDRe.ReplaceAllStringFunc(value, func(m string) string {
				prefix, _, _ := strings.Cut(m, "_")
				return prefix + "_fx" + r.mac(m)[:20]
			})
		}
		return "fx_" + r.mac(value)[:24]
	case pathKeys[key]:
		return r.Path(value)
	case key == "procStart":
		// Linux: /proc/<pid>/stat starttime in clock ticks since boot; macOS: UTC lstart.
		if isDigits(value) {
			return value
		}
		return r.ShiftLstart(value)
	case key == "tmux":
		return r.TmuxTarget(value)
	case isoRe.MatchString(value):
		return r.shiftISO(value)
	}
	return Placeholder
}

// Redact redacts a decoded JSON value. key is the key it was found under, and keep says it sits below a
// subtree whose short identifier strings stay.
func (r *Redactor) Redact(v any, key string, keep bool) any {
	switch x := v.(type) {
	case *object:
		subKeep := keep || keepSubtrees[key]
		out := newObject()
		for _, k := range x.keys {
			out.set(k, r.Redact(x.vals[k], k, subKeep))
		}
		return out
	case []any:
		if forbiddenKeys[key] || key == "content" {
			// Content arrays keep one object per block with only its type.
			out := make([]any, len(x))
			for i, b := range x {
				if obj, ok := b.(*object); ok {
					block := newObject()
					typ, has := obj.get("type")
					if !has {
						typ = Placeholder
					}
					block.set("type", typ)
					out[i] = block
				} else {
					out[i] = Placeholder
				}
			}
			return out
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = r.Redact(e, key, keep)
		}
		return out
	case nil, bool:
		return x
	case json.Number:
		switch {
		case timeMsKeys[key]:
			return ShiftNumber(x, r.shiftMs)
		case timeSecKeys[key]:
			return ShiftNumber(x, r.shiftMs/1000)
		}
		return x
	case string:
		if forbiddenKeys[key] {
			return Placeholder
		}
		if keep && !idKeys[key] {
			if isoRe.MatchString(x) {
				return r.shiftISO(x)
			}
			if safeTokenRe.MatchString(x) {
				return x
			}
		}
		return r.redactString(key, x)
	}
	return Placeholder
}

// RedactJSON redacts one JSON document and returns it as compact JSON, or indented when indent is set.
func (r *Redactor) RedactJSON(data []byte, indent string) ([]byte, error) {
	v, err := decodeOrdered(data)
	if err != nil {
		return nil, err
	}
	return encodeOrdered(r.Redact(v, "", false), indent)
}

// RedactJSONL redacts each line of a JSON Lines file. A line that is not JSON becomes {"_unparsable":true}.
func (r *Redactor) RedactJSONL(lines [][]byte) ([]byte, int) {
	var out bytes.Buffer
	n := 0
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		redacted, err := r.RedactJSON(line, "")
		if err != nil {
			redacted = []byte(`{"_unparsable":true}`)
		}
		out.Write(redacted)
		out.WriteByte('\n')
		n++
	}
	return out.Bytes(), n
}

// keepComm says whether the name of a process in an ancestor chain says nothing about the owner's work.
func keepComm(comm string) bool {
	name := strings.ToLower(strings.TrimPrefix(comm, "-"))
	if commAllowlist[name] {
		return true
	}
	for _, marker := range []string{"code helper", "cursor helper", "visual studio code", "jetbrains", "gnome-terminal", "sshd", "tmux"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

var commAllowlist = set(
	"claude", "codex", "node", "tmux", "tmux: server", "login", "launchd", "systemd", "init", "sh", "bash", "zsh", "fish", "dash", "ksh", "tcsh", "csh", "nu",
	"sshd", "sshd-session", "terminal", "iterm2", "ghostty", "wezterm-gui", "wezterm", "kitty", "alacritty", "konsole", "xterm", "tilix", "terminator", "foot",
	"warp", "hyper", "rio", "tabby", "code", "code-insiders", "cursor", "windsurf", "idea", "goland", "pycharm", "webstorm", "clion", "rider", "su", "sudo", "screen",
)

// ProcComm redacts a process name: a known shell, terminal, agent or multiplexer stays, anything else is the
// placeholder.
func ProcComm(comm string) string {
	if keepComm(comm) {
		return comm
	}
	return Placeholder
}

// ShiftNumber adds delta to a JSON number in place, digit for digit: the integer part moves and a fraction stays
// as it was written, so fractional seconds keep their precision and a whole number stays whole. A number written
// with an exponent goes through exact rational arithmetic instead.
func ShiftNumber(n json.Number, delta int64) json.Number {
	s := n.String()
	if !strings.ContainsAny(s, "eE") {
		whole, frac, hasFrac := strings.Cut(s, ".")
		if i, err := strconv.ParseInt(whole, 10, 64); err == nil && !strings.HasPrefix(whole, "-") {
			out := strconv.FormatInt(i+delta, 10)
			if hasFrac {
				out += "." + frac
			}
			return json.Number(out)
		}
	}
	v, ok := new(big.Rat).SetString(s)
	if !ok {
		return n
	}
	out := v.Add(v, new(big.Rat).SetInt64(delta)).FloatString(9)
	out = strings.TrimRight(strings.TrimRight(out, "0"), ".")
	return json.Number(out)
}
