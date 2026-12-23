// Package access decides who may use the console: the access provider that ATC_TOWER_ACCESS chooses
// (security.md, "Access to the console"). A provider has a name, a startup check, a gate that every request passes
// on every route, and the identity of a browser request. The console builds one provider at start and every route
// asks it; nothing else in the console knows which provider runs.
package access

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The names of the providers, the values of ATC_TOWER_ACCESS.
const (
	NameTailscale = "tailscale"
	NameLocal     = "local"
	// NameProxyHeader is named so the interface has room for it; this release refuses it.
	NameProxyHeader = "proxy-header"
)

// The variables a provider's check names in its problems (deployment.md, "atc-tower serve").
const (
	envAccess     = "ATC_TOWER_ACCESS"
	envOwnerLogin = "ATC_TOWER_OWNER_LOGIN"
	envBaseURL    = "ATC_TOWER_BASE_URL"
)

// HeaderTailscaleLogin is the header tailscale serve adds with the login name of the caller.
const HeaderTailscaleLogin = "Tailscale-User-Login"

// Provider is the access provider.
type Provider interface {
	// Name is the provider's name, the value of ATC_TOWER_ACCESS.
	Name() string
	// Admit is the gate of every request, on every route (the owner's, the daemon's, /healthz), before anything
	// else of the request is read. A refusal is 403 forbidden.
	Admit(r *http.Request) error
	// Identity is the owner's login for a browser request, or a 403 forbidden refusal.
	Identity(r *http.Request) (string, error)
}

// Settings is what a provider is built from: the bootstrap settings that LoadConfig has read.
type Settings struct {
	// Name is ATC_TOWER_ACCESS, already defaulted by the mode.
	Name string
	// OwnerLogin is ATC_TOWER_OWNER_LOGIN, or, under local access, the OS user when it is unset. Empty under
	// tailscale access when the variable is unset, which the check refuses.
	OwnerLogin string
	// BaseURL is the console's address in its normalized form (protocol.CheckConsoleURL). Empty when it was refused.
	BaseURL string
	// ListenPort is the port of ATC_TOWER_LISTEN; 0 picks a free port, for tests.
	ListenPort int
}

// Check is what the startup check found: problems stop the start with a configuration error, and warnings are
// logged. Each names the variable and never repeats a secret.
type Check struct {
	Problems []string
	Warnings []string
}

// New builds the provider that s names and runs its startup check (security.md, "What refuses startup"). The
// provider is nil when the check found a problem.
func New(s Settings) (Provider, Check) {
	var check Check
	switch s.Name {
	case NameTailscale:
		if s.OwnerLogin == "" {
			check.Problems = append(check.Problems, fmt.Sprintf(
				"%s is not set: tailscale access needs the owner's Tailscale login name, for example name@example.com", envOwnerLogin))
		}
		if len(check.Problems) > 0 {
			return nil, check
		}
		return tailscale{owner: s.OwnerLogin}, check
	case NameLocal:
		return newLocal(s)
	case NameProxyHeader:
		// The message never repeats a value (deployment.md, "atc-tower serve"), so it names the provider in words.
		check.Problems = append(check.Problems, fmt.Sprintf(
			"%s names the proxy header provider, which is not in this release: use %s or %s", envAccess, NameTailscale, NameLocal))
	default:
		check.Problems = append(check.Problems, fmt.Sprintf("%s is neither %s nor %s", envAccess, NameTailscale, NameLocal))
	}
	return nil, check
}

