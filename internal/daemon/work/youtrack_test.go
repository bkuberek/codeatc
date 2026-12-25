package work

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type youTrackTransport func(*http.Request) (*http.Response, error)

func (f youTrackTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestYouTrackReaderAdapter(t *testing.T) {
	checkout := t.TempDir()
	credentials := t.TempDir()
	if err := os.Chmod(credentials, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(credentials, "youtrack.toml")
	if err := os.WriteFile(filename, []byte("kind = \"youtrack\"\nurl = \"https://tracker.example.com\"\ntoken = \"test-reader-token\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	env := Env{Now: func() time.Time { return time.Unix(1800000000, 0) }, HTTP: &http.Client{Transport: youTrackTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Authorization") != "Bearer test-reader-token" {
			t.Fatal("missing test authorization")
		}
		body := `{"idReadable":"PRJ-12","summary":"Test project","project":{"shortName":"PRJ"},"customFields":[{"name":"State","value":{"name":"Open","isResolved":false}}],"description":"Issue detail"}`
		if req.URL.Path == "/api/issues" {
			if req.URL.Query().Get("$skip") == "0" {
				body = "[" + body + "]"
			} else {
				body = "[]"
			}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	config := []byte(fmt.Sprintf(`{"url":"https://tracker.example.com","token_file":%q}`, filename))
	reader, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerYouTrack, Ref: "PRJ", Config: config, CheckoutPath: checkout}, env)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := reader.Snapshot(t.Context())
	if err != nil || len(snapshot.items) != 1 || !snapshot.items[0].Ready || snapshot.items[0].Body != "" {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	item, err := reader.Item(t.Context(), "PRJ-12")
	if err != nil || item.Body != "Issue detail" {
		t.Fatalf("item=%+v err=%v", item, err)
	}
	_, err = reader.Item(t.Context(), "OTHER-12")
	code, _ := codeOf(err)
	if code != protocol.CodeInvalid {
		t.Fatalf("invalid detail error=%v", err)
	}
	withoutCheckout, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerYouTrack, Ref: "PRJ", Config: config}, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withoutCheckout.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls != 5 {
		t.Fatalf("calls=%d", calls)
	}
}
