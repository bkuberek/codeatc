package console

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console/access"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The environment of `atc-tower serve` (deployment.md, "Commands and defaults").
const (
	EnvDatabaseURL = "ATC_TOWER_DATABASE_URL"
	// SQLiteFile is the database's file in the data directory when ATC_TOWER_DATABASE_URL is unset.
	SQLiteFile               = "atc-tower.db"
	EnvOwnerTokenHash        = "ATC_TOWER_OWNER_TOKEN_HASH"
	EnvOwnerLogin            = "ATC_TOWER_OWNER_LOGIN"
	EnvBaseURL               = "ATC_TOWER_BASE_URL"
	EnvListen                = "ATC_TOWER_LISTEN"
	EnvDataDir               = "ATC_TOWER_DATA_DIR"
	EnvMode                  = "ATC_TOWER_MODE"
	EnvTimeZone              = "ATC_TOWER_TIME_ZONE"
	EnvAccess                = "ATC_TOWER_ACCESS"
	EnvProxyIdentityHeader   = "ATC_TOWER_PROXY_IDENTITY_HEADER"
	EnvProxyTrustedAddresses = "ATC_TOWER_PROXY_TRUSTED_ADDRESSES"
)

// The modes of ATC_TOWER_MODE. A mode picks defaults and nothing else (deployment.md, "atc-tower serve").
const (
	ModeFleet = "fleet"
	ModeLocal = "local"
)

const (
	// DefaultListen is where the console listens: `tailscale serve` proxies to it, or the owner's browser on the
	// same machine reaches it.
	DefaultListen = "127.0.0.1:8741"
	// DefaultLocalHost is the host of the base URL in local mode, a name of the console's own, so that its session
	// cookie reaches no other server on the machine (security.md, "The local provider"). The port is the listen
	// port. Fleet mode has no default base URL.
	DefaultLocalHost = "codeatc.localhost"
)

// OldSQLiteFile is the database's file in the data directory before the rename to CodeATC.
const OldSQLiteFile = "lab-console.db"

// DefaultSQLiteFile is the database's file in dataDir when no URL names one: SQLiteFile, or OldSQLiteFile when only
// that one is there, because a database file is never renamed (deployment.md, "Old directories").
func DefaultSQLiteFile(dataDir string) string {
	path := filepath.Join(dataDir, SQLiteFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		old := filepath.Join(dataDir, OldSQLiteFile)
		if _, err := os.Stat(old); err == nil {
			return old
		}
	}
	return path
}

// ErrConfig marks an error of the configuration: the environment is missing a value or holds a bad one. A caller
// that exits on it uses the status for a usage error, because starting again cannot help.
var ErrConfig = errors.New("configuration error")

// Config is what the console reads from its environment. It never holds a secret that could be printed: the
// owner token hash is a digest, and Config has no String method that repeats it.
type Config struct {
	// Mode is ATC_TOWER_MODE: ModeFleet (the default) or ModeLocal. It only picks defaults.
	Mode string
	// DatabaseURL is the database (data-model.md, Storage): a Postgres URL, or sqlite:///absolute/path, which is
	// atc-tower.db in DataDir when ATC_TOWER_DATABASE_URL is unset. A Postgres URL is not parsed here; store.Open
	// does, and its errors never repeat the password.
	DatabaseURL string
	// OwnerTokenHash is the SHA-256 of the owner token in lowercase hex.
	OwnerTokenHash string
	// OwnerLogin is the owner's login, which events, join tokens and owner sessions record: ATC_TOWER_OWNER_LOGIN
	// (under tailscale access the owner's Tailscale login name), or under local access the OS user when it is unset.
	OwnerLogin string
	// Access is ATC_TOWER_ACCESS: tailscale (the fleet default), local (the local default), or proxy-header.
	Access string
	// ProxyIdentityHeader is the authenticated X- header supplied by the trusted proxy.
	ProxyIdentityHeader string
	// ProxyTrustedAddresses lists the literal loopback IPs trusted as transport peers.
	ProxyTrustedAddresses string
	// BaseURL is the console's public URL in the one form join strings carry, with its port ("https://host:443").
	// It is empty under tailscale access when ATC_TOWER_BASE_URL is unset: each request then gives the console's
	// address, from its Host and X-Forwarded-Proto (BaseURLFor).
	BaseURL string
	// Listen is the loopback address the console listens on.
	Listen string
	// DataDir is the directory of the console's files, the bytes of message attachments: ATC_TOWER_DATA_DIR, or
	// ~/.local/share/atc-tower below the HOME of the environment. It is empty when neither is set, and then the
	// console takes no attachment.
	DataDir string
	// TimeZone is ATC_TOWER_TIME_ZONE, an IANA zone name, read only while the time_zone setting is not stored:
	// the start stores it (deployment.md, "atc-tower serve", step 4). Empty when unset.
	TimeZone string
	// Warnings are what the access provider's check found worth saying at start but not refusing.
	Warnings []string

	// provider is the access provider, built and checked by LoadConfig.
	provider access.Provider
}

