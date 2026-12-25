package youtrack

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSharedCredentialReloadAndBinding(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "youtrack.toml")
	write := func(kind, url, token string) {
		t.Helper()
		text := fmt.Sprintf("kind = %q\nurl = %q\ntoken = %q\n", kind, url, token)
		if err := os.WriteFile(filename, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const base = "https://tracker.example.com/youtrack"
	write("youtrack", base, "test-alpha")
	expected := "Bearer test-alpha"
	calls := 0
	transport := roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/youtrack/api/issues/PRJ-12" || req.Header.Get("Authorization") != expected {
			t.Fatal("credential binding or context path lost")
		}
		return response(200, encoded(t, fixture(t)[0])), nil
	})
	r, err := New("PRJ", Config{URL: base, TokenFile: filename}, transport, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Item(t.Context(), "PRJ-12"); err != nil {
		t.Fatal(err)
	}
	write("youtrack", base, "test-beta")
	expected = "Bearer test-beta"
	if _, err := r.Item(t.Context(), "PRJ-12"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ kind, url string }{{"jira", base}, {"youtrack", "https://other.example.com/youtrack"}, {"youtrack", "https://tracker.example.com/other"}} {
		write(c.kind, c.url, "test-refused")
		_, err := r.Item(t.Context(), "PRJ-12")
		errorCode(t, err, "credential_refused")
	}
	write("youtrack", base, "test-refused")
	if err := os.Chmod(filename, 0644); err != nil {
		t.Fatal(err)
	}
	_, err = r.Item(t.Context(), "PRJ-12")
	errorCode(t, err, "credential_refused")
	if calls != 2 {
		t.Fatalf("refused credentials reached transport: calls=%d", calls)
	}
}

func TestSnapshotRefreshThrottle(t *testing.T) {
	calls := 0
	r := newTestReader(t, func(*http.Request) (*http.Response, error) { calls++; return response(200, "[]"), nil })
	now := r.now()
	r.now = func() time.Time { return now }
	for range 3 {
		if _, err := r.Snapshot(t.Context()); err != nil {
			t.Fatal(err)
		}
		now = now.Add(10 * time.Second)
	}
	if calls != 1 {
		t.Fatalf("refresh bypassed API interval: %d calls", calls)
	}
	now = now.Add(time.Minute)
	if _, err := r.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("interval did not refresh: %d calls", calls)
	}
}
