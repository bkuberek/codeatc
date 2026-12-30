package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Module sends alerts only from the console, never from a daemon.
type Module struct {
	st      *store.Store
	hub     *console.Hub
	v       *vault
	keys    vapidKeys
	base    string
	dataDir string
	logger  *slog.Logger
	mu      sync.Mutex
	now     func() time.Time
	// sent, when set, takes the place of the network in a test: it gets each payload dispatch sends.
	sent func(store.NotificationDestination, envelope) sendResult
}

func New() *Module { return &Module{} }
func (m *Module) Register(r *console.Routes) error {
	m.st, m.hub, m.now = r.Store(), r.Hub(), r.Store().Now
	m.base = r.Config().BaseURL
	m.dataDir = r.Config().DataDir
	m.logger = r.Logger()
	if !canonicalRoot(m.base) {
		m.base = ""
	}
	if err := m.initialize(context.Background()); err != nil {
		if !errors.Is(err, errKey) {
			return err
		}
		m.v = nil
		m.keys = vapidKeys{}
	}
	r.Owner("GET /v1/notifications", m.get)
	r.Owner("POST /v1/notifications/destinations", m.save)
	r.Owner("PUT /v1/notifications/destinations/{id}", m.save)
	r.Owner("DELETE /v1/notifications/destinations/{id}", m.remove)
	r.Owner("POST /v1/notifications/destinations/{id}/test", m.test)
	r.Owner("PUT /v1/notifications/rules/{scope}", m.rule)
	r.Owner("POST /v1/notifications/devices", m.device)
	r.Owner("POST /v1/notifications/devices/prepare", m.prepareDevice)
	r.Owner("POST /v1/notifications/reset", m.reset)
	r.Owner("DELETE /v1/notifications/devices/{id}", m.remove)
	r.Owner("GET /v1/notifications/log", m.log)
	r.Owner("POST /v1/notifications/attention/{kind}/{id}", m.attention)
	r.Owner("POST /v1/notifications/rotate-key", m.rotate)
	r.Go(m.run)
	return nil
}

