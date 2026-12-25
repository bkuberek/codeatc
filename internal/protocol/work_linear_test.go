package protocol_test

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestLinearTrackerValidation(t *testing.T) {
	for _, tc := range []struct {
		ref, config string
		valid       bool
	}{
		{"ENG", `{"token_file":"/srv/credentials/linear.toml"}`, true},
		{"ENG", `{"token_file":"/srv/credentials/linear.toml","project":"00000000-0000-4000-8000-000000000001","state_map":{"checking":"in_review"}}`, true},
		{"ENG", `{"token_file":"/srv/credentials/linear.toml","url":"https://api.linear.app/graphql"}`, true},
		{"ENG", `{"token_file":"/srv/credentials/linear.toml","url":"https://other.example.com/graphql"}`, false},
		{"eng", `{"token_file":"/srv/credentials/linear.toml"}`, false},
		{"ENG", `{}`, false},
		{"ENG", `{"token_file":"relative.toml"}`, false},
		{"ENG", `{"token_file":"/srv/credentials/linear.toml","project":"not-a-uuid"}`, false},
		{"ENG", `{"token_file":"/srv/credentials/linear.toml","team":"OTHER"}`, false},
	} {
		_, err := protocol.ValidateTracker(protocol.TrackerLinear, tc.ref, json.RawMessage(tc.config))
		if (err == nil) != tc.valid {
			t.Fatalf("ref=%s config=%s err=%v", tc.ref, tc.config, err)
		}
	}
	if !protocol.ReadableTracker(protocol.TrackerLinear) || !protocol.ValidTrackerItem(protocol.TrackerLinear, "ENG-123") || protocol.ValidTrackerItem(protocol.TrackerLinear, "eng-123") {
		t.Fatal("Linear not enabled or issue shape incorrect")
	}
}
