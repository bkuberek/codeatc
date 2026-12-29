package linear

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string, headers http.Header) *http.Response {
	return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}
}

func TestClientReadOnlyKeyAndSanitizedErrors(t *testing.T) {
	keyReads := 0
	c := Client{Key: func() (string, error) { keyReads++; return "example-key", nil }, HTTP: &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.URL.String() != Endpoint || req.Header.Get("Authorization") != "example-key" {
			t.Fatal("wrong credential destination or auth header")
		}
		b, _ := io.ReadAll(req.Body)
		if !strings.Contains(string(b), "CodeATCLinearIssues") {
			t.Fatal("wrong query")
		}
		return response(200, `{"data":{"issues":{"nodes":[]}},"errors":[{"message":"example-key private upstream detail","extensions":{"code":"FORBIDDEN"}}]}`, nil), nil
	})}}
	var out any
	err := c.Query(context.Background(), listQuery, nil, &out)
	var public *Error
	if !errors.As(err, &public) || public.Code != "scope_missing" || strings.Contains(err.Error(), "example-key") {
		t.Fatalf("unsafe error: %v", err)
	}
	if out != nil || keyReads != 1 {
		t.Fatal("partial data accepted")
	}
	if err := c.Query(context.Background(), "mutation { issueUpdate }", nil, &out); err == nil || keyReads != 1 {
		t.Fatal("arbitrary query accepted")
	}
}

func TestClientRateLimitBackoff(t *testing.T) {
	for _, status := range []int{200, 400, 429} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			clock := now()
			calls := 0
			keys := 0
			c := Client{Now: func() time.Time { return clock }, Key: func() (string, error) { keys++; return "example-key", nil }, HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				calls++
				return response(status, `{"errors":[{"extensions":{"code":"RATELIMITED"}}]}`, http.Header{"Retry-After": []string{"120"}}), nil
			})}}
			for range 2 {
				var out any
				err := c.Query(context.Background(), listQuery, nil, &out)
				var limited *Error
				if !errors.As(err, &limited) || limited.Code != "rate_limited" || !limited.RetryAt.Equal(clock.Add(120*time.Second)) {
					t.Fatalf("%v", err)
				}
			}
			if calls != 1 || keys != 1 {
				t.Fatalf("requested during backoff: calls=%d keys=%d", calls, keys)
			}
			clock = clock.Add(120 * time.Second)
			var out any
			_ = c.Query(context.Background(), detailQuery, nil, &out)
			if calls != 2 {
				t.Fatal("did not retry after deadline")
			}
		})
	}
}

func TestClientRefusesRedirectAndBoundsResponse(t *testing.T) {
	for _, status := range []int{302, 401, 403, 404, 500, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			c := Client{Key: func() (string, error) { return "example-key", nil }, HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				calls++
				b := `invalid`
				if status == 200 {
					b = strings.Repeat("x", maxResponseBytes+1)
				}
				return response(status, b, http.Header{"Location": []string{"https://other.example.com/"}}), nil
			})}}
			var out any
			if err := c.Query(context.Background(), listQuery, nil, &out); err == nil {
				t.Fatal("accepted unsafe response")
			}
			if calls != 1 {
				t.Fatal("followed redirect")
			}
		})
	}
}

func TestResetHeadersAndFallback(t *testing.T) {
	clock := now()
	for _, tc := range []struct {
		h       http.Header
		seconds int
	}{
		{nil, 60}, {http.Header{"Retry-After": []string{"-1"}}, 60},
		{http.Header{"Retry-After": []string{"1"}}, 5},
		{http.Header{"Retry-After": []string{"86400"}}, 3600},
		{http.Header{"X-Ratelimit-Requests-Reset": []string{fmt.Sprint(clock.Add(24 * time.Hour).UnixMilli())}}, 3600},
		{http.Header{"X-Ratelimit-Requests-Reset": []string{fmt.Sprint(clock.Add(time.Second).UnixMilli())}}, 5},
		{http.Header{"Retry-After": []string{clock.Add(30 * time.Second).Format(http.TimeFormat)}}, 30},
		{http.Header{"X-Ratelimit-Requests-Reset": []string{fmt.Sprint(clock.Add(90 * time.Second).UnixMilli())}, "Retry-After": []string{"10"}}, 90},
	} {
		if got := retryTime(tc.h, clock); !got.Equal(clock.Add(time.Duration(tc.seconds) * time.Second)) {
			t.Fatalf("got %s", got)
		}
	}
}

func TestClientAllowsCompiledScopeReads(t *testing.T) {
	calls := 0
	c := Client{Key: func() (string, error) { return "example-key", nil }, HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { calls++; return response(200, `{"data":{}}`, nil), nil })}}
	for _, q := range []string{viewerQuery, projectsQuery} {
		var out any
		if err := c.Query(t.Context(), q, nil, &out); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("scope reads=%d", calls)
	}
	var out any
	if err := c.Query(t.Context(), `query { projects { nodes { id } } }`, nil, &out); err == nil || calls != 2 {
		t.Fatal("arbitrary project query accepted")
	}
}
