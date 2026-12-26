package protocol

import (
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Provider sign-in (terminal.md, "Provider sign-in"; worker-protocol.md, "On-demand relay WebSocket"): the owner
// checks a machine's provider CLIs now on a providers relay, and signs one in on a login relay.
const (
	RelayProviders = "providers"
	RelayLogin     = "login"

	// FeatureProviderLogin: providers and login relays.
	FeatureProviderLogin = "provider_login"

	FrameProvidersResult = "providers_result"
	FrameLoginPrompt     = "login_prompt"
	FrameLoginCode       = "login_code"
	FrameLoginCancel     = "login_cancel"
	FrameLoginResult     = "login_result"
)

// The sign-in methods: Claude Code's subscription and Console sign-ins, and Codex's device code.
const (
	LoginMethodClaudeAI = "claudeai"
	LoginMethodConsole  = "console"
	LoginMethodDevice   = "device"
)

// The outcomes of a sign-in, in a login_result frame.
const (
	LoginSignedIn = "signed_in"
	LoginFailed   = "failed"
	LoginTimedOut = "timed_out"
	LoginCanceled = "canceled"
)

// Why a sign-in did not sign in (console-api.md, "Subscriptions and provider sign-in").
const (
	LoginReasonCLIMissing   = "cli_missing"
	LoginReasonUnparsed     = "unparsed"
	LoginReasonRejected     = "rejected"
	LoginReasonExited       = "exited"
	LoginReasonNotSignedIn  = "not_signed_in"
	LoginReasonBusy         = "busy"
	LoginReasonRelayLost    = "relay_lost"
	LoginReasonTimedOut     = "timed_out"
	LoginReasonCanceled     = "canceled"
	LoginReasonUnreachable  = "machine_unreachable"
	LoginReasonSpawnFailed  = "spawn_failed"
	LoginReasonEnvRefused   = "env_refused"
	LoginReasonInvalidInput = "invalid"
)

// The error codes of the sign-in routes.
const (
	CodeLoginUnsupported = "login_unsupported"
	CodeCLIMissing       = "cli_missing"
	CodeLoginInProgress  = "login_in_progress"
	CodeLoginNotWaiting  = "login_not_waiting"
)

// Limits of a sign-in.
const (
	// MaxLoginCodeBytes bounds the code the owner pastes.
	MaxLoginCodeBytes = 2048
	// MaxLoginMessageRunes bounds the sanitized status line.
	MaxLoginMessageRunes = 200
	// MaxLoginURLBytes bounds the sign-in link.
	MaxLoginURLBytes = 4096
)

// LoginRequest is what a login relay item asks atcd to run.
type LoginRequest struct {
	Provider string `json:"provider"`
	Method   string `json:"method"`
}

// ValidLoginMethod says whether method signs provider in: claudeai or console for Claude Code, device for Codex.
func ValidLoginMethod(provider, method string) bool {
	switch provider {
	case ProviderClaude:
		return method == LoginMethodClaudeAI || method == LoginMethodConsole
	case ProviderCodex:
		return method == LoginMethodDevice
	}
	return false
}

// DefaultLoginMethod is the method a request that names none takes.
func DefaultLoginMethod(provider string) string {
	if provider == ProviderCodex {
		return LoginMethodDevice
	}
	return LoginMethodClaudeAI
}

// Validate checks the provider and its method.
func (l LoginRequest) Validate() error {
	if !ValidLoginMethod(l.Provider, l.Method) {
		return errors.New("a login names claude with claudeai or console, or codex with device")
	}
	return nil
}

// ValidLoginCode says whether a code is 1 to MaxLoginCodeBytes visible ASCII characters. It never says why in terms
// of the code's content.
func ValidLoginCode(code string) bool {
	if code == "" || len(code) > MaxLoginCodeBytes {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '!' || code[i] > '~' {
			return false
		}
	}
	return true
}

// loginHosts are the hosts, with their subdomains, of each provider's sign-in pages.
var loginHosts = map[string][]string{
	ProviderClaude: {"claude.ai", "claude.com", "anthropic.com"},
	ProviderCodex:  {"openai.com", "chatgpt.com"},
}

// ValidLoginURL says whether raw is an https link, with no credentials, to a host of the provider's sign-in pages.
func ValidLoginURL(provider, raw string) bool {
	if raw == "" || len(raw) > MaxLoginURLBytes {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range loginHosts[provider] {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// ValidDeviceCode says whether code looks like a device code: 4 and 4 to 6 capital letters or digits, joined by a
// hyphen.
func ValidDeviceCode(code string) bool {
	left, right, ok := strings.Cut(code, "-")
	if !ok || len(left) != 4 || len(right) < 4 || len(right) > 6 {
		return false
	}
	for _, part := range []string{left, right} {
		for i := 0; i < len(part); i++ {
			c := part[i]
			if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
				return false
			}
		}
	}
	return true
}

// ProvidersResult is atcd's answer on a providers relay: each provider CLI, checked now.
type ProvidersResult struct {
	Type      string         `json:"type"`
	Providers []ProviderInfo `json:"providers"`
}

// NewProvidersResult returns a providers_result frame.
func NewProvidersResult(providers []ProviderInfo) ProvidersResult {
	return ProvidersResult{Type: FrameProvidersResult, Providers: providers}
}

// FrameType implements Frame.
func (ProvidersResult) FrameType() string { return FrameProvidersResult }

// Validate checks every provider.
func (p ProvidersResult) Validate() error {
	if len(p.Providers) > 8 {
		return errors.New("a providers_result names at most 8 providers")
	}
	for _, info := range p.Providers {
		if err := info.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// LoginPrompt is the link of a sign-in and, for Codex, its device code.
type LoginPrompt struct {
	Type       string `json:"type"`
	URL        string `json:"url"`
	DeviceCode string `json:"device_code,omitempty"`
	NeedsCode  bool   `json:"needs_code"`
}

// NewLoginPrompt returns a login_prompt frame.
func NewLoginPrompt(link, deviceCode string, needsCode bool) LoginPrompt {
	return LoginPrompt{Type: FrameLoginPrompt, URL: link, DeviceCode: deviceCode, NeedsCode: needsCode}
}

// FrameType implements Frame.
func (LoginPrompt) FrameType() string { return FrameLoginPrompt }

// Validate requires an https link and, when present, a device code's shape. The provider's hosts are checked by
// whoever knows the provider.
func (p LoginPrompt) Validate() error {
	if !ValidLoginURL(ProviderClaude, p.URL) && !ValidLoginURL(ProviderCodex, p.URL) {
		return errors.New("a login_prompt carries an https link of a provider's sign-in page")
	}
	if p.DeviceCode != "" && !ValidDeviceCode(p.DeviceCode) {
		return errors.New("device_code is 4 and 4 to 6 capital letters or digits joined by a hyphen")
	}
	return nil
}

// LoginCode is the code the owner pasted, which atcd types once. Its Validate never quotes it.
type LoginCode struct {
	Type string `json:"type"`
	Code string `json:"code"`
}

// NewLoginCode returns a login_code frame.
func NewLoginCode(code string) LoginCode { return LoginCode{Type: FrameLoginCode, Code: code} }

// FrameType implements Frame.
func (LoginCode) FrameType() string { return FrameLoginCode }

// Validate requires 1 to 2,048 visible ASCII characters.
func (c LoginCode) Validate() error {
	if !ValidLoginCode(c.Code) {
		return errors.New("a login code is 1 to 2048 visible ASCII characters")
	}
	return nil
}

// LoginCancel asks atcd to kill the sign-in.
type LoginCancel struct {
	Type string `json:"type"`
}

// NewLoginCancel returns a login_cancel frame.
func NewLoginCancel() LoginCancel { return LoginCancel{Type: FrameLoginCancel} }

// FrameType implements Frame.
func (LoginCancel) FrameType() string { return FrameLoginCancel }

// Validate has nothing to check.
func (LoginCancel) Validate() error { return nil }

// LoginResult is how a sign-in ended.
type LoginResult struct {
	Type    string `json:"type"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	SignIn  string `json:"sign_in,omitempty"`
}

// NewLoginResult returns a login_result frame.
func NewLoginResult(outcome, reason, message, signIn string) LoginResult {
	return LoginResult{Type: FrameLoginResult, Outcome: outcome, Reason: reason, Message: message, SignIn: signIn}
}

// FrameType implements Frame.
func (LoginResult) FrameType() string { return FrameLoginResult }

// Validate checks the outcome, the reason's shape, the message's length and the sign-in.
func (r LoginResult) Validate() error {
	if !oneOf(r.Outcome, LoginSignedIn, LoginFailed, LoginTimedOut, LoginCanceled) {
		return errors.New("outcome is signed_in, failed, timed_out or canceled")
	}
	if len(r.Reason) > 40 || strings.ContainsFunc(r.Reason, func(c rune) bool { return (c < 'a' || c > 'z') && c != '_' }) {
		return errors.New("reason is a short lowercase code")
	}
	if utf8.RuneCountInString(r.Message) > MaxLoginMessageRunes || !utf8.ValidString(r.Message) {
		return errors.New("message is at most 200 characters")
	}
	if r.SignIn != "" && !oneOf(r.SignIn, SignedIn, SignedOut, SignedUnknown) {
		return errors.New("sign_in is signed_in, signed_out or unknown")
	}
	return nil
}

// ProviderLogin is the data of provider.login_started.
type ProviderLogin struct {
	LoginID  string `json:"login_id"`
	Provider string `json:"provider"`
	Method   string `json:"method"`
	Sessions int    `json:"sessions"`
}

// ProviderLoginFinished is the data of provider.login_finished.
type ProviderLoginFinished struct {
	LoginID  string `json:"login_id"`
	Provider string `json:"provider"`
	Method   string `json:"method"`
	Outcome  string `json:"outcome"`
	Reason   string `json:"reason,omitempty"`
}
