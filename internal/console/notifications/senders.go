package notifications

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	webpush "github.com/SherClockHolmes/webpush-go"
)

type credentials struct {
	UserKey       string                `json:"user_key,omitempty"`
	RoomID        string                `json:"room_id,omitempty"`
	Username      string                `json:"username,omitempty"`
	Password      string                `json:"password,omitempty"`
	From          string                `json:"from,omitempty"`
	To            string                `json:"to,omitempty"`
	URL           string                `json:"url,omitempty"`
	Token         string                `json:"token,omitempty"`
	ChatID        string                `json:"chat_id,omitempty"`
	SigningSecret string                `json:"signing_secret,omitempty"`
	Subscription  *webpush.Subscription `json:"subscription,omitempty"`
}
type vapidKeys struct {
	Private string `json:"private"`
	Public  string `json:"public"`
}
type envelope struct {
	Version    int    `json:"version"`
	ID         string `json:"id"`
	OccurredAt int64  `json:"occurred_at"`
	Kind       string `json:"kind,omitempty"`
	Project    string `json:"project,omitempty"`
	Sender     string `json:"sender,omitempty"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	URL        string `json:"url,omitempty"`
	Count      int    `json:"count"`
	// Unread is the inbox's unread count, on Web Push only and only while the unread_badge setting is on, so the
	// service worker can badge the app's icon while the app is closed.
	Unread *int `json:"unread,omitempty"`
	// Inbox marks a Web Push alert whose every source is a message of the inbox, so the service worker closes it once
	// the inbox is read and leaves the others.
	Inbox bool `json:"inbox,omitempty"`
	// Answer is the approval or owner request that a Web Push alert's Approve and Deny buttons answer (notifications.md,
	// "Answering from an alert"). Only its kind and ID: never an option's label.
	Answer *pushAnswer `json:"answer,omitempty"`
}

// pushAnswer names what an alert's buttons answer: kind approval or request, and its ID.
type pushAnswer struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}
type sendResult struct {
	Status    int           `json:"http_status"`
	Code      string        `json:"error_code,omitempty"`
	Retry     time.Duration `json:"-"`
	Transient bool          `json:"-"`
	Revoke    bool          `json:"-"`
}

func preview(text string) string {
	var b strings.Builder
	count := 0
	for _, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			r = ' '
		}
		if count == 240 {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

// Discord's markdown and automatic links are independent of allowed_mentions.
func escapeDiscord(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\*_`~|[]()#<>-+!", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
		if r == ':' || r == '.' {
			b.WriteRune('\u200b')
		}
	}
	return b.String()
}