// Provider is the access provider the configuration names (security.md, "Access to the console").
func (c Config) Provider() access.Provider { return c.provider }

// LoadConfig reads the configuration from an environment lookup, and refuses a missing or invalid value with an
// error that names the variable and never repeats its value. Every problem is reported, not only the first.
func LoadConfig(getenv func(string) string) (Config, error) {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	value := func(name string) string { return strings.TrimSpace(getenv(name)) }

	cfg := Config{DatabaseURL: value(EnvDatabaseURL)}
	switch mode := value(EnvMode); mode {
	case "", ModeFleet:
		cfg.Mode = ModeFleet
	case ModeLocal:
		cfg.Mode = ModeLocal
	default:
		fail("%s is neither %s nor %s", EnvMode, ModeFleet, ModeLocal)
	}

	if hash := value(EnvOwnerTokenHash); hash == "" {
		fail("%s is not set: it is the SHA-256 of the owner token in hexadecimal", EnvOwnerTokenHash)
	} else if raw, err := hex.DecodeString(hash); err != nil || len(raw) != sha256.Size {
		fail("%s is not the SHA-256 of a token: it is %d hexadecimal characters", EnvOwnerTokenHash, 2*sha256.Size)
	} else {
		cfg.OwnerTokenHash = hex.EncodeToString(raw)
	}

	cfg.Access = value(EnvAccess)
	if cfg.Access == "" {
		cfg.Access = access.NameTailscale
		if cfg.Mode == ModeLocal {
			cfg.Access = access.NameLocal
		}
	}

	login := value(EnvOwnerLogin)
	if login == "" && cfg.Access == access.NameLocal {
		login = osUser(value)
	}
	if strings.ContainsFunc(login, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		fail("%s holds spaces or control characters", EnvOwnerLogin)
	} else {
		cfg.OwnerLogin = login
	}

	listen := value(EnvListen)
	if listen == "" {
		listen = DefaultListen
	}
	listenPort, err := checkLoopback(listen)
	if err != nil {
		fail("%s is not a loopback address and a port: %v", EnvListen, err)
	}
	cfg.Listen = listen

	base := value(EnvBaseURL)
	switch {
	case base != "":
	case cfg.Mode != ModeLocal && cfg.Access != access.NameLocal:
		// The address comes from each request (BaseURLFor): tailscale serve sends the console's tailnet name in Host.
	case err != nil:
		// The listen address was refused above, so there is no port to default to.
	case listenPort == 0:
		fail("%s is not set, and %s picks a free port: set the base URL with the port the console listens on", EnvBaseURL, EnvListen)
	default:
		base = "http://" + net.JoinHostPort(DefaultLocalHost, strconv.Itoa(listenPort))
	}
	if base != "" {
		if normalized, err := protocol.CheckConsoleURL(base); err != nil {
			fail("%s is not an address atcd can reach a console at: %v", EnvBaseURL, err)
		} else {
			cfg.BaseURL = normalized
		}
	}

	cfg.ProxyIdentityHeader = value(EnvProxyIdentityHeader)
	cfg.ProxyTrustedAddresses = value(EnvProxyTrustedAddresses)
	provider, check := access.New(access.Settings{
		Name: cfg.Access, OwnerLogin: cfg.OwnerLogin, BaseURL: cfg.BaseURL, ListenPort: listenPort,
		ProxyIdentityHeader: cfg.ProxyIdentityHeader, ProxyTrustedAddresses: cfg.ProxyTrustedAddresses,
	})
	problems = append(problems, check.Problems...)
	cfg.provider, cfg.Warnings = provider, check.Warnings

	switch dir := value(EnvDataDir); {
	case dir != "" && !filepath.IsAbs(dir):
		fail("%s is not an absolute path", EnvDataDir)
	case dir != "":
		cfg.DataDir = filepath.Clean(dir)
	case value("HOME") != "":
		cfg.DataDir = filepath.Join(value("HOME"), ".local", "share", "atc-tower")
	}

	switch {
	case cfg.DatabaseURL == "" && cfg.DataDir == "":
		fail("%s is not set, and neither is %s nor HOME: the SQLite database needs a directory", EnvDatabaseURL, EnvDataDir)
	case cfg.DatabaseURL == "":
		cfg.DatabaseURL = store.SQLiteURL(DefaultSQLiteFile(cfg.DataDir))
	case store.IsSQLiteURL(cfg.DatabaseURL):
		if _, ok := store.SQLitePath(cfg.DatabaseURL); !ok {
			fail("%s names a SQLite file by a relative path or a malformed URL: write sqlite:///absolute/path", EnvDatabaseURL)
		}
	}

	if zone := value(EnvTimeZone); zone != "" {
		if _, err := time.LoadLocation(zone); err != nil || zone == "Local" {
			fail("%s is not an IANA zone name, such as Europe/Berlin", EnvTimeZone)
		} else {
			cfg.TimeZone = zone
		}
	}

	if len(problems) > 0 {
		return Config{}, fmt.Errorf("%w: %s", ErrConfig, strings.Join(problems, "; "))
	}
	return cfg, nil
}

