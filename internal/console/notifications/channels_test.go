package notifications

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"net/url"
	"strings"
	"testing"
	"time"
)

type channelRoundTrip func(*http.Request) (*http.Response, error)

func (f channelRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAdditionalHTTPChannels(t *testing.T) {
	for _, provider := range []string{"pushover", "gotify", "matrix"} {
		t.Run(provider, func(t *testing.T) {
			token := testSecret(t)
			p := envelope{ID: "alpha", Body: `<b>@room</b> **literal** & text`, URL: "https://console.example.ts.net/#/inbox"}
			c := credentials{URL: "https://example.com/prefix", Token: token, UserKey: "example-user", RoomID: "!alpha:example.com"}
			client := &http.Client{Transport: channelRoundTrip(func(r *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(r.Body)
				must(t, err)
				reply := `{}`
				switch provider {
				case "pushover":
					if r.URL.String() != "https://api.pushover.net/1/messages.json" || r.Method != "POST" {
						t.Error("wrong Pushover endpoint")
					}
					values, err := url.ParseQuery(string(body))
					must(t, err)
					if values.Get("token") != token || values.Get("user") != c.UserKey || values.Get("message") != p.Body || values.Get("url") != p.URL || values.Get("html") != "" {
						t.Error("wrong Pushover form")
					}
					reply = `{"status":1}`
				case "gotify":
					if r.URL.Path != "/prefix/message" || r.Header.Get("X-Gotify-Key") != token {
						t.Error("wrong Gotify request")
					}
					var data struct {
						Message  string
						Priority int
					}
					must(t, json.Unmarshal(body, &data))
					if data.Message != p.Body+"\n"+p.URL || data.Priority != 5 {
						t.Error("wrong Gotify content")
					}
				case "matrix":
					if r.Method != "PUT" || !strings.HasSuffix(r.URL.Path, "/send/m.room.message/alpha") || r.Header.Get("Authorization") != "Bearer "+token {
						t.Error("wrong Matrix request")
					}
					var data map[string]any
					must(t, json.Unmarshal(body, &data))
					if data["body"] != p.Body+"\n"+p.URL || data["msgtype"] != "m.text" || strings.Contains(data["formatted_body"].(string), "<b>") || !strings.Contains(data["formatted_body"].(string), "&lt;b&gt;") || data["m.mentions"] == nil {
						t.Error("unsafe Matrix content")
					}
					reply = `{"event_id":"$example"}`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply)), Header: http.Header{}}, nil
			})}
			if result := send(t.Context(), provider, c, p, vapidKeys{}, client, time.Now()); result.Code != "" {
				t.Fatalf("send failed: %s", result.Code)
			}
		})
	}
}

func TestAdditionalProviderFailures(t *testing.T) {
	for _, tc := range []struct {
		provider   string
		status     int
		body, code string
		transient  bool
	}{
		{"pushover", 200, `{"status":0}`, "application_error", false},
		{"matrix", 200, `{}`, "application_error", false},
		{"matrix", 429, `{"retry_after_ms":120000}`, "provider_retry", true},
		{"gotify", 401, `{"error":"private detail"}`, "provider_rejected", false},
		{"gotify", 503, `{}`, "provider_retry", true},
	} {
		t.Run(tc.provider+tc.code, func(t *testing.T) {
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(fake.Close)
			result := send(t.Context(), tc.provider, credentials{URL: fake.URL, RoomID: "!alpha:example.com"}, envelope{ID: "alpha"}, vapidKeys{}, &http.Client{Transport: channelRoundTrip(func(r *http.Request) (*http.Response, error) {
				u, err := url.Parse(fake.URL)
				if err != nil {
					return nil, err
				}
				r.URL.Scheme = u.Scheme
				r.URL.Host = u.Host
				return fake.Client().Transport.RoundTrip(r)
			})}, time.Now())
			if result.Code != tc.code || result.Transient != tc.transient {
				t.Fatalf("wrong result: %+v", result)
			}
			if tc.status == 429 && result.Retry != 2*time.Minute {
				t.Error("lost Matrix retry interval")
			}
		})
	}
}

