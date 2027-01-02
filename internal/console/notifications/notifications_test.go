package notifications

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }
func testSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func TestVaultBindingRotationAndLoss(t *testing.T) {
	dir := t.TempDir()
	v, err := openVault(dir, false)
	must(t, err)
	plain := testSecret(t)
	sealed, err := v.seal("alpha", "webhook", []byte(plain))
	must(t, err)
	if strings.Contains(sealed, plain) {
		t.Fatal("plaintext persisted")
	}
	raw, err := v.open("alpha", "webhook", sealed)
	must(t, err)
	if string(raw) != plain {
		t.Fatal("round trip")
	}
	for _, pair := range [][2]string{{"beta", "webhook"}, {"alpha", "ntfy"}} {
		if _, err = v.open(pair[0], pair[1], sealed); err == nil {
			t.Fatal("ciphertext was not bound to record and provider")
		}
	}
	originalPath := v.path
	originalVersion := v.ring.Active
	v.path = filepath.Join(t.TempDir(), "missing", "notification-keys.json")
	if v.addVersion() == nil || v.ring.Active != originalVersion {
		t.Fatal("failed rotation changed active key")
	}
	v.path = originalPath
	must(t, v.addVersion())
	raw, err = v.open("alpha", "webhook", sealed)
	must(t, err)
	newSealed, err := v.seal("alpha", "webhook", raw)
	must(t, err)
	if newSealed == sealed {
		t.Fatal("rotation did not reencrypt")
	}
	reopened, err := openVault(dir, true)
	must(t, err)
	_, err = reopened.open("alpha", "webhook", newSealed)
	must(t, err)
	backup, err := os.ReadFile(filepath.Join(dir, "notification-keys.json"))
	must(t, err)
	must(t, os.Remove(filepath.Join(dir, "notification-keys.json")))
	if _, err = openVault(dir, true); err == nil {
		t.Fatal("missing key was replaced")
	}
	must(t, os.WriteFile(filepath.Join(dir, "notification-keys.json"), backup, 0600))
	_, err = openVault(dir, true)
	must(t, err)
	must(t, os.Chmod(filepath.Join(dir, "notification-keys.json"), 0644))
	if _, err = openVault(dir, true); err == nil {
		t.Fatal("permissive key mode accepted")
	}
}
func TestOutboundValidationAndRedirects(t *testing.T) {
	for _, raw := range []string{"http://example.com/", "https://user:pass@example.com/", "https://example.com/#fragment", "https://169.254.169.254/", "http://169.254.169.254/", "https://[fd00:ec2::254]/", "https://metadata.google.internal/", "https://[::ffff:169.254.169.254]/"} {
		if _, err := validateURL(raw, "webhook", false); err == nil {
			t.Fatalf("accepted forbidden URL shape")
		}
	}
	for _, addr := range []string{"169.254.169.254", "100.100.100.200", "fd00:ec2::254", "fe80::1", "::", "224.0.0.1"} {
		if allowedAddress(netip.MustParseAddr(addr), true) {
			t.Fatal("metadata or reserved address allowed")
		}
	}
	if allowedAddress(netip.MustParseAddr("127.0.0.1"), false) || !allowedAddress(netip.MustParseAddr("127.0.0.1"), true) {
		t.Fatal("private opt-in")
	}
	for _, raw := range []string{"https://example.com/push", "https://fcm.googleapis.com.example.com/push"} {
		if _, err := validateURL(raw, "webpush", false); err == nil {
			t.Fatal("untrusted push endpoint")
		}
	}
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { t.Error("followed redirect") }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	client := destinationClient(u, true)
	defer client.CloseIdleConnections()
	response, err := client.Get(server.URL)
	must(t, err)
	_ = response.Body.Close()
	if response.StatusCode != 302 {
		t.Fatal("redirect not refused")
	}
	client = destinationClient(u, false)
	defer client.CloseIdleConnections()
	if response, err = client.Get(server.URL); err == nil {
		_ = response.Body.Close()
		t.Fatal("connection-time loopback validation missing")
	}
}

