package coordinators

import (
	"os"
	"strings"
	"testing"
)

func TestJiraBriefGolden(t *testing.T) {
	d := briefData{Name: "Example", Slug: "example", Machine: "alpha", Home: "repo", DefaultBranch: "main", Generation: 2,
		Tracker: briefTool{Kind: "jira", Ref: "PRJ"}, Memory: briefTool{Kind: "none"}, Autonomy: "supervised", Supervised: true,
		AutonomyText: "The owner approves each launch.", MergePolicy: "owner", MergeText: "The owner merges.", CycleMerge: "Report to owner.",
		Machines: "alpha", MachineCaps: "alpha 3", MaxWorkers: 3, LaunchesPerHour: 12, Ceiling: 90, MemoryFloor: "4 GiB",
		Repositories: []briefRepository{{Slug: "repo", Home: true, RepoURL: "https://github.com/example/repo", Path: "/srv/example/repo", DefaultBranch: "main"}}}
	got, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	const file = "testdata/jira_none_supervised.golden"
	if os.Getenv("ATC_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatal("Jira brief differs from golden")
	}
	for _, text := range []string{"PRJ", "lab/prj-123", "atc_progress", "read-only credentials", "only writer", "completed state"} {
		if !strings.Contains(got, text) {
			t.Errorf("missing %q", text)
		}
	}
}