// SameLogin compares two logins as the console does: case-insensitively after trimming whitespace.
func SameLogin(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// tailscale is the provider of a fleet: tailscale serve publishes the console on the tailnet and vouches for the
// caller's login in a header it adds.
type tailscale struct{ owner string }

func (tailscale) Name() string { return NameTailscale }

// Admit lets every request through: the tailnet decides which devices reach the console, and the routes check the
// identity header or the machine credential themselves.
func (tailscale) Admit(*http.Request) error { return nil }

// Identity checks the header tailscale serve adds. It compares the login with the owner's case-insensitively after
// trimming whitespace, and refuses a request with no such header or with more than one: tailscale serve replaces
// what a client sends, so a second value did not come from it.
func (t tailscale) Identity(r *http.Request) (string, error) {
	values := r.Header.Values(HeaderTailscaleLogin)
	if len(values) != 1 || !SameLogin(values[0], t.owner) {
		return "", protocol.NewError(protocol.CodeForbidden, "this console answers its owner only, through the tailnet")
	}
	// The configured spelling is the one the audit trail and the sessions keep, whatever case the header had.
	return t.owner, nil
}

// local is the provider of a console and one atcd on one machine: the owner token is the only credential, and the
// Host check stops DNS rebinding.
type local struct {
	owner string
	// host is the base URL's host and port, in lowercase, with the scheme's default port filled in.
	host string
	// scheme is the base URL's scheme, which names the default port of a Host that leaves it out.
	scheme string
	// refusal is the message of the Host check's refusal: where to open the console.
	refusal string
}

func newLocal(s Settings) (Provider, Check) {
	var check Check
	if s.BaseURL == "" {
		// The base URL itself was refused, and LoadConfig said why.
		return nil, check
	}
	u, err := url.Parse(s.BaseURL)
	if err != nil {
		check.Problems = append(check.Problems, fmt.Sprintf("%s is not a URL", envBaseURL))
		return nil, check
	}
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	if !protocol.IsLoopbackHost(hostname) {
		check.Problems = append(check.Problems, fmt.Sprintf(
			"%s is not on a loopback host: local access needs a loopback address, localhost, or a name that ends in .localhost", envBaseURL))
	}
	if s.ListenPort != 0 && port != strconv.Itoa(s.ListenPort) {
		check.Problems = append(check.Problems, fmt.Sprintf(
			"%s names another port than ATC_TOWER_LISTEN: local access needs the port the console listens on", envBaseURL))
	}
	if len(check.Problems) > 0 {
		return nil, check
	}
	if !protocol.IsLocalhostName(hostname) {
		check.Warnings = append(check.Warnings, fmt.Sprintf(
			"%s is not a name of the console's own: the session cookie then reaches every server on %s, on any port; a name that ends in .localhost keeps it to the console", envBaseURL, hostname))
	}
	return local{
		owner: s.OwnerLogin, host: net.JoinHostPort(hostname, port), scheme: strings.ToLower(u.Scheme),
		refusal: "open the console at " + display(u.Scheme, hostname, port),
	}, check
}

func (local) Name() string { return NameLocal }

// Admit is the Host check: exactly one Host that equals the base URL's host and port, compared in lowercase, with
// the scheme's default port filled in when either side leaves it out. Go's server already refuses a request with
// two Host headers, and keeps the one it read in r.Host.
func (l local) Admit(r *http.Request) error {
	if l.sameHost(r.Host) {
		return nil
	}
	return protocol.NewError(protocol.CodeForbidden, "%s", l.refusal)
}

// Identity is the owner's under local access, once the Host check passed: no header is read for identity, and the
// session cookie, from the owner token, is what lets a request in.
func (l local) Identity(r *http.Request) (string, error) {
	if err := l.Admit(r); err != nil {
		return "", err
	}
	return l.owner, nil
}

func (l local) sameHost(raw string) bool {
	if raw == "" {
		return false
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		// No port: the scheme's default one.
		host, port = strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]"), defaultPort(l.scheme)
	}
	return net.JoinHostPort(strings.ToLower(host), port) == l.host
}

func defaultPort(scheme string) string {
	if strings.EqualFold(scheme, "https") {
		return "443"
	}
	return "80"
}

// display is the base URL as the owner types it: the default port left out.
func display(scheme, host, port string) string {
	scheme = strings.ToLower(scheme)
	if port == defaultPort(scheme) {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return scheme + "://" + host
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}
