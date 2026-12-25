package access_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/access"
)

func proxySettings() access.Settings {
	return access.Settings{Name: access.NameProxyHeader, OwnerLogin: "Owner@Example.com", BaseURL: "https://console.example.com:443", ProxyIdentityHeader: "X-Authenticated-User", ProxyTrustedAddresses: "127.0.0.1, ::1"}
}

func TestProxyHeaderPeerTrust(t *testing.T) {
	p := provider(t, proxySettings())
	if p.Name() != access.NameProxyHeader {
		t.Fatal(p.Name())
	}
	for _, peer := range []string{"127.0.0.1:1234", "[::1]:1234", "[::ffff:127.0.0.1]:1234", "127.0.0.2:1234", "192.0.2.1:1234", "", "localhost:1234", "127.0.0.1", "127.0.0.1:bad", "[::1%alpha]:1234"} {
		t.Run(peer, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = peer
			r.Header.Set("X-Authenticated-User", " owner@example.COM ")
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			r.Header.Set("Forwarded", "for=127.0.0.1")
			r.Header.Set("X-Real-IP", "127.0.0.1")
			want := peer == "127.0.0.1:1234" || peer == "[::1]:1234" || peer == "[::ffff:127.0.0.1]:1234"
			if (p.Admit(r) == nil) != want {
				t.Fatal("peer admission disagrees")
			}
			login, err := p.Identity(r)
			if (err == nil) != want || (want && login != "Owner@Example.com") {
				t.Fatalf("identity %q, error %v", login, err)
			}
			if !want {
				if _, ok := forbidden(err); !ok {
					t.Fatal("expected forbidden")
				}
			}
		})
	}
}

func TestProxyHeaderIdentity(t *testing.T) {
	p := provider(t, proxySettings())
	for _, values := range [][]string{nil, {""}, {"other@example.com"}, {"owner@example.com", "owner@example.com"}, {"owner@example.com, owner@example.com"}, {" owner@example.COM "}} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header["X-Authenticated-User"] = values
		r.Header.Set(access.HeaderTailscaleLogin, "owner@example.com")
		if err := p.Admit(r); err != nil {
			t.Fatal("daemon request requires no identity", err)
		}
		login, err := p.Identity(r)
		want := len(values) == 1 && values[0] == " owner@example.COM "
		if (err == nil) != want || (want && login != "Owner@Example.com") {
			t.Fatalf("values %q: identity %q, %v", values, login, err)
		}
	}
}

func TestProxyHeaderMisconfigurationFailsClosed(t *testing.T) {
	tests := []struct {
		name     string
		change   func(*access.Settings)
		variable string
	}{
		{"no owner", func(s *access.Settings) { s.OwnerLogin = "" }, "OWNER_LOGIN"},
		{"comma in owner", func(s *access.Settings) { s.OwnerLogin = "owner,alpha" }, "OWNER_LOGIN"},
		{"no URL", func(s *access.Settings) { s.BaseURL = "" }, "BASE_URL"},
		{"HTTP URL", func(s *access.Settings) { s.BaseURL = "http://localhost:8741" }, "BASE_URL"},
		{"bad URL", func(s *access.Settings) { s.BaseURL = "://" }, "BASE_URL"},
	}
	for _, name := range []string{"", "Authorization", "Cookie", "Origin", "Host", "X-Forwarded-For", "x-forwarded-proto", "X-Real-IP", "X-", "X-User:Name", "X-User\r\n", "X-Üser"} {
		tests = append(tests, struct {
			name     string
			change   func(*access.Settings)
			variable string
		}{"header " + name, func(s *access.Settings) { s.ProxyIdentityHeader = name }, "PROXY_IDENTITY_HEADER"})
	}
	for _, peers := range []string{"", "localhost", "127.0.0.1:8741", "127.0.0.0/8", "0.0.0.0", "192.0.2.1", "::", "::1%alpha", "127.0.0.1,", ",127.0.0.1", "127.0.0.1,,::1"} {
		tests = append(tests, struct {
			name     string
			change   func(*access.Settings)
			variable string
		}{"peers " + peers, func(s *access.Settings) { s.ProxyTrustedAddresses = peers }, "PROXY_TRUSTED_ADDRESSES"})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := proxySettings()
			tt.change(&s)
			p, check := access.New(s)
			if p != nil || !strings.Contains(strings.Join(check.Problems, " "), "ATC_TOWER_"+tt.variable) {
				t.Fatalf("provider %v, problems %q", p, check.Problems)
			}
		})
	}
}