// rewriteTransport permits testing fixed-provider contracts only against a local fake service.
type rewriteTransport struct {
	target    *url.URL
	transport http.RoundTripper
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	copyURL := *req.URL
	copyURL.Scheme = r.target.Scheme
	copyURL.Host = r.target.Host
	clone.URL = &copyURL
	return r.transport.RoundTrip(clone)
}
func TestTypedSendersAndSignedBytes(t *testing.T) {
	now := time.Unix(1800000000, 0)
	key := testSecret(t)
	for _, provider := range []string{"ntfy", "discord", "telegram", "google_chat", "slack", "webhook"} {
		t.Run(provider, func(t *testing.T) {
			called := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				raw, err := io.ReadAll(r.Body)
				must(t, err)
				if provider == "webhook" {
					mac := hmac.New(sha256.New, []byte(key))
					_, _ = mac.Write([]byte(r.Header.Get("X-CodeATC-Timestamp") + "."))
					_, _ = mac.Write(raw)
					if !hmac.Equal([]byte(r.Header.Get("X-CodeATC-Signature")), []byte("v1="+hex.EncodeToString(mac.Sum(nil)))) {
						t.Error("signature differs from exact bytes")
					}
					if r.Header.Get("X-CodeATC-Id") != "delivery-alpha" {
						t.Error("delivery ID missing")
					}
				}
				if provider == "discord" {
					var body struct {
						Allowed struct {
							Parse []string `json:"parse"`
						} `json:"allowed_mentions"`
					}
					must(t, json.Unmarshal(raw, &body))
					if len(body.Allowed.Parse) != 0 {
						t.Error("mentions enabled")
					}
				}
				switch provider {
				case "slack":
					_, _ = w.Write([]byte("ok"))
				case "telegram":
					_, _ = w.Write([]byte(`{"ok":true}`))
				default:
					w.WriteHeader(204)
				}
			}))
			defer server.Close()
			u, _ := url.Parse(server.URL)
			client := &http.Client{Transport: rewriteTransport{u, http.DefaultTransport}, Timeout: time.Second}
			result := send(t.Context(), provider, credentials{URL: server.URL, Token: testSecret(t), ChatID: "alpha", SigningSecret: key}, envelope{Version: 1, ID: "delivery-alpha", Body: "hello @everyone <@alpha>", Count: 1}, vapidKeys{}, client, now)
			if !called || result.Code != "" {
				t.Fatalf("send failed: %+v", result)
			}
		})
	}
}
func TestProviderErrorsAndRetryHints(t *testing.T) {
	for _, tc := range []struct {
		status    int
		body      string
		provider  string
		code      string
		transient bool
	}{{429, `{"retry_after":120}`, "discord", "provider_retry", true}, {503, "unavailable", "webhook", "provider_retry", true}, {401, "invalid token", "ntfy", "provider_rejected", false}, {200, "invalid_auth", "slack", "application_error", false}, {200, `{"ok":false}`, "telegram", "application_error", false}, {302, "redirect", "webhook", "provider_rejected", false}} {
		t.Run(tc.provider+tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			u, _ := url.Parse(server.URL)
			client := &http.Client{Transport: rewriteTransport{u, http.DefaultTransport}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			result := send(t.Context(), tc.provider, credentials{URL: server.URL, Token: testSecret(t)}, envelope{ID: "alpha", Body: "hello"}, vapidKeys{}, client, time.Now())
			if result.Code != tc.code || result.Transient != tc.transient {
				t.Fatalf("%+v", result)
			}
			if tc.status == 429 && result.Retry != 120*time.Second {
				t.Fatal("provider hint ignored")
			}
		})
	}
}
func TestWebPushUsesEncryptedFakeServiceAndRevocation(t *testing.T) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	must(t, err)
	auth := make([]byte, 16)
	_, err = rand.Read(auth)
	must(t, err)
	private, public, err := webpush.GenerateVAPIDKeys()
	must(t, err)
	plain := "A message is waiting in CodeATC"
	for _, status := range []int{201, 410} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			must(t, err)
			if strings.Contains(string(raw), plain) || r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("Authorization") == "" {
				t.Error("unencrypted or unauthenticated push")
			}
			w.WriteHeader(status)
		}))
		sub := &webpush.Subscription{Endpoint: server.URL, Keys: webpush.Keys{P256dh: base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), Auth: base64.RawURLEncoding.EncodeToString(auth)}}
		result := send(t.Context(), "webpush", credentials{Subscription: sub}, envelope{ID: "alpha", Body: plain}, vapidKeys{private, public}, server.Client(), time.Now())
		server.Close()
		if result.Status != status || result.Revoke != (status == 410) {
			t.Fatalf("%+v", result)
		}
	}
}
func TestBatchRetryAndSuppressionAfterRead(t *testing.T) {
	clock := storetest.NewClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	st := storetest.New(t, store.WithClock(clock.Now))
	v, err := openVault(t.TempDir(), false)
	must(t, err)
	m := &Module{st: st, v: v, now: clock.Now, base: "https://console.example.ts.net"}
	must(t, m.loadKeys(t.Context()))
	endpointPath := "/notifications/" + st.NewID()
	var calls atomic.Int32
	var delivered atomic.Pointer[envelope]
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != endpointPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var payload envelope
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		delivered.Store(&payload)
		if calls.Add(1) <= 2 {
			w.WriteHeader(503)
		} else {
			w.WriteHeader(204)
		}
	}))
	defer fake.Close()
	c := credentials{URL: fake.URL + endpointPath, SigningSecret: testSecret(t)}
	raw, _ := json.Marshal(c)
	id := st.NewID()
	secret, err := v.seal(id, "webhook", raw)
	must(t, err)
	must(t, st.SaveNotificationDestination(t.Context(), store.NotificationDestination{ID: id, Provider: "webhook", Label: "Example endpoint", Enabled: true, Primary: true, AllowPrivate: true, Secret: secret}, false, store.SystemActor))
	msg, created, err := st.CreateMessage(t.Context(), store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 1, Kind: store.MsgInstruction, Body: "Review the plan"})
	must(t, err)
	if !created {
		t.Fatal("message not created")
	}
	var createdAt, dueAt int64
	must(t, st.RawQueryRow(t.Context(), "SELECT created_at,due_at FROM notification_jobs WHERE source_id=$1", msg.ID).Scan(&createdAt, &dueAt))
	if createdAt != clock.Now().UnixMilli() || dueAt != createdAt+15000 || !m.now().Equal(st.Now()) {
		t.Fatalf("collection clocks: module=%s store=%s created=%d due=%d", m.now(), st.Now(), createdAt, dueAt)
	}
	// A readiness probe of a released port can reach this server from another
	// package. Neither it nor a foreign webhook may count as this destination.
	for _, foreign := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/healthz", "", http.StatusNotFound},
		{http.MethodPost, "/notifications/foreign", `{"version":1,"id":"foreign","count":1}`, http.StatusNotFound},
		{http.MethodPost, endpointPath, "not JSON", http.StatusBadRequest},
	} {
		req, err := http.NewRequestWithContext(t.Context(), foreign.method, fake.URL+foreign.path, strings.NewReader(foreign.body))
		must(t, err)
		response, err := fake.Client().Do(req)
		must(t, err)
		must(t, response.Body.Close())
		if response.StatusCode != foreign.status {
			t.Fatalf("foreign request %s %s: status %d, want %d", foreign.method, foreign.path, response.StatusCode, foreign.status)
		}
	}
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 0 {
		t.Fatalf("collection window skipped: payload=%+v", delivered.Load())
	}
	clock.Advance(15*time.Second - time.Millisecond)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 0 {
		t.Fatalf("collection window ended early: payload=%+v", delivered.Load())
	}
	clock.Advance(time.Millisecond)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 1 {
		t.Fatal("batch not sent")
	}
	if payload := delivered.Load(); payload.Kind != "message" || payload.Count != 1 || payload.Unread != nil || payload.OccurredAt != dueAt || !strings.Contains(payload.Body, msg.Body) {
		t.Fatalf("unexpected batch at collection deadline: %+v", payload)
	}
	entries, err := st.NotificationLog(t.Context(), "retrying", "", id)
	must(t, err)
	if len(entries) != 1 {
		t.Fatal("retry not persisted")
	}
	// Retry after the pacing interval, then model restart and read before the following retry.
	clock.Advance(time.Minute)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 2 {
		t.Fatal("retry not delivered to fake destination")
	}
	m = &Module{st: st, v: v, now: clock.Now, base: "https://console.example.ts.net"}
	must(t, m.loadKeys(t.Context()))
	_, err = st.MarkInboxRead(t.Context(), []string{msg.ID}, false)
	must(t, err)
	clock.Advance(time.Minute)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 2 {
		t.Fatal("read item retried")
	}
	entries, err = st.NotificationLog(t.Context(), "skipped_seen", "", id)
	must(t, err)
	if len(entries) != 1 {
		t.Fatal("suppression not logged")
	}
	pending, _, err := st.NotificationCounts(t.Context())
	must(t, err)
	if pending != 0 {
		t.Fatal("completed job retained")
	}
	// Quiet hours hold both sources; the digest excludes the one read during the hold.
	rule := store.DefaultNotificationRule()
	rule.QuietStart = "12:00"
	rule.QuietEnd = "13:00"
	rule.Zone = "UTC"
	must(t, st.SetNotificationRule(t.Context(), "global", &rule, store.SystemActor))
	var readID string
	for seq := int64(2); seq <= 4; seq++ {
		msg, _, err := st.CreateMessage(t.Context(), store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: seq, Kind: store.MsgInstruction, Body: "A digest item"})
		must(t, err)
		readID = msg.ID
	}
	clock.Advance(15 * time.Second)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 2 {
		t.Fatal("quiet hours sent an alert")
	}
	_, err = st.MarkInboxRead(t.Context(), []string{readID}, false)
	must(t, err)
	clock.Advance(time.Hour)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 3 || delivered.Load().Count != 2 {
		t.Fatal("quiet digest did not contain exactly two unseen sources")
	}
	accepted, err := st.NotificationLog(t.Context(), "accepted", "", id)
	must(t, err)
	if len(accepted) != 2 {
		t.Fatal("digest acceptance missing")
	}
}
func TestQuietHoursAcrossDSTAndUnicodePreview(t *testing.T) {
	rule := store.NotificationRule{QuietStart: "22:00", QuietEnd: "08:00", Zone: "America/New_York"}
	now := time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC)
	end := quietUntil(now, rule)
	if end != time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC) {
		t.Fatalf("DST hold end %s", end)
	}
	now = time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	end = quietUntil(now, rule)
	if end != time.Date(2026, 11, 1, 13, 0, 0, 0, time.UTC) {
		t.Fatal("repeated local hour")
	}
	if len([]rune(preview(strings.Repeat("界", 300)))) != 240 {
		t.Fatal("preview splits Unicode")
	}
	if strings.ContainsAny(preview("hello\nworld\x00"), "\n\x00") {
		t.Fatal("control characters retained")
	}
}

