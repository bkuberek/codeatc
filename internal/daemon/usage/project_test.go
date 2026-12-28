package usage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func mkfile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProjectResolutionFollowsTheFiveRules(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	registry := []protocol.ProjectRef{
		{ID: "01P1", Slug: "outer", CheckoutPath: filepath.Join(root, "dev", "outer")},
		{ID: "01P2", Slug: "inner", CheckoutPath: filepath.Join(root, "dev", "outer", "packages", "inner")},
		{ID: "01P3", Slug: "other", CheckoutPath: filepath.Join(root, "dev", "other")},
	}
	// A repository with an origin, one without, and a linked worktree of the first.
	repo := filepath.Join(root, "src", "withorigin")
	mkfile(t, filepath.Join(repo, ".git", "config"), "[core]\n\tbare = false\n[remote \"upstream\"]\n\turl = git@github.com:someone/else.git\n[remote \"origin\"]\n\turl = git@github.com:example/lab-console.git\n[branch \"main\"]\n\tremote = origin\n")
	bare := filepath.Join(root, "src", "noremote")
	mkfile(t, filepath.Join(bare, ".git", "config"), "[core]\n\tbare = false\n")
	worktree := filepath.Join(root, "elsewhere", "feature-x")
	mkfile(t, filepath.Join(repo, ".git", "worktrees", "feature-x", "commondir"), "../..\n")
	mkfile(t, filepath.Join(worktree, ".git"), "gitdir: "+filepath.Join(repo, ".git", "worktrees", "feature-x")+"\n")
	httpsRepo := filepath.Join(root, "src", "https")
	mkfile(t, filepath.Join(httpsRepo, ".git", "config"), "[remote \"origin\"]\n\turl = https://github.com/acme/widget.git\n")
	plain := filepath.Join(root, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}

	r := NewProjectResolver(func() []protocol.ProjectRef { return registry }, home, nil)
	for name, tc := range map[string]struct {
		cwd    string
		want   string
		wantID string
	}{
		"registry checkout":                      {filepath.Join(root, "dev", "other"), "other", "01P3"},
		"below a checkout":                       {filepath.Join(root, "dev", "other", "a", "b"), "other", "01P3"},
		"longest prefix wins":                    {filepath.Join(root, "dev", "outer", "packages", "inner", "src"), "inner", "01P2"},
		"outer when not inside inner":            {filepath.Join(root, "dev", "outer", "packages", "x"), "outer", "01P1"},
		"a sibling name is not a prefix":         {filepath.Join(root, "dev", "other-thing"), Unassigned, ""},
		"worktree path":                          {filepath.Join(home, "development", ".worktrees", "atc-tower", "01KC123", "pkg"), "atc-tower", ""},
		"worktree of a registry slug has its ID": {filepath.Join(home, "development", ".worktrees", "other", "01KC123", "roles"), "other", "01P3"},
		"worktree of a slug the registry lacks":  {filepath.Join(home, "development", ".worktrees", "elsewhere", "01KC123"), "elsewhere", ""},
		"a checkout wins over a worktree path":   {filepath.Join(root, "dev", "other", ".worktrees", "outer", "x"), "other", "01P3"},
		"worktree root itself is nothing":        {filepath.Join(home, "development", ".worktrees"), Unassigned, ""},
		"git origin over scp":                    {filepath.Join(repo, "internal"), "example/lab-console", ""},
		"git origin over https":                  {httpsRepo, "acme/widget", ""},
		"git worktree uses the common config":    {worktree, "example/lab-console", ""},
		"git without origin: base name":          {filepath.Join(bare, "cmd"), "noremote", ""},
		"no git, no rule":                        {plain, Unassigned, ""},
		"empty":                                  {"", Unassigned, ""},
		"relative":                               {"relative/dir", Unassigned, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := r.Resolve(tc.cwd)
			if got.Label != tc.want || got.ID != tc.wantID {
				t.Errorf("Resolve(%q) = %+v, want label %q id %q", tc.cwd, got, tc.want, tc.wantID)
			}
			// ID is what session discovery's Config.Project takes: it must name the project Resolve names.
			if id := r.ID(tc.cwd); id != tc.wantID {
				t.Errorf("ID(%q) = %q, want %q", tc.cwd, id, tc.wantID)
			}
		})
	}
	// A repository nested in another project's workspace resolves to its own project, and one project's
	// repositories all resolve to it.
	workspace := filepath.Join(root, "dev", "widget-workspace")
	nested := []protocol.ProjectRef{
		{ID: "01PV", Slug: "widget", CheckoutPath: workspace, Repositories: []protocol.RepositoryRef{
			{ID: "01RW", Slug: "widget-workspace", CheckoutPath: workspace},
			{ID: "01RS", Slug: "widget-website", CheckoutPath: filepath.Join(root, "dev", "widget-website")},
		}},
		{ID: "01PA", Slug: "app", CheckoutPath: filepath.Join(workspace, "development", "widget"), Repositories: []protocol.RepositoryRef{
			{ID: "01RA", Slug: "widget", CheckoutPath: filepath.Join(workspace, "development", "widget")},
		}},
	}
	multi := NewProjectResolver(func() []protocol.ProjectRef { return nested }, home, nil)
	for cwd, want := range map[string]string{
		filepath.Join(workspace, "docs"):                                           "01PV",
		filepath.Join(root, "dev", "widget-website", "src"):                        "01PV",
		filepath.Join(workspace, "development", "widget", "cmd"):                   "01PA",
		filepath.Join(workspace, "development", "other"):                           "01PV",
		filepath.Join(home, "development", ".worktrees", "app", "widget", "01KC1"): "01PA",
	} {
		if got := multi.ID(cwd); got != want {
			t.Errorf("ID(%q) = %q, want %q", cwd, got, want)
		}
	}

	// With no registry no directory names a project of it, whatever its path says.
	empty := NewProjectResolver(func() []protocol.ProjectRef { return nil }, home, nil)
	for _, cwd := range []string{filepath.Join(root, "dev", "other"), filepath.Join(home, "development", ".worktrees", "other", "01KC123")} {
		if id := empty.ID(cwd); id != "" {
			t.Errorf("ID(%q) = %q with no registry", cwd, id)
		}
	}
}

