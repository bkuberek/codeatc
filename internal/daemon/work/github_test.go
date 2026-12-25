package work

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestGitHubReaderFitsTheWorkRelay(t *testing.T) {
	fixture, err := os.ReadFile("github/testdata/project.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	read := protocol.WorkRead{Kind: protocol.TrackerGitHub, Ref: "example/repo", CheckoutPath: "", Config: json.RawMessage(`{"project":"orgs/example/projects/1"}`)}
	reader, err := NewReader(read, Env{Now: func() time.Time { return now }, GitHubQuery: func(_ context.Context, _ string, _ map[string]any, out any) error {
		return remote.DecodeGraphQL(fixture, nil, now, out)
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := reader.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	frame := snapshot.frame(now.UnixMilli())
	if len(frame.Items) != 5 {
		t.Fatalf("relay items: %d", len(frame.Items))
	}
	found := false
	for _, state := range frame.States {
		if state.Label == "Unused" && state.Count == 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("relay dropped unused project Status option")
	}
	if err := frame.Validate(); err != nil {
		t.Fatal(err)
	}
	code, message := codeOf(&remote.Error{Code: "unauthorized"})
	if code != "unauthorized" || message == "" {
		t.Fatal("API error code lost")
	}
}
