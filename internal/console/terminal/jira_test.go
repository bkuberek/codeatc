package terminal

import "testing"

func TestJiraIssueAndBranch(t *testing.T) {
	for _, key := range []string{"PRJ-123", "PRJ_2-9"} {
		if err := ValidateIssue("jira", key); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"prj-123", "PRJ-0", "PRJ-01", "PRJ-1/../../", "#123"} {
		if ValidateIssue("jira", key) == nil {
			t.Fatalf("accepted %q", key)
		}
	}
	if got := trackers["jira"].branch("PRJ-123"); got != "lab/prj-123" {
		t.Fatal(got)
	}
}