// initialize validates encrypted records without creating VAPID keys.
func (m *Module) initialize(ctx context.Context) error {
	existing, err := m.st.HasNotificationSecrets(ctx)
	if err != nil {
		return err
	}
	m.v, err = openVault(m.dataDir, existing)
	if err != nil {
		return err
	}
	if err = m.loadKeys(ctx); err != nil {
		return err
	}
	// Check every encrypted record before serving, including retained retry payloads.
	ds, err := m.st.NotificationDestinations(ctx)
	if err != nil {
		return err
	}
	for _, d := range ds {
		if _, err := m.decrypt(d); err != nil {
			return err
		}
	}
	prepared, err := m.st.PreparedNotificationJobs(ctx)
	if err != nil {
		return err
	}
	providers := map[string]string{}
	for _, d := range ds {
		providers[d.ID] = d.Provider
	}
	for _, j := range prepared {
		if _, err := m.v.open(j.BatchID, providers[j.DestinationID], j.Payload); err != nil {
			return err
		}
	}
	return nil
}
func (m *Module) loadKeys(ctx context.Context) error {
	secret, err := m.st.NotificationSecret(ctx, "vapid")
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	raw, err := m.v.open("vapid", "vapid", secret)
	if err != nil || json.Unmarshal(raw, &m.keys) != nil {
		return errKey
	}
	return nil
}
func invalid(message string) error { return protocol.Invalid("%s", message) }
func (m *Module) get(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ds, err := m.st.NotificationDestinations(r.Context())
	if err != nil {
		return err
	}
	rules, err := m.st.NotificationRules(r.Context())
	if err != nil {
		return err
	}
	if _, ok := rules["global"]; !ok {
		rules["global"] = store.DefaultNotificationRule()
	}
	devices := []store.NotificationDestination{}
	for _, d := range ds {
		if d.Provider == "webpush" {
			devices = append(devices, d)
		}
	}
	pending, failed, err := m.st.NotificationCounts(r.Context())
	if err != nil {
		return err
	}
	if ds == nil {
		ds = []store.NotificationDestination{}
	}
	lastResults := map[string]store.NotificationLogEntry{}
	for _, d := range ds {
		last, err := m.st.NotificationLastResult(r.Context(), d.ID)
		if err == nil {
			lastResults[d.ID] = last
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	protocol.WriteJSON(w, 200, map[string]any{"key_unavailable": m.v == nil, "last_results": lastResults, "destinations": ds, "devices": devices, "rules": rules, "vapid_public_key": m.keys.Public, "links_available": m.base != "", "pending": pending, "failed": failed})
	return nil
}

type destinationInput struct {
	Label              string      `json:"label"`
	Provider           string      `json:"provider"`
	Enabled            bool        `json:"enabled"`
	Primary            bool        `json:"primary"`
	Fanout             bool        `json:"fanout"`
	Private            bool        `json:"private_alert"`
	Link               bool        `json:"include_link"`
	AllowPrivate       bool        `json:"allow_private"`
	ConfirmPrivateHost bool        `json:"confirm_private_host"`
	Credentials        credentials `json:"credentials"`
}

func validateCredentials(provider string, c credentials, allowPrivate bool) error {
	if strings.ContainsAny(c.Token+c.ChatID+c.SigningSecret+c.UserKey+c.RoomID+c.Username+c.Password+c.From+c.To, "\r\n\x00") || len(c.Token) > 4096 || len(c.ChatID) > 256 || len(c.SigningSecret) > 4096 || len(c.URL) > 8192 {
		return invalid("Invalid notification credentials")
	}
	if len(c.UserKey)+len(c.RoomID)+len(c.Username)+len(c.Password)+len(c.From)+len(c.To) > 8192 {
		return invalid("Invalid notification credentials")
	}
	switch provider {
	case "email":
		if c.Username == "" || c.Password == "" || !singleMailbox(c.From) || !singleMailbox(c.To) {
			return invalid("Email requires username, app password, sender, and one recipient")
		}
	case "pushover":
		if c.Token == "" || c.UserKey == "" || c.URL != "" || allowPrivate {
			return invalid("Pushover requires application token and user key, without a custom URL")
		}
		return nil
	case "gotify", "matrix":
		u, err := url.Parse(c.URL)
		if err != nil || u.RawQuery != "" || u.ForceQuery || c.Token == "" || provider == "matrix" && (!strings.HasPrefix(c.RoomID, "!") || !strings.Contains(c.RoomID, ":")) {
			return invalid("Supply a base URL, access token, and Matrix room ID when required")
		}
	case "telegram":
		if c.Token == "" || c.ChatID == "" || strings.ContainsAny(c.Token, "/?#% ") {
			return invalid("Telegram requires a bot token and chat ID")
		}
		return nil
	case "webhook":
		if len(c.SigningSecret) < 32 {
			return invalid("Webhook signing secret must be at least 32 characters")
		}
	case "ntfy", "discord", "slack", "google_chat":
	default:
		return invalid("Unknown notification provider")
	}
	if _, err := validateURL(c.URL, provider, allowPrivate); err != nil {
		return invalid("Destination URL is invalid or requires explicit private-network permission")
	}
	return nil
}
func (m *Module) decrypt(d store.NotificationDestination) (credentials, error) {
	var c credentials
	raw, err := m.v.open(d.ID, d.Provider, d.Secret)
	if err != nil {
		return c, err
	}
	if json.Unmarshal(raw, &c) != nil {
		return c, errKey
	}
	return c, nil
}
func mergeCredentials(old, replacement credentials) credentials {
	if replacement.URL != "" {
		old.URL = replacement.URL
	}
	if replacement.Token != "" {
		old.Token = replacement.Token
	}
	if replacement.ChatID != "" {
		old.ChatID = replacement.ChatID
	}
	if replacement.SigningSecret != "" {
		old.SigningSecret = replacement.SigningSecret
	}
	if replacement.UserKey != "" {
		old.UserKey = replacement.UserKey
	}
	if replacement.RoomID != "" {
		old.RoomID = replacement.RoomID
	}
	if replacement.Username != "" {
		old.Username = replacement.Username
	}
	if replacement.Password != "" {
		old.Password = replacement.Password
	}
	if replacement.From != "" {
		old.From = replacement.From
	}
	if replacement.To != "" {
		old.To = replacement.To
	}
	return old
}
func (m *Module) save(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.v == nil {
		return keyUnavailable()
	}
	var in destinationInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	in.Label = preview(in.Label)
	if in.Label == "" || len([]rune(in.Label)) > 80 {
		return invalid("A destination label of at most 80 characters is required")
	}
	if in.Link && m.base == "" {
		return invalid("Set canonical HTTPS ATC_TOWER_BASE_URL or omit notification links")
	}
	id := r.PathValue("id")
	if id == "" && in.Provider == "webpush" {
		return invalid("Register Web Push through Enable on this device")
	}
	c := in.Credentials
	if id == "" {
		id = m.st.NewID()
	} else {
		d, err := m.st.NotificationDestination(r.Context(), id)
		if err != nil {
			return err
		}
		if d.Provider != in.Provider {
			return invalid("Provider cannot be changed")
		}
		old, err := m.decrypt(d)
		if err != nil {
			return err
		}
		c = mergeCredentials(old, c)
		if in.AllowPrivate && destinationHost(old.URL) != destinationHost(c.URL) && !in.ConfirmPrivateHost {
			in.AllowPrivate = false
		}
	}
	if in.Provider != "webpush" {
		if err := validateCredentials(in.Provider, c, in.AllowPrivate); err != nil {
			return err
		}
	}
	raw, _ := json.Marshal(c)
	secret, err := m.v.seal(id, in.Provider, raw)
	if err != nil {
		return err
	}
	d := store.NotificationDestination{ID: id, Label: in.Label, Provider: in.Provider, Enabled: in.Enabled, Primary: in.Primary, Fanout: in.Fanout, Private: in.Private, Link: in.Link, AllowPrivate: in.AllowPrivate, Secret: secret}
	if err = m.st.SaveNotificationDestination(r.Context(), d, false, store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	m.hub.Poke()
	protocol.WriteJSON(w, 200, d)
	return nil
}
func (m *Module) remove(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.st.DeleteNotificationDestination(r.Context(), r.PathValue("id"), store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	m.hub.Poke()
	w.WriteHeader(204)
	return nil
}
func (m *Module) device(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.v == nil {
		return keyUnavailable()
	}
	var in struct {
		Label        string               `json:"label"`
		Subscription webpush.Subscription `json:"subscription"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if len(in.Label) == 0 || len([]rune(in.Label)) > 80 {
		return invalid("A device label of at most 80 characters is required")
	}
	if _, err := validateURL(in.Subscription.Endpoint, "webpush", false); err != nil {
		return invalid("Unsupported push service")
	}
	if err := validateSubscriptionKeys(in.Subscription.Keys.P256dh, in.Subscription.Keys.Auth); err != nil {
		return invalid("Invalid push subscription")
	}
	if err := m.ensureKeys(r.Context()); err != nil {
		return err
	}
	// Re-registering the same device must not fan out duplicates.
	ds, err := m.st.NotificationDestinations(r.Context())
	if err != nil {
		return err
	}
	id := m.st.NewID()
	primary := len(ds) == 0
	for _, d := range ds {
		if d.Provider == "webpush" {
			c, err := m.decrypt(d)
			if err != nil {
				return err
			}
			if c.Subscription != nil && c.Subscription.Endpoint == in.Subscription.Endpoint {
				id = d.ID
				primary = d.Primary
			}
		}
	}
	c := credentials{Subscription: &in.Subscription}
	raw, _ := json.Marshal(c)
	secret, err := m.v.seal(id, "webpush", raw)
	if err != nil {
		return err
	}
	d := store.NotificationDestination{ID: id, Provider: "webpush", Label: preview(in.Label), Enabled: true, Primary: primary, Fanout: !primary, Link: m.base != "", Secret: secret}
	if err = m.st.SaveNotificationDestination(r.Context(), d, true, store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	protocol.WriteJSON(w, 201, d)
	return nil
}
func (m *Module) rule(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in *store.NotificationRule
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	scope := r.PathValue("scope")
	if scope != "global" && scope != "unprojected" {
		p, err := m.st.GetProject(r.Context(), scope)
		if err != nil {
			return err
		}
		scope = p.ID
	}
	if in != nil {
		for _, kind := range in.Kinds {
			if kind != "message" && kind != "request" && kind != "approval" && kind != "notice" {
				return invalid("Unknown notification kind")
			}
		}
		if in.QuietStart != "" || in.QuietEnd != "" {
			if _, err := time.LoadLocation(in.Zone); err != nil || in.Zone == "Local" || in.Zone == "" {
				return invalid("Quiet hours require an IANA time zone")
			}
			if _, err := time.Parse("15:04", in.QuietStart); err != nil {
				return invalid("Quiet start must be HH:MM")
			}
			if _, err := time.Parse("15:04", in.QuietEnd); err != nil || in.QuietEnd == in.QuietStart {
				return invalid("Quiet end must differ from start")
			}
		}
		for _, id := range in.Destinations {
			if _, err := m.st.NotificationDestination(r.Context(), id); err != nil {
				return invalid("Unknown notification destination")
			}
		}
	}
	if err := m.st.SetNotificationRule(r.Context(), scope, in, store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	m.hub.Poke()
	protocol.WriteJSON(w, 200, map[string]any{"scope": scope, "rule": in})
	return nil
}
func (m *Module) attention(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	if err := m.st.AcknowledgeNotification(r.Context(), r.PathValue("kind"), r.PathValue("id"), store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	m.hub.Poke()
	w.WriteHeader(204)
	return nil
}
func (m *Module) log(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	q := r.URL.Query()
	entries, err := m.st.NotificationLog(r.Context(), q.Get("status"), q.Get("kind"), q.Get("destination"))
	if err != nil {
		return err
	}
	if entries == nil {
		entries = []store.NotificationLogEntry{}
	}
	protocol.WriteJSON(w, 200, map[string]any{"entries": entries})
	return nil
}
func (m *Module) test(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.v == nil {
		return keyUnavailable()
	}
	d, err := m.st.NotificationDestination(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	ok, err := m.st.NotificationPace(r.Context(), d.ID, m.now().UnixMilli(), true)
	if err != nil {
		return err
	}
	if !ok {
		return &protocol.Error{Status: 429, Detail: protocol.ErrorDetail{Code: "rate_limited", Message: "Wait one minute before testing this destination again"}}
	}
	p := envelope{Version: 1, ID: m.st.NewID(), OccurredAt: m.now().UnixMilli(), Title: "CodeATC", Body: "CodeATC notification test", Count: 1}
	if d.Private {
		p.Body = "A message is waiting in CodeATC"
	}
	if d.Link {
		p.URL = m.base
	}
	deliver := m.prepareDelivery(r.Context(), d, p)
	m.mu.Unlock()
	result := deliver()
	m.mu.Lock()
	status := "accepted"
	if result.Code != "" {
		status = "failed"
	}
	j := store.NotificationJob{ID: p.ID, BatchID: p.ID, DestinationID: d.ID, Kind: "test", Attempts: 1}
	if err = m.st.FinishNotificationJob(r.Context(), j, d.Label, status, result.Status, result.Code, 0); err != nil {
		return err
	}
	protocol.WriteJSON(w, 200, map[string]any{"status": status, "result": result})
	return nil
}

// prepareDelivery snapshots credentials and keys under m.mu; the returned send runs without it.
func (m *Module) prepareDelivery(ctx context.Context, d store.NotificationDestination, p envelope) func() sendResult {
	if m.sent != nil {
		sent := m.sent
		return func() sendResult { return sent(d, p) }
	}
	c, err := m.decrypt(d)
	keys, now := m.keys, m.now()
	return func() (result sendResult) {
		defer func() {
			if result.Code != "" && m.logger != nil {
				m.logger.Warn("notification delivery failed", "provider", d.Provider, "error_code", result.Code, "http_status", result.Status)
			}
		}()
		if err != nil {
			return sendResult{Code: "key_unavailable"}
		}
		endpoint := c.URL
		if d.Provider == "pushover" {
			endpoint = "https://api.pushover.net/1/messages.json"
		}
		if d.Provider == "telegram" {
			endpoint = "https://api.telegram.org"
		}
		if d.Provider == "webpush" && c.Subscription != nil {
			endpoint = c.Subscription.Endpoint
		}
		u, err := validateURL(endpoint, d.Provider, d.AllowPrivate)
		if err != nil {
			return sendResult{Code: "invalid_destination"}
		}
		if d.Provider == "email" {
			return sendEmail(ctx, c, p, u, d.AllowPrivate)
		}
		client := destinationClient(u, d.AllowPrivate)
		defer client.CloseIdleConnections()
		return send(ctx, d.Provider, c, p, keys, client, now)
	}
}
func (m *Module) rotate(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.v == nil {
		return keyUnavailable()
	}
	if err := m.v.addVersion(); err != nil {
		return err
	}
	err := m.st.InTx(r.Context(), func(tx *store.Tx) error {
		ds, err := tx.NotificationDestinations(r.Context())
		if err != nil {
			return err
		}
		for _, d := range ds {
			raw, err := m.v.open(d.ID, d.Provider, d.Secret)
			if err != nil {
				return err
			}
			secret, err := m.v.seal(d.ID, d.Provider, raw)
			if err != nil {
				return err
			}
			if err = tx.ReplaceNotificationCiphertext(r.Context(), "notification_destinations", d.ID, secret); err != nil {
				return err
			}
		}
		prepared, err := tx.PreparedNotificationJobs(r.Context())
		if err != nil {
			return err
		}
		providers := map[string]string{}
		for _, d := range ds {
			providers[d.ID] = d.Provider
		}
		for _, j := range prepared {
			raw, err := m.v.open(j.BatchID, providers[j.DestinationID], j.Payload)
			if err != nil {
				return err
			}
			secret, err := m.v.seal(j.BatchID, providers[j.DestinationID], raw)
			if err != nil {
				return err
			}
			if err = tx.ReplaceNotificationPayload(r.Context(), j.ID, secret); err != nil {
				return err
			}
		}
		secret, err := tx.NotificationSecret(r.Context(), "vapid")
		if errors.Is(err, store.ErrNotFound) {
			_, err = tx.AppendEvent(r.Context(), store.NewEvent{Type: "notification.key_rotated", Actor: store.OwnerActor(owner.Login), Subject: store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID}})
			return err
		}
		if err != nil {
			return err
		}
		raw, err := m.v.open("vapid", "vapid", secret)
		if err != nil {
			return err
		}
		secret, err = m.v.seal("vapid", "vapid", raw)
		if err != nil {
			return err
		}
		if err := tx.SaveNotificationSecret(r.Context(), "vapid", secret); err != nil {
			return err
		}
		_, err = tx.AppendEvent(r.Context(), store.NewEvent{Type: "notification.key_rotated", Actor: store.OwnerActor(owner.Login), Subject: store.Subject{Kind: store.SubjectConsole, ID: store.ConsoleSubjectID}})
		return err
	})
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, 200, map[string]string{"result": "rotated; back up the keyring separately"})
	return nil
}

// canonicalRoot is intentionally independent of request headers.
func canonicalRoot(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/")
}

func keyUnavailable() error {
	return &protocol.Error{Status: 503, Detail: protocol.ErrorDetail{Code: "key_unavailable", Message: "Restore the notification keyring backup or confirm resetting notifications in Settings"}}
}
func (m *Module) prepareDevice(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.v == nil {
		return keyUnavailable()
	}
	if err := m.ensureKeys(r.Context()); err != nil {
		return err
	}
	protocol.WriteJSON(w, 200, map[string]string{"vapid_public_key": m.keys.Public})
	return nil
}
func (m *Module) reset(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if !in.Confirm {
		return invalid("Confirm discarding notification credentials, devices, rules, and pending deliveries")
	}
	if m.dataDir == "" {
		return keyUnavailable()
	}
	if m.v != nil {
		return invalid("Notifications are available; reset is only for key recovery")
	}
	if err := m.st.ResetNotificationCredentials(r.Context(), store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(m.dataDir, "notification-keys.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return keyUnavailable()
	}
	v, err := openVault(m.dataDir, false)
	if err != nil {
		return keyUnavailable()
	}
	m.v, m.keys = v, vapidKeys{}
	m.hub.Poke()
	w.WriteHeader(204)
	return nil
}

// destinationHost binds permission to a normalized host and effective port.
func destinationHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
		if u.Scheme == "smtp" {
			port = "587"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func (m *Module) ensureKeys(ctx context.Context) error {
	if m.keys.Public == "" {
		private, public, err := webpush.GenerateVAPIDKeys()
		if err != nil {
			return errKey
		}
		keys := vapidKeys{private, public}
		raw, _ := json.Marshal(keys)
		secret, err := m.v.seal("vapid", "vapid", raw)
		if err != nil {
			return err
		}
		if err = m.st.SaveNotificationSecret(ctx, "vapid", secret); err != nil {
			return err
		}
		m.keys = keys
	}
	return nil
}
