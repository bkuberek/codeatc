package terminal

import "testing"

func TestYouTrackIssueBranch(t *testing.T) {
	for _, id := range []string{"PRJ-12", "A1-1"} {
		if err := ValidateIssue("youtrack", id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"prj-12", "PRJ-0", "PRJ-12/path", "PRJ_12", "PRJ-12345678901"} {
		if ValidateIssue("youtrack", id) == nil {
			t.Errorf("accepted %q", id)
		}
	}
	if got := trackers["youtrack"].branch("PRJ-12"); got != "lab/prj-12" {
		t.Fatalf("branch=%s", got)
	}
}