func TestRetryBudgetsAndSevenDayQuietExpiry(t *testing.T) {
	clock := storetest.NewClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	st := storetest.New(t, store.WithClock(clock.Now))
	v, err := openVault(t.TempDir(), false)
	must(t, err)
	m := &Module{st: st, v: v, now: clock.Now}
	must(t, m.loadKeys(t.Context()))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	id := st.NewID()
	raw, _ := json.Marshal(credentials{URL: server.URL, SigningSecret: testSecret(t)})
	secret, err := v.seal(id, "webhook", raw)
	must(t, err)
	d := store.NotificationDestination{ID: id, Label: "Example bridge", Provider: "webhook", Enabled: true, Primary: true, Secret: secret, AllowPrivate: true}
	must(t, st.SaveNotificationDestination(t.Context(), d, false, store.SystemActor))
	source := func(seq int64) {
		t.Helper()
		_, _, err := st.CreateMessage(t.Context(), store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: seq, Kind: store.MsgInstruction, Body: "Example"})
		must(t, err)
	}
	source(1)
	for range 9 {
		clock.Advance(time.Hour)
		must(t, m.dispatch(t.Context()))
	}
	if calls.Load() != 8 {
		t.Fatalf("attempt count %d", calls.Load())
	}
	pending, _, err := st.NotificationCounts(t.Context())
	must(t, err)
	if pending != 0 {
		t.Fatal("retry budget did not terminate job")
	}
	source(2)
	clock.Advance(time.Minute)
	must(t, m.dispatch(t.Context()))
	clock.Advance(25 * time.Hour)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 9 {
		t.Fatal("24-hour retry deadline ignored")
	}
	rule := store.DefaultNotificationRule()
	rule.QuietStart = "00:00"
	rule.QuietEnd = "23:59"
	rule.Zone = "UTC"
	must(t, st.SetNotificationRule(t.Context(), "global", &rule, store.SystemActor))
	source(3)
	clock.Advance(time.Minute)
	must(t, m.dispatch(t.Context()))
	clock.Advance(8 * 24 * time.Hour)
	must(t, m.dispatch(t.Context()))
	if calls.Load() != 9 {
		t.Fatal("stale quiet job was delivered")
	}
	entries, err := st.NotificationLog(t.Context(), "expired", "", id)
	must(t, err)
	if len(entries) != 2 {
		t.Fatal("expiry metadata missing")
	}
}