func TestTheGitAnswerIsCachedForAMinute(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mkfile(t, filepath.Join(repo, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:a/first.git\n")
	now := time.Now()
	r := NewProjectResolver(func() []protocol.ProjectRef { return nil }, "", func() time.Time { return now })
	if got := r.Resolve(repo).Label; got != "a/first" {
		t.Fatalf("first = %q", got)
	}
	mkfile(t, filepath.Join(repo, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:a/second.git\n")
	if got := r.Resolve(repo).Label; got != "a/first" {
		t.Errorf("within the minute = %q, want the cached a/first", got)
	}
	now = now.Add(gitCacheTTL + time.Second)
	if got := r.Resolve(repo).Label; got != "a/second" {
		t.Errorf("after the minute = %q, want a/second", got)
	}
}

func TestOwnerRepoReadsEveryRemoteForm(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:example/lab-console.git":          "example/lab-console",
		"https://github.com/example/lab-console.git":      "example/lab-console",
		"https://github.com/example/lab-console":          "example/lab-console",
		"ssh://git@github.com/example/lab-console.git":    "example/lab-console",
		"https://gitlab.com/group/sub/project.git":        "sub/project",
		"https://user:token@github.com/example/repo.git/": "example/repo",
		"repo": "",
		"":     "",
	} {
		if got := ownerRepo(in); got != want {
			t.Errorf("ownerRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

// A checkout belongs to the project that lists its repository, wherever it lives: a Widget repository cloned
// inside a workspace, away from its default checkout path, still resolves to Widget, and its origin beats the
// checkout path of another project that holds the directory.
func TestTheOriginRemoteNamesTheProjectWhereverTheCheckoutLives(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	workspace := filepath.Join(home, "development", "widget-workspace")
	app := filepath.Join(workspace, "development", "widget")
	mkfile(t, filepath.Join(workspace, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:example/widget-workspace.git\n")
	mkfile(t, filepath.Join(app, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:example/Widget.git\n")
	stray := filepath.Join(workspace, "development", "stray")
	mkfile(t, filepath.Join(stray, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:someone/stray.git\n")
	registry := []protocol.ProjectRef{
		{ID: "01PO", Slug: "owner-of-the-folder", CheckoutPath: workspace},
		{ID: "01PV", Slug: "widget", CheckoutPath: filepath.Join(home, "development", "example", "widget-workspace"),
			Repositories: []protocol.RepositoryRef{
				{ID: "01RW", Slug: "widget-workspace", RepoURL: "https://github.com/example/widget-workspace", CheckoutPath: filepath.Join(home, "development", "example", "widget-workspace")},
				{ID: "01RA", Slug: "widget", RepoURL: "git@github.com:example/widget.git", CheckoutPath: filepath.Join(home, "development", "example", "widget")},
			}},
	}
	r := NewProjectResolver(func() []protocol.ProjectRef { return registry }, home, nil)
	for cwd, want := range map[string]Project{
		filepath.Join(app, "cmd"):           {ID: "01PV", Label: "widget"},
		workspace:                           {ID: "01PV", Label: "widget"},
		filepath.Join(stray, "src"):         {ID: "01PO", Label: "owner-of-the-folder"},
		filepath.Join(root, "not-git", "x"): {Label: Unassigned},
	} {
		if got := r.Resolve(cwd); got != want {
			t.Errorf("Resolve(%q) = %+v, want %+v", cwd, got, want)
		}
		if got := r.ID(cwd); got != want.ID {
			t.Errorf("ID(%q) = %q, want %q", cwd, got, want.ID)
		}
	}
}

// A session started by hand inside a folder lands in the folder's project; a folder several projects share goes to the
// project that writes it, else the oldest; a folder nested in a checkout is the longer prefix.
func TestFoldersPlaceSessions(t *testing.T) {
	root := t.TempDir()
	notes := filepath.Join(root, "notes")
	kb := filepath.Join(root, "kb")
	shared := filepath.Join(root, "shared")
	work := filepath.Join(root, "dev", "work")
	registry := []protocol.ProjectRef{
		{ID: "01P1", Slug: "oldest", CheckoutPath: work, Folders: []protocol.FolderPlace{
			{Slug: "kb", Path: kb, Access: protocol.FolderAccessRead},
			{Slug: "shared", Path: shared, Access: protocol.FolderAccessRead},
		}},
		{ID: "01P2", Slug: "writer", Folders: []protocol.FolderPlace{
			{Slug: "kb", Path: kb, Access: protocol.FolderAccessWrite},
			{Slug: "notes", Path: notes, Access: protocol.FolderAccessRead},
			{Slug: "inside", Path: filepath.Join(work, "notes"), Access: protocol.FolderAccessRead},
		}},
		{ID: "01P3", Slug: "reader", Folders: []protocol.FolderPlace{
			{Slug: "shared", Path: shared, Access: protocol.FolderAccessRead},
		}},
	}
	r := NewProjectResolver(func() []protocol.ProjectRef { return registry }, filepath.Join(root, "home"), nil)
	for name, tc := range map[string]struct{ cwd, want string }{
		"inside a folder":                    {filepath.Join(notes, "2026"), "01P2"},
		"a shared folder goes to its writer": {kb, "01P2"},
		"a shared folder nobody writes":      {shared, "01P1"},
		"a folder nested in a checkout":      {filepath.Join(work, "notes", "a"), "01P2"},
		"the checkout around it":             {filepath.Join(work, "src"), "01P1"},
		"a sibling of a folder":              {filepath.Join(root, "notes-old"), ""},
	} {
		if got := r.ID(tc.cwd); got != tc.want {
			t.Errorf("%s: %s resolves to %q, want %q", name, tc.cwd, got, tc.want)
		}
	}
}

func TestConfiguredAndPersistedWorktreeUsage(t *testing.T) {
	registry := []protocol.ProjectRef{{ID: "project", Slug: "demo", WorktreePaths: []string{"/srv/old/demo/repo/lane"}}}
	resolver := NewProjectResolver(func() []protocol.ProjectRef { return registry }, "/home/user", nil)
	resolver.WorktreeRoot = func() string { return "/srv/new" }
	if got := resolver.Resolve("/srv/new/demo/repo/new-lane"); got.ID != "project" {
		t.Fatalf("configured root: %+v", got)
	}
	if got := resolver.Resolve("/srv/old/demo/repo/lane"); got.ID != "project" {
		t.Fatalf("old lane: %+v", got)
	}
	if got := resolver.Resolve("/srv/old/demo/repo/sibling"); got.ID != "" {
		t.Fatalf("old sibling: %+v", got)
	}
}

// With no worktree root, as the console sends while the machine's root is refused, rule 3 places nothing below the
// default root; a persisted lane still resolves by rule 2.
func TestNoWorktreeRootPlacesNothingBelowTheDefaultRoot(t *testing.T) {
	registry := []protocol.ProjectRef{{ID: "project", Slug: "demo", WorktreePaths: []string{"/home/user/development/.worktrees/demo/repo/lane"}}}
	resolver := NewProjectResolver(func() []protocol.ProjectRef { return registry }, "/home/user", nil)
	resolver.WorktreeRoot = func() string { return "" }
	if got := resolver.Resolve("/home/user/development/.worktrees/demo/repo/sibling"); got.Label == "demo" {
		t.Fatalf("an unrecorded worktree below the default root = %+v", got)
	}
	if got := resolver.Resolve("/home/user/development/.worktrees/demo/repo/lane/pkg"); got.ID != "project" {
		t.Fatalf("persisted lane = %+v", got)
	}
}
