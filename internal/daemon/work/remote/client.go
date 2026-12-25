package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	MaxResponseBytes = 8 << 20
	RequestTimeout   = 20 * time.Second
)

// Error contains only a stable code and safe retry metadata, never upstream text.
type Error struct {
	Code    string
	Status  int
	RetryAt time.Time
}

func (e *Error) Error() string { return "tracker request: " + e.Code }

// NewHTTPClient refuses every redirect, including same-host redirects, and has no
// cookie jar or environment proxy. A credential cannot be redirected elsewhere.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       RequestTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
			IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 2,
		},
	}
}

// Client binds every request to BaseURL's HTTPS host. Token never enters a URL.
// AuthScheme is Bearer by default; use "raw" for APIs with unprefixed tokens, or
// "Basic" with an already encoded email:token. HTTP is injectable for fixtures.
type Client struct {
	BaseURL    string
	Token      string
	AuthScheme string
	HTTP       *http.Client
	Now        func() time.Time
}

func (*Client) String() string   { return "[tracker client]" }
func (*Client) GoString() string { return "[tracker client]" }

// JSON performs a GET or POST read and decodes a bounded JSON response. The caller
// supplies only compiled API paths/queries, never user-provided query languages.
func (c *Client) JSON(ctx context.Context, method, target string, payload, result any) (http.Header, error) {
	base, err := httpsURL(c.BaseURL)
	if err != nil {
		return nil, &Error{Code: "credential_refused"}
	}
	endpoint, err := url.Parse(target)
	if err != nil {
		return nil, &Error{Code: "invalid"}
	}
	basePath := strings.TrimRight(base.Path, "/")
	if !endpoint.IsAbs() && basePath != "" {
		endpoint.Path = basePath + "/" + strings.TrimLeft(endpoint.Path, "/")
		endpoint.RawPath = ""
	}
	endpoint = base.ResolveReference(endpoint)
	if endpoint.Scheme != "https" || !strings.EqualFold(endpoint.Host, base.Host) || endpoint.User != nil || endpoint.Fragment != "" ||
		basePath != "" && endpoint.Path != basePath && !strings.HasPrefix(endpoint.Path, basePath+"/") ||
		path.Clean(endpoint.Path) != strings.TrimRight(endpoint.Path, "/") && endpoint.Path != "/" && endpoint.Path != "" {

		return nil, &Error{Code: "credential_refused"}
	}
	if method != http.MethodGet && method != http.MethodPost {
		return nil, &Error{Code: "invalid"}
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, &Error{Code: "invalid"}
		}
		body = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, &Error{Code: "invalid"}
	}
	if c.Token != "" {
		scheme := c.AuthScheme
		if scheme == "" {
			scheme = "Bearer"
		}
		authorization := scheme + " " + c.Token
		if scheme == "raw" {
			authorization = c.Token
		}
		req.Header.Set("Authorization", authorization)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "CodeATC tracker reader")
	client := c.HTTP
	if client == nil {
		client = NewHTTPClient()
	}
	// Even an injected client must not follow redirects with a credential.
	bounded := *client
	bounded.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := bounded.Do(req)
	if err != nil {
		return nil, &Error{Code: "unreachable"}
	}
	defer func() { _ = response.Body.Close() }()
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil {
		return response.Header, &Error{Code: "unreachable"}
	}
	if len(data) > MaxResponseBytes {
		return response.Header, &Error{Code: "response_too_large"}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		failure := ResponseError(response.StatusCode, response.Header, now)
		var envelope graphQLEnvelope
		if json.Unmarshal(data, &envelope) == nil {
			if structured := graphQLFailure(envelope, response.Header, now); structured != nil && structured.Code != "unreachable" {
				structured.Status = response.StatusCode
				return response.Header, structured
			}
		}
		return response.Header, failure
	}
	if err := json.Unmarshal(data, result); err != nil {
		return response.Header, &Error{Code: "invalid_response"}
	}
	return response.Header, nil
}

// NewClient binds a client to a parsed credential's exact API base. The caller
// reloads the credential for each read; tokens remain in daemon memory only.
func NewClient(credential Credential) (*Client, error) {
	if _, err := httpsURL(credential.URL); err != nil || credential.Token == "" || strings.ContainsAny(credential.Token+credential.Username, "\r\n") {
		return nil, &Error{Code: "credential_refused"}
	}
	client := &Client{BaseURL: credential.URL, Token: credential.Token, HTTP: NewHTTPClient()}
	switch credential.Kind {
	case "github", "youtrack", "gitlab":
	case "linear":
		client.AuthScheme = "raw"
	case "jira":
		if credential.Username != "" {
			client.AuthScheme = "Basic"
			client.Token = base64.StdEncoding.EncodeToString([]byte(credential.Username + ":" + credential.Token))
		}
	default:
		return nil, &Error{Code: "credential_refused"}
	}
	return client, nil
}

