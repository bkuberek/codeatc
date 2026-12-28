package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestWorktreeRootSettings(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	home := "/home/user"
	m.HomeDir = &home
	s := store.DefaultSettings(false)
	if got := store.EffectiveWorktreeRoot(m, s); got != home+"/development/.worktrees" {
		t.Fatal(got)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingDefaultWorktreeRoot: "~/trees"}, owner, nil); err != nil {
		t.Fatal(err)
	}
	s, err := f.GetSettings(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.EffectiveWorktreeRoot(m, s); got != home+"/trees" {
		t.Fatal(got)
	}
	root := "/srv/worktrees"
	updated, err := f.SetWorktreeRoot(f.ctx, m.ID, &root, owner)
	if err != nil {
		t.Fatal(err)
	}
	if updated.DesiredRev <= m.DesiredRev {
		t.Fatal("desired revision did not advance")
	}
	if got := store.EffectiveWorktreeRoot(updated, s); got != root {
		t.Fatal(got)
	}
	updated, err = f.SetWorktreeRoot(f.ctx, m.ID, nil, owner)
	if err != nil || updated.WorktreeRoot != nil {
		t.Fatalf("reset: %+v %v", updated, err)
	}
	for _, bad := range []string{"/", "~/../trees", "/srv//trees"} {
		if _, err := f.SetWorktreeRoot(f.ctx, m.ID, &bad, owner); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
