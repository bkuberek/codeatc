package coordinators_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func (r *rig) folder(path string, body any, want int) coordinators.FolderView {
	r.t.Helper()
	method := http.MethodPost
	if strings.Contains(path, "/folders/") {
		method = http.MethodPatch
	}
	got := r.do(method, path, body)
	if got.status != want {
		r.t.Fatalf("%s %s = %d %s, want %d", method, path, got.status, got.body, want)
	}
	var out struct {
		Folder coordinators.FolderView `json:"folder"`
	}
	if want < 300 {
		got.json(r.t, &out)
	}
	return out.Folder
}

// home is the machine's home directory, from its report.
func (m *machine) home() string {
	m.r.t.Helper()
	got, err := m.r.st.GetMachine(m.r.t.Context(), m.id)
	if err != nil {
		m.r.t.Fatal(err)
	}
	return got.Home()
}

func (r *rig) countEvents(typ string) int {
	r.t.Helper()
	events, err := r.st.EventsOfType(r.t.Context(), typ, 0, 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	return len(events)
}

// The owner adds, edits and removes a project's folders and their paths; the console checks each path against its
// machine, keeps slugs apart from the repositories', writes only on a change, and the registry of a machine with the
// folders feature carries the folder.
func TestFoldersThroughTheOwnerAPI(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha", protocol.FeatureFolders), r.machine("beta")
	home := alpha.home()
	r.project(map[string]any{"slug": "orion", "name": "Orion", "repositories": []map[string]any{{"repo_url": "git@github.com:example/orion.git"}}})

	before := beta.desiredRev()
	notes := r.folder("/v1/projects/orion/folders", map[string]any{
		"slug": "notes", "name": "Personal notes", "purpose": "notes", "description": "The owner's notes.",
		"paths": map[string]string{"alpha": home + "/notes"},
	}, http.StatusCreated)
	if notes.Access != "read" || notes.Attach != "on_request" || len(notes.Paths) != 1 || notes.Paths[0].Machine != "alpha" || notes.ManagerRoleID != nil {
		t.Fatalf("folder = %+v", notes)
	}
	if beta.desiredRev() != before {
		t.Error("a folder with no path on beta moved beta's revision")
	}

	// Each refused place, and a path of the wrong shape.
	for path, code := range map[string]int{
		home + "/.ssh":                         http.StatusForbidden,
		home:                                   http.StatusForbidden,
		home + "/.config/notes":                http.StatusForbidden,
		home + "/development/.worktrees/orion": http.StatusForbidden,
		"notes":                                http.StatusBadRequest,
		home + "/notes/":                       http.StatusBadRequest,
	} {
		if got := r.do(http.MethodPut, "/v1/projects/orion/folders/notes/paths/alpha", map[string]string{"path": path}); got.status != code {
			t.Errorf("path %s = %d %s, want %d", path, got.status, got.body, code)
		}
	}
	// A slug the project has as a repository, and a manager role before roles exist.
	r.folder("/v1/projects/orion/folders", map[string]any{"slug": "orion", "name": "Orion"}, http.StatusBadRequest)
	r.folder("/v1/projects/orion/folders", map[string]any{"slug": "x", "name": "X", "manager_role_id": "01J"}, http.StatusBadRequest)
	if got := r.do(http.MethodPost, "/v1/projects/orion/repositories", map[string]any{"slug": "notes", "repo_url": "git@github.com:example/notes.git"}); got.status != http.StatusBadRequest {
		t.Errorf("a repository with a folder's slug = %d %s", got.status, got.body)
	}

	// A save that changes nothing writes nothing, and a path set again neither.
	events := r.countEvents(protocol.EventFolderUpdated)
	r.folder("/v1/projects/orion/folders/notes", map[string]any{"name": "Personal notes", "access": "read"}, http.StatusOK)
	if got := r.do(http.MethodPut, "/v1/projects/orion/folders/notes/paths/alpha", map[string]string{"path": home + "/notes"}); got.status != http.StatusOK {
		t.Fatalf("same path = %d %s", got.status, got.body)
	}
	if r.countEvents(protocol.EventFolderUpdated) != events {
		t.Error("an unchanged folder was written")
	}

	// The registry of a machine whose atcd applies folders lists the folder; an older atcd gets none.
	d, err := alpha.client.Desired(t.Context(), alpha.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Projects) != 1 || len(d.Projects[0].Folders) != 1 || d.Projects[0].Folders[0].Path != home+"/notes" {
		t.Fatalf("alpha's registry = %+v", d.Projects)
	}
	if got := r.do(http.MethodPut, "/v1/projects/orion/folders/notes/paths/beta", map[string]string{"path": "/srv/notes"}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	if d, _ := beta.client.Desired(t.Context(), beta.epoch, 0); len(d.Projects) != 1 || len(d.Projects[0].Folders) != 0 {
		t.Fatalf("beta's registry = %+v", d.Projects)
	}

	// One project writes a path: a second writer is refused, naming the first.
	r.folder("/v1/projects/orion/folders/notes", map[string]any{"access": "write"}, http.StatusOK)
	r.project(map[string]any{"slug": "lyra", "name": "Lyra"})
	r.folder("/v1/projects/lyra/folders", map[string]any{"slug": "notes", "name": "Notes", "paths": map[string]string{"alpha": home + "/notes"}}, http.StatusCreated)
	got := r.do(http.MethodPatch, "/v1/projects/lyra/folders/notes", map[string]any{"access": "write"})
	if got.status != http.StatusConflict || !strings.Contains(string(got.body), protocol.CodeFolderWriteTaken) || !strings.Contains(string(got.body), "orion") {
		t.Fatalf("second writer = %d %s", got.status, got.body)
	}
	// A project with only folders is in the registry with them.
	d, _ = alpha.client.Desired(t.Context(), alpha.epoch, 0)
	lyra := slices.IndexFunc(d.Projects, func(p protocol.ProjectRef) bool { return p.Slug == "lyra" })
	if len(d.Projects) != 2 || lyra < 0 || d.Projects[lyra].CheckoutPath != "" || len(d.Projects[lyra].Folders) != 1 {
		t.Fatalf("alpha's registry = %+v", d.Projects)
	}

	// The project's JSON lists its folders, and atc_project too.
	var project struct {
		Project coordinators.ProjectView `json:"project"`
	}
	r.do(http.MethodGet, "/v1/projects/orion", nil).json(t, &project)
	if len(project.Project.Folders) != 1 || project.Project.Folders[0].Access != "write" || len(project.Project.Folders[0].Paths) != 2 {
		t.Fatalf("project folders = %+v", project.Project.Folders)
	}
	settings, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, Project: "orion"})
	if err != nil || len(settings.Folders) != 1 || settings.Folders[0].Paths["alpha"] != home+"/notes" {
		t.Fatalf("atc_project folders = %+v, %v", settings.Folders, err)
	}

	if got := r.do(http.MethodDelete, "/v1/projects/orion/folders/notes", nil); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	if r.countEvents(protocol.EventFolderDeleted) != 1 {
		t.Error("no folder.deleted")
	}
	if got := r.do(http.MethodGet, "/v1/projects/orion/folders/notes", nil); got.status != http.StatusNotFound {
		t.Errorf("a removed folder = %d", got.status)
	}
}

