package coordinators

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestBriefGolden(t *testing.T) {
	for _, kinds := range [][2]string{{"beads", "engram"}, {"none", "engram"}, {"none", "none"}, {"files", "none"}, {"files", "engram"}} {
		for _, adopted := range []bool{false, true} {
			name := fmt.Sprintf("%s_%s_%t", kinds[0], kinds[1], adopted)
			t.Run(name, func(t *testing.T) {
				d := briefData{Name: "Example", Slug: "example", Machine: "box", Home: "repo", DefaultBranch: "main", Generation: 2, Adopted: adopted, CWD: "/work", Branch: "fix",
					Tracker: briefTool{Kind: kinds[0]}, Memory: briefTool{Kind: kinds[1]}, Autonomy: "manual", AutonomyText: "Owner launches.", MergePolicy: "owner", MergeText: "Owner merges.", CycleMerge: "Report to owner.", Machines: "box", MachineCaps: "box 3, any other 2", MaxWorkers: 3, LaunchesPerHour: 12, Ceiling: 90, MemoryFloor: "4 GiB",
					Repositories: []briefRepository{{Slug: "repo", Home: true, RepoURL: "repo.git", Path: "/repo", DefaultBranch: "main"}}}
				switch d.Tracker.Kind {
				case "beads":
					d.Tracker.Ref = "tasks"
				case "files":
					d.Tracker.Ref, d.Tracker.Layout = "odd/tasks/*.md", "files"
					if d.Memory.Kind == "engram" {
						d.Tracker.Ref, d.Tracker.Layout = "docs/ledger.md", "table"
					}
				}
				if d.Memory.Kind == "engram" {
					d.Memory.Ref = d.Slug
				}
				got, err := executeBrief("", d)
				if err != nil {
					t.Fatal(err)
				}
				if os.Getenv("ATC_UPDATE_GOLDEN") == "1" {
					if err := os.WriteFile("testdata/"+name+".golden", []byte(got), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile("testdata/" + name + ".golden")
				if err != nil {
					t.Fatal(err)
				}
				if got != string(want) {
					t.Errorf("brief differs from %s.golden:\n%s", name, got)
				}
				// Both headers, while sessions from before the rename run (deployment.md, "Old message header").
				if !strings.Contains(got, "[atc message ...") || !strings.Contains(got, "[lab message ...") {
					t.Errorf("the brief does not name both headers")
				}
			})
		}
	}
}

// A project with folders lists them after its repositories, says how to launch into and with them, and adds the
// rule; a files tracker rooted in a folder names it (folders.md, "The brief").
func TestBriefFoldersGolden(t *testing.T) {
	d := briefData{Name: "Example", Slug: "example", Machine: "box", Home: "repo", DefaultBranch: "main", Generation: 2,
		Tracker: briefTool{Kind: "files", Ref: "tasks/*.md", Layout: "files", Root: "the folder notes"}, Memory: briefTool{Kind: "none"},
		Autonomy: "manual", AutonomyText: "Owner launches.", MergePolicy: "owner", MergeText: "Owner merges.", CycleMerge: "Report to owner.",
		Machines: "box", MachineCaps: "box 3, any other 2", MaxWorkers: 3, LaunchesPerHour: 12, Ceiling: 90, MemoryFloor: "4 GiB",
		Repositories: []briefRepository{{Slug: "repo", Home: true, RepoURL: "repo.git", Path: "/repo", DefaultBranch: "main"}},
		Folders: []briefFolder{
			{Slug: "data", Name: "Data", Purpose: "data", Elsewhere: "gamma", Access: "write", Writable: true},
			{Slug: "journal", Name: "Journal", Path: "/srv/journal", Access: "write", Writable: true, GitPush: true},
			{Slug: "notes", Name: "Personal notes", Purpose: "notes", Path: "/srv/notes", Access: "read",
				Description: "The owner's notes and knowledge.\n    Ask before quoting them."},
		}}
	got, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	const name = "testdata/folders.golden"
	if os.Getenv("ATC_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(name, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("brief differs from %s:\n%s", name, got)
	}
}

func TestBriefOverride(t *testing.T) {
	d := briefData{Tracker: briefTool{Kind: "beads", Ref: "tasks"}, Memory: briefTool{Kind: "none"}}
	got, err := executeBrief(`{{template "tracker.project" .}} / {{.DirectTools}}{{template "memory.rule" .}}`, d)
	if err != nil || got != "- Beads database: tasks / bd" {
		t.Fatalf("%q, %v", got, err)
	}
	for _, source := range []string{"first\n{{if}}", "first\n{{.BadField}}", "first\n{{index .Repositories 0}}"} {
		_, err = executeBrief(source, d)
		if !protocol.IsCode(err, protocol.CodeInvalid) || !strings.Contains(err.Error(), ":2") {
			t.Errorf("template error = %v", err)
		}
	}
	m := new(Module)
	got, err = m.openingPrompt(t.Context(), store.Project{CoordinatorPrompt: " own ", BriefTemplate: "{{bad}}"}, 1)
	if err != nil || got != "own" {
		t.Fatalf("opening prompt = %q, %v", got, err)
	}
}

func TestBriefCaps(t *testing.T) {
	a, b := 3, 4
	live := []store.Machine{{Name: "z", WorkerCap: &a}, {Name: "x", WorkerCap: &b}, {Name: "a", WorkerCap: &a}, {Name: "other"}}
	if got := machineCapsText(live, store.Settings{DefaultWorkerCap: 2}); got != "x 4, a 3, z 3, any other 2" {
		t.Fatal(got)
	}
}

func TestProjectToolReferences(t *testing.T) {
	p := store.Project{Slug: "demo", TrackerKind: "none", MemoryKind: "none"}
	beads, engram, none, files, ref := "beads", "engram", "none", "files", " tasks "
	for _, in := range []projectInput{{TrackerRef: &ref}, {TrackerKind: &files}, {MemoryRef: &ref}, {TrackerKind: &engram}, {MemoryKind: &beads}} {
		if err := in.resolveTools(p); !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("expected invalid, got %v", err)
		}
	}
	in := projectInput{TrackerKind: &beads, TrackerRef: &ref, MemoryKind: &engram}
	if err := in.resolveTools(p); err != nil || deref(in.TrackerRef) != "tasks" || deref(in.MemoryRef) != "demo" {
		t.Fatalf("resolved %+v: %v", in, err)
	}
	p.MemoryKind = engram
	in = projectInput{MemoryKind: &none}
	if err := in.resolveTools(p); err != nil || in.MemoryRef == nil || *in.MemoryRef != "" {
		t.Fatal("none did not clear the reference")
	}
}

// The tracker of a project changes as one: the kind, its reference and its config (work.md, "Trackers").
func TestProjectTrackerChanges(t *testing.T) {
	p := store.Project{Slug: "demo", TrackerKind: "none", MemoryKind: "none", TrackerConfig: json.RawMessage(`{}`)}
	beads, files, none := "beads", "files", "none"
	glob, ledger, empty, bad := "odd/tasks/*.md", "docs/ledger.md", "", "../x.md"
	table := json.RawMessage(`{"layout":"table","columns":{"state":"Stage"}}`)
	wrong := json.RawMessage(`{"layout":"tree"}`)

	in := projectInput{TrackerKind: &beads}
	if err := in.resolveTools(p); err != nil || *in.TrackerRef != ".beads" || string(*in.TrackerConfig) != "{}" {
		t.Fatalf("beads with no reference = %v %v", in.TrackerRef, err)
	}
	in = projectInput{TrackerKind: &files, TrackerRef: &glob}
	if err := in.resolveTools(p); err != nil || *in.TrackerRef != glob {
		t.Fatalf("files = %v", err)
	}
	for name, in := range map[string]projectInput{
		"files with no reference":         {TrackerKind: &files, TrackerRef: &empty},
		"a reference out of the checkout": {TrackerKind: &files, TrackerRef: &bad},
		"a glob in the table layout":      {TrackerKind: &files, TrackerRef: &glob, TrackerConfig: &table},
		"an unknown layout":               {TrackerKind: &files, TrackerRef: &glob, TrackerConfig: &wrong},
		"a config under none":             {TrackerConfig: &table},
	} {
		if err := in.resolveTools(p); !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("%s = %v", name, err)
		}
	}
	in = projectInput{TrackerKind: &files, TrackerRef: &ledger, TrackerConfig: &table}
	if err := in.resolveTools(p); err != nil {
		t.Fatal(err)
	}

	// A reference alone keeps the kind and its config; a new kind clears the config.
	p = store.Project{Slug: "demo", TrackerKind: "files", TrackerRef: &ledger, MemoryKind: "none", TrackerConfig: table}
	other := "docs/other.md"
	in = projectInput{TrackerRef: &other}
	if err := in.resolveTools(p); err != nil || string(*in.TrackerConfig) != string(table) {
		t.Fatalf("a reference alone = %s, %v", deref(in.TrackerConfig), err)
	}
	in = projectInput{TrackerKind: &beads}
	if err := in.resolveTools(p); err != nil || *in.TrackerRef != ".beads" || string(*in.TrackerConfig) != "{}" {
		t.Fatalf("to beads = %v %s %v", deref(in.TrackerRef), deref(in.TrackerConfig), err)
	}
	in = projectInput{TrackerKind: &none}
	if err := in.resolveTools(p); err != nil || *in.TrackerRef != "" || string(*in.TrackerConfig) != "{}" {
		t.Fatalf("to none = %v %v", deref(in.TrackerRef), err)
	}
}

