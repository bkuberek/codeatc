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

func TestGitHubIssueAndBranchPatterns(t *testing.T) {
	for _, issue := range []string{"#1", "#123", "example/repo#123"} {
		if err := ValidateIssue("github", issue); err != nil {
			t.Fatal(err)
		}
		if branch := trackers["github"].branch(issue); branch != "lab/issue-"+strings.Split(issue, "#")[1] {
			t.Fatal("wrong default branch:", branch)
		}
	}
	for _, issue := range []string{"123", "#0", "#01", "#-1", "example/repo#1;exit", "https://github.com/example/repo#1", "#12345678901"} {
		if err := ValidateIssue("github", issue); err == nil {
			t.Fatal("accepted invalid GitHub issue:", issue)
		}
	}
}
