package coordinators

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestLinearSupervisedBriefGolden(t *testing.T) {
	d := briefData{Name: "Example", Slug: "example", Machine: "alpha", Home: "repo", DefaultBranch: "main", Generation: 1,
		Tracker: briefTool{Kind: "linear", Ref: "ENG"}, Memory: briefTool{Kind: "none"},
		Supervised: true, Autonomy: "supervised", AutonomyText: "The owner approves each launch.", MergePolicy: "owner", MergeText: "Owner merges.", CycleMerge: "Report to the owner.",
		Machines: "alpha", MachineCaps: "alpha 2", MaxWorkers: 2, LaunchesPerHour: 6, Ceiling: 90, MemoryFloor: "4 GiB",
		Repositories: []briefRepository{{Slug: "repo", Home: true, RepoURL: "https://github.com/example/repo", Path: "/srv/example/repo", DefaultBranch: "main"}},
	}
	got, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	const path = "testdata/linear_supervised.golden"
	if os.Getenv("ATC_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("brief differs from %s", path)
	}
	for _, text := range []string{"incoming blocks relation", "lab/eng-123", "Never complete it before merge", "read-only key", "atc_progress", "owner"} {
		if !strings.Contains(got, text) {
			t.Fatalf("missing %q", text)
		}
	}
}

func TestLinearBriefKeepsProjectScope(t *testing.T) {
	ref := "ENG"
	config := json.RawMessage(`{"token_file":"/srv/credentials/linear.toml","project":"00000000-0000-4000-8000-000000000001"}`)
	tool := trackerOf(store.Project{TrackerKind: "linear", TrackerRef: &ref, TrackerConfig: config})
	got, err := executeBrief(`{{template "tracker.project" .}} {{template "tracker.find" .}}`, briefData{Tracker: tool, Memory: briefTool{Kind: "none"}})
	if err != nil || strings.Count(got, "00000000-0000-4000-8000-000000000001") != 2 {
		t.Fatalf("project scope missing: %s %v", got, err)
	}
}
