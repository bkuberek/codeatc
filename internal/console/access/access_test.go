package access_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/access"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func provider(t *testing.T, s access.Settings) access.Provider {
	t.Helper()
	p, check := access.New(s)
	if len(check.Problems) > 0 || p == nil {
		t.Fatalf("New(%+v) = %v, %q", s, p, check.Problems)
	}
	return p
}

func forbidden(err error) (string, bool) {
	var refused *protocol.Error
	if errors.As(err, &refused) && refused.Detail.Code == protocol.CodeForbidden {
		return refused.Detail.Message, true
	}
	return "", false
}

// Under local access every request must carry the base URL's host and port, in any case and with the default port
// filled in, and anything else is refused with where to open the console.
func TestLocalHostCheck(t *testing.T) {
	p := provider(t, access.Settings{Name: access.NameLocal, OwnerLogin: "owner", BaseURL: "http://codeatc.localhost:8741", ListenPort: 8741})
	for host, want := range map[string]bool{
		"codeatc.localhost:8741": true, "CodeATC.Localhost:8741": true,
		"127.0.0.1:8741": false, "localhost:8741": false, "codeatc.localhost": false, "codeatc.localhost:8742": false,
		"evil.example.com:8741": false, "": false, "codeatc.localhost.evil:8741": false,
	} {
		r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		r.Host = host
		err := p.Admit(r)
		if got := err == nil; got != want {
			t.Errorf("Host %q: admitted %v, want %v", host, got, want)
		}
		if !want {
			if msg, ok := forbidden(err); !ok || msg != "open the console at http://codeatc.localhost:8741" {
				t.Errorf("Host %q: refusal %v", host, err)
			}
			if _, err := p.Identity(r); err == nil {
				t.Errorf("Host %q: an identity without the Host check", host)
			}
			continue
		}
		// No header is read for identity: the login is the configured one.
		r.Header.Set(access.HeaderTailscaleLogin, "someone-else@example.com")
		if login, err := p.Identity(r); err != nil || login != "owner" {
			t.Errorf("Host %q: identity %q, %v", host, login, err)
		}
	}
}

// The scheme's default port is filled in on either side.
func TestLocalHostCheckFillsTheDefaultPort(t *testing.T) {
	p := provider(t, access.Settings{Name: access.NameLocal, OwnerLogin: "o", BaseURL: "http://codeatc.localhost:80", ListenPort: 80})
	for _, host := range []string{"codeatc.localhost", "codeatc.localhost:80"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = host
		if err := p.Admit(r); err != nil {
			t.Errorf("Host %q: %v", host, err)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = "codeatc.localhost:8080"
	if msg, ok := forbidden(p.Admit(r)); !ok || msg != "open the console at http://codeatc.localhost" {
		t.Errorf("refusal %q", msg)
	}

	v6 := provider(t, access.Settings{Name: access.NameLocal, OwnerLogin: "o", BaseURL: "http://[::1]:8741", ListenPort: 8741})
	r.Host = "[::1]:8741"
	if err := v6.Admit(r); err != nil {
		t.Errorf("IPv6 Host: %v", err)
	}
}

// Under tailscale access every request is admitted, and the identity is the one identity header, equal to the owner.
func TestTailscaleIdentity(t *testing.T) {
	p := provider(t, access.Settings{Name: access.NameTailscale, OwnerLogin: "Owner@Example.com", BaseURL: "https://console.example.ts.net:443"})
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = "anything:1"
	if err := p.Admit(r); err != nil {
		t.Errorf("admit: %v", err)
	}
	if _, err := p.Identity(r); err == nil {
		t.Error("no header gave an identity")
	}
	r.Header.Set(access.HeaderTailscaleLogin, " owner@example.COM ")
	if login, err := p.Identity(r); err != nil || login != "Owner@Example.com" {
		t.Errorf("identity %q, %v: the configured spelling is kept", login, err)
	}
	r.Header.Add(access.HeaderTailscaleLogin, "owner@example.com")
	if _, err := p.Identity(r); err == nil {
		t.Error("two headers gave an identity")
	}
}

func TestStartupChecks(t *testing.T) {
	for _, tt := range []struct {
		name string
		s    access.Settings
		ok   bool
		warn bool
	}{
		{"tailscale", access.Settings{Name: access.NameTailscale, OwnerLogin: "o@x", BaseURL: "https://c.example.ts.net:443"}, true, false},
		{"tailscale with no login", access.Settings{Name: access.NameTailscale, BaseURL: "https://c.example.ts.net:443"}, false, false},
		{"local", access.Settings{Name: access.NameLocal, OwnerLogin: "o", BaseURL: "http://codeatc.localhost:8741", ListenPort: 8741}, true, false},
		{"local on 127.0.0.1", access.Settings{Name: access.NameLocal, OwnerLogin: "o", BaseURL: "http://127.0.0.1:8741", ListenPort: 8741}, true, true},
		{"local off loopback", access.Settings{Name: access.NameLocal, OwnerLogin: "o", BaseURL: "https://c.example.ts.net:443", ListenPort: 443}, false, false},
		{"local on another port", access.Settings{Name: access.NameLocal, OwnerLogin: "o", BaseURL: "http://codeatc.localhost:8741", ListenPort: 9000}, false, false},
		{"local on a free port", access.Settings{Name: access.NameLocal, OwnerLogin: "o", BaseURL: "http://codeatc.localhost:8741"}, true, false},
		{"proxy-header", access.Settings{Name: access.NameProxyHeader}, false, false},
		{"unknown", access.Settings{Name: "vpn"}, false, false},
	} {
		p, check := access.New(tt.s)
		if ok := len(check.Problems) == 0 && p != nil; ok != tt.ok {
			t.Errorf("%s: ok %v, want %v (%q)", tt.name, ok, tt.ok, check.Problems)
		}
		if warn := len(check.Warnings) > 0; warn != tt.warn {
			t.Errorf("%s: warnings %q", tt.name, check.Warnings)
		}
		if p != nil && p.Name() != tt.s.Name {
			t.Errorf("%s: name %q", tt.name, p.Name())
		}
	}
}
