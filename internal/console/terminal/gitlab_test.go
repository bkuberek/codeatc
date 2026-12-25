package terminal

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestGitLabLaunchIssueAndBranch(t *testing.T) {
	for _, id := range []string{"#1", "example/repo#1", "example/group/repo#1"} {
		if err := ValidateIssue(protocol.TrackerGitLab, id); err != nil {
			t.Fatal(err)
		}
		if branch := trackers[protocol.TrackerGitLab].branch(id); branch != "lab/issue-1" {
			t.Fatal(branch)
		}
	}
	for _, id := range []string{"#0", "example/../repo#1", "E5"} {
		if ValidateIssue(protocol.TrackerGitLab, id) == nil {
			t.Fatal("invalid issue accepted")
		}
	}
}