// golden compares a rendered brief with its file in testdata, and writes it with ATC_UPDATE_GOLDEN=1.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := "testdata/" + name + ".golden"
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
		t.Errorf("brief differs from %s:\n%s", path, got)
	}
}

// rolesData is a project with a planner, a reviewer and a notes folder its manager writes (roles.md, "The brief").
func rolesData() briefData {
	return briefData{Name: "Example", Slug: "example", Machine: "box", Home: "repo", DefaultBranch: "main", Generation: 1,
		Tracker: briefTool{Kind: "beads", Ref: "tasks"}, Memory: briefTool{Kind: "engram", Ref: "example"}, DirectTools: "bd and Engram",
		Autonomy: "autonomous", AutonomyText: "Your launches proceed within the limits below.", MergePolicy: "coordinator_after_review",
		MergeText:  "You may merge only after an approving review from a session of the reviewer role (reviewer:example) of the other provider, with green CI where the repository has it. Check the approving review on the pull request itself or, without a pull request, the reviewer's [review approve] <branch>@<sha> answer in the thread of your message.",
		CycleMerge: "Once you have checked the reviewer's approval on the pull request or, without one, its [review approve] <branch>@<sha> answer in the thread of your message, and CI is green where the repository has it, merge and tell the owner.",
		Machines:   "box", MachineCaps: "box 3, any other 2", MaxWorkers: 3, LaunchesPerHour: 12, Ceiling: 80, MemoryFloor: "4 GiB",
		Repositories: []briefRepository{{Slug: "repo", Home: true, RepoURL: "repo.git", Path: "/repo", DefaultBranch: "main"}},
		Folders: []briefFolder{
			{Slug: "notes", Name: "Notes", Purpose: "notes", Path: "/srv/notes", Access: "write", Manager: "notes-manager:example"},
		},
		Roles: []briefRoleEntry{
			{Slug: "notes-manager", Name: "Notes manager", Description: "Keeps the notes folder committed.", Address: "notes-manager:example", Lifecycle: "standing", CoordinatorMayStart: true},
			{Slug: "planner", Name: "Planner", Description: "Plans tasks larger than one worker's.", Address: "planner:example", Lifecycle: "standing", CoordinatorMayStart: true},
			{Slug: "reviewer", Name: "Reviewer", Description: "Reviews pull requests.", Address: "reviewer:example", Lifecycle: "on_demand", Provider: "other", Model: "review-model", CoordinatorChooses: true, CoordinatorMayStart: true, Reviews: true},
		},
		Reviewer: "reviewer:example",
	}
}

