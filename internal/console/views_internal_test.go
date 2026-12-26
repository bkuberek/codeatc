package console

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestDeepestCheckoutHoldsTheDirectory(t *testing.T) {
	checkouts := []checkoutPath{
		{"workspace", "/home/user/development/me/workspace"},
		{"app", "/home/user/development/me/workspace/development/app"},
		{"foo", "/a/foo/"},
	}
	tests := []struct {
		name, dir, want string
	}{
		{"the deepest of nested checkouts", "/home/user/development/me/workspace/development/app/src", "app"},
		{"the checkout itself", "/home/user/development/me/workspace/development/app", "app"},
		{"the outer checkout outside the inner one", "/home/user/development/me/workspace/docs", "workspace"},
		{"a sibling that shares a prefix with the inner one", "/home/user/development/me/workspace/development/app-old", "workspace"},
		{"no checkout", "/srv/elsewhere", ""},
		{"a prefix of a path is not inside it", "/a/foobar", ""},
		{"below a checkout given with a trailing slash", "/a/foo/bar", "foo"},
		{"a directory given with a trailing slash", "/a/foo/", "foo"},
		{"a directory above every checkout", "/home/user", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deepestCheckout(tt.dir, checkouts); got != tt.want {
				t.Errorf("deepestCheckout(%q) = %q, want %q", tt.dir, got, tt.want)
			}
		})
	}
	if got := deepestCheckout("/srv/x", []checkoutPath{{"root", "/"}}); got != "root" {
		t.Errorf("a checkout at / holds everything: got %q", got)
	}
	if got := deepestCheckout("/srv/x", nil); got != "" {
		t.Errorf("no checkouts: got %q", got)
	}
}

func TestCheckoutsOnAMachine(t *testing.T) {
	str := func(s string) *string { return &s }
	places := []store.RepositoryPlace{
		{ProjectID: "p", Slug: "app", RepoURL: "git@github.com:me/app.git", MachineID: str("m1"), Path: str("/srv/app"), ProjectPath: "~/development/me/app"},
		{ProjectID: "p", Slug: "app", RepoURL: "git@github.com:me/app.git", MachineID: str("m2"), Path: str("/opt/app"), ProjectPath: "~/development/me/app"},
		{ProjectID: "p", Slug: "odd", RepoURL: "not a url"},
		{ProjectID: "p", Slug: "workspace", RepoURL: "https://github.com/me/workspace", Home: true, ProjectPath: "~/development/me/workspace"},
		{ProjectID: "q", Slug: "other", RepoURL: "git@github.com:me/other.git", MachineID: str("m1"), Path: str("/srv/other"), ProjectPath: "~/development/me/other"},
	}
	home, got := checkoutsOn(places, "p", "m1", "/home/user")
	want := []checkoutPath{{"app", "/srv/app"}, {"workspace", "/home/user/development/me/workspace"}}
	if home != "workspace" || len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("checkoutsOn(m1) = %q, %v; want workspace, %v", home, got, want)
	}
	// An absolute project path is the same on every machine, with or without a home.
	abs := append([]store.RepositoryPlace(nil), places...)
	abs[3].ProjectPath = "/srv/workspace"
	if _, got := checkoutsOn(abs, "p", "gamma", ""); len(got) != 1 || got[0] != (checkoutPath{"workspace", "/srv/workspace"}) {
		t.Errorf("checkoutsOn(gamma) with an absolute project path = %v", got)
	}
	// With no known home directory, only the explicit paths count.
	if _, got := checkoutsOn(places, "p", "gamma", ""); len(got) != 0 {
		t.Errorf("checkoutsOn(gamma) with no home = %v, want none", got)
	}
	if _, got := checkoutsOn(places, "p", "m2", ""); len(got) != 1 || got[0] != (checkoutPath{"app", "/opt/app"}) {
		t.Errorf("checkoutsOn(m2) = %v, want app at /opt/app", got)
	}
}
