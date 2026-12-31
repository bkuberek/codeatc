package coordinators

import (
	"os"
	"strings"
	"testing"
)

// A project with streams gets the Streams section, the stream argument of atc_launch and the rule; the golden file
// holds the whole brief (coordinators.md, "Streams").
func TestTheBriefListsStreams(t *testing.T) {
	two := 2
	d := briefData{Name: "Shop", Slug: "shop", Machine: "alpha", Home: "shop", DefaultBranch: "main", Generation: 1,
		Tracker: briefTool{Kind: "none"}, Memory: briefTool{Kind: "none"}, Autonomy: "autonomous",
		AutonomyText: "Your launches proceed within the limits below.", MergePolicy: "owner", MergeText: "The owner merges.", CycleMerge: "Report to owner.",
		Machines: "alpha", MachineCaps: "alpha 3", MaxWorkers: 3, LaunchesPerHour: 12, Ceiling: 90, MemoryFloor: "4 GiB",
		Repositories: []briefRepository{{Slug: "shop", Home: true, RepoURL: "https://github.com/example/repo", Path: "/home/user/development/example/repo", DefaultBranch: "main"}},
		Streams: []briefStream{
			{Slug: "billing", Name: "Billing", ScopeKind: "tracker_project", ScopeRef: "0b6f3c1e-1111-4a2b-9c3d-000000000001", ScopeName: "Billing",
				Paths: []string{"services/api/billing/", "services/worker/"}, Notes: "docs/streams/billing.md in shop", Lead: "none", Address: "coordinator:shop/billing", MaxWorkers: &two},
			{Slug: "search", Name: "Search", ScopeKind: "label", ScopeRef: "search", Paths: []string{}, Lead: "none", Address: "coordinator:shop/search"},
			{Slug: "web", Name: "Web", ScopeKind: "none", Paths: []string{"services/web/"}, Lead: "none", Address: "coordinator:shop/web"},
		}}
	got, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	const file = "testdata/streams.golden"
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
		t.Fatal("the brief with streams differs from golden")
	}
	for _, text := range []string{
		"## Streams",
		"- Billing (billing): Linear project Billing; owns the paths services/api/billing/, services/worker/; notes docs/streams/billing.md in shop; at most 2 workers; address coordinator:shop/billing.",
		"- Search (search): label search; address coordinator:shop/search.",
		"- Web (web): no tracker scope: its items are the sessions launched into it; owns the paths services/web/; address coordinator:shop/web.",
		"atc_launch with stream (a stream's slug) launches into that stream",
		"- Launch every worker with its item's stream, and keep the notes of the streams you handle.",
	} {
		if !strings.Contains(got, text) {
			t.Errorf("the brief lacks %q", text)
		}
	}
	d.Streams = nil
	plain, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "stream") || strings.Contains(plain, "Stream") {
		t.Error("a project without streams reads of streams")
	}
}
