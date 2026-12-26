package protocol

import (
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Checkouts (data-model.md, "Checkout paths"; worker-protocol.md, "Heartbeat" and "On-demand relay WebSocket"):
// atcd reports what is at each repository's path of its registry, and clones one on the owner's request.
const (
	// FeatureCheckouts: the report's checkouts and clone relays.
	FeatureCheckouts = "checkouts"

	RelayClone = "clone"

	FrameCloneProgress = "clone_progress"
	FrameCloneResult   = "clone_result"
)

// The states of a checkout in the report.
const (
	CheckoutReady           = "ready"
	CheckoutMissing         = "missing"
	CheckoutNotRepository   = "not_repository"
	CheckoutDifferentRemote = "different_remote"
	CheckoutUnknown         = "unknown"
)

// MaxCheckouts bounds the report's checkouts.
const MaxCheckouts = 256

// The outcomes of a clone, in a clone_result frame.
const (
	CloneCloned  = "cloned"
	CloneRefused = "refused"
	CloneFailed  = "failed"
)

// Why a clone did not clone (console-api.md, "Projects, approvals and switches").
const (
	CloneReasonExists           = "exists"
	CloneReasonNotRegistered    = "not_registered"
	CloneReasonCredentialsInURL = "credentials_in_url"
	CloneReasonBusy             = "busy"
	CloneReasonGitFailed        = "git_failed"
	CloneReasonTimedOut         = "timed_out"
	CloneReasonRelayLost        = "relay_lost"
	CloneReasonUnreachable      = "machine_unreachable"
)

// The error codes of the clone routes.
const (
	CodeCloneUnsupported = "clone_unsupported"
	CodeCloneInProgress  = "clone_in_progress"
)

// Limits of a clone's frames.
const (
	MaxCloneMessageRunes = 200
	MaxClonePhaseRunes   = 64
)

// CheckoutStatus is what atcd found at one repository's path of its registry.
type CheckoutStatus struct {
	ProjectID    string `json:"project_id"`
	RepositoryID string `json:"repository_id"`
	Path         string `json:"path"`
	State        string `json:"state"`
	// CheckedAgeMs is how long before the measurement atcd looked.
	CheckedAgeMs int64 `json:"checked_age_ms"`
}

// ValidCheckoutState says whether state is one the report gives.
func ValidCheckoutState(state string) bool {
	return oneOf(state, CheckoutReady, CheckoutMissing, CheckoutNotRepository, CheckoutDifferentRemote, CheckoutUnknown)
}

// Validate checks the IDs, the path and the state.
func (c CheckoutStatus) Validate() error {
	switch {
	case !ValidULID(c.ProjectID) || !ValidULID(c.RepositoryID):
		return errors.New("a checkout names its project and repository by ID")
	case !strings.HasPrefix(c.Path, "/") || len(c.Path) > 1024 || !utf8.ValidString(c.Path):
		return errors.New("a checkout's path is absolute, at most 1024 bytes")
	case !ValidCheckoutState(c.State):
		return errors.New("a checkout's state is ready, missing, not_repository, different_remote or unknown")
	case c.CheckedAgeMs < 0:
		return errors.New("checked_age_ms is not negative")
	}
	return nil
}

// RepositoryPath is the path of a repository URL that names it, owner and name with any subgroups, in lowercase
// and without scheme, host, user, password, port or .git: git@github.com:Example/Acme.git and
// https://github.com/example/acme are both example/acme. It is "" for a URL with no such path.
func RepositoryPath(repoURL string) string {
	p := strings.TrimSpace(repoURL)
	if i := strings.Index(p, "://"); i >= 0 {
		u, err := url.Parse(p)
		if err != nil {
			return ""
		}
		p = u.Path
	} else if i := strings.Index(p, ":"); i >= 0 && !strings.HasPrefix(p, "/") {
		p = p[i+1:]
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	p = strings.Trim(p, "/")
	if p == "" {
		return ""
	}
	return strings.ToLower(p)
}

// URLHasCredentials says whether a repository URL may carry a credential: a user or password over HTTP or HTTPS
// (git+https and the like included), a password over any scheme, or a query string, where tokens travel
// (?private_token=...). An scp-style URL (git@host:owner/repo) carries a user name only, which is no secret.
func URLHasCredentials(repoURL string) bool {
	p := strings.TrimSpace(repoURL)
	if !strings.Contains(p, "://") {
		return false
	}
	u, err := url.Parse(p)
	if err != nil {
		return true // unparseable: assume the worst
	}
	if u.RawQuery != "" || u.ForceQuery {
		return true
	}
	if u.User == nil {
		return false
	}
	if _, has := u.User.Password(); has {
		return true
	}
	scheme := strings.ToLower(u.Scheme)
	if i := strings.LastIndex(scheme, "+"); i >= 0 {
		scheme = scheme[i+1:]
	}
	return scheme == "http" || scheme == "https"
}

// CloneProgress is Git's progress while it clones.
type CloneProgress struct {
	Type    string `json:"type"`
	Phase   string `json:"phase"`
	Percent int    `json:"percent"`
}

// NewCloneProgress returns a clone_progress frame.
func NewCloneProgress(phase string, percent int) CloneProgress {
	return CloneProgress{Type: FrameCloneProgress, Phase: phase, Percent: percent}
}

// FrameType implements Frame.
func (CloneProgress) FrameType() string { return FrameCloneProgress }

// Validate checks the phase's length and the percent.
func (p CloneProgress) Validate() error {
	if p.Phase == "" || utf8.RuneCountInString(p.Phase) > MaxClonePhaseRunes || !utf8.ValidString(p.Phase) {
		return errors.New("phase is 1 to 64 characters")
	}
	if p.Percent < 0 || p.Percent > 100 {
		return errors.New("percent is 0 to 100")
	}
	return nil
}

// CloneResult is how a clone ended.
type CloneResult struct {
	Type    string `json:"type"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// NewCloneResult returns a clone_result frame.
func NewCloneResult(outcome, reason, message string) CloneResult {
	return CloneResult{Type: FrameCloneResult, Outcome: outcome, Reason: reason, Message: message}
}

// FrameType implements Frame.
func (CloneResult) FrameType() string { return FrameCloneResult }

// Validate checks the outcome, the reason's shape and the message's length.
func (r CloneResult) Validate() error {
	if !oneOf(r.Outcome, CloneCloned, CloneRefused, CloneFailed) {
		return errors.New("outcome is cloned, refused or failed")
	}
	if r.Outcome != CloneCloned && r.Reason == "" {
		return errors.New("a clone that did not clone says why")
	}
	if len(r.Reason) > 40 || strings.ContainsFunc(r.Reason, func(c rune) bool { return (c < 'a' || c > 'z') && c != '_' }) {
		return errors.New("reason is a short lowercase code")
	}
	if utf8.RuneCountInString(r.Message) > MaxCloneMessageRunes || !utf8.ValidString(r.Message) {
		return errors.New("message is at most 200 characters")
	}
	return nil
}

// RegistryCheckoutPaths is every repository's checkout path in a project registry: the checkouts that may sit inside
// another one's path, as a workspace holds its parts.
func RegistryCheckoutPaths(projects []ProjectRef) []string {
	var out []string
	for _, p := range projects {
		for _, r := range p.Repositories {
			if r.CheckoutPath != "" {
				out = append(out, r.CheckoutPath)
			}
		}
	}
	return out
}
