package protocol_test

import (
	"encoding/json"
	"fmt"
	"strings"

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
		{"", `{"scope":"mine","token_file":"/srv/key.toml"}`, true},
		{"", `{"projects":["00000000-0000-4000-8000-000000000001"],"assigned_to_me":true,"token_file":"/srv/key.toml"}`, true},
		{"", `{"token_file":"/srv/key.toml"}`, false},
		{"ENG", `{"scope":"all","token_file":"/srv/key.toml"}`, false},
		{"ENG", `{"projects":["invalid"],"token_file":"/srv/key.toml"}`, false},
		{"ENG", `{"projects":["00000000-0000-4000-8000-000000000001","00000000-0000-4000-8000-000000000001"],"token_file":"/srv/key.toml"}`, false},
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

func TestLinearScopeLimitsAndKindIsolation(t *testing.T) {
	projects := make([]string, 101)
	for i := range projects {
		projects[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
	}
	raw, _ := json.Marshal(protocol.TrackerConfig{Scope: "mine", Projects: projects, TokenFile: "/srv/key.toml"})
	if _, err := protocol.ValidateTracker("linear", "", raw); err == nil {
		t.Fatal("unbounded projects accepted")
	}
	for _, kind := range []string{"none", "beads", "files", "github", "gitlab", "jira", "youtrack"} {
		for _, raw := range []json.RawMessage{json.RawMessage(`{"scope":"mine"}`), json.RawMessage(`{"projects":["00000000-0000-4000-8000-000000000001"]}`), json.RawMessage(`{"assigned_to_me":true}`)} {
			if _, err := protocol.ParseTrackerConfig(kind, raw); err == nil {
				t.Fatalf("%s accepted Linear settings %s", kind, raw)
			}
		}
	}
	for _, item := range []protocol.WorkItem{{ID: "ENG-1", State: "todo", ProjectID: "invalid"}, {ID: "ENG-1", State: "todo", ProjectName: "No ID"}, {ID: "ENG-1", State: "todo", ProjectID: projects[0], ProjectName: strings.Repeat("x", 129)}} {
		if err := item.Validate(); err == nil {
			t.Fatal("invalid project metadata accepted")
		}
	}
}

func TestLinearProjectUUIDsUseCanonicalCase(t *testing.T) {
	upper := "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"
	lower := strings.ToLower(upper)
	for _, key := range []string{"project", "projects"} {
		config := map[string]any{"token_file": "/srv/key.toml"}
		if key == "projects" {
			config[key] = []string{upper}
		} else {
			config[key] = upper
		}
		raw, _ := json.Marshal(config)
		c, err := protocol.ValidateTracker("linear", "ENG", raw)
		if err != nil {
			t.Fatal(err)
		}
		if key == "projects" && c.Projects[0] != lower || key == "project" && c.Project != lower {
			t.Fatalf("UUID case not canonical: %+v", c)
		}
	}
	raw, _ := json.Marshal(map[string]any{"projects": []string{upper, lower}, "token_file": "/srv/key.toml"})
	if _, err := protocol.ValidateTracker("linear", "ENG", raw); err == nil {
		t.Fatal("same UUID in different case accepted twice")
	}
}
