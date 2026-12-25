package remote_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
)

func code(t *testing.T, err error) string {
	t.Helper()
	var failure *remote.Error
	if !errors.As(err, &failure) {
		t.Fatalf("expected safe error, got %v", err)
	}
	return failure.Code
}

func TestCredentialIsPrivateHostBoundAndRedacted(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "github.toml")
	data := []byte("kind = \"github\"\nurl = \"https://api.github.com/graphql\"\ntoken = \"test-placeholder\"\n")
	write := func(mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filename, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filename, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(0600)
	credential, err := remote.ReadCredential(filename, "https://api.github.com/graphql")
	if err != nil || credential.Token != "test-placeholder" || credential.Kind != "github" {
		t.Fatalf("credential parse failed: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", credential, credential, credential), credential.Token) {
		t.Fatal("credential formatting discloses token")
	}
	if _, err := remote.ReadCredential(filename, "https://api.github.com/other"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	if _, err := remote.ReadCredential(filename, "https://other.example.com"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	write(0644)
	if _, err := remote.ReadCredential(filename, "https://api.github.com/graphql"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	write(0600)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.ReadCredential(filename, "https://api.github.com/graphql"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.toml")
	if err := os.Symlink(filename, link); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.ReadCredential(link, "https://api.github.com/graphql"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	if _, err := remote.ReadCredential(filepath.Join(dir, "missing"), "https://api.github.com/graphql"); code(t, err) != "credential_missing" {
		t.Fatal(err)
	}
	data = []byte("kind = 'jira'\nurl = 'https://api.atlassian.com/ex/jira/example'\ntoken = 'test-placeholder'\nusername = 'user@example.com'\n")
	write(0600)
	jira, err := remote.ReadCredential(filename, "https://api.atlassian.com/ex/jira/example", "jira")
	if err != nil || jira.Username != "user@example.com" {
		t.Fatalf("username parse failed: %v", err)
	}
	if _, err := remote.ReadCredential(filename, "https://api.atlassian.com/ex/jira/example", "github"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	data = []byte("kind = 'unknown'\nurl = 'https://api.github.com/graphql'\ntoken = 'test-placeholder'\n")
	write(0600)
	if _, err := remote.ReadCredential(filename, "https://api.github.com/graphql"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}

}

func TestClientRefusesRedirectsAndUnsafeDestinations(t *testing.T) {
	calls := 0
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; _, _ = w.Write([]byte(`{}`)) }))
	t.Cleanup(destination.Close)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-placeholder" {
			t.Error("authorization missing")
		}
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	t.Cleanup(origin.Close)
	client := remote.Client{BaseURL: origin.URL, Token: "test-placeholder", HTTP: origin.Client()}
	var out any
	if _, err := client.JSON(t.Context(), "GET", origin.URL, nil, &out); code(t, err) != "unreachable" {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("followed redirect")
	}
	if _, err := client.JSON(t.Context(), "GET", destination.URL, nil, &out); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	client.BaseURL = "http://example.com"
	if _, err := client.JSON(t.Context(), "GET", "/", nil, &out); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
}

func TestGraphQLAndBoundedErrors(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/graphql":
			var query struct {
				Query     string
				Variables map[string]any
			}
			if err := json.NewDecoder(r.Body).Decode(&query); err != nil || query.Query != "query { viewer { login } }" || query.Variables["owner"] != "example" {
				t.Error("invalid GraphQL request")
			}
			_, _ = w.Write([]byte(`{"data":{"viewer":{"login":"alpha"}}}`))
		case "/large":
			_, _ = w.Write([]byte(strings.Repeat("x", remote.MaxResponseBytes+1)))
		case "/bad":
			_, _ = w.Write([]byte(`token test-placeholder`))
		case "/rate":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`test-placeholder`))
		case "/denied":
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`test-placeholder`))
		}
	}))
	t.Cleanup(server.Close)
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	client := remote.Client{BaseURL: server.URL, Token: "test-placeholder", HTTP: server.Client(), Now: func() time.Time { return now }}
	var out map[string]any
	if err := client.GraphQL(t.Context(), "query { viewer { login } }", map[string]any{"owner": "example"}, &out); err != nil || out["viewer"] == nil {
		t.Fatal(err)
	}
	for path, expected := range map[string]string{"/large": "response_too_large", "/bad": "invalid_response", "/rate": "rate_limited", "/denied": "unauthorized"} {
		_, err := client.JSON(t.Context(), "GET", path, nil, &out)
		if code(t, err) != expected || strings.Contains(err.Error(), client.Token) {
			t.Fatal(path, err)
		}
		if path == "/rate" {
			var failure *remote.Error
			if !errors.As(err, &failure) || !failure.RetryAt.Equal(now.Add(2*time.Minute)) {
				t.Fatal("retry time wrong")
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.JSON(ctx, "GET", "/graphql", nil, &out); code(t, err) != "unreachable" {
		t.Fatal(err)
	}
}

func TestGraphQLErrorsAreSafeAndRESTQueryIsEncoded(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/graphql" {
			_, _ = w.Write([]byte(`{"data":null,"errors":[{"type":"RATE_LIMITED","message":"test-placeholder"}]}`))
			return
		}
		if r.URL.Query().Get("query") != "project: example repo" {
			t.Error("query was not encoded")
		}
		_, _ = w.Write([]byte(`{"items":[1]}`))
	}))
	t.Cleanup(server.Close)
	client, err := remote.NewClient(remote.Credential{Kind: "linear", URL: server.URL, Token: "test-placeholder"})
	if err != nil {
		t.Fatal(err)
	}
	client.HTTP = server.Client()
	var out map[string]any
	if err := client.GraphQL(t.Context(), "query { viewer { login } }", nil, &out); code(t, err) != "rate_limited" || strings.Contains(err.Error(), "test-placeholder") {
		t.Fatal(err)
	}
	if err := client.GetJSON(t.Context(), "/issues", url.Values{"query": {"project: example repo"}}, &out); err != nil || out["items"] == nil {
		t.Fatal(err)
	}
	if client.AuthScheme != "raw" {
		t.Fatal("Linear scheme is not raw")
	}
	jira, err := remote.NewClient(remote.Credential{Kind: "jira", URL: server.URL, Token: "test-placeholder", Username: "user@example.com"})
	if err != nil || jira.AuthScheme != "Basic" {
		t.Fatal("Jira scheme is not Basic")
	}
}

