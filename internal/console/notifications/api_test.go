package notifications

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestOwnerAPIKeepsSecretsWriteOnlyAndRotates(t *testing.T) {
	st := storetest.New(t)
	token := testSecret(t)
	vars := map[string]string{console.EnvOwnerTokenHash: protocol.Digest(token), console.EnvOwnerLogin: "owner@example.com", console.EnvBaseURL: "https://console.example.ts.net", console.EnvDataDir: t.TempDir()}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	must(t, err)
	module := New()
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), console.WithModules(module))
	must(t, err)
	t.Cleanup(con.Close)
	server := httptest.NewServer(con.Handler())
	t.Cleanup(server.Close)
	var cookie *http.Cookie
	request := func(method, path string, body any, signed, origin bool) (int, []byte) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, err = json.Marshal(body)
			must(t, err)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, bytes.NewReader(raw))
		must(t, err)
		req.Header.Set(console.HeaderTailscaleLogin, "owner@example.com")
		req.Header.Set("Content-Type", "application/json")
		if origin {
			req.Header.Set("Origin", vars[console.EnvBaseURL])
		}
		if signed && cookie != nil {
			req.AddCookie(cookie)
		}
		response, err := server.Client().Do(req)
		must(t, err)
		defer func() { _ = response.Body.Close() }()
		for _, c := range response.Cookies() {
			if c.Name == console.SessionCookie {
				cookie = c
			}
		}
		answer, err := io.ReadAll(response.Body)
		must(t, err)
		return response.StatusCode, answer
	}
	if status, _ := request("GET", "/v1/notifications", nil, false, false); status != 401 {
		t.Fatal("notifications open without owner session")
	}
	if status, _ := request("POST", "/v1/session", map[string]string{"token": token}, false, true); status != 200 {
		t.Fatal("could not sign in")
	}
	for _, route := range []string{"/v1/notifications/devices/prepare", "/v1/notifications/reset"} {
		if status, _ := request("POST", route, map[string]bool{"confirm": true}, false, true); status != 401 {
			t.Fatalf("%s accepts unauthenticated writes", route)
		}
		if status, _ := request("POST", route, map[string]bool{"confirm": true}, true, false); status != 403 {
			t.Fatalf("%s accepts missing Origin", route)
		}
	}
	signing := testSecret(t)
	endpoint := "https://example.com/private-endpoint"
	input := destinationInput{Label: "Example bridge", Provider: "webhook", Link: true, Credentials: credentials{URL: endpoint, SigningSecret: signing}}
	if status, _ := request("POST", "/v1/notifications/destinations", input, true, false); status != 403 {
		t.Fatal("missing Origin accepted")
	}
	status, raw := request("POST", "/v1/notifications/destinations", input, true, true)
	if status != 200 {
		t.Fatalf("create status %d", status)
	}
	for _, secret := range []string{signing, endpoint} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("create reveals credentials")
		}
	}
	var saved struct {
		ID string `json:"id"`
	}
	must(t, json.Unmarshal(raw, &saved))
	before, err := st.NotificationDestination(t.Context(), saved.ID)
	must(t, err)
	if strings.Contains(before.Secret, signing) || strings.Contains(before.Secret, endpoint) {
		t.Fatal("database stores plaintext")
	}
	input.Label = "Replacement label"
	input.Credentials = credentials{}
	if status, _ = request("PUT", "/v1/notifications/destinations/"+saved.ID, input, true, true); status != 200 {
		t.Fatalf("replace status %d", status)
	}
	d, err := st.NotificationDestination(t.Context(), saved.ID)
	must(t, err)
	c, err := module.decrypt(d)
	must(t, err)
	if c.URL != endpoint || c.SigningSecret != signing {
		t.Fatal("blank replacements erased secrets")
	}
	if status, _ = request("POST", "/v1/notifications/rotate-key", map[string]any{}, true, true); status != 200 {
		t.Fatalf("rotation status %d", status)
	}
	after, err := st.NotificationDestination(t.Context(), saved.ID)
	must(t, err)
	if after.Secret == d.Secret {
		t.Fatal("rotation did not reencrypt destination")
	}
	c, err = module.decrypt(after)
	must(t, err)
	if c.SigningSecret != signing {
		t.Fatal("rotation lost secret")
	}
	_, raw = request("GET", "/v1/notifications", nil, true, false)
	for _, secret := range []string{signing, endpoint} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("GET reveals credentials")
		}
	}
	if status, _ = request("POST", "/v1/notifications/devices", map[string]any{"label": "Example device", "subscription": map[string]any{"endpoint": "https://example.com/push"}}, true, true); status != 400 {
		t.Fatal("arbitrary push endpoint accepted")
	}
	if status, _ = request("DELETE", "/v1/notifications/destinations/"+saved.ID, nil, true, true); status != 204 {
		t.Fatal("delete destination failed")
	}
	for provider, credential := range map[string]credentials{
		"pushover": {Token: testSecret(t), UserKey: testSecret(t)},
		"gotify":   {URL: "https://example.com/gotify", Token: testSecret(t)},
		"matrix":   {URL: "https://example.com/matrix", Token: testSecret(t), RoomID: "!alpha:example.com"},
		"email":    {URL: "smtp://smtp.example.com:587", Username: "example", Password: testSecret(t), From: "alerts@example.com", To: "owner@example.com"},
	} {
		in := destinationInput{Label: "Example " + provider, Provider: provider, Credentials: credential}
		status, raw = request("POST", "/v1/notifications/destinations", in, true, true)
		if status != 200 {
			t.Fatalf("%s create status %d", provider, status)
		}
		must(t, json.Unmarshal(raw, &saved))
		if strings.Contains(string(raw), "credentials") {
			t.Fatal("returned credential fields")
		}
		d, err = st.NotificationDestination(t.Context(), saved.ID)
		must(t, err)
		got, err := module.decrypt(d)
		must(t, err)
		if got != credential {
			t.Fatal("encrypted credential round trip changed")
		}
		encoded, err := json.Marshal(credential)
		must(t, err)
		if strings.Contains(d.Secret, string(encoded)) {
			t.Fatal("plaintext credential record")
		}
		in.Credentials = credentials{}
		if status, _ = request("PUT", "/v1/notifications/destinations/"+saved.ID, in, true, true); status != 200 {
			t.Fatal("blank credential edit failed")
		}
		if status, _ = request("POST", "/v1/notifications/rotate-key", map[string]any{}, true, true); status != 200 {
			t.Fatal("credential rotation failed")
		}
		d, err = st.NotificationDestination(t.Context(), saved.ID)
		must(t, err)
		got, err = module.decrypt(d)
		must(t, err)
		if got != credential {
			t.Fatal("blank edit or rotation lost credentials")
		}
	}

}
