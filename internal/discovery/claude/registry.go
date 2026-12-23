// Package claude parses the files Claude Code writes: the registry file per live process in
// ~/.claude/sessions/ and the append-only transcript of each session (session-discovery.md, "Claude Code
// sources"). Every format is undocumented, so each parser decodes into typed structs, rejects a record
// with a missing required field or a wrong type, and ignores what it does not know ("Format drift").
package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Registry statuses (session-discovery.md, "Claude Code sources").
const (
	StatusIdle    = "idle"
	StatusBusy    = "busy"
	StatusShell   = "shell"
	StatusWaiting = "waiting"
)

// The waitingFor values of a waiting status: an open permission prompt, and a request for the person's input.
// Claude Code 2.1.346 holds these two, next to each other, and no other (session-discovery.md, "Claude Code
// sources").
const (
	WaitingPermission = "permission prompt"
	WaitingInput      = "input needed"
)

// Registry is ~/.claude/sessions/<pid>.json. Only the fields discovery uses are decoded; bridgeSessionId,
// asksForConvertedSkills and the rest are ignored.
type Registry struct {
	PID                 int      `json:"pid"`
	SessionID           string   `json:"sessionId"`
	CWD                 string   `json:"cwd"`
	StartedAt           int64    `json:"startedAt"`
	ProcStart           string   `json:"procStart"`
	Version             string   `json:"version"`
	Kind                string   `json:"kind"`
	Entrypoint          string   `json:"entrypoint"`
	PIDDomain           string   `json:"pidDomain"`
	Name                string   `json:"name"`
	NameSource          string   `json:"nameSource"`
	Tmux                string   `json:"tmux"`
	Status              string   `json:"status"`
	WaitingFor          string   `json:"waitingFor"`
	StatusUpdatedAt     int64    `json:"statusUpdatedAt"`
	UpdatedAt           int64    `json:"updatedAt"`
	MessagingSocketPath string   `json:"messagingSocketPath"`
	PeerProtocol        int      `json:"peerProtocol"`
	PeerFeatures        []string `json:"peerFeatures"`
	// CrossSessionInbound is the session's setting for messages from other sessions: allow, hold or refuse.
	// None of the tested versions writes it into the registry; it is read when a version does.
	CrossSessionInbound string `json:"crossSessionInbound"`
}

// ErrRejected wraps the reason a registry file was refused.
var ErrRejected = errors.New("registry rejected")

// RejectReason names the reason a parser refused a record, for the counter atcd.parse_rejects.
type RejectReason string

// The reasons a registry file is rejected.
const (
	RejectNotJSON      RejectReason = "not_json"
	RejectBadType      RejectReason = "bad_type"
	RejectMissingField RejectReason = "missing_field"
	RejectTooLarge     RejectReason = "too_large"
)

// Rejection says why a record was refused.
type Rejection struct {
	Reason RejectReason
	Detail string
}

func (r *Rejection) Error() string { return fmt.Sprintf("%v: %s: %s", ErrRejected, r.Reason, r.Detail) }

func (r *Rejection) Unwrap() error { return ErrRejected }

// MaxRegistryBytes bounds a registry file; a real one is under 2 KiB.
const MaxRegistryBytes = 256 << 10

// ParseRegistry decodes a registry file and checks its required fields: pid, sessionId, cwd and procStart.
func ParseRegistry(data []byte) (Registry, error) {
	if len(data) > MaxRegistryBytes {
		return Registry{}, &Rejection{RejectTooLarge, "the file is over 256 KiB"}
	}
	var r Registry
	if err := json.Unmarshal(data, &r); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return Registry{}, &Rejection{RejectBadType, fmt.Sprintf("field %s is not a %s", typeErr.Field, typeErr.Type)}
		}
		return Registry{}, &Rejection{RejectNotJSON, "the file is not a JSON object"}
	}
	switch {
	case r.PID < 1:
		return Registry{}, &Rejection{RejectMissingField, "pid"}
	case r.SessionID == "":
		return Registry{}, &Rejection{RejectMissingField, "sessionId"}
	case r.CWD == "":
		return Registry{}, &Rejection{RejectMissingField, "cwd"}
	case r.ProcStart == "":
		return Registry{}, &Rejection{RejectMissingField, "procStart"}
	}
	return r, nil
}

var registryName = regexp.MustCompile(`^(\d+)\.json$`)

// RegistryPID reads the PID out of a registry file name. A name that is not `<pid>.json` is not a registry
// file: `<pid>.<hex>.key` files, temporary files and anything else are skipped by name, and are never opened.
func RegistryPID(name string) (int, bool) {
	m := registryName.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	pid, err := strconv.Atoi(m[1])
	return pid, err == nil && pid > 0
}

// IsKeyFile says whether a name is one of the session key files that discovery never opens.
func IsKeyFile(name string) bool { return strings.HasSuffix(name, ".key") }

// EncodeProjectDir encodes a working directory as Claude Code names its project folder under
// ~/.claude/projects: every character that is not a letter or a digit becomes a hyphen.
func EncodeProjectDir(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}
