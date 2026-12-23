package console_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func lookup(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestLoadConfigReadsTheEnvironmentAndAppliesTheDefaults(t *testing.T) {
	cfg, err := console.LoadConfig(lookup(map[string]string{
		console.EnvDatabaseURL:    " postgres://atc_tower:s3cret@db.example:5432/atc_tower?sslmode=prefer ",
		console.EnvOwnerTokenHash: strings.ToUpper(protocol.Digest(ownerToken)),
		console.EnvOwnerLogin:     "  Owner@Example.com ",
		console.EnvBaseURL:        "https://console.example.ts.net",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DatabaseURL != "postgres://atc_tower:s3cret@db.example:5432/atc_tower?sslmode=prefer" {
		t.Errorf("database URL = %q", cfg.DatabaseURL)
	}
	if cfg.OwnerTokenHash != protocol.Digest(ownerToken) {
		t.Errorf("hash = %q, want it in lowercase", cfg.OwnerTokenHash)
	}
	if cfg.OwnerLogin != "Owner@Example.com" {
		t.Errorf("login = %q", cfg.OwnerLogin)
	}
	if cfg.BaseURL != "https://console.example.ts.net:443" || cfg.Origin() != "https://console.example.ts.net" || !cfg.SecureCookie() {
		t.Errorf("base URL %q, origin %q, secure %v", cfg.BaseURL, cfg.Origin(), cfg.SecureCookie())
	}
	if cfg.Listen != "127.0.0.1:8741" {
		t.Errorf("listen = %q", cfg.Listen)
	}
	if cfg.Mode != console.ModeFleet || cfg.Access != "tailscale" || cfg.Provider() == nil || cfg.Provider().Name() != "tailscale" || len(cfg.Warnings) != 0 {
		t.Errorf("mode %q, access %q, provider %v, warnings %q: fleet mode defaults to tailscale access", cfg.Mode, cfg.Access, cfg.Provider(), cfg.Warnings)
	}
}

// No tailnet name is a default in the code: in fleet mode with tailscale access and no base URL, each request
// gives the console's address, from its Host and X-Forwarded-Proto. Local access keeps a base URL of its own name.
func TestLoadConfigTakesTheBaseURLFromEachRequestInFleetMode(t *testing.T) {
	for _, mode := range []string{"", "fleet"} {
		cfg, err := console.LoadConfig(lookup(map[string]string{
			console.EnvMode: mode, console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), console.EnvOwnerLogin: "o@x",
		}))
		if err != nil || cfg.BaseURL != "" || cfg.Origin() != "" {
			t.Fatalf("mode %q with no base URL: %q, %v", mode, cfg.BaseURL, err)
		}
		request := func(host string, header map[string]string) *http.Request {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = host
			for k, v := range header {
				r.Header.Set(k, v)
			}
			return r
		}
		tests := []struct {
			name           string
			r              *http.Request
			base, origin   string
			secure, joinOK bool
		}{
			{"through tailscale serve", request("console.example.ts.net", map[string]string{"X-Forwarded-Proto": "https"}), "https://console.example.ts.net:443", "https://console.example.ts.net", true, true},
			{"a proxy that names no scheme", request("console.example.ts.net", nil), "https://console.example.ts.net:443", "https://console.example.ts.net", true, true},
			{"a browser on this machine", request("127.0.0.1:8741", nil), "http://127.0.0.1:8741", "http://127.0.0.1:8741", false, true},
			{"http off loopback", request("console.example.ts.net", map[string]string{"X-Forwarded-Proto": "http"}), "", "http://console.example.ts.net", false, false},
			{"no Host", request("", nil), "", "", true, false},
		}
		for _, tt := range tests {
			base, err := cfg.BaseURLFor(tt.r)
			if base != tt.base || (err == nil) != tt.joinOK || cfg.OriginFor(tt.r) != tt.origin || cfg.SecureCookieFor(tt.r) != tt.secure {
				t.Errorf("%s: base %q (%v), origin %q, secure %v", tt.name, base, err, cfg.OriginFor(tt.r), cfg.SecureCookieFor(tt.r))
			}
			if err != nil && !strings.Contains(err.Error(), console.EnvBaseURL) {
				t.Errorf("%s: the refusal does not say to set %s: %v", tt.name, console.EnvBaseURL, err)
			}
		}
	}
	// A configured base URL wins over every request.
	cfg, err := console.LoadConfig(lookup(map[string]string{
		console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), console.EnvOwnerLogin: "o@x",
		console.EnvBaseURL: "https://console.example.ts.net",
	}))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = "other.example.ts.net"
	if base, _ := cfg.BaseURLFor(r); base != "https://console.example.ts.net:443" || cfg.OriginFor(r) != "https://console.example.ts.net" {
		t.Errorf("configured: base %q, origin %q", base, cfg.OriginFor(r))
	}
	// Fleet mode with local access defaults the base URL as local mode does: its Host check needs one.
	cfg, err = console.LoadConfig(lookup(map[string]string{
		console.EnvAccess: "local", console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone",
	}))
	if err != nil || cfg.BaseURL != "http://codeatc.localhost:8741" {
		t.Errorf("fleet mode, local access: %q, %v", cfg.BaseURL, err)
	}
}

// Local mode picks local access, the OS user as the login, and a base URL of the console's own name on the listen
// port, so the session cookie reaches no other server on the machine.
func TestLoadConfigLocalModeDefaults(t *testing.T) {
	cfg, err := console.LoadConfig(lookup(map[string]string{
		console.EnvMode: "local", console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != console.ModeLocal || cfg.Access != "local" || cfg.Provider().Name() != "local" {
		t.Errorf("mode %q, access %q", cfg.Mode, cfg.Access)
	}
	if cfg.BaseURL != "http://codeatc.localhost:8741" || cfg.Origin() != "http://codeatc.localhost:8741" || cfg.SecureCookie() {
		t.Errorf("base URL %q, origin %q, secure %v", cfg.BaseURL, cfg.Origin(), cfg.SecureCookie())
	}
	if cfg.OwnerLogin != "someone" || len(cfg.Warnings) != 0 {
		t.Errorf("login %q, warnings %q", cfg.OwnerLogin, cfg.Warnings)
	}

	cfg, err = console.LoadConfig(lookup(map[string]string{
		console.EnvMode: "local", console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"),
		console.EnvListen: "localhost:9100", console.EnvOwnerLogin: "Owner@Example.com",
	}))
	if err != nil || cfg.BaseURL != "http://codeatc.localhost:9100" || cfg.OwnerLogin != "Owner@Example.com" {
		t.Errorf("local mode on port 9100: %q %q, %v", cfg.BaseURL, cfg.OwnerLogin, err)
	}
	if cfg, err = console.LoadConfig(lookup(map[string]string{
		console.EnvMode: "local", console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone",
	})); err != nil || cfg.OwnerLogin != "someone" {
		t.Errorf("login %q, %v", cfg.OwnerLogin, err)
	}
}

// A mode only picks defaults: either provider runs in either mode when its own checks pass.
func TestLoadConfigAccessAndModeAreIndependent(t *testing.T) {
	base := map[string]string{console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t")}
	with := func(extra map[string]string) map[string]string {
		vars := map[string]string{}
		for k, v := range base {
			vars[k] = v
		}
		for k, v := range extra {
			vars[k] = v
		}
		return vars
	}
	cfg, err := console.LoadConfig(lookup(with(map[string]string{
		console.EnvMode: "fleet", console.EnvAccess: "local", console.EnvBaseURL: "http://codeatc.localhost:8741", "USER": "someone",
	})))
	if err != nil || cfg.Access != "local" || cfg.Mode != console.ModeFleet {
		t.Errorf("local access in fleet mode: %+v, %v", cfg, err)
	}
	cfg, err = console.LoadConfig(lookup(with(map[string]string{
		console.EnvMode: "local", console.EnvAccess: "tailscale", console.EnvOwnerLogin: "o@x",
	})))
	if err != nil || cfg.Access != "tailscale" || cfg.BaseURL != "http://codeatc.localhost:8741" {
		t.Errorf("tailscale access in local mode: %+v, %v", cfg, err)
	}
	if _, err := console.LoadConfig(lookup(with(map[string]string{console.EnvMode: "local", console.EnvAccess: "tailscale", "USER": "someone"}))); !errors.Is(err, console.ErrConfig) ||
		!strings.Contains(err.Error(), console.EnvOwnerLogin) {
		t.Errorf("tailscale access with no owner login: %v, want it refused", err)
	}
}

// The local provider takes a base URL on 127.0.0.1 or localhost, and warns that the cookie then reaches every
// server on that host.
func TestLoadConfigLocalAccessWarnsOfABaseURLOnASharedHost(t *testing.T) {
	for _, base := range []string{"http://127.0.0.1:8741", "http://localhost:8741"} {
		cfg, err := console.LoadConfig(lookup(map[string]string{
			console.EnvMode: "local", console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "u",
			console.EnvBaseURL: base,
		}))
		if err != nil || len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], console.EnvBaseURL) {
			t.Errorf("%s: warnings %q, %v", base, cfg.Warnings, err)
		}
	}
	// Port 0 picks a free port, for tests: the base URL is taken as given.
	if _, err := console.LoadConfig(lookup(map[string]string{
		console.EnvMode: "local", console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "u",
		console.EnvListen: "127.0.0.1:0", console.EnvBaseURL: "http://codeatc.localhost:5555",
	})); err != nil {
		t.Errorf("port 0 with a base URL: %v", err)
	}
}

func TestLoadConfigAcceptsOverrides(t *testing.T) {
	for _, tt := range []struct {
		base, wantBase, wantOrigin string
		secure                     bool
	}{
		{"https://ALPHA.Example.ts.net", "https://alpha.example.ts.net:443", "https://alpha.example.ts.net", true},
		{"https://alpha.example.ts.net:8443", "https://alpha.example.ts.net:8443", "https://alpha.example.ts.net:8443", true},
		{"http://localhost:8741", "http://127.0.0.1:8741", "http://127.0.0.1:8741", false},
	} {
		vars := map[string]string{
			console.EnvDatabaseURL: "postgres://x", console.EnvOwnerTokenHash: protocol.Digest("t"), console.EnvOwnerLogin: "o@x",
			console.EnvBaseURL: tt.base, console.EnvListen: "localhost:9000",
		}
		cfg, err := console.LoadConfig(lookup(vars))
		if err != nil || cfg.BaseURL != tt.wantBase || cfg.Origin() != tt.wantOrigin || cfg.SecureCookie() != tt.secure || cfg.Listen != "localhost:9000" {
			t.Errorf("%s: %+v, %v", tt.base, cfg, err)
		}
	}
	for _, listen := range []string{"127.0.0.1:0", "[::1]:8741", "127.0.0.2:80"} {
		vars := map[string]string{
			console.EnvDatabaseURL: "x", console.EnvOwnerTokenHash: protocol.Digest("t"), console.EnvOwnerLogin: "o@x", console.EnvListen: listen,
			console.EnvBaseURL: "https://console.example.ts.net",
		}
		if _, err := console.LoadConfig(lookup(vars)); err != nil {
			t.Errorf("listen %s: %v", listen, err)
		}
	}
}

// Every refusal names the variable, every problem is reported at once, and none repeats a value, which can be a
// password or a hash.
func TestLoadConfigRefusesWhatCannotRunAndNeverEchoesAValue(t *testing.T) {
	valid := func() map[string]string {
		return map[string]string{
			console.EnvDatabaseURL: "postgres://atc_tower:hunter2@db.example/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
			console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: "https://console.example.ts.net",
		}
	}
	tests := []struct {
		name   string
		change func(map[string]string)
		names  []string
	}{
		{"nothing set", func(v map[string]string) { clear(v) }, []string{console.EnvDatabaseURL, console.EnvOwnerTokenHash, console.EnvOwnerLogin}},
		{"an unknown mode", func(v map[string]string) { v[console.EnvMode] = "cluster" }, []string{console.EnvMode}},
		{"an unknown access provider", func(v map[string]string) { v[console.EnvAccess] = "vpn" }, []string{console.EnvAccess}},
		{"proxy-header access, which is not in this release", func(v map[string]string) { v[console.EnvAccess] = "proxy-header" }, []string{console.EnvAccess, "proxy header provider, which is not in this release"}},
		{"local access on a tailnet name", func(v map[string]string) { v[console.EnvAccess] = "local" }, []string{console.EnvBaseURL, "loopback"}},
		{"local access on another port", func(v map[string]string) {
			v[console.EnvAccess], v[console.EnvBaseURL] = "local", "http://codeatc.localhost:9000"
		}, []string{console.EnvBaseURL, console.EnvListen}},
		{"local mode on a free port with no base URL", func(v map[string]string) {
			v[console.EnvMode], v[console.EnvListen] = "local", "127.0.0.1:0"
			delete(v, console.EnvBaseURL)
		}, []string{console.EnvBaseURL, console.EnvListen}},
		{"no database", func(v map[string]string) { delete(v, console.EnvDatabaseURL) }, []string{console.EnvDatabaseURL}},
		{"a database of spaces", func(v map[string]string) { v[console.EnvDatabaseURL] = "   " }, []string{console.EnvDatabaseURL}},
		{"no token hash", func(v map[string]string) { delete(v, console.EnvOwnerTokenHash) }, []string{console.EnvOwnerTokenHash}},
		{"a hash that is not hex", func(v map[string]string) { v[console.EnvOwnerTokenHash] = strings.Repeat("zz", 32) }, []string{console.EnvOwnerTokenHash}},
		{"a hash that is short", func(v map[string]string) { v[console.EnvOwnerTokenHash] = "abcd" }, []string{console.EnvOwnerTokenHash}},
		{"a hash that is long", func(v map[string]string) { v[console.EnvOwnerTokenHash] = strings.Repeat("ab", 33) }, []string{console.EnvOwnerTokenHash}},
		{"no owner login", func(v map[string]string) { delete(v, console.EnvOwnerLogin) }, []string{console.EnvOwnerLogin}},
		{"a login with a space inside", func(v map[string]string) { v[console.EnvOwnerLogin] = "a b@example.com" }, []string{console.EnvOwnerLogin}},
		{"a base URL off loopback over http", func(v map[string]string) { v[console.EnvBaseURL] = "http://alpha.example.ts.net" }, []string{console.EnvBaseURL}},
		{"a base URL with a path", func(v map[string]string) { v[console.EnvBaseURL] = "https://alpha.example.ts.net/console" }, []string{console.EnvBaseURL}},
		{"a base URL that is a name", func(v map[string]string) { v[console.EnvBaseURL] = "alpha" }, []string{console.EnvBaseURL}},
		{"listening on every interface", func(v map[string]string) { v[console.EnvListen] = "0.0.0.0:8741" }, []string{console.EnvListen}},
		{"listening on a LAN address", func(v map[string]string) { v[console.EnvListen] = "192.168.1.5:8741" }, []string{console.EnvListen}},
		{"listening with no host", func(v map[string]string) { v[console.EnvListen] = ":8741" }, []string{console.EnvListen}},
		{"listening on a name", func(v map[string]string) { v[console.EnvListen] = "alpha:8741" }, []string{console.EnvListen}},
		{"listening on no port", func(v map[string]string) { v[console.EnvListen] = "127.0.0.1" }, []string{console.EnvListen}},
		{"listening on a bad port", func(v map[string]string) { v[console.EnvListen] = "127.0.0.1:http" }, []string{console.EnvListen}},
		{"several at once", func(v map[string]string) {
			delete(v, console.EnvOwnerLogin)
			v[console.EnvListen] = "0.0.0.0:1"
		}, []string{console.EnvOwnerLogin, console.EnvListen}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vars := valid()
			tt.change(vars)
			_, err := console.LoadConfig(lookup(vars))
			if !errors.Is(err, console.ErrConfig) {
				t.Fatalf("error = %v, want ErrConfig", err)
			}
			for _, name := range tt.names {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("the error does not name %s: %v", name, err)
				}
			}
			for value := range vars {
				if secret := vars[value]; secret != "" && len(secret) > 6 && strings.Contains(err.Error(), secret) {
					t.Errorf("the error repeats the value of %s: %v", value, err)
				}
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the error repeats the password: %v", err)
			}
		})
	}
}

// Without ATC_TOWER_DATABASE_URL the console uses SQLite in its data directory (data-model.md, Storage).
// A data directory that holds only lab-console.db, from before the rename to CodeATC, keeps using it; once
// atc-tower.db is there, that one is used (deployment.md, "Old directories").
func TestTheOldSQLiteFileIsUsedWhileItIsTheOnlyOne(t *testing.T) {
	dir := t.TempDir()
	env := lookup(map[string]string{
		console.EnvMode: "local", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone", console.EnvDataDir: dir,
	})
	for _, tt := range []struct{ make, want string }{
		{"", console.SQLiteFile}, {console.OldSQLiteFile, console.OldSQLiteFile}, {console.SQLiteFile, console.SQLiteFile},
	} {
		if tt.make != "" {
			if err := os.WriteFile(filepath.Join(dir, tt.make), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := console.LoadConfig(env)
		if want := store.SQLiteURL(filepath.Join(dir, tt.want)); err != nil || cfg.DatabaseURL != want {
			t.Errorf("with %q made: database %q (%v), want %q", tt.make, cfg.DatabaseURL, err, want)
		}
	}
}

func TestLoadConfigDefaultsToSQLiteInTheDataDirectory(t *testing.T) {
	cfg, err := console.LoadConfig(lookup(map[string]string{
		console.EnvMode: "local", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone", "HOME": "/home/user",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if want := "sqlite:///home/user/.local/share/atc-tower/atc-tower.db"; cfg.DatabaseURL != want {
		t.Errorf("database %q, want %q", cfg.DatabaseURL, want)
	}
	cfg, err = console.LoadConfig(lookup(map[string]string{
		console.EnvMode: "local", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone",
		console.EnvDatabaseURL: "sqlite:///srv/console/state.db",
	}))
	if err != nil || cfg.DatabaseURL != "sqlite:///srv/console/state.db" {
		t.Errorf("database %q, %v", cfg.DatabaseURL, err)
	}
	for _, bad := range []string{"sqlite://state.db", "sqlite:state.db", "sqlite://host/srv/state.db"} {
		_, err := console.LoadConfig(lookup(map[string]string{
			console.EnvMode: "local", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone", console.EnvDatabaseURL: bad,
		}))
		if !errors.Is(err, console.ErrConfig) || !strings.Contains(err.Error(), console.EnvDatabaseURL) {
			t.Errorf("%s: %v, want a configuration error that names %s", bad, err, console.EnvDatabaseURL)
		}
	}
}

// A console needs two variables and no more (deployment.md, "atc-tower serve"): the owner token's digest, always,
// and with tailscale access the owner's login. Every other variable has a default: the mode, the access, the base
// URL, the listen address, the data directory and its SQLite database, and the time zone.
func TestLoadConfigNeedsOnlyTheOwnerTokenAndTheLogin(t *testing.T) {
	home := t.TempDir()
	cfg, err := console.LoadConfig(lookup(map[string]string{
		"HOME": home, console.EnvOwnerTokenHash: protocol.Digest("t"), console.EnvOwnerLogin: "o@x",
	}))
	if err != nil || cfg.Mode != console.ModeFleet || cfg.Access != "tailscale" || cfg.BaseURL != "" ||
		cfg.DatabaseURL != store.SQLiteURL(filepath.Join(home, ".local", "share", "atc-tower", "atc-tower.db")) {
		t.Fatalf("fleet: %+v, %v", cfg, err)
	}
	if _, err := console.LoadConfig(lookup(map[string]string{"HOME": home, console.EnvMode: "local", console.EnvOwnerTokenHash: protocol.Digest("t"), "USER": "someone"})); err != nil {
		t.Fatalf("local: %v", err)
	}
	_, err = console.LoadConfig(lookup(map[string]string{"HOME": home}))
	if err == nil || !strings.Contains(err.Error(), console.EnvOwnerTokenHash) || !strings.Contains(err.Error(), console.EnvOwnerLogin) {
		t.Fatalf("nothing set: %v", err)
	}
	for _, name := range []string{console.EnvBaseURL, console.EnvDatabaseURL, console.EnvTimeZone, console.EnvMode, console.EnvAccess, console.EnvListen, console.EnvDataDir} {
		if strings.Contains(err.Error(), name) {
			t.Errorf("%s is named as missing: %v", name, err)
		}
	}
}
