package work

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type linearRoundTrip func(*http.Request) (*http.Response, error)

func (f linearRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLinearAdapterReloadsPrivateCredential(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "linear.toml")
	writeKey := func(key string) {
		t.Helper()
		if err := os.WriteFile(keyFile, []byte("kind = \"linear\"\nurl = \"https://api.linear.app/graphql\"\ntoken = \""+key+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeKey("example-first")
	cfg, _ := json.Marshal(map[string]string{"token_file": keyFile})
	calls := 0
	expectedKey := "example-first"
	env := Env{Now: func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) }, HTTP: &http.Client{Transport: linearRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != "https://api.linear.app/graphql" || req.Header.Get("Authorization") != expectedKey {
			t.Fatal("wrong credential or destination")
		}
		var request struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		fixture := "open"
		if strings.Contains(request.Query, "CodeATCLinearIssue(") {
			fixture = "detail"
		} else if _, ok := request.Variables["filter"].(map[string]any)["or"]; ok {
			fixture = "closed"
		}
		b, err := os.ReadFile(filepath.Join("linear", "testdata", fixture+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":` + string(b) + `}`))}, nil
	})}}
	reader, err := NewReader(protocol.WorkRead{Kind: "linear", Ref: "ENG", Config: cfg, CheckoutPath: t.TempDir()}, env)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("construction made an API call without a viewer read")
	}
	snapshot, err := reader.Snapshot(t.Context())
	if err != nil || len(snapshot.items) != 9 {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	frame := snapshot.frame(env.Now().UnixMilli())
	if err := frame.Validate(); err != nil {
		t.Fatal(err)
	}
	writeKey("example-second")
	expectedKey = "example-second"
	item, err := reader.Item(t.Context(), "ENG-1")
	if err != nil || !strings.Contains(item.Body, "description") {
		t.Fatalf("item=%+v err=%v", item, err)
	}
	before := calls
	if err := os.Chmod(keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = reader.Snapshot(t.Context())
	code, message := codeOf(err)
	if code != "credential_refused" || calls != before || strings.Contains(message, "example-second") {
		t.Fatalf("mode refusal code=%s calls=%d before=%d", code, calls, before)
	}
}

func TestLinearAdapterSanitizesFailures(t *testing.T) {
	for _, kind := range []string{"github", "linear"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			keyFile := filepath.Join(dir, "key.toml")
			if err := os.WriteFile(keyFile, []byte("kind = \""+kind+"\"\nurl = \"https://api.linear.app/graphql\"\ntoken = \"example-key\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, _ := json.Marshal(map[string]string{"token_file": keyFile})
			calls := 0
			reader, err := NewReader(protocol.WorkRead{Kind: "linear", Ref: "ENG", Config: cfg, CheckoutPath: t.TempDir()}, Env{HTTP: &http.Client{Transport: linearRoundTrip(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 401, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("example-key private upstream text"))}, nil
			})}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = reader.Snapshot(context.Background())
			code, message := codeOf(err)
			expected := "credential_refused"
			if kind == "linear" {
				expected = "unauthorized"
			}
			if code != expected || strings.Contains(message, "example-key") || (kind == "github" && calls != 0) {
				t.Fatalf("code=%s calls=%d", code, calls)
			}
		})
	}
}

func TestLinearAPIReadNeedsNoCheckout(t *testing.T) {
	reader, err := NewReader(protocol.WorkRead{Kind: "linear", Ref: "ENG", Config: json.RawMessage(`{"token_file":"/srv/credentials/linear.toml"}`)}, Env{})
	if err != nil || reader == nil {
		t.Fatalf("API reader required a local checkout: %v", err)
	}
}
