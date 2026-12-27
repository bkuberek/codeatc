package daemon_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The report carries what is at each repository's path of the registry, checked when a desired state changes the
// registry (worker-protocol.md, "Heartbeat", checkouts).
func TestTheReportCarriesTheRegistrysCheckouts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	r := newRig(t)
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.MkdirAll(filepath.Join(plain, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain, "inside", "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	project, present, missing := protocol.NewULID(), protocol.NewULID(), protocol.NewULID()
	r.console.SetDesired(protocol.DesiredState{Projects: []protocol.ProjectRef{{
		ID: project, Slug: "acme", RepoURL: "git@github.com:example/acme.git", CheckoutPath: plain, DefaultBranch: "main", Repository: "acme",
		Repositories: []protocol.RepositoryRef{
			{ID: present, Slug: "acme", RepoURL: "git@github.com:example/acme.git", CheckoutPath: plain, DefaultBranch: "main"},
			{ID: missing, Slug: "docs", RepoURL: "git@github.com:example/docs.git", CheckoutPath: filepath.Join(dir, "docs"), DefaultBranch: "main"},
		},
	}}})
	r.start()
	var got []protocol.CheckoutStatus
	eventually(t, "a report with the checkouts", func() bool {
		for _, beat := range r.console.Heartbeats() {
			if beat.Report != nil && len(beat.Report.Checkouts) == 2 {
				got = beat.Report.Checkouts
				return true
			}
		}
		return false
	})
	want := []protocol.CheckoutStatus{
		{ProjectID: project, RepositoryID: present, Path: plain, State: protocol.CheckoutNotRepository},
		{ProjectID: project, RepositoryID: missing, Path: filepath.Join(dir, "docs"), State: protocol.CheckoutMissing},
	}
	for i := range want {
		if got[i].ProjectID != want[i].ProjectID || got[i].RepositoryID != want[i].RepositoryID || got[i].Path != want[i].Path ||
			got[i].State != want[i].State || got[i].CheckedAgeMs < 0 {
			t.Errorf("checkout %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
