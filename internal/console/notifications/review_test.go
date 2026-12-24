package notifications

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func reviewConsole(t *testing.T, st *store.Store, dir string) (*Module, func(string, string, any) (int, []byte)) {
	t.Helper()
	token := testSecret(t)
	vars := map[string]string{console.EnvOwnerTokenHash: protocol.Digest(token), console.EnvOwnerLogin: "owner@example.com", console.EnvBaseURL: "https://console.example.ts.net", console.EnvDataDir: dir}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	must(t, err)
	m := New()
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), console.WithModules(m))
	must(t, err)
	t.Cleanup(con.Close)
	server := httptest.NewServer(con.Handler())
	t.Cleanup(server.Close)
	var cookie *http.Cookie
	request := func(method, path string, body any) (int, []byte) {
		t.Helper()
		raw, err := json.Marshal(body)
		must(t, err)
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, bytes.NewReader(raw))
		must(t, err)
		req.Header.Set(console.HeaderTailscaleLogin, "owner@example.com")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", vars[console.EnvBaseURL])
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := server.Client().Do(req)
		must(t, err)
		defer func() { _ = res.Body.Close() }()
		for _, c := range res.Cookies() {
			if c.Name == console.SessionCookie {
				cookie = c
			}
		}
		raw, err = io.ReadAll(res.Body)
		must(t, err)
		return res.StatusCode, raw
	}
	if status, _ := request("POST", "/v1/session", map[string]string{"token": token}); status != 200 {
		t.Fatal("sign in failed")
	}
	return m, request
}

func TestKeyringFailureDegradesConsoleAndConfirmedResetRecovers(t *testing.T) {
	for _, mode := range []string{"missing", "corrupt", "0644"} {
		t.Run(mode, func(t *testing.T) {
			st, dir := storetest.New(t), t.TempDir()
			v, err := openVault(dir, false)
			must(t, err)
			raw, _ := json.Marshal(credentials{URL: "https://example.com/notify", SigningSecret: testSecret(t)})
			secret, err := v.seal("alpha", "webhook", raw)
			must(t, err)
			must(t, st.SaveNotificationDestination(t.Context(), store.NotificationDestination{ID: "alpha", Label: "Alpha", Provider: "webhook", Enabled: true, Primary: true, Secret: secret}, false, store.SystemActor))
			keys := filepath.Join(dir, "notification-keys.json")
			backup, err := os.ReadFile(keys)
			must(t, err)
			switch mode {
			case "missing":
				must(t, os.Remove(keys))
			case "corrupt":
				must(t, os.WriteFile(keys, []byte("invalid"), 0600))
			case "0644":
				must(t, os.Chmod(keys, 0644))
			}
			m, request := reviewConsole(t, st, dir)
			status, raw := request("GET", "/v1/notifications", nil)
			if status != 200 || !bytes.Contains(raw, []byte(`"key_unavailable":true`)) {
				t.Fatal("console did not expose degraded status")
			}
			must(t, m.dispatch(t.Context()))
			for _, route := range []string{"/destinations", "/destinations/alpha/test", "/devices/prepare", "/rotate-key"} {
				status, raw = request("POST", "/v1/notifications"+route, map[string]any{})
				if status != 503 || !bytes.Contains(raw, []byte("key_unavailable")) {
					t.Fatalf("%s not blocked: %d", route, status)
				}
			}
			if status, _ = request("POST", "/v1/notifications/reset", map[string]bool{"confirm": false}); status != 400 {
				t.Fatal("unconfirmed reset accepted")
			}
			if _, err := st.NotificationDestination(t.Context(), "alpha"); err != nil {
				t.Fatal("unconfirmed reset discarded credentials")
			}
			if status, _ = request("POST", "/v1/notifications/reset", map[string]bool{"confirm": true}); status != 204 {
				t.Fatalf("reset failed: %d", status)
			}
			if _, err := st.NotificationDestination(t.Context(), "alpha"); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("reset retained encrypted destination")
			}
			exists, err := st.HasNotificationSecrets(t.Context())
			must(t, err)
			if exists {
				t.Fatal("reset created eager VAPID secret")
			}
			fresh, err := os.ReadFile(keys)
			must(t, err)
			info, err := os.Stat(keys)
			must(t, err)
			if bytes.Equal(backup, fresh) || info.Mode().Perm() != 0600 {
				t.Fatal("reset failed to replace protected keyring")
			}
			status, raw = request("GET", "/v1/notifications", nil)
			if status != 200 || !bytes.Contains(raw, []byte(`"key_unavailable":false`)) {
				t.Fatal("reset did not recover")
			}
			status, raw = request("POST", "/v1/notifications/devices/prepare", map[string]any{})
			if status != 200 || bytes.Contains(raw, []byte(`"vapid_public_key":""`)) {
				t.Fatal("cannot begin registration after reset")
			}
		})
	}
}

