package console_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Requests use the handler directly: no proxy, Tailscale, listener, or external identity service.
func TestProxyHeaderOwnerRoutes(t *testing.T) {
	cfg, err := console.LoadConfig(env(map[string]string{
		console.EnvAccess: "proxy-header", console.EnvBaseURL: "https://console.example.com",
		console.EnvProxyIdentityHeader: "X-Authenticated-User", console.EnvProxyTrustedAddresses: "127.0.0.1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	st := storetest.New(t)
	c, err := console.New(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	handler := c.Handler()
	send := func(method, path, peer, identity, origin string, cookie *http.Cookie, bodies ...string) *httptest.ResponseRecorder {
		body := `{"token":"` + ownerToken + `"}`
		if len(bodies) > 0 {
			body = bodies[0]
		}
		r := httptest.NewRequest(method, "https://console.example.com"+path, strings.NewReader(body))
		r.RemoteAddr = peer
		r.Header.Set("Content-Type", "application/json")
		if identity != "" {
			r.Header.Set("X-Authenticated-User", identity)
		}
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("X-Forwarded-Proto", "http")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/healthz", "/sign-in", "/v1/session", "/ui/brand/manifest.webmanifest", "/v1/machines/register"} {
		if w := send(http.MethodGet, path, "127.0.0.2:1234", ownerLogin, "https://console.example.com", nil); w.Code != http.StatusForbidden {
			t.Fatalf("untrusted %s: %d", path, w.Code)
		}
	}
	if w := send(http.MethodGet, "/healthz", "127.0.0.1:1234", "", "", nil); w.Code != http.StatusOK {
		t.Fatalf("health: %d", w.Code)
	}
	for _, identity := range []string{"", "other@example.com", "owner@example.com, owner@example.com"} {
		if w := send(http.MethodGet, "/sign-in", "127.0.0.1:1234", identity, "", nil); w.Code != http.StatusForbidden {
			t.Fatalf("identity %q: %d", identity, w.Code)
		}
	}
	if w := send(http.MethodGet, "/v1/machines", "127.0.0.1:1234", ownerLogin, "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("header without owner session: %d", w.Code)
	}
	if w := send(http.MethodPost, "/v1/session", "127.0.0.1:1234", ownerLogin, "https://evil.example.com", nil); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin sign-in: %d", w.Code)
	}
	w := send(http.MethodPost, "/v1/session", "127.0.0.1:1234", ownerLogin, "https://console.example.com", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("sign-in: %d %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("owner cookie attributes")
	}
	cookie := cookies[0]

	// A daemon enrolls without a browser identity and uses only its scoped credential.
	grant := send(http.MethodPost, protocol.PathJoinTokens, "127.0.0.1:1234", ownerLogin, "https://console.example.com", cookie, `{"machine_name":"alpha"}`)
	if grant.Code != http.StatusCreated {
		t.Fatalf("join grant status: %d", grant.Code)
	}
	var created protocol.JoinTokenCreated
	if err := json.Unmarshal(grant.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	join, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		t.Fatal("invalid join string")
	}
	registration, err := json.Marshal(protocol.RegisterRequest{JoinToken: join.Token, MachineID: st.NewID(), Name: "alpha", OS: "linux", Arch: "amd64", LabdVersion: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	registered := send(http.MethodPost, protocol.PathRegister, "127.0.0.1:1234", "", "", nil, string(registration))
	if registered.Code != http.StatusOK {
		t.Fatalf("daemon enrollment status: %d", registered.Code)
	}
	if len(registered.Result().Cookies()) != 0 {
		t.Fatal("daemon enrollment created a browser cookie")
	}
	var machine protocol.RegisterResponse
	if err := json.Unmarshal(registered.Body.Bytes(), &machine); err != nil {
		t.Fatal(err)
	}
	sessionBody, err := json.Marshal(protocol.SessionRequest{Protocol: protocol.Version, LabdVersion: "0.1.0", Manifest: protocol.Manifest{Hostname: "alpha", OS: "linux", Arch: "amd64", Tmux: protocol.TmuxInfo{Present: true, Path: "/usr/bin/tmux", Version: "3.4"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, credential := range []string{"", machine.Credential} {
		req := httptest.NewRequest(http.MethodPost, "https://console.example.com"+protocol.MachinePath(machine.MachineID, "sessions"), strings.NewReader(string(sessionBody)))
		req.RemoteAddr = "127.0.0.1:1234"
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		req.Header.Set("Content-Type", "application/json")
		got := httptest.NewRecorder()
		handler.ServeHTTP(got, req)
		if credential == "" && got.Code != http.StatusUnauthorized {
			t.Fatalf("daemon without credential: %d", got.Code)
		}
		if credential != "" && got.Code != http.StatusOK {
			t.Fatalf("daemon with credential: %d", got.Code)
		}
		if len(got.Result().Cookies()) != 0 {
			t.Fatal("daemon route created a browser cookie")
		}
	}
	if w := send(http.MethodGet, "/v1/session", "127.0.0.1:1234", ownerLogin, "", cookie); w.Code != http.StatusOK {
		t.Fatalf("session: %d", w.Code)
	}
	if w := send(http.MethodDelete, "/v1/session", "127.0.0.1:1234", ownerLogin, "https://evil.example.com", cookie); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin mutation: %d", w.Code)
	}
	if w := send(http.MethodGet, "/v1/session", "127.0.0.1:1234", "other@example.com", "", cookie); w.Code != http.StatusForbidden {
		t.Fatalf("cookie with wrong identity: %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "https://console.example.com/v1/session", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("X-Authenticated-User", ownerLogin)
	r.Header.Set("Origin", "https://evil.example.com")
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.AddCookie(cookie)
	ws := httptest.NewRecorder()
	handler.ServeHTTP(ws, r)
	if ws.Code != http.StatusForbidden {
		t.Fatalf("cross-origin websocket: %d %s", ws.Code, ws.Body.String())
	}
}

func TestProxyHeaderConfig(t *testing.T) {
	vars := map[string]string{console.EnvAccess: "proxy-header", console.EnvBaseURL: "https://console.example.com", console.EnvProxyIdentityHeader: "X-Authenticated-User", console.EnvProxyTrustedAddresses: "127.0.0.1"}
	cfg, err := console.LoadConfig(env(vars))
	if err != nil || cfg.Provider().Name() != "proxy-header" {
		t.Fatalf("config: %v", err)
	}
	for _, key := range []string{console.EnvOwnerLogin, console.EnvBaseURL, console.EnvProxyIdentityHeader, console.EnvProxyTrustedAddresses} {
		t.Run(key, func(t *testing.T) {
			v := map[string]string{}
			for k, val := range vars {
				v[k] = val
			}
			v[key] = ""
			_, err := console.LoadConfig(env(v))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("missing variable: %v", err)
			}
		})
	}
	vars[console.EnvListen] = "0.0.0.0:8741"
	if _, err := console.LoadConfig(env(vars)); err == nil || !strings.Contains(err.Error(), console.EnvListen) {
		t.Fatalf("public listener: %v", err)
	}
}