// GraphQL sends a compiled query and decodes its data envelope into result. It
// directly matches an API reader's injectable query callback signature.
func (c *Client) GraphQL(ctx context.Context, query string, variables map[string]any, result any) error {
	endpoint := c.BaseURL
	if base, err := url.Parse(endpoint); err == nil && (base.Path == "" || base.Path == "/") {
		endpoint = strings.TrimRight(endpoint, "/") + "/graphql"
	}
	var envelope json.RawMessage
	headers, err := c.JSON(ctx, http.MethodPost, endpoint, struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}{query, variables}, &envelope)
	if err != nil {
		return err
	}

	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	return DecodeGraphQL(envelope, headers, now, result)
}

// DecodeGraphQL shares safe envelope handling with gh's bounded stdout, without
// introducing another HTTP transport or exposing upstream error messages.
func DecodeGraphQL(data []byte, headers http.Header, now time.Time, result any) error {
	var envelope graphQLEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return &Error{Code: "invalid_response"}
	}
	if failure := graphQLFailure(envelope, headers, now); failure != nil {
		return failure
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return &Error{Code: "not_found"}
	}
	if err := json.Unmarshal(envelope.Data, result); err != nil {
		return &Error{Code: "invalid_response"}
	}
	return nil
}

type graphQLEnvelope struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Type       string `json:"type"`
		Message    string `json:"message"`
		Extensions struct {
			Code string `json:"code"`
		} `json:"extensions"`
	} `json:"errors"`
}

func graphQLFailure(envelope graphQLEnvelope, headers http.Header, now time.Time) *Error {
	if len(envelope.Errors) > 0 {
		failure := &Error{Code: "unreachable"}
		for _, upstream := range envelope.Errors {
			category := strings.ToUpper(upstream.Type + " " + upstream.Extensions.Code)
			switch {
			case strings.Contains(category, "RATE_LIMIT"), strings.Contains(category, "RATELIMITED"):
				failure.Code, failure.RetryAt = "rate_limited", RetryAt(headers, now)
				return failure
			case strings.Contains(category, "UNAUTHENTICATED"), strings.Contains(category, "UNAUTHORIZED"):
				failure.Code = "unauthorized"
			case strings.Contains(category, "FORBIDDEN"), strings.Contains(category, "SCOPE"), strings.Contains(upstream.Message, "read:project"):
				failure.Code = "scope_missing"
			case strings.Contains(category, "NOT_FOUND"):
				failure.Code = "not_found"
			}
		}
		return failure
	}
	return nil
}

// GetJSON sends a REST read with separately encoded query parameters.
func (c *Client) GetJSON(ctx context.Context, path string, query url.Values, result any) error {
	target, err := url.Parse(path)
	if err != nil {
		return &Error{Code: "invalid"}
	}
	if query != nil {
		target.RawQuery = query.Encode()
	}
	_, err = c.JSON(ctx, http.MethodGet, target.String(), nil, result)
	return err
}

// ResponseError maps HTTP status without exposing upstream bodies or headers.
func ResponseError(status int, header http.Header, now time.Time) *Error {
	e := &Error{Code: "unreachable", Status: status}
	switch {
	case status == http.StatusUnauthorized:
		e.Code = "unauthorized"
	case status == http.StatusNotFound:
		e.Code = "not_found"
	case status == http.StatusTooManyRequests || status == http.StatusForbidden && (header.Get("Retry-After") != "" || header.Get("X-RateLimit-Remaining") == "0"):
		e.Code, e.RetryAt = "rate_limited", RetryAt(header, now)
	case status == http.StatusForbidden:
		e.Code = "scope_missing"
	}
	return e
}

// RetryAt honors explicit Retry-After before a reset timestamp, with bounded
// delays: five seconds minimum, one hour maximum, and a one-minute fallback.
func RetryAt(header http.Header, now time.Time) time.Time {
	retry := now.Add(time.Minute)
	if seconds, err := strconv.ParseInt(header.Get("Retry-After"), 10, 32); err == nil {
		retry = now.Add(time.Duration(seconds) * time.Second)
	} else if at, err := http.ParseTime(header.Get("Retry-After")); err == nil {
		retry = at
	} else if seconds, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		retry = time.Unix(seconds, 0)
	}
	if minimum := now.Add(5 * time.Second); retry.Before(minimum) {
		return minimum
	}
	if maximum := now.Add(time.Hour); retry.After(maximum) {
		return maximum
	}
	return retry
}