func TestVAPIDIsLazyAndStableAcrossRegistrationAndRestart(t *testing.T) {
	st, dir := storetest.New(t), t.TempDir()
	m, request := reviewConsole(t, st, dir)
	if _, err := st.NotificationSecret(t.Context(), "vapid"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("startup generated VAPID")
	}
	status, raw := request("GET", "/v1/notifications", nil)
	if status != 200 || !bytes.Contains(raw, []byte(`"vapid_public_key":""`)) {
		t.Fatal("GET created VAPID")
	}
	status, first := request("POST", "/v1/notifications/devices/prepare", map[string]any{})
	if status != 200 {
		t.Fatal("prepare failed")
	}
	status, second := request("POST", "/v1/notifications/devices/prepare", map[string]any{})
	if status != 200 || !bytes.Equal(first, second) {
		t.Fatal("prepare replaced VAPID")
	}
	other := &Module{st: st, dataDir: dir}
	must(t, other.initialize(t.Context()))
	if other.keys != m.keys {
		t.Fatal("restart changed VAPID")
	}
}

func TestPrivatePermissionRequiresConfirmationForNewHostAndPort(t *testing.T) {
	_, request := reviewConsole(t, storetest.New(t), t.TempDir())
	in := destinationInput{Label: "Example", Provider: "webhook", AllowPrivate: true, Credentials: credentials{URL: "https://alpha.example.com:8443/notify", SigningSecret: testSecret(t)}}
	status, raw := request("POST", "/v1/notifications/destinations", in)
	if status != 200 {
		t.Fatal("create failed")
	}
	var d store.NotificationDestination
	must(t, json.Unmarshal(raw, &d))
	for _, endpoint := range []string{"https://alpha.example.com:8443/other", "https://beta.example.com:8443/notify", "https://beta.example.com:9443/notify"} {
		in.Credentials.URL = endpoint
		status, raw = request("PUT", "/v1/notifications/destinations/"+d.ID, in)
		if status != 200 {
			t.Fatal("edit failed")
		}
		must(t, json.Unmarshal(raw, &d))
		if d.AllowPrivate != strings.Contains(endpoint, "alpha.") {
			t.Fatal("permission did not bind exact host and port")
		}
	}
	in.ConfirmPrivateHost = true
	status, raw = request("PUT", "/v1/notifications/destinations/"+d.ID, in)
	must(t, json.Unmarshal(raw, &d))
	if status != 200 || !d.AllowPrivate {
		t.Fatal("explicit reauthorization failed")
	}
}