// Google Chat's text contract has no plain-text flag. Neutralize its formatting
// delimiters without displaying backslash escapes as literal text.
func escapeGoogleChat(s string) string {
	return strings.NewReplacer("*", "＊", "_", "＿", "~", "～", "`", "｀", "<", "＜", ">", "＞", ":", ":\u200b", ".", ".\u200b").Replace(s)
}
func retryAfter(h string, now time.Time) time.Duration {
	if n, err := strconv.ParseInt(h, 10, 64); err == nil && n > 0 {
		return time.Duration(min(n, 86401)) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil && t.After(now) {
		return min(t.Sub(now), 24*time.Hour+time.Second)
	}
	return 0
}

// send owns only the provider contract. Durable retries belong to the worker.
func send(ctx context.Context, provider string, c credentials, p envelope, keys vapidKeys, client *http.Client, now time.Time) sendResult {
	var response *http.Response
	var err error
	if provider == "webpush" {
		if c.Subscription == nil {
			return sendResult{Code: "invalid_subscription"}
		}
		raw, _ := json.Marshal(p)
		response, err = webpush.SendNotificationWithContext(ctx, raw, c.Subscription, &webpush.Options{HTTPClient: client, Subscriber: "https://example.com", VAPIDPublicKey: keys.Public, VAPIDPrivateKey: keys.Private, TTL: 86400, Topic: p.ID})
	} else {
		endpoint := c.URL
		if provider == "pushover" {
			endpoint = "https://api.pushover.net/1/messages.json"
		}
		if provider == "gotify" {
			endpoint = strings.TrimRight(endpoint, "/") + "/message"
		}
		if provider == "matrix" {
			endpoint = strings.TrimRight(endpoint, "/") + "/_matrix/client/v3/rooms/" + url.PathEscape(c.RoomID) + "/send/m.room.message/" + url.PathEscape(p.ID)
		}
		if provider == "telegram" {
			endpoint = "https://api.telegram.org/bot" + url.PathEscape(c.Token) + "/sendMessage"
		}
		req, result := providerRequest(ctx, provider, endpoint, c, p, now)
		if result.Code != "" {
			return result
		}
		response, err = client.Do(req)
	}
	if err != nil {
		return sendResult{Code: "transport_error", Transient: true}
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8193))
	if err != nil || len(body) > 8192 {
		return sendResult{Status: response.StatusCode, Code: "response_limit", Transient: true}
	}
	result := sendResult{Status: response.StatusCode, Retry: retryAfter(response.Header.Get("Retry-After"), now)}
	if response.StatusCode == 429 || response.StatusCode >= 500 {
		result.Code = "provider_retry"
		result.Transient = true
		var data struct {
			RetryAfter   float64 `json:"retry_after"`
			RetryAfterMS int64   `json:"retry_after_ms"`
			Parameters   struct {
				RetryAfter int `json:"retry_after"`
			} `json:"parameters"`
		}
		if json.Unmarshal(body, &data) == nil {
			delay := time.Duration(data.RetryAfter * float64(time.Second))
			if provider == "matrix" && data.RetryAfterMS > 0 {
				delay = time.Duration(min(data.RetryAfterMS, int64(86400001))) * time.Millisecond
			}
			if data.Parameters.RetryAfter > 0 {
				delay = time.Duration(data.Parameters.RetryAfter) * time.Second
			}
			if data.RetryAfter > 86400 || data.Parameters.RetryAfter > 86400 {
				delay = 24*time.Hour + time.Second
			}
			if delay > result.Retry {
				result.Retry = delay
			}
		}
		return result
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		result.Code = "provider_rejected"
		result.Revoke = provider == "webpush" && (response.StatusCode == 404 || response.StatusCode == 410)
		return result
	}
	if provider == "slack" && strings.TrimSpace(string(body)) != "ok" {
		result.Code = "application_error"
	}
	if provider == "pushover" {
		var data struct {
			Status int `json:"status"`
		}
		if json.Unmarshal(body, &data) != nil || data.Status != 1 {
			result.Code = "application_error"
		}
	}
	if provider == "matrix" {
		var data struct {
			EventID string `json:"event_id"`
		}
		if json.Unmarshal(body, &data) != nil || data.EventID == "" {
			result.Code = "application_error"
		}
	}
	if provider == "telegram" {
		var data struct {
			OK bool `json:"ok"`
		}
		if json.Unmarshal(body, &data) != nil || !data.OK {
			result.Code = "application_error"
		}
	}
	return result
}
func providerRequest(ctx context.Context, provider, endpoint string, c credentials, p envelope, now time.Time) (*http.Request, sendResult) {
	var body []byte
	contentType := "application/json"
	text := p.Body
	if p.URL != "" {
		text += "\n" + p.URL
	}
	var data any
	switch provider {
	case "pushover":
		values := url.Values{"token": {c.Token}, "user": {c.UserKey}, "message": {p.Body}, "title": {"CodeATC"}, "priority": {"0"}}
		if p.URL != "" {
			values.Set("url", p.URL)
		}
		body = []byte(values.Encode())
		contentType = "application/x-www-form-urlencoded"
	case "gotify":
		data = map[string]any{"title": "CodeATC", "message": text, "priority": 5}
	case "matrix":
		data = map[string]any{"msgtype": "m.text", "body": text, "format": "org.matrix.custom.html", "formatted_body": strings.ReplaceAll(html.EscapeString(text), "\n", "<br>"), "m.mentions": map[string]any{}}
	case "ntfy":
		body = []byte(p.Body)
		contentType = "text/plain; charset=utf-8"
	case "discord":
		u, err := url.Parse(endpoint)
		if err != nil {
			return nil, sendResult{Code: "invalid_destination"}
		}
		query := u.Query()
		query.Set("wait", "true")
		u.RawQuery = query.Encode()
		endpoint = u.String()
		if p.URL != "" {
			text = escapeDiscord(p.Body) + "\n<" + p.URL + ">"
		}
		if p.URL == "" {
			text = escapeDiscord(p.Body)
		}
		data = map[string]any{"content": text, "flags": 4, "allowed_mentions": map[string]any{"parse": []string{}}}
	case "slack":
		data = map[string]any{"text": text, "mrkdwn": false, "parse": "none", "unfurl_links": false, "unfurl_media": false, "blocks": []any{map[string]any{"type": "section", "text": map[string]any{"type": "plain_text", "text": text, "emoji": false}}}}
	case "google_chat":
		text = escapeGoogleChat(p.Body)
		if p.URL != "" {
			text += "\n" + p.URL
		}
		data = map[string]string{"text": text}
	case "telegram":
		data = map[string]any{"chat_id": c.ChatID, "text": text, "link_preview_options": map[string]bool{"is_disabled": true}}
	case "webhook":
		data = p
	default:
		return nil, sendResult{Code: "unknown_provider"}
	}
	if data != nil {
		body, _ = json.Marshal(data)
	}
	if len(body) > 65536 {
		return nil, sendResult{Code: "request_limit"}
	}
	method := http.MethodPost
	if provider == "matrix" {
		method = http.MethodPut
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, sendResult{Code: "invalid_destination"}
	}
	req.Header.Set("Content-Type", contentType)
	if provider == "gotify" {
		req.Header.Set("X-Gotify-Key", c.Token)
	}
	if provider == "matrix" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if provider == "ntfy" {
		req.Header.Set("Title", "CodeATC")
		if p.URL != "" {
			req.Header.Set("Click", p.URL)
		}
	}
	if (provider == "ntfy" || provider == "webhook") && c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if provider == "webhook" {
		timestamp := strconv.FormatInt(now.Unix(), 10)
		mac := hmac.New(sha256.New, []byte(c.SigningSecret))
		_, _ = mac.Write([]byte(timestamp + "."))
		_, _ = mac.Write(body)
		req.Header.Set("X-CodeATC-Id", p.ID)
		req.Header.Set("X-CodeATC-Timestamp", timestamp)
		req.Header.Set("X-CodeATC-Signature", "v1="+hex.EncodeToString(mac.Sum(nil)))
	}
	return req, sendResult{}
}