// The coordinator's brief of a project with roles has the Roles section, says atc_launch takes role, launches the
// reviewer in the work cycle, and adds the rule; a managed folder is not the coordinator's to write.
func TestBriefRolesGolden(t *testing.T) {
	got, err := executeBrief("", rolesData())
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "roles", got)
}

// A role's brief: who it is, its home, its instructions, the project, and its rules; the reviewer's says how to
// review, and the manager writes its folder.
func TestRoleBriefGolden(t *testing.T) {
	planner := rolesData()
	planner.Role = briefRole{Slug: "planner", Name: "Planner", Description: "Plans tasks larger than one worker's.", Address: "planner:example",
		Instructions: "Write each plan to plans/<task>.md, then answer with it.", Lifecycle: "standing", HomeKind: "repository",
		Home: "repo", Mode: "checkout", Path: "/repo", AnswersTo: "coordinator:example"}
	got, err := executeBrief(roleCoreTemplate, planner)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "role_planner", got)

	reviewer := rolesData()
	reviewer.Memory, reviewer.DirectTools = briefTool{Kind: "none"}, "bd"
	reviewer.Role = briefRole{Slug: "reviewer", Name: "Reviewer", Description: "Reviews pull requests.", Address: "reviewer:example",
		Lifecycle: "on_demand", HomeKind: "repository", Home: "repo", Mode: "worktree", AnswersTo: "coordinator:example", Reviews: true}
	if got, err = executeBrief(roleCoreTemplate, reviewer); err != nil {
		t.Fatal(err)
	}
	golden(t, "role_reviewer", got)

	manager := rolesData()
	manager.Folders[0].Writable = true
	manager.Role = briefRole{Slug: "notes-manager", Name: "Notes manager", Description: "Keeps the notes folder committed.",
		Address: "notes-manager:example", Lifecycle: "standing", HomeKind: "folder", Home: "notes", Mode: "directory", Path: "/srv/notes",
		AnswersTo: "owner"}
	if got, err = executeBrief(roleCoreTemplate, manager); err != nil {
		t.Fatal(err)
	}
	golden(t, "role_manager", got)
}