// TestUnreadCountRidesOnWebPushOnly proves that a Web Push payload carries the inbox's unread count while the
// unread_badge setting is on and 0 while it is off, and that no other provider's envelope carries it (notifications.md,
// "The unread count outside the page").
func TestUnreadCountRidesOnWebPushOnly(t *testing.T) {
	st := storetest.New(t)
	m := &Module{st: st}
	ctx := t.Context()
	for i := range 2 {
		if _, _, err := st.CreateMessage(ctx, store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: int64(i + 1), Kind: store.MsgNotice, Body: "Done"}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := m.unreadFor(ctx, "webpush")
	if err != nil || n == nil || *n != 2 {
		t.Fatalf("webpush unread = %v, %v; want 2", n, err)
	}
	raw, _ := json.Marshal(envelope{ID: "alpha", Body: "Done", Unread: n})
	if !strings.Contains(string(raw), `"unread":2`) {
		t.Fatalf("payload %s has no unread", raw)
	}
	for _, provider := range []string{"webhook", "ntfy", "email"} {
		if n, err := m.unreadFor(ctx, provider); err != nil || n != nil {
			t.Fatalf("%s unread = %v, %v; want none", provider, n, err)
		}
	}
	raw, _ = json.Marshal(envelope{ID: "alpha", Body: "Done"})
	if strings.Contains(string(raw), "unread") {
		t.Fatalf("envelope without a count has one: %s", raw)
	}
	if _, err := st.ChangeSettings(ctx, map[string]any{store.SettingUnreadBadge: false}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	if n, err := m.unreadFor(ctx, "webpush"); err != nil || n == nil || *n != 0 {
		t.Fatalf("webpush unread with the setting off = %v, %v; want 0", n, err)
	}
	if n, err := m.unreadFor(ctx, "webhook"); err != nil || n != nil {
		t.Fatalf("webhook unread with the setting off = %v, %v; want none", n, err)
	}
}

// TestDispatchSendsAFreshUnreadCountAndTheInboxFlag proves that the Web Push payload dispatch sends carries the unread
// count and the inbox flag, and that a retry of the frozen payload carries the count of its own attempt
// (notifications.md, "The unread count outside the page").
func TestDispatchSendsAFreshUnreadCountAndTheInboxFlag(t *testing.T) {
	clock := storetest.NewClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	st := storetest.New(t, store.WithClock(clock.Now))
	ctx := t.Context()
	v, err := openVault(t.TempDir(), false)
	must(t, err)
	var sent []envelope
	m := &Module{st: st, v: v, now: clock.Now, sent: func(d store.NotificationDestination, p envelope) sendResult {
		if d.Provider != "webpush" {
			t.Errorf("sent to %s", d.Provider)
		}
		sent = append(sent, p)
		if len(sent) == 1 {
			return sendResult{Status: 503, Code: "http_503", Transient: true}
		}
		return sendResult{Status: 201}
	}}
	must(t, m.loadKeys(ctx))
	// An unread message from before the destination has no alert, but counts.
	earlier, _, err := st.CreateMessage(ctx, store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 1, Kind: store.MsgNotice, Body: "Earlier"})
	must(t, err)
	raw, _ := json.Marshal(credentials{Subscription: &webpush.Subscription{Endpoint: "https://fcm.googleapis.com/fcm/send/example", Keys: webpush.Keys{P256dh: "key", Auth: "auth"}}})
	id := st.NewID()
	secret, err := v.seal(id, "webpush", raw)
	must(t, err)
	must(t, st.SaveNotificationDestination(ctx, store.NotificationDestination{ID: id, Provider: "webpush", Label: "Example phone", Enabled: true, Primary: true, Secret: secret}, true, store.SystemActor))
	_, _, err = st.CreateMessage(ctx, store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 2, Kind: store.MsgInstruction, Body: "Review the plan"})
	must(t, err)
	clock.Advance(15 * time.Second)
	must(t, m.dispatch(ctx))
	if len(sent) != 1 || sent[0].Unread == nil || *sent[0].Unread != 2 || !sent[0].Inbox {
		t.Fatalf("first attempt = %+v; want unread 2 and the inbox flag", sent)
	}
	_, err = st.MarkInboxRead(ctx, []string{earlier.ID}, false)
	must(t, err)
	clock.Advance(time.Minute)
	must(t, m.dispatch(ctx))
	if len(sent) != 2 || sent[1].ID != sent[0].ID || sent[1].Body != sent[0].Body {
		t.Fatalf("retry = %+v; want the frozen payload again", sent)
	}
	if sent[1].Unread == nil || *sent[1].Unread != 1 || !sent[1].Inbox {
		t.Fatalf("retry unread = %v, inbox %v; want 1 and the inbox flag", sent[1].Unread, sent[1].Inbox)
	}
}