func TestNetworkSendDoesNotHoldModuleMutex(t *testing.T) {
	st := storetest.New(t)
	_, request := reviewConsole(t, st, t.TempDir())
	entered, release := make(chan struct{}), make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { close(entered); <-release; w.WriteHeader(204) }))
	defer fake.Close()
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	in := destinationInput{Label: "Example", Provider: "webhook", AllowPrivate: true, Credentials: credentials{URL: fake.URL, SigningSecret: testSecret(t)}}
	status, raw := request("POST", "/v1/notifications/destinations", in)
	if status != 200 {
		t.Fatal("create failed")
	}
	var d store.NotificationDestination
	must(t, json.Unmarshal(raw, &d))
	done := make(chan int, 1)
	go func() {
		status, _ := request("POST", "/v1/notifications/destinations/"+d.ID+"/test", map[string]any{})
		done <- status
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not start")
	}
	saved := make(chan int, 1)
	go func() {
		status, _ := request("POST", "/v1/notifications/rotate-key", map[string]any{})
		saved <- status
	}()
	select {
	case status := <-saved:
		if status != 200 {
			t.Fatal("rotation failed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("network send blocked key rotation")
	}
	unblock()
	select {
	case status := <-done:
		if status != 200 {
			t.Fatal("test send failed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("test send did not finish")
	}
}

func TestProviderTextContracts(t *testing.T) {
	text := "[text](https://example.com) ||spoiler|| # heading *bold* _italic_ `code` ~strike~ <@alpha> https://example.com"
	req, result := providerRequest(t.Context(), "discord", "https://discord.com/api/webhooks/example", credentials{}, envelope{Body: text}, time.Now())
	if result.Code != "" {
		t.Fatal(result.Code)
	}
	var discord struct {
		Content string `json:"content"`
	}
	must(t, json.NewDecoder(req.Body).Decode(&discord))
	for _, forbidden := range []string{"[text](", "||spoiler||", "https://", "example.com", "<@alpha>"} {
		if strings.Contains(discord.Content, forbidden) {
			t.Fatalf("Discord left active markup %q", forbidden)
		}
	}
	if !strings.Contains(discord.Content, `\# heading`) {
		t.Fatal("Discord heading is not escaped")
	}
	req, _ = providerRequest(t.Context(), "slack", "https://hooks.slack.com/services/example", credentials{}, envelope{Body: text}, time.Now())
	var slack struct {
		Text   string `json:"text"`
		Blocks []struct {
			Text struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"text"`
		} `json:"blocks"`
	}
	must(t, json.NewDecoder(req.Body).Decode(&slack))
	if slack.Text != text || len(slack.Blocks) != 1 || slack.Blocks[0].Text.Type != "plain_text" || slack.Blocks[0].Text.Text != text {
		t.Fatal("Slack is not unescaped plain text")
	}
	if strings.ContainsAny(escapeGoogleChat(text), "\\*_`~<>") {
		t.Fatal("Google Chat retained formatting or literal escapes")
	}
}

func TestWNSAndSpecialUseAddressValidation(t *testing.T) {
	for _, raw := range []string{"fec0::1", "2002::1", "192.0.0.1", "198.18.0.1"} {
		if allowedAddress(netip.MustParseAddr(raw), true) || allowedAddress(netip.MustParseAddr(raw), false) {
			t.Fatal("special-use address allowed")
		}
	}
	for _, endpoint := range []string{"https://alpha.notify.windows.com/w/?token=example", "https://alpha.notify.windows.com:443/w/"} {
		if _, err := validateURL(endpoint, "webpush", false); err != nil {
			t.Fatal("WNS refused")
		}
	}
	for _, endpoint := range []string{"https://notify.windows.com.example.com/w/", "http://alpha.notify.windows.com/w/", "https://alpha.notify.windows.com:8443/w/"} {
		if _, err := validateURL(endpoint, "webpush", true); err == nil {
			t.Fatal("unsafe WNS accepted")
		}
	}
}

func TestDispatchSendDoesNotHoldModuleMutex(t *testing.T) {
	clock := storetest.NewClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	st := storetest.New(t, store.WithClock(clock.Now))
	v, err := openVault(t.TempDir(), false)
	must(t, err)
	m := &Module{st: st, v: v, now: clock.Now}
	entered, release := make(chan struct{}), make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { close(entered); <-release; w.WriteHeader(204) }))
	defer fake.Close()
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	raw, _ := json.Marshal(credentials{URL: fake.URL, SigningSecret: testSecret(t)})
	secret, err := v.seal("alpha", "webhook", raw)
	must(t, err)
	must(t, st.SaveNotificationDestination(t.Context(), store.NotificationDestination{ID: "alpha", Provider: "webhook", Label: "Alpha", Enabled: true, Primary: true, AllowPrivate: true, Secret: secret}, false, store.SystemActor))
	_, _, err = st.CreateMessage(t.Context(), store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 1, Kind: store.MsgInstruction, Body: "Review the plan"})
	must(t, err)
	must(t, m.dispatch(t.Context()))
	clock.Advance(15 * time.Second)
	done := make(chan error, 1)
	go func() { done <- m.dispatch(t.Context()) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch did not start")
	}
	if !m.mu.TryLock() {
		t.Fatal("worker holds module mutex during network send")
	}
	m.mu.Unlock()
	unblock()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch did not finish")
	}
}

func TestGoogleChatEscapesBodyAndPreservesOptedInConsoleURL(t *testing.T) {
	const body = "*review* <https://example.com/hidden> @alpha"
	const consoleURL = "https://console.example.ts.net/#/inbox?thread=example"
	for _, link := range []string{"", consoleURL} {
		t.Run(map[bool]string{false: "no link", true: "opted in link"}[link != ""], func(t *testing.T) {
			req, result := providerRequest(t.Context(), "google_chat", "https://chat.googleapis.com/v1/spaces/example/messages", credentials{}, envelope{Body: body, URL: link}, time.Now())
			if result.Code != "" {
				t.Fatal(result.Code)
			}
			defer func() { _ = req.Body.Close() }()
			var payload struct {
				Text string `json:"text"`
			}
			must(t, json.NewDecoder(req.Body).Decode(&payload))
			want := escapeGoogleChat(body)
			if link != "" {
				want += "\n" + consoleURL
			}
			if payload.Text != want {
				t.Fatalf("Google Chat text=%q want=%q", payload.Text, want)
			}
			if strings.Contains(payload.Text, "https://example.com/hidden") {
				t.Fatal("body URL was not neutralized")
			}
			if link != "" && !strings.HasSuffix(payload.Text, "\n"+consoleURL) {
				t.Fatal("opted-in console URL changed")
			}
		})
	}
}
