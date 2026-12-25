package protocol_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestJiraTrackerConfig(t *testing.T) {
	valid := `{"url":"https://api.atlassian.com/ex/jira/example-cloud-id","token_file":"/home/user/.config/atcd/trackers/jira.toml","deployment":"cloud","state_map":{"review":"in_review"}}`
	if _, err := protocol.ValidateTracker("jira", "PRJ", json.RawMessage(valid)); err != nil {
		t.Fatal(err)
	}
	if !protocol.ReadableTracker("jira") {
		t.Fatal("jira not readable")
	}
	for _, test := range []struct{ ref, raw string }{
		{"prj", valid}, {"PRJ OR 1=1", valid}, {"PRJ", `{}`},
		{"PRJ", strings.Replace(valid, "https:", "http:", 1)},
		{"PRJ", strings.Replace(valid, "https://api.atlassian.com", "https://reader:EXAMPLE@api.atlassian.com", 1)},
		{"PRJ", strings.Replace(valid, "example-cloud-id", "example-cloud-id?secret=EXAMPLE", 1)},
		{"PRJ", strings.Replace(valid, "/home/user/.config/atcd/trackers/jira.toml", "../jira.toml", 1)},
		{"PRJ", strings.Replace(valid, `"cloud"`, `"server"`, 1)},
		{"PRJ", strings.Replace(valid, `"in_review"`, `"unknown"`, 1)},
	} {
		if _, err := protocol.ValidateTracker("jira", test.ref, json.RawMessage(test.raw)); err == nil {
			t.Errorf("accepted invalid reference or config: %s", test.ref)
		}
	}
}
