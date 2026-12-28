package files

import "testing"

// A path below the worktree root resolves to the worktree its next element names: below a repository's directory of
// worktrees as that repository's, below the project's as the home repository's unless the element is a repository.
func TestMatchFindsTheWorktree(t *testing.T) {
	base := "/home/user/development/.worktrees/demo"
	all := []candidate{
		{root: "demo", dir: "/home/user/development/demo"},
		{root: "demo", dir: base + "/demo", worktree: anyWorktree},
		{root: "api", dir: base + "/api", worktree: anyWorktree},
		{root: "demo", dir: base, worktree: anyWorktree},
		{root: "demo", dir: "/srv/wt/lane-9", worktree: "lane-9"},
	}
	cases := []struct {
		path, root, worktree, dir string
	}{
		{"/home/user/development/demo/docs/a.md", "demo", "", "/home/user/development/demo"},
		{base + "/demo/01JLANE/docs/a.md", "demo", "01JLANE", base + "/demo/01JLANE"},
		{base + "/api/lane-2/main.go", "api", "lane-2", base + "/api/lane-2"},
		{base + "/spec-f2/docs/specs/files.md", "demo", "spec-f2", base + "/spec-f2"},
		{"/srv/wt/lane-9/x.md", "demo", "lane-9", "/srv/wt/lane-9"},
	}
	for _, c := range cases {
		var best *candidate
		for _, cand := range all {
			if got, ok := match(cand, c.path, all); ok && (best == nil || len(got.dir) > len(best.dir)) {
				best = &got
			}
		}
		if best == nil || best.root != c.root || best.worktree != c.worktree || best.dir != c.dir {
			t.Errorf("%s = %+v, want %s %s %s", c.path, best, c.root, c.worktree, c.dir)
		}
	}
	if _, ok := match(all[1], base+"/demo", all); ok {
		t.Error("the directory of worktrees itself is no worktree")
	}
}

func TestOldLaneCandidateDoesNotAdmitItsSibling(t *testing.T) {
	old := candidate{root: "demo", dir: "/srv/old/demo/repo/lane", worktree: "lane"}
	current := candidate{root: "demo", dir: "/srv/new/demo/repo", worktree: anyWorktree}
	all := []candidate{old, current}
	if _, ok := match(old, old.dir+"/notes.md", all); !ok {
		t.Fatal("persisted old lane is unreachable")
	}
	for _, p := range []string{"/srv/old/demo/repo", "/srv/old/demo/repo/sibling/notes.md"} {
		for _, c := range all {
			if _, ok := match(c, p, all); ok {
				t.Errorf("accepted %s", p)
			}
		}
	}
}
