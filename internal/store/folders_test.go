package store_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func (f *fixture) rev(t *testing.T, machineID string) int64 {
	t.Helper()
	m, err := f.GetMachine(f.ctx, machineID)
	if err != nil {
		t.Fatal(err)
	}
	return m.DesiredRev
}

func TestAFolderIsWrittenOnlyOnAChange(t *testing.T) {
	f := newFixture(t)
	alpha, beta := f.machine(t, "alpha"), f.machine(t, "beta")
	p := f.project(t, "demo")

	before := f.rev(t, alpha.ID)
	betaBefore := f.rev(t, beta.ID)
	folder, err := f.CreateFolder(f.ctx, p.ID, store.NewFolder{
		Slug: "notes", Name: " Notes ", Purpose: "notes", Description: "The owner's notes.",
		Paths: map[string]string{alpha.ID: "/home/user/notes"},
	}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if folder.Name != "Notes" || folder.Access != "read" || folder.Attach != "on_request" || folder.ManagerRoleID != nil || folder.Writable() {
		t.Fatalf("folder = %+v", folder)
	}
	if f.countEvents(t, "folder.created") != 1 {
		t.Fatal("no folder.created")
	}
	// Only the machine where the folder has a path moves: its registry lists the folder.
	if f.rev(t, alpha.ID) == before || f.rev(t, beta.ID) != betaBefore {
		t.Fatalf("revisions: alpha %d -> %d, beta %d -> %d", before, f.rev(t, alpha.ID), betaBefore, f.rev(t, beta.ID))
	}

	// The same values are no change: no event, no revision.
	events, rev := f.countEvents(t, "folder.updated"), f.rev(t, alpha.ID)
	same, read := "Notes", "read"
	if _, err := f.UpdateFolder(f.ctx, folder.ID, store.FolderUpdate{Name: &same, Access: &read}, owner); err != nil {
		t.Fatal(err)
	}
	if err := f.SetFolderPath(f.ctx, folder.ID, alpha.ID, "/home/user/notes", owner); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteFolderPath(f.ctx, folder.ID, beta.ID, owner); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, "folder.updated") != events || f.rev(t, alpha.ID) != rev {
		t.Fatal("an unchanged folder was written")
	}

	// A description changes no registry: an event, no revision.
	desc := "Notes and knowledge."
	updated, err := f.UpdateFolder(f.ctx, folder.ID, store.FolderUpdate{Description: &desc}, owner)
	if err != nil || updated.Description != desc {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	if f.countEvents(t, "folder.updated") != events+1 || f.rev(t, alpha.ID) != rev {
		t.Fatal("a description moved the registry, or wrote no event")
	}
	// Access does: the registry carries it.
	write := "write"
	if updated, err = f.UpdateFolder(f.ctx, folder.ID, store.FolderUpdate{Access: &write}, owner); err != nil || !updated.Writable() {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	if f.rev(t, alpha.ID) == rev {
		t.Fatal("access moved no revision")
	}
	// A new path moves that machine only.
	rev, betaBefore = f.rev(t, alpha.ID), f.rev(t, beta.ID)
	if err := f.SetFolderPath(f.ctx, folder.ID, beta.ID, "/srv/notes", owner); err != nil {
		t.Fatal(err)
	}
	if f.rev(t, beta.ID) == betaBefore || f.rev(t, alpha.ID) != rev {
		t.Fatal("a path moved the wrong machine")
	}
	places, err := f.FolderPlaces(f.ctx, beta.ID)
	if err != nil || len(places) != 1 || places[0].Path != "/srv/notes" || places[0].Slug != "notes" {
		t.Fatalf("places = %+v, %v", places, err)
	}
	if err := f.DeleteFolder(f.ctx, folder.ID, owner); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, "folder.deleted") != 1 {
		t.Fatal("no folder.deleted")
	}
	if places, _ := f.FolderPlaces(f.ctx, beta.ID); len(places) != 0 {
		t.Fatalf("a deleted folder's paths stayed: %+v", places)
	}
}

func TestSlugsAreUniqueAcrossRepositoriesAndFolders(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo") // its repository is demo
	if _, err := f.CreateFolder(f.ctx, p.ID, store.NewFolder{Slug: "demo", Name: "Demo"}, owner); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatalf("a folder with a repository's slug: %v", err)
	}
	if _, err := f.CreateFolder(f.ctx, p.ID, store.NewFolder{Slug: "notes", Name: "Notes"}, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateRepository(f.ctx, p.ID, store.NewRepository{Slug: "notes", RepoURL: "git@github.com:example/notes.git"}, owner); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatalf("a repository with a folder's slug: %v", err)
	}
	if _, err := f.CreateFolder(f.ctx, p.ID, store.NewFolder{Slug: "notes", Name: "Again"}, owner); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatalf("a second folder notes: %v", err)
	}
	// Another project may use the slug.
	other := f.project(t, "other")
	if _, err := f.CreateFolder(f.ctx, other.ID, store.NewFolder{Slug: "notes", Name: "Notes"}, owner); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []store.NewFolder{
		{Slug: "Bad Slug", Name: "x"}, {Slug: "x1", Name: ""}, {Slug: "x2", Name: "x", Access: "admin"},
		{Slug: "x3", Name: "x", Attach: "sometimes"}, {Slug: "x4", Name: "two\nlines"},
	} {
		if _, err := f.CreateFolder(f.ctx, p.ID, bad, owner); !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestOneProjectWritesAPath(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	a, b := f.project(t, "alpha-project"), f.project(t, "beta-project")
	const shared = "/home/user/knowledge"
	if _, err := f.CreateFolder(f.ctx, a.ID, store.NewFolder{Slug: "kb", Name: "KB", Access: "write", Paths: map[string]string{m.ID: shared}}, owner); err != nil {
		t.Fatal(err)
	}
	// Another project may read it,
	kb, err := f.CreateFolder(f.ctx, b.ID, store.NewFolder{Slug: "kb", Name: "KB", Paths: map[string]string{m.ID: shared}}, owner)
	if err != nil {
		t.Fatal(err)
	}
	// but not write it, whether it asks for write access or for the path as a writer.
	write := "write"
	if _, err := f.UpdateFolder(f.ctx, kb.ID, store.FolderUpdate{Access: &write}, owner); !protocol.IsCode(err, protocol.CodeFolderWriteTaken) {
		t.Fatalf("a second writer by access: %v", err)
	}
	if _, err := f.CreateFolder(f.ctx, b.ID, store.NewFolder{Slug: "kb2", Name: "KB", Access: "write", Paths: map[string]string{m.ID: shared}}, owner); !protocol.IsCode(err, protocol.CodeFolderWriteTaken) {
		t.Fatalf("a second writer at creation: %v", err)
	}
	other, err := f.CreateFolder(f.ctx, b.ID, store.NewFolder{Slug: "kb3", Name: "KB", Access: "write"}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetFolderPath(f.ctx, other.ID, m.ID, shared, owner); !protocol.IsCode(err, protocol.CodeFolderWriteTaken) {
		t.Fatalf("a second writer by path: %v", err)
	}
	// A refused change leaves nothing behind.
	if got, _ := f.GetFolder(f.ctx, kb.ID); got.Access != "read" {
		t.Fatalf("access = %s", got.Access)
	}
}

// One project writes a directory: a write path inside another project's write folder, or one that holds it, is
// refused on the same machine, compared on clean paths; a sibling that only shares a prefix, a reader, and another
// machine are not.
func TestOneProjectWritesANestedPath(t *testing.T) {
	f := newFixture(t)
	m, other := f.machine(t, "alpha"), f.machine(t, "beta")
	a, b := f.project(t, "alpha-project"), f.project(t, "beta-project")
	if _, err := f.CreateFolder(f.ctx, a.ID, store.NewFolder{Slug: "kb", Name: "KB", Access: "write", Paths: map[string]string{m.ID: "/srv/kb"}}, owner); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/srv/kb/notes", "/srv/kb/a/b", "/srv", "/srv/kb"} {
		_, err := f.CreateFolder(f.ctx, b.ID, store.NewFolder{Slug: "w" + string(rune('a'+len(path)%26)), Name: "W", Access: "write", Paths: map[string]string{m.ID: path}}, owner)
		if !protocol.IsCode(err, protocol.CodeFolderWriteTaken) || !strings.Contains(err.Error(), "alpha-project") {
			t.Errorf("a writer at %s: %v", path, err)
		}
	}
	// Inside, by path: a read folder that turns writer, and a writer that sets a path.
	inside, err := f.CreateFolder(f.ctx, b.ID, store.NewFolder{Slug: "inside", Name: "Inside", Paths: map[string]string{m.ID: "/srv/kb/inside"}}, owner)
	if err != nil {
		t.Fatal(err)
	}
	write := "write"
	if _, err := f.UpdateFolder(f.ctx, inside.ID, store.FolderUpdate{Access: &write}, owner); !protocol.IsCode(err, protocol.CodeFolderWriteTaken) {
		t.Errorf("a reader inside turning writer: %v", err)
	}
	outer, err := f.CreateFolder(f.ctx, b.ID, store.NewFolder{Slug: "outer", Name: "Outer", Access: "write"}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetFolderPath(f.ctx, outer.ID, m.ID, "/srv", owner); !protocol.IsCode(err, protocol.CodeFolderWriteTaken) {
		t.Errorf("a writer holding the folder: %v", err)
	}
	// Not refused: a sibling that shares a prefix, the same path on another machine, and the writer's own project.
	if err := f.SetFolderPath(f.ctx, outer.ID, m.ID, "/srv/kb2", owner); err != nil {
		t.Errorf("a sibling /srv/kb2: %v", err)
	}
	if err := f.SetFolderPath(f.ctx, outer.ID, other.ID, "/srv/kb/notes", owner); err != nil {
		t.Errorf("another machine: %v", err)
	}
	if _, err := f.CreateFolder(f.ctx, a.ID, store.NewFolder{Slug: "kb-notes", Name: "Notes", Access: "write", Paths: map[string]string{m.ID: "/srv/kb/notes"}}, owner); err != nil {
		t.Errorf("the writer's own project nesting: %v", err)
	}
}
