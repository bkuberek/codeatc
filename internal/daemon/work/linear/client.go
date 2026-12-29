package linear

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
)

const maxResponseBytes = remote.MaxResponseBytes

// Error carries only a fixed public message, never an upstream error or credential.
type Error struct {
	Code    string
	RetryAt time.Time
}

func (e *Error) Error() string {
	if e.Code == "project_limit_exceeded" {
		return "more than 100 Linear projects match; narrow with projects"
	}
	if e.Code == "rate_limited" {
		return "Linear rate limited; retry after " + e.RetryAt.UTC().Format(time.RFC3339)
	}
	return "Linear read failed: " + e.Code
}

// Client executes the compiled queries at Linear's fixed endpoint. Key reloads the shared credential file for
// each request; it must verify the credential's kind and bound URL before returning its key.
type Client struct {
	HTTP    *http.Client
	Key     func() (string, error)
	Now     func() time.Time
	mu      sync.Mutex
	retryAt time.Time
}

// Query sends no mutation and refuses redirects. Backoff is shared by list and detail requests of this client.
func (c *Client) Query(ctx context.Context, query string, vars map[string]any, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	if now.Before(c.retryAt) {
		return &Error{Code: "rate_limited", RetryAt: c.retryAt}
	}
	if query != listQuery && query != detailQuery && query != viewerQuery && query != projectsQuery {
		return &Error{Code: "invalid"}
	}
	if c.Key == nil {
		return &Error{Code: "credential_missing"}
	}
	key, err := c.Key()
	if err != nil {
		return err
	}
	if key == "" || strings.ContainsAny(key, "\r\n") {
		return &Error{Code: "credential_refused"}
	}
	if c.HTTP == nil {
		c.HTTP = remote.NewHTTPClient()
	}
	clientCopy := *c.HTTP
	httpClient := &clientCopy
	base := httpClient.Transport
	if base == nil {
		base = remote.NewHTTPClient().Transport
	}
	var headers http.Header
	httpClient.Transport = headerObserver{base: base, headers: &headers}
	transport := remote.Client{BaseURL: Endpoint, Token: key, AuthScheme: "raw", HTTP: httpClient, Now: c.Now}
	if err := transport.GraphQL(ctx, query, vars, out); err != nil {
		var failure *remote.Error
		if errors.As(err, &failure) && failure.Code == "rate_limited" {
			c.retryAt = retryTime(headers, now)
			return &Error{Code: "rate_limited", RetryAt: c.retryAt}
		}
		if errors.As(err, &failure) {
			return &Error{Code: failure.Code}
		}
		return &Error{Code: "unreachable"}
	}
	return nil
}

// headerObserver preserves Linear's millisecond reset headers while the shared client classifies safe errors.
// It neither interprets bodies nor changes the shared transport's destination, redirects, or authorization.
type headerObserver struct {
	base    http.RoundTripper
	headers *http.Header
}

func (o headerObserver) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := o.base.RoundTrip(req)
	if err == nil && response != nil {
		*o.headers = response.Header.Clone()
	}
	return response, err
}

func retryTime(h http.Header, now time.Time) time.Time {
	retry := now
	if seconds, err := strconv.ParseInt(h.Get("Retry-After"), 10, 32); err == nil && seconds > 0 {
		retry = now.Add(time.Duration(seconds) * time.Second)
	} else if date, err := http.ParseTime(h.Get("Retry-After")); err == nil && date.After(now) {
		retry = date
	}
	for _, name := range []string{"X-RateLimit-Requests-Reset", "X-RateLimit-Endpoint-Requests-Reset", "X-RateLimit-Complexity-Reset"} {
		if resetMillis, err := strconv.ParseInt(h.Get(name), 10, 64); err == nil {
			at := time.UnixMilli(resetMillis)
			if at.After(retry) {
				retry = at
			}
		}
	}
	if !retry.After(now) {
		retry = now.Add(time.Minute)
	}
	if minimum := now.Add(5 * time.Second); retry.Before(minimum) {
		return minimum
	}
	if maximum := now.Add(time.Hour); retry.After(maximum) {
		return maximum
	}
	return retry
}
