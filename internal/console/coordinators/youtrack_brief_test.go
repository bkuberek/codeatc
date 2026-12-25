package coordinators

import (
	"os"
	"strings"
	"testing"
)

func TestYouTrackBriefGolden(t *testing.T) {
	d := briefData{Name: "Example", Slug: "example", Machine: "alpha", Home: "repo", DefaultBranch: "main", Tracker: briefTool{Kind: "youtrack", Ref: "PRJ"}, Memory: briefTool{Kind: "none"}, Supervised: true, Autonomy: "supervised", AutonomyText: "Each launch waits for the owner's approval.", MergePolicy: "owner", MergeText: "The owner merges.", CycleMerge: "Report to the owner, who merges.", Machines: "alpha, beta", MachineCaps: "any other 2", MaxWorkers: 2, LaunchesPerHour: 12, Ceiling: 80, MemoryFloor: "4 GiB"}
	got, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("ATC_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile("testdata/youtrack_supervised.golden", []byte(got), 0600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/youtrack_supervised.golden")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatal("YouTrack brief differs from golden")
	}
	for _, text := range []string{"depends on link is resolved", "You claim and close; workers report", "lab/prj-12", "after the merge", "waits for the owner's approval"} {
		if !strings.Contains(got, text) {
			t.Errorf("brief lacks %q", text)
		}
	}
}
