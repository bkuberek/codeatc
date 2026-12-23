package protocol_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestFolderPathRules(t *testing.T) {
	const home = "/home/user"
	cases := []struct {
		path string
		fold bool
		code string // "" when allowed
	}{
		{"/home/user/notes", false, ""},
		{"/home/user/development/workspace/notes", false, ""},
		{"/srv/knowledge", false, ""},
		{"notes", false, protocol.CodeInvalid},
		{"/home/user/notes/", false, protocol.CodeInvalid},
		{"/home/user/../etc", false, protocol.CodeInvalid},
		{"/home/user/no\ttab", false, protocol.CodeInvalid},
		{"/" + strings.Repeat("x", 1024), false, protocol.CodeInvalid},
		{"/", false, protocol.CodeForbidden},
		{"/home/user", false, protocol.CodeForbidden},
		{"/home/user/.ssh", false, protocol.CodeForbidden},
		{"/home/user/.config/notes", false, protocol.CodeForbidden},
		{"/home/user/.claude", false, protocol.CodeForbidden},
		{"/home/user/.local/state/atcd/x", false, protocol.CodeForbidden},
		{"/home/user/development/.worktrees", false, protocol.CodeForbidden},
		{"/home/user/development/.worktrees/codeatc/codeatc/01JF", false, protocol.CodeForbidden},
		{"/home/user/development/.worktreesx", false, ""},
		{"/home/user/Development/.Worktrees/x", true, protocol.CodeForbidden},
		{"/home/user/.SSH", true, protocol.CodeForbidden},
		{"/home/user/.SSH", false, ""},
	}
	for _, c := range cases {
		err := protocol.CheckFolderPath(c.path, home, c.fold)
		switch {
		case c.code == "" && err != nil:
			t.Errorf("%s (fold %v) refused: %v", c.path, c.fold, err)
		case c.code != "" && !protocol.IsCode(err, c.code):
			t.Errorf("%s (fold %v) = %v, want %s", c.path, c.fold, err, c.code)
		}
	}
	// Without a home only the shape and the root are checked; atcd checks the rest.
	if err := protocol.CheckFolderPath("/home/user/.ssh", "", false); err != nil {
		t.Errorf("no home: %v", err)
	}
	if err := protocol.CheckFolderPath("/", "", false); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Errorf("no home, root: %v", err)
	}
}

func TestLaunchItemFolders(t *testing.T) {
	var d protocol.DesiredState
	if err := json.Unmarshal(fixture(t, "desired.json"), &d); err != nil {
		t.Fatal(err)
	}
	base := d.Launches[0]
	base.CodexConfig = nil
	notes := protocol.FolderRef{Slug: "notes", Path: "/home/user/notes"}
	journal := protocol.FolderRef{Slug: "journal", Path: "/home/user/journal", Write: true}

	inFolder := base
	inFolder.Mode, inFolder.Worktree, inFolder.Directory, inFolder.Folder = protocol.ModeDirectory, nil, notes.Path, &notes
	inFolder.Folders = []protocol.FolderRef{journal}
	if err := inFolder.Validate(); err != nil {
		t.Fatalf("a launch in a folder: %v", err)
	}
	if !inFolder.HasFolders() || base.HasFolders() {
		t.Error("HasFolders")
	}

	elsewhere := inFolder
	elsewhere.Directory = "/srv/other"
	if elsewhere.Validate() == nil {
		t.Error("a folder launch outside the folder's path passed")
	}
	twice := inFolder
	twice.Folders = []protocol.FolderRef{notes}
	if twice.Validate() == nil {
		t.Error("the working folder named again passed")
	}
	nine := base
	for i := range 9 {
		nine.Folders = append(nine.Folders, protocol.FolderRef{Slug: "f" + string(rune('a'+i)), Path: "/srv/f" + string(rune('a'+i))})
	}
	if nine.Validate() == nil {
		t.Error("nine folders passed")
	}
	bad := base
	bad.Folders = []protocol.FolderRef{{Slug: "Notes", Path: "/srv/x"}}
	if bad.Validate() == nil {
		t.Error("a bad slug passed")
	}
}

func TestRegistryProjectWithFoldersOnly(t *testing.T) {
	p := protocol.ProjectRef{
		ID: protocol.NewULID(), Slug: "notes-only",
		Folders: []protocol.FolderPlace{{ID: protocol.NewULID(), Slug: "notes", Path: "/home/user/notes", Access: protocol.FolderAccessRead}},
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("a project with only folders: %v", err)
	}
	if paths := p.CheckoutPaths(); len(paths) != 0 {
		t.Errorf("checkout paths %v", paths)
	}
	p.Folders[0].Access = "admin"
	if p.Validate() == nil {
		t.Error("a bad access passed")
	}
	p.Folders = nil
	if p.Validate() == nil {
		t.Error("a project with neither a checkout nor a folder passed")
	}
}

func TestFolderRelayAndCheckFrame(t *testing.T) {
	item := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayFolder, ProjectID: protocol.NewULID(),
		Folder: &protocol.FolderProbe{Path: "/home/user/notes"}, ReadOnly: true, ExpiresAt: 1}
	if err := item.Validate(); err != nil {
		t.Fatal(err)
	}
	item.LaneID = protocol.NewULID()
	if item.Validate() == nil {
		t.Error("a folder relay with a lane passed")
	}
	work := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayWork, ProjectID: protocol.NewULID(),
		Folder: &protocol.FolderProbe{Path: "/x"}, ExpiresAt: 1}
	if work.Validate() == nil {
		t.Error("a work relay with a folder passed")
	}

	check := protocol.NewFolderCheck("/home/user/notes")
	check.Exists, check.Dir, check.RealPath = true, true, "/home/user/notes"
	check.Git = &protocol.FolderGit{Branch: "main", Remote: "git@github.com:me/notes.git"}
	data, err := protocol.EncodeFrame(check)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := protocol.DecodeDaemonFrame(data)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := frame.(protocol.FolderCheck); !ok || got.Git == nil || got.Git.Branch != "main" {
		t.Errorf("decoded %#v", frame)
	}
}

func TestStripURLCredentials(t *testing.T) {
	cases := map[string]string{
		"git@github.com:me/notes.git":                    "git@github.com:me/notes.git",
		"https://github.com/me/notes.git":                "https://github.com/me/notes.git",
		"https://x-access-token:ghp_abc@github.com/me/n": "https://github.com/me/n",
		"https://ghp_abc@github.com/me/n":                "https://github.com/me/n",
		"ssh://git@host:22/me/notes":                     "ssh://host:22/me/notes",
		"https://user:p%zz@github.com/me/n":              "https://github.com/me/n",
	}
	for in, want := range cases {
		if got := protocol.StripURLCredentials(in); got != want {
			t.Errorf("StripURLCredentials(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrackerRoot(t *testing.T) {
	if _, err := protocol.ParseTrackerConfig(protocol.TrackerFiles, json.RawMessage(`{"root":"notes"}`)); err != nil {
		t.Errorf("a files root: %v", err)
	}
	for kind, raw := range map[string]string{
		protocol.TrackerFiles: `{"root":"Not A Slug"}`,
		protocol.TrackerBeads: `{"root":"notes"}`,
		protocol.TrackerNone:  `{"root":"notes"}`,
	} {
		if _, err := protocol.ParseTrackerConfig(kind, json.RawMessage(raw)); err == nil {
			t.Errorf("%s %s passed", kind, raw)
		}
	}
}