// TestOnlyInboxSourcesAreAboutTheInbox proves which alerts the service worker may close once the inbox is read: those of
// messages and of the notices whose source is an inbox message, never a request's, an approval's or an event notice's.
func TestOnlyInboxSourcesAreAboutTheInbox(t *testing.T) {
	for _, c := range []struct {
		job  store.NotificationJob
		want bool
	}{
		{store.NotificationJob{Kind: "message"}, true},
		{store.NotificationJob{Kind: "notice", Transition: "worker_ended"}, true},
		{store.NotificationJob{Kind: "notice", Transition: "restart_exhausted"}, true},
		{store.NotificationJob{Kind: "notice", Transition: "session.launch_failed"}, false},
		{store.NotificationJob{Kind: "notice", Transition: "launch.dequeued"}, false},
		{store.NotificationJob{Kind: "request"}, false},
		{store.NotificationJob{Kind: "approval"}, false},
		{store.NotificationJob{Kind: "test"}, false},
	} {
		if got := c.job.AboutInbox(); got != c.want {
			t.Errorf("%s %s: AboutInbox = %v, want %v", c.job.Kind, c.job.Transition, got, c.want)
		}
	}
}

// TestUnreadCountLeavesHiddenNoticesOut proves that while notices_in_inbox is off a Web Push payload's unread count
// leaves the console's notices out, which the Inbox then hides (messaging.md, "Owner inbox").
func TestUnreadCountLeavesHiddenNoticesOut(t *testing.T) {
	st := storetest.New(t)
	m := &Module{st: st}
	ctx := t.Context()
	if _, _, err := st.CreateMessage(ctx, store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 1, Kind: store.MsgNotice, Body: "Done"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateMessage(ctx, store.NewMessage{Address: "owner", FromKind: store.FromSystem, FromID: store.SystemActor.ID, SenderSeq: 1, Kind: store.MsgNotice, Body: "A launch expired"}); err != nil {
		t.Fatal(err)
	}
	if n, err := m.unreadFor(ctx, "webpush"); err != nil || n == nil || *n != 2 {
		t.Fatalf("webpush unread = %v, %v; want 2", n, err)
	}
	if _, err := st.ChangeSettings(ctx, map[string]any{store.SettingNoticesInInbox: false}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	if n, err := m.unreadFor(ctx, "webpush"); err != nil || n == nil || *n != 1 {
		t.Fatalf("webpush unread with the notices hidden = %v, %v; want 1", n, err)
	}
}
