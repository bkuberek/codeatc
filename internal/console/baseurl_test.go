package console_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// throughServe makes a request look as tailscale serve sends it: the console's tailnet name in Host and https in
// X-Forwarded-Proto.
func throughServe(req *http.Request) {
	req.Host = "console.example.ts.net"
	req.Header.Set("X-Forwarded-Proto", "https")
}

// A fleet console with tailscale access and no ATC_TOWER_BASE_URL takes its address from each request
// (deployment.md, "atc-tower serve"): the session cookie is Secure over https, the Origin check compares with the
// address the request was sent to, join strings carry it, and Settings shows it.
func TestAConsoleWithNoBaseURLTakesItsAddressFromEachRequest(t *testing.T) {
	h := newHarnessWith(t, map[string]string{console.EnvBaseURL: ""})
	b := h.browser()
	r := b.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, throughServe)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("sign-in = %d %s", r.StatusCode, r.Body)
	}
	for _, c := range r.Cookies() {
		if c.Name == console.SessionCookie {
			b.cookie = c
		}
	}
	if b.cookie == nil || !strings.Contains(r.Header.Get("Set-Cookie"), "Secure") {
		t.Fatalf("cookie %q", r.Header.Get("Set-Cookie"))
	}

	// The join string names the address the owner's browser used.
	r = b.send(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: "alpha"}, throughServe)
	var created protocol.JoinTokenCreated
	r.json(t, &created)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("join token = %d %s", r.StatusCode, r.Body)
	}
	if js, err := protocol.ParseJoinString(created.JoinString); err != nil || js.ConsoleURL != "https://console.example.ts.net:443" {
		t.Fatalf("join string names %q (%v)", js.ConsoleURL, err)
	}

	// A page of another site is refused, as with a configured base URL.
	r = b.send(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: "beta"}, throughServe,
		func(req *http.Request) { req.Header.Set("Origin", "https://evil.example") })
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("a foreign origin = %d %s", r.StatusCode, r.Body)
	}

	// An address atcd could not reach gives no join string, and says to set the variable.
	r = b.send(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: "gamma"}, throughServe,
		func(req *http.Request) {
			req.Header.Set("X-Forwarded-Proto", "http")
			req.Header.Set("Origin", "http://console.example.ts.net")
		})
	if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(r.Body), console.EnvBaseURL) {
		t.Fatalf("http off loopback = %d %s", r.StatusCode, r.Body)
	}

	var got settingsAnswer
	r = b.send(http.MethodGet, "/v1/settings", nil, throughServe)
	r.json(t, &got)
	if got.Console["base_url"] != "https://console.example.ts.net:443" || got.Console["base_url_set"] != false {
		t.Fatalf("settings console = %v", got.Console)
	}
}