func TestChannelCredentialsAndAddresses(t *testing.T) {
	valid := map[string]credentials{
		"pushover": {Token: "example-token", UserKey: "example-user"},
		"gotify":   {URL: "https://example.com/prefix", Token: "example-token"},
		"matrix":   {URL: "https://example.com/prefix", Token: "example-token", RoomID: "!alpha:example.com"},
		"email":    {URL: "smtp://example.com:587", Username: "example", Password: "example-app-password", From: "alerts@example.com", To: "owner@example.com"},
	}
	for provider, c := range valid {
		t.Run(provider, func(t *testing.T) {
			must(t, validateCredentials(provider, c, false))
			if merged := mergeCredentials(c, credentials{}); merged != c {
				t.Error("blank edit changed credentials")
			}
			replacement := credentials{UserKey: "replacement", RoomID: "!beta:example.com", Username: "beta", Password: "replacement", From: "beta@example.com", To: "alpha@example.com"}
			merged := mergeCredentials(c, replacement)
			if merged.UserKey != replacement.UserKey || merged.Password != replacement.Password || merged.From != replacement.From || merged.To != replacement.To || merged.RoomID != replacement.RoomID || merged.Username != replacement.Username {
				t.Error("replacement lost")
			}
			c.Token = "injected\r\nheader"
			if validateCredentials(provider, c, false) == nil {
				t.Error("accepted control characters")
			}
		})
	}
	for _, provider := range []string{"gotify", "matrix", "email"} {
		scheme := "https"
		if provider == "email" {
			scheme = "smtp"
		}
		if _, err := validateURL(scheme+"://127.0.0.1:587", provider, false); err == nil {
			t.Error("accepted unconfirmed loopback")
		}
		if _, err := validateURL(scheme+"://127.0.0.1:587", provider, true); err != nil {
			t.Error("rejected confirmed loopback")
		}
		if _, err := validateURL(scheme+"://169.254.169.254:587", provider, true); err == nil {
			t.Error("accepted metadata")
		}
	}
	for _, raw := range []string{"https://example.com:587", "smtp://example.com/path", "smtp://user:pass@example.com", "smtp://example.com?secret=example"} {
		if _, err := validateURL(raw, "email", false); err == nil {
			t.Error("accepted invalid SMTP URL")
		}
	}
	c := valid["email"]
	c.To = "alpha@example.com,beta@example.com"
	if validateCredentials("email", c, false) == nil {
		t.Error("accepted multiple recipients")
	}
	if destinationHost("smtp://example.com") != destinationHost("smtp://example.com:587") {
		t.Error("SMTP default port mismatch")
	}
}

func TestEmailAlternatives(t *testing.T) {
	c := credentials{From: "alerts@example.com", To: "owner@example.com"}
	p := envelope{ID: "alpha", Body: "<script>alert('example')</script> & **literal** 界", URL: "https://console.example.ts.net/#/inbox"}
	raw, err := emailMessage(c, p)
	must(t, err)
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	must(t, err)
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	must(t, err)
	reader := multipart.NewReader(msg.Body, params["boundary"])
	for _, kind := range []string{"text/plain", "text/html"} {
		part, err := reader.NextRawPart()
		must(t, err)
		data, err := io.ReadAll(quotedprintable.NewReader(part))
		must(t, err)
		if !strings.HasPrefix(part.Header.Get("Content-Type"), kind) {
			t.Error("wrong MIME alternative")
		}
		if kind == "text/plain" && strings.ReplaceAll(string(data), "\r\n", "\n") != p.Body+"\n"+p.URL {
			t.Error("plain text altered")
		}
		if kind == "text/html" && (strings.Contains(string(data), "<script>") || !strings.Contains(string(data), "&lt;script&gt;")) {
			t.Error("unsafe HTML")
		}
	}
}