// specOf reads the launch item stored with a session.
func (r *rig) specOf(lane string) protocol.LaunchItem {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
		r.t.Fatal(err)
	}
	return item
}

// A launch runs in a folder or takes folders by slug, and gets the attached ones unnamed; the item says whether the
// session may write each, the worker's prompt says so too, and a machine without the folder or without the feature
// is refused.
func TestLaunchesTakeFolders(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureFolders, protocol.FeatureLaunchOptions, protocol.FeatureAllPermissionModes)
	home := alpha.home()
	r.machine("beta")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}},
		"autonomy": "autonomous", "worker_prompt": "Be careful.", "codex_permission_mode": "approve_for_me"})
	r.folder("/v1/projects/lyra/folders", map[string]any{"slug": "notes", "name": "Notes", "paths": map[string]string{"alpha": home + "/notes"}}, http.StatusCreated)
	r.folder("/v1/projects/lyra/folders", map[string]any{"slug": "journal", "name": "Journal", "access": "write", "git_push": true,
		"attach": "always", "paths": map[string]string{"alpha": home + "/journal"}}, http.StatusCreated)
	r.folder("/v1/projects/lyra/folders", map[string]any{"slug": "data", "name": "Data", "paths": map[string]string{"beta": "/srv/data"}}, http.StatusCreated)
	coord := r.coordinator(alpha, p.ID)

	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", PermissionMode: "approve_for_me", Folders: []string{"notes"}, Prompt: "read the notes",
		AddDirs: []string{home + "/notes/sub"}})
	if err != nil {
		t.Fatal(err)
	}
	item := r.specOf(reply.LaneID)
	if item.PermissionMode != "approve_for_me" {
		t.Fatalf("permission mode = %q", item.PermissionMode)
	}
	want := []protocol.FolderRef{{Slug: "notes", Path: home + "/notes"}, {Slug: "journal", Path: home + "/journal", Write: true}}
	if !slices.Equal(item.Folders, want) || item.Folder != nil {
		t.Fatalf("folders = %+v", item.Folders)
	}
	if !strings.HasPrefix(item.Prompt, "Be careful.\n\nFolders on this machine") || !strings.HasSuffix(item.Prompt, "\n\nread the notes") ||
		!strings.Contains(item.Prompt, "- notes: "+home+"/notes, read only") || !strings.Contains(item.Prompt, "push after you commit") {
		t.Fatalf("prompt = %q", item.Prompt)
	}

	// A launch in a folder is a directory launch in its path.
	reply, err = alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Folder: "notes", Prompt: "tidy"})
	if err != nil {
		t.Fatal(err)
	}
	item = r.specOf(reply.LaneID)
	if item.Mode != protocol.ModeDirectory || item.Directory != home+"/notes" || item.Folder == nil || item.Folder.Write ||
		len(item.Folders) != 1 || item.Folders[0].Slug != "journal" || !strings.Contains(item.Prompt, "(you run in it)") {
		t.Fatalf("folder launch = %+v %+v", item.Folder, item.Folders)
	}
	events, err := r.st.EventsOfType(t.Context(), protocol.EventSessionLaunchRequested, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	var data map[string]any
	_ = json.Unmarshal(last.Data, &data)
	if data["folder"] != "notes" || len(data["folders"].([]any)) != 1 {
		t.Errorf("launch event = %s", last.Data)
	}

	// Refusals: a folder the project lacks, one with no path on the machine, a folder with a directory, a machine
	// without the feature.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Folders: []string{"nope"}, Prompt: "x"}); codeOf(err) != protocol.CodeNotFound {
		t.Errorf("an unknown folder = %v", err)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Folders: []string{"data"}, Prompt: "x"}); codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "beta only") {
		t.Errorf("a folder elsewhere = %v", err)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Folder: "notes", Directory: "/tmp/x", Prompt: "x"}); err == nil {
		t.Error("a folder launch with a directory passed")
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Folders: []string{"data"}, Prompt: "x"}); codeOf(err) != protocol.CodeFoldersUnsupported {
		t.Errorf("a machine without the feature = %v", err)
	}
	// A launch with no folder there still goes to an atcd without the feature.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "x"}); err != nil {
		t.Errorf("a plain launch on beta = %v", err)
	}
	// A coordinator's add_dirs may point into its project's folders, and nowhere else outside its checkouts.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", AddDirs: []string{"/srv/elsewhere"}, Prompt: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("add_dirs outside = %v", err)
	}
}