// osUser is the login of local access when ATC_TOWER_OWNER_LOGIN is unset: USER, else the name the system
// gives for the process's user ID.
func osUser(value func(string) string) string {
	if name := value("USER"); name != "" {
		return name
	}
	if u, err := user.Current(); err == nil {
		return strings.TrimSpace(u.Username)
	}
	return ""
}

// checkLoopback accepts host:port where the host is a loopback address or localhost, and returns the port. The
// console is reached through `tailscale serve` or the owner's browser on the same machine and nothing else, so it
// never listens on another interface.
func checkLoopback(addr string) (int, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, errors.New("it is host:port")
	}
	if port == "" {
		return 0, errors.New("it names no port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return 0, errors.New("the port is not a number from 0 to 65535")
	}
	if host == "localhost" {
		return n, nil
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return 0, errors.New("the host is a loopback address (127.0.0.0/8, ::1 or localhost), so that nothing off this machine reaches the console")
	}
	return n, nil
}

// Origin returns the console's exact origin as a browser sends it in the Origin header: scheme and host, with
// the port only when it is not the default one. It is empty when the base URL comes from each request; OriginFor
// gives it for a request.
func (c Config) Origin() string {
	origin, _ := canonicalOrigin(c.BaseURL)
	return origin
}

// OriginFor is the console's origin for a request: Origin, or, with no base URL configured, the origin the request
// was sent to (requestOrigin). Empty when the request names none.
func (c Config) OriginFor(r *http.Request) string {
	if c.BaseURL != "" {
		return c.Origin()
	}
	origin, _ := canonicalOrigin(requestOrigin(r))
	return origin
}

// BaseURLFor is the console's address for a request, in the form join strings carry: BaseURL, or, with no base URL
// configured, the address the request was sent to, which must be one atcd may reach (https://, or http:// on a
// loopback host). The request has passed the access provider's gate: under tailscale access it came through
// tailscale serve, which sends the name it serves the console at in Host, since the console listens on loopback only.
func (c Config) BaseURLFor(r *http.Request) (string, error) {
	if c.BaseURL != "" {
		return c.BaseURL, nil
	}
	base, err := protocol.CheckConsoleURL(requestOrigin(r))
	if err != nil {
		return "", fmt.Errorf("the address this request was sent to is not one atcd can reach a console at (%w): set %s", err, EnvBaseURL)
	}
	return base, nil
}

// SecureCookie says whether the session cookie carries the Secure attribute: it does whenever the console's
// address is https, which it always is behind tailscale serve. A console on http:// (local access, or a development
// setup) gets no Secure, because a browser would not send the cookie back. With no base URL configured, the
// request's scheme decides (SecureCookieFor).
func (c Config) SecureCookie() bool { return strings.HasPrefix(c.BaseURL, "https://") }

// SecureCookieFor is SecureCookie for a request: with no base URL configured, whether the request was sent over https.
func (c Config) SecureCookieFor(r *http.Request) bool {
	if c.BaseURL != "" {
		return c.SecureCookie()
	}
	return requestScheme(r) == "https"
}

// requestOrigin is scheme://host of the address a request was sent to: its Host, with requestScheme.
func requestOrigin(r *http.Request) string {
	if r.Host == "" {
		return ""
	}
	return requestScheme(r) + "://" + r.Host
}

// requestScheme is the scheme a request was sent with: X-Forwarded-Proto when the proxy in front of the console sent
// it (tailscale serve does), else https when the console terminated TLS itself, else http for a loopback Host, which
// a browser on this machine reaches directly, and https for any other: a request for another host reached the
// loopback listener through the proxy, which serves https only.
func requestScheme(r *http.Request) string {
	if proto := r.Header.Values("X-Forwarded-Proto"); len(proto) == 1 {
		first, _, _ := strings.Cut(proto[0], ",")
		switch scheme := strings.ToLower(strings.TrimSpace(first)); scheme {
		case "http", "https":
			return scheme
		}
	}
	if r.TLS != nil {
		return "https"
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if protocol.IsLoopbackHost(strings.ToLower(strings.Trim(host, "[]"))) {
		return "http"
	}
	return "https"
}

// canonicalOrigin reduces an Origin header value or a base URL to scheme://host[:port] with the host in lowercase
// and the default port left out, so "https://console.example.ts.net" and "https://console.example.ts.net:443" are one origin.
// It returns false for anything that is not an origin: "null", a path, credentials, another scheme.
func canonicalOrigin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	switch {
	case scheme == "https" && port == "443", scheme == "http" && port == "80":
		port = ""
	case scheme != "https" && scheme != "http":
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if port == "" {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return scheme + "://" + host, true
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}