func TestBriefReviewChoices(t *testing.T) {
	for _, tc := range []struct {
		name, policy, reviewer, merge, want string
		other                               bool
	}{
		{"role", store.ReviewReviewerRole, "reviewer:example", store.MergeCoordinatorAfterReview, "using the role's configured provider and model", false},
		{"role fallback", store.ReviewReviewerRole, "", store.MergeCoordinatorAfterReview, "provider and model you choose for each review", false},
		{"coordinator chooses", store.ReviewCoordinatorChooses, "reviewer:example", store.MergeCoordinatorAfterReview, "provider and model you choose for each review", false},
		{"other provider role", store.ReviewOtherProvider, "reviewer:example", store.MergeCoordinatorAfterReview, "reviewer role (reviewer:example) of the other provider", true},
		{"other provider worker", store.ReviewOtherProvider, "", store.MergeCoordinatorAfterReview, "worker of the other provider", true},
		{"owner", store.ReviewReviewerRole, "", store.MergeOwner, "The owner merges every reviewed target", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := rolesData()
			d.ReviewPolicy, d.Reviewer, d.MergePolicy = tc.policy, tc.reviewer, tc.merge
			if tc.reviewer == "" {
				d.Roles = nil
			} else {
				d.Roles = []briefRoleEntry{{Slug: "reviewer", Name: "Reviewer", Address: tc.reviewer, Reviews: true, Provider: "claude", Model: "review-model", Lifecycle: "on_demand", CoordinatorMayStart: true}}
			}
			setReviewPolicy(&d)
			if !strings.Contains(d.MergeText, tc.want) {
				t.Fatalf("merge text = %s", d.MergeText)
			}
			for _, want := range []string{"Never use the session that wrote the work", "branch and range (base..head)", "[review approve] <branch>@<sha>", "[review changes] <branch>@<sha>", "answer coordinator:example"} {
				if !strings.Contains(d.CycleReview, want) {
					t.Errorf("review cycle lacks %q: %s", want, d.CycleReview)
				}
			}
			if tc.merge == store.MergeCoordinatorAfterReview {
				for _, want := range []string{"[review approve] <branch>@<sha>", "green CI", "Never use the session that wrote the work"} {
					if !strings.Contains(d.MergeText, want) {
						t.Errorf("merge text lacks %q", want)
					}
				}
				for _, want := range []string{"assigned reviewer", "head still matches the approved SHA", "fast-forward", "request a new review"} {
					if !strings.Contains(d.CycleMerge, want) {
						t.Errorf("merge cycle lacks %q", want)
					}
				}
				other := strings.Contains(d.MergeText, "of the other provider")
				if other != tc.other {
					t.Errorf("forced other provider = %v", other)
				}
			}
			text, err := executeBrief("", d)
			if err != nil || !strings.Contains(text, "6. "+d.CycleReview) {
				t.Fatalf("rendered review step: %v\n%s", err, text)
			}
		})
	}
}

func TestReviewChoiceRespectsReviewerLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, lifecycle string
		mayStart        bool
		want            string
	}{
		{"standing", "standing", true, "Ask the standing reviewer role (reviewer:example) by message"},
		{"owner starts", "on_demand", false, "Ask the owner to launch the reviewer role"},
		{"coordinator starts", "on_demand", true, "Launch the reviewer: use atc_launch with role reviewer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := briefData{MergePolicy: store.MergeCoordinatorAfterReview, ReviewPolicy: store.ReviewReviewerRole, Reviewer: "reviewer:example", Roles: []briefRoleEntry{{Slug: "reviewer", Reviews: true, Lifecycle: tc.lifecycle, CoordinatorMayStart: tc.mayStart}}}
			setReviewPolicy(&d)
			if !strings.Contains(d.CycleReview, tc.want) {
				t.Fatalf("review step = %s", d.CycleReview)
			}
		})
	}
}

// Exercise the same policy initialization and complete template as production.
func TestBriefReviewPolicyGoldens(t *testing.T) {
	for _, policy := range []string{store.ReviewReviewerRole, store.ReviewCoordinatorChooses, store.ReviewOtherProvider} {
		for _, reviewer := range []bool{false, true} {
			for _, merge := range []string{store.MergeOwner, store.MergeCoordinatorAfterReview} {
				name := fmt.Sprintf("review_%s_reviewer_%t_%s", policy, reviewer, merge)
				t.Run(name, func(t *testing.T) {
					d := rolesData()
					d.ReviewPolicy, d.MergePolicy = policy, merge
					if !reviewer {
						d.Reviewer = ""
						d.Roles = nil
					}
					setReviewPolicy(&d)
					got, err := executeBrief("", d)
					if err != nil {
						t.Fatal(err)
					}
					if d.CycleReview == "" || !strings.Contains(got, "6. "+d.CycleReview) {
						t.Fatal("production review step missing")
					}
					golden(t, name, got)
				})
			}
		}
	}
}

func TestReviewRoleStepRespectsProviderChoice(t *testing.T) {
	for _, chooses := range []bool{false, true} {
		d := rolesData()
		d.ReviewPolicy = store.ReviewReviewerRole
		for i := range d.Roles {
			if d.Roles[i].Reviews {
				d.Roles[i].CoordinatorChooses = chooses
			}
		}
		setReviewPolicy(&d)
		if strings.Contains(d.CycleReview, "Choose provider and model for this launch") != chooses || strings.Contains(d.CycleReview, "Use the role's configured provider and model") == chooses {
			t.Fatalf("chooses=%v: %s", chooses, d.CycleReview)
		}
	}
}

func TestGitHubBriefGoldensAndFindOverride(t *testing.T) {
	for _, project := range []bool{false, true} {
		for _, adopted := range []bool{false, true} {
			config := json.RawMessage(`{}`)
			if project {
				config = json.RawMessage(`{"project":"orgs/example/projects/1"}`)
			}
			ref := "example/repo"
			tracker := trackerOf(store.Project{TrackerKind: protocol.TrackerGitHub, TrackerRef: &ref, TrackerConfig: config})
			d := briefData{Name: "Example", Slug: "example", Machine: "alpha", Home: "repo", DefaultBranch: "main", Generation: 1, Adopted: adopted, CWD: "/work", Branch: "main",
				Tracker: tracker, Memory: briefTool{Kind: "none"}, Autonomy: "supervised", AutonomyText: "The owner approves each launch.", MergePolicy: "owner", MergeText: "Owner merges.", CycleMerge: "Report to owner.", Machines: "alpha", MachineCaps: "alpha 2", MaxWorkers: 2, LaunchesPerHour: 12, Ceiling: 80, MemoryFloor: "4 GiB",
				Repositories: []briefRepository{{Slug: "repo", Home: true, RepoURL: "https://github.com/example/repo", Path: "/work/repo", DefaultBranch: "main"}}}
			got, err := executeBrief("", d)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, fmt.Sprintf("github_project_%t_adopted_%t", project, adopted), got)
			find, err := executeBrief(`{{template "tracker.find" .}}`, d)
			if err != nil || !strings.Contains(find, "blockedBy") || !strings.Contains(find, "Taken by <handle>") {
				t.Fatalf("GitHub find override: %s %v", find, err)
			}
			if project && !strings.Contains(find, "gh project item-list 1 --owner example") {
				t.Fatal("project reader missing from brief")
			}
		}
	}
}