// A real loopback SMTP conversation proves that credentials and DATA follow TLS.
func TestSMTPStartTLS(t *testing.T) {
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(certServer.Close)
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	for _, mode := range []string{"accepted", "no-starttls", "untrusted", "temporary", "permanent", "auth-unavailable"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			must(t, err)
			t.Cleanup(func() { _ = listener.Close() })
			done := make(chan struct{})
			t.Cleanup(func() { <-done })
			go func() {
				defer close(done)
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				rw := textproto.NewConn(conn)
				_ = rw.PrintfLine("220 example.com ESMTP")
				secure := false
				for {
					line, err := rw.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						if !secure && mode != "no-starttls" {
							_ = rw.PrintfLine("250-example.com\r\n250 STARTTLS")
						} else if mode == "auth-unavailable" {
							_ = rw.PrintfLine("250 example.com")
						} else {
							_ = rw.PrintfLine("250-example.com\r\n250 AUTH PLAIN")
						}
					case line == "STARTTLS":
						_ = rw.PrintfLine("220 Ready")
						tlsConn := tls.Server(conn, certServer.TLS)
						if err = tlsConn.Handshake(); err != nil {
							return
						}
						secure = true
						rw = textproto.NewConn(tlsConn)
					case strings.HasPrefix(line, "AUTH"):
						if !secure {
							t.Error("credentials before TLS")
							return
						}
						_ = rw.PrintfLine("235 Authenticated")
					case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
						if !secure {
							t.Error("envelope before TLS")
							return
						}
						code := "250 OK"
						if mode == "temporary" {
							code = "450 Try later"
						}
						if mode == "permanent" {
							code = "550 Rejected"
						}
						_ = rw.PrintfLine("%s", code)
					case line == "DATA":
						if !secure {
							t.Error("DATA before TLS")
							return
						}
						_ = rw.PrintfLine("354 Send data")
						data, err := io.ReadAll(rw.DotReader())
						if err != nil {
							return
						}
						if !strings.Contains(string(data), "multipart/alternative") {
							t.Error("missing MIME alternatives")
						}
						_ = rw.PrintfLine("250 Accepted")
					case line == "QUIT":
						_ = rw.PrintfLine("221 Bye")
						return
					default:
						t.Error("unexpected SMTP command")
						return
					}
				}
			}()
			conn, err := net.Dial("tcp", listener.Addr().String())
			must(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			config := &tls.Config{ServerName: "example.com", RootCAs: roots, MinVersion: tls.VersionTLS12}
			// httptest's certificate identifies example.com.
			if mode == "untrusted" {
				config.RootCAs = x509.NewCertPool()
			}
			c := credentials{Username: "example", Password: testSecret(t), From: "alerts@example.com", To: "owner@example.com"}
			raw, err := emailMessage(c, envelope{ID: "alpha", Body: "Example notification"})
			must(t, err)
			result := smtpExchange(conn, "example.com", c, raw, config)
			switch mode {
			case "accepted":
				if result.Code != "" {
					t.Fatalf("SMTP failed: %+v", result)
				}
			case "auth-unavailable":
				if result.Code != "smtp_auth_unavailable" || result.Transient {
					t.Error("unsupported SMTP auth retried")
				}
			case "no-starttls":
				if result.Code != "starttls_required" {
					t.Error("missing STARTTLS accepted")
				}
			case "untrusted":
				if result.Code != "tls_failed" {
					t.Error("untrusted TLS accepted")
				}
			case "temporary":
				if !result.Transient {
					t.Error("4xx not retried")
				}
			case "permanent":
				if result.Transient || result.Code == "" {
					t.Error("5xx classification")
				}
			}
		})
	}
}

func TestSMTPResponseBound(t *testing.T) {
	client, server := net.Pipe()
	done := make(chan struct{})
	t.Cleanup(func() { _ = client.Close(); _ = server.Close(); <-done })
	go func() {
		defer close(done)
		_, _ = io.WriteString(server, "220 "+strings.Repeat("x", 9000)+"\r\n")
	}()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	result := smtpExchange(client, "example.com", credentials{}, nil, &tls.Config{MinVersion: tls.VersionTLS12})
	if result.Code != "response_limit" {
		t.Fatalf("unbounded SMTP greeting: %s", result.Code)
	}
}
