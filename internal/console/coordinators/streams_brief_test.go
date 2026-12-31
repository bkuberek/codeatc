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

// streamsBriefData is a project with a Linear stream that has a standing coordinator, a label stream after an earlier
// label stream, and a paths-only stream.
func streamsBriefData(tracker string) briefData {
	two := 2
	d := briefData{Name: "Shop", Slug: "shop", Machine: "alpha", Home: "shop", DefaultBranch: "main", Generation: 1,
		Tracker: briefTool{Kind: tracker, Ref: "ENG"}, Memory: briefTool{Kind: "none"}, Autonomy: "autonomous",
		AutonomyText: "Your launches proceed within the limits below.", MergePolicy: "owner", MergeText: "The owner merges.", CycleMerge: "Report to owner.",
		Machines: "alpha", MachineCaps: "alpha 3", MaxWorkers: 3, LaunchesPerHour: 12, Ceiling: 90, MemoryFloor: "4 GiB",
		Repositories: []briefRepository{{Slug: "shop", Home: true, RepoURL: "https://github.com/example/repo", Path: "/home/user/development/example/repo", DefaultBranch: "main"}},
		Streams: []briefStream{
			{Slug: "billing", Name: "Billing", ScopeKind: "tracker_project", ScopeRef: "0b6f3c1e-1111-4a2b-9c3d-000000000001", ScopeName: "Billing",
				Paths: []string{"services/api/billing/"}, Notes: "docs/streams/billing.md in shop", Lead: "standing", Address: "coordinator:shop/billing", MaxWorkers: &two},
			{Slug: "infra", Name: "Infra", ScopeKind: "label", ScopeRef: "infra", Paths: []string{"deploy/"}, Lead: "none", Address: "coordinator:shop/infra"},
			{Slug: "search", Name: "Search", ScopeKind: "label", ScopeRef: "search", Paths: []string{"services/search/"}, Lead: "standing", Address: "coordinator:shop/search"},
			{Slug: "web", Name: "Web", ScopeKind: "none", Paths: []string{"services/web/"}, Lead: "none", Address: "coordinator:shop/web"},
		}}
	d.StreamsOwnPaths = true
	setReviewPolicy(&d)
	return d
}

// A stream's coordinator gets the core with its stream: its stream first, its address, the Linear fragment narrowed to
// its project, a label stream's earlier labels, and its rules; the project's coordinator names each stream's lead; a
// project without streams renders as before (coordinators.md, "The brief").
func TestTheStreamCoordinatorsBrief(t *testing.T) {
	linear := streamsBriefData("linear")
	if err := forStream(&linear, "billing"); err != nil {
		t.Fatal(err)
	}
	got, err := executeBrief("", linear)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "stream_linear", got)
	for _, text := range []string{
		"You are the coordinator of the stream Billing (billing) of the project Shop (shop)",
		"Other sessions reach you at coordinator:shop/billing",
		"- Scope: the Linear project Billing (UUID 0b6f3c1e-1111-4a2b-9c3d-000000000001).",
		"Restrict the issues to your stream's Linear project, UUID 0b6f3c1e-1111-4a2b-9c3d-000000000001.",
		"- At most 2 workers of your stream at a time.",
		"the worker sends answer to coordinator:shop/billing",
		"Tell the reviewer to answer coordinator:shop/billing in the same thread",
		"- Billing (billing), your stream: Linear project Billing; owns the paths services/api/billing/; address coordinator:shop/billing.",
		"- Work only on this stream's items and paths, and agree with the owning coordinator before touching another stream's paths.",
	} {
		if !strings.Contains(got, text) {
			t.Errorf("the Linear stream's brief lacks %q", text)
		}
	}

	label := streamsBriefData("github")
	if err := forStream(&label, "search"); err != nil {
		t.Fatal(err)
	}
	if got, err = executeBrief("", label); err != nil {
		t.Fatal(err)
	}
	golden(t, "stream_label", got)
	for _, text := range []string{
		"- Scope: the items with the label search, without the labels of earlier streams (infra).",
		"Take only your stream's items: the items with the label search and none of the labels of earlier streams (infra).",
	} {
		if !strings.Contains(got, text) {
			t.Errorf("the label stream's brief lacks %q", text)
		}
	}

	project := streamsBriefData("linear")
	if got, err = executeBrief("", project); err != nil {
		t.Fatal(err)
	}
	golden(t, "streams_led", got)
	if want := "address coordinator:shop/search; it has a coordinator of its own at that address, which handles its items while it is live: you handle them while it is not."; !strings.Contains(got, want) {
		t.Errorf("the project coordinator's brief lacks %q", want)
	}
	if strings.Contains(got, "## Your stream") || strings.Contains(got, "address coordinator:shop/web; it has a coordinator") {
		t.Error("the project coordinator's brief reads as a stream's")
	}
}