func TestBriefExplainsRoleMachineChoice(t *testing.T) {
	d := rolesData()
	d.Roles[0].MachineChooses = true
	text, err := executeBrief("", d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Coordinator chooses the machine", "atc_hosts", "--machine beta", "free cap", "Standing restarts keep their last machine"} {
		if !strings.Contains(text, want) {
			t.Errorf("brief lacks %q", want)
		}
	}
}

// While auto_placement is on, the work cycle launches with machine auto unless the task needs a machine; off, it
// picks one from atc_hosts (coordinators.md, "Automatic placement").
func TestBriefLaunchesWithMachineAuto(t *testing.T) {
	d := rolesData()
	for _, auto := range []bool{true, false} {
		d.AutoPlacement = auto
		text, err := executeBrief("", d)
		if err != nil {
			t.Fatal(err)
		}
		on := "3. Launch with machine auto unless the task needs a particular machine: the console places the worker where there is most room."
		off := "3. Call atc_hosts and pick a machine and provider within the limits."
		if auto != strings.Contains(text, on) || auto == strings.Contains(text, off) {
			t.Errorf("auto_placement %t: brief step 3 wrong:\n%s", auto, text)
		}
	}
}

// With review_sizing on, step 6 ends with the review sizing rules: CI first, the reviewer's tier by how the reviewer
// is chosen and bound, and a fix round's range; the reviewer's brief gains the range rule. With it off, every brief is
// the golden of the release before (the review policy goldens above), byte for byte (coordinators.md, "Review
// sizing").
func TestBriefReviewSizingGoldens(t *testing.T) {
	for _, tc := range []struct {
		name, policy, tier string
		roles              func(d *briefData)
	}{
		{"review_sizing_reviewer_chooses", store.ReviewReviewerRole, "It runs at the tier of the work it reviews", func(*briefData) {}},
		{"review_sizing_reviewer_bound", store.ReviewReviewerRole, "binds its own model and effort", func(d *briefData) {
			d.Roles[2].CoordinatorChooses, d.Roles[2].boundToModel = false, true
		}},
		{"review_sizing_worker", store.ReviewOtherProvider, "Launch the reviewing worker at the tier of the work it reviews", func(d *briefData) {
			d.Roles, d.Reviewer = nil, ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := rolesData()
			d.ReviewPolicy, d.MergePolicy, d.ReviewSizing = tc.policy, store.MergeCoordinatorAfterReview, true
			tc.roles(&d)
			setReviewPolicy(&d)
			for _, want := range []string{"only once CI is green", tc.tier, "old_head..new_head"} {
				if !strings.Contains(d.CycleReview, want) {
					t.Errorf("step 6 lacks %q: %s", want, d.CycleReview)
				}
			}
			got, err := executeBrief("", d)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, tc.name, got)

			d.ReviewSizing = false
			setReviewPolicy(&d)
			if strings.Contains(d.CycleReview, "old_head") {
				t.Errorf("off, step 6 has the sizing rules: %s", d.CycleReview)
			}
		})
	}

	reviewer := rolesData()
	reviewer.Memory, reviewer.DirectTools, reviewer.ReviewSizing = briefTool{Kind: "none"}, "bd", true
	reviewer.Role = briefRole{Slug: "reviewer", Name: "Reviewer", Description: "Reviews pull requests.", Address: "reviewer:example",
		Lifecycle: "on_demand", HomeKind: "repository", Home: "repo", Mode: "worktree", AnswersTo: "coordinator:example", Reviews: true}
	got, err := executeBrief(roleCoreTemplate, reviewer)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Review the range you are given") {
		t.Errorf("the reviewer's brief lacks the range rule:\n%s", got)
	}
	golden(t, "role_reviewer_sizing", got)

	// The range rule is the reviewer's: another role's brief is unchanged.
	planner := rolesData()
	planner.ReviewSizing = true
	planner.Role = briefRole{Slug: "planner", Name: "Planner", Description: "Plans tasks larger than one worker's.", Address: "planner:example",
		Instructions: "Write each plan to plans/<task>.md, then answer with it.", Lifecycle: "standing", HomeKind: "repository",
		Home: "repo", Mode: "checkout", Path: "/repo", AnswersTo: "coordinator:example"}
	if got, err = executeBrief(roleCoreTemplate, planner); err != nil || strings.Contains(got, "Review the range") {
		t.Errorf("the planner's brief has the range rule: %v", err)
	}
}