func TestNonSuccessGraphQLRateLimitIsTypedAndBounded(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "180")
		w.WriteHeader(http.StatusBadRequest)
		if r.URL.Path == "/large" {
			_, _ = w.Write([]byte(strings.Repeat("x", remote.MaxResponseBytes+1)))
			return
		}
		_, _ = w.Write([]byte(`{"errors":[{"message":"test-placeholder","extensions":{"code":"RATELIMITED"}}]}`))
	}))
	t.Cleanup(server.Close)
	client := &remote.Client{BaseURL: server.URL, Token: "test-placeholder", HTTP: server.Client(), Now: func() time.Time { return now }}
	var out any
	for _, call := range []func() error{
		func() error { return client.GraphQL(t.Context(), "query { viewer { id } }", nil, &out) },
		func() error { return client.GetJSON(t.Context(), "/issues", nil, &out) },
	} {
		err := call()
		var failure *remote.Error
		if !errors.As(err, &failure) || failure.Code != "rate_limited" || failure.Status != 400 || !failure.RetryAt.Equal(now.Add(3*time.Minute)) || strings.Contains(err.Error(), "test-placeholder") {
			t.Fatalf("wrong rate-limit error: %v", err)
		}
	}
	if err := client.GetJSON(t.Context(), "/large", nil, &out); code(t, err) != "response_too_large" {
		t.Fatal(err)
	}
}

func TestBasePathHeadersAndRetryBounds(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ex/jira/example/rest/api/3/search/jql" {
			t.Error("gateway base path lost:", r.URL.Path)
		}
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(429)
	}))
	t.Cleanup(server.Close)
	client := &remote.Client{BaseURL: server.URL + "/ex/jira/example", Token: "test-placeholder", HTTP: server.Client()}
	var out any
	headers, err := client.JSON(t.Context(), "GET", "/rest/api/3/search/jql", nil, &out)
	if code(t, err) != "rate_limited" || headers.Get("Retry-After") != "10" {
		t.Fatal("error headers lost:", err)
	}
	if _, err := client.JSON(t.Context(), "GET", server.URL+"/rest/api/3/search/jql", nil, &out); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{"10": 10 * time.Second, "0": 5 * time.Second, "-10": 5 * time.Second, "999999": time.Hour} {
		if at := remote.RetryAt(http.Header{"Retry-After": {value}}, now); !at.Equal(now.Add(want)) {
			t.Errorf("retry %s: got %v, want %v", value, at, now.Add(want))
		}
	}
}

func TestCredentialEmailAlias(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "jira.toml")
	data := "kind = 'jira'\nurl = 'https://api.atlassian.com/ex/jira/example'\ntoken = 'test-placeholder'\nemail = 'user@example.com'\n"
	if err := os.WriteFile(filename, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	credential, err := remote.ReadCredential(filename, "https://api.atlassian.com/ex/jira/example", "jira")
	if err != nil || credential.Username != "user@example.com" {
		t.Fatal("alias not mapped:", err)
	}
	if err := os.WriteFile(filename, []byte(data+"username = 'other@example.com'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.ReadCredential(filename, "https://api.atlassian.com/ex/jira/example", "jira"); code(t, err) != "credential_refused" {
		t.Fatal(err)
	}
}