// The reviewer of a project whose streams own paths lists the files outside the work's stream and answers
// [review changes] without an agreement (roles.md, "The brief").
func TestTheReviewersBriefChecksStreamPaths(t *testing.T) {
	d := streamsBriefData("none")
	d.Role = briefRole{Slug: "reviewer", Name: "Reviewer", Address: "reviewer:shop", Lifecycle: "on_demand", HomeKind: "repository", Home: "shop",
		Mode: "worktree", Path: "/home/user/development/example/repo", AnswersTo: "coordinator:shop", Reviews: true}
	got, err := executeBrief(roleCoreTemplate, d)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "role_reviewer_streams", got)
	for _, text := range []string{
		"List the files the change touches (git diff --name-only base..head)",
		"- Billing (billing): services/api/billing/; address coordinator:shop/billing",
		"answer [review changes] and name those files.",
	} {
		if !strings.Contains(got, text) {
			t.Errorf("the reviewer's brief lacks %q", text)
		}
	}
	d.Streams, d.StreamsOwnPaths = nil, false
	plain, err := executeBrief(roleCoreTemplate, d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "stream") {
		t.Error("a reviewer without streams reads of streams")
	}
}

// A project with a stream whose lead is on_demand gets the Leads part of the Streams section, the lead argument of
// atc_launch and the rule to stop a lead, while the owner allows leads; with leads off it says to handle those streams
// itself, and a project whose streams have no on_demand lead reads nothing of leads (coordinators.md, "Leads").
func TestTheBriefTellsWhenToLaunchALead(t *testing.T) {
	d := briefData{Name: "Shop", Slug: "shop", Machine: "alpha", Home: "shop", DefaultBranch: "main", Generation: 1,
		Tracker: briefTool{Kind: "none"}, Memory: briefTool{Kind: "none"}, Autonomy: "autonomous",
		AutonomyText: "Your launches proceed within the limits below.", MergePolicy: "owner", MergeText: "The owner merges.", CycleMerge: "Report to owner.",
		Machines: "alpha", MachineCaps: "alpha 3", MaxWorkers: 3, LaunchesPerHour: 12, Ceiling: 90, MemoryFloor: "4 GiB",
		Repositories: []briefRepository{{Slug: "shop", Home: true, RepoURL: "https://github.com/example/repo", Path: "/home/user/development/example/repo", DefaultBranch: "main"}},
		Streams: []briefStream{
			{Slug: "billing", Name: "Billing", ScopeKind: "none", Paths: []string{"services/api/billing/"}, Lead: "on_demand", Address: "coordinator:shop/billing"},
			{Slug: "web", Name: "Web", ScopeKind: "none", Paths: []string{"services/web/"}, Lead: "none", Address: "coordinator:shop/web"},
		},
		Leads: &briefLeads{Allowed: true, Depth: 2, Max: 3, MaxPerStream: 1},
	}
	render := func() string {
		t.Helper()
		got, err := executeBrief("", d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := render()
	for _, text := range []string{
		"- Billing (billing): no tracker scope: its items are the sessions launched into it; owns the paths services/api/billing/; lead on demand; address coordinator:shop/billing.",
		"### Leads",
		"which launches the stream's workers and reports to you at coordinator:shop.",
		"atc_launch with stream, lead: true, a machine and a provider as for a worker",
		"At most 3 leads run at a time, and 1 in one stream",
		"Stop the lead with atc_stop once its batch is merged.",
		", and with lead: true starts that stream's on-demand lead instead of a worker",
		"- Launch a lead only into a stream with lead on demand, and stop it with atc_stop once its batch is merged.",
	} {
		if !strings.Contains(got, text) {
			t.Errorf("the brief lacks %q", text)
		}
	}
	if strings.Contains(got, "sub-lead") {
		t.Error("the brief at lead_depth 2 offers a sub-lead")
	}
	if strings.Contains(got, "- Web (web): no tracker scope: its items are the sessions launched into it; owns the paths services/web/; lead") {
		t.Error("a stream without on_demand reads as having a lead")
	}
	d.Leads.Depth = 3
	if got := render(); !strings.Contains(got, "(and, for a large batch, one level of sub-lead)") {
		t.Error("the brief at lead_depth 3 does not offer a sub-lead")
	}
	d.Leads.Allowed = false
	off := render()
	if !strings.Contains(off, "The owner does not allow leads now: handle the items of every stream yourself, those with lead on demand included.") ||
		strings.Contains(off, "lead: true") || strings.Contains(off, "- Launch a lead") {
		t.Errorf("the brief with leads off:\n%s", off)
	}
	d.Leads = nil
	d.Streams[0].Lead = "none"
	if none := render(); strings.Contains(none, "lead") || strings.Contains(none, "Lead") {
		t.Error("a project without an on_demand stream reads of leads")
	}
}
