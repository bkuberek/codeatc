package terminal

import (
	"strings"
	"testing"
)

func TestTrackerIssues(t *testing.T) {
	for _, kind := range []string{"none", "beads"} {
		for _, issue := range []string{"bd-42", "x_1.2", strings.Repeat("a", 64)} {
			if ValidateIssue(kind, issue) != nil || trackers[kind].branch(issue) != "lab/"+issue {
				t.Errorf("%s issue %s", kind, issue)
			}
		}
		for _, issue := range []string{"-bad", "x/y", "a b", strings.Repeat("a", 65)} {
			if ValidateIssue(kind, issue) == nil {
				t.Errorf("%s accepted %s", kind, issue)
			}
		}
	}
}