// The coordinator's brief lists the project's folders with their paths on its machine, and the rule.
func TestTheBriefListsFolders(t *testing.T) {
	r := newRig(t)
	home := r.machine("alpha", protocol.FeatureFolders).home()
	r.machine("beta")
	r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}})
	r.folder("/v1/projects/lyra/folders", map[string]any{"slug": "notes", "name": "Notes", "purpose": "notes",
		"description": "What the owner knows.", "paths": map[string]string{"alpha": home + "/notes"}}, http.StatusCreated)
	r.folder("/v1/projects/lyra/folders", map[string]any{"slug": "data", "name": "Data", "paths": map[string]string{"beta": "/srv/data"}}, http.StatusCreated)
	got := r.do(http.MethodGet, "/v1/projects/lyra/brief", nil)
	var brief struct {
		Brief string `json:"brief"`
	}
	got.json(t, &brief)
	for _, want := range []string{
		"- notes (Notes, notes): at " + home + "/notes; read only: read it, never write it.\n    What the owner knows.",
		"- data (Data): on beta only; ask the owner for what is in it.",
		"or in one of the project's folders (folder: its slug)",
		"- Write a folder only when it is writable.",
	} {
		if !strings.Contains(brief.Brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief.Brief)
		}
	}
	// A files tracker may read a folder, and only one the project has.
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"tracker_kind": "files", "tracker_ref": "tasks/*.md", "tracker_config": map[string]any{"root": "nope"}}); got.status != http.StatusBadRequest {
		t.Errorf("an unknown root = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"tracker_kind": "files", "tracker_ref": "tasks/*.md", "tracker_config": map[string]any{"root": "notes"}}); got.status != http.StatusOK {
		t.Fatalf("a folder root = %d %s", got.status, got.body)
	}
	r.do(http.MethodGet, "/v1/projects/lyra/brief", nil).json(t, &brief)
	if !strings.Contains(brief.Brief, "- Task files: tasks/*.md in the folder notes (one file per task)") {
		t.Errorf("the brief's tracker line:\n%s", brief.Brief)
	}
}
