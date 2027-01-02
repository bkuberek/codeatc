package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestProjectSummaryBucketsKeepRequestsAndSessionsScoped(t *testing.T) {
	f := newFixture(t)
	r := newRequestRig(t, f)
	r.ask(t, f, false)
	r.ask(t, f, true)
	other := f.project(t, "beta")
	f.startedAs(t, r.m.ID, other.ID, store.RoleWorker, "", 102)
	counts, err := f.ProjectWaitingCounts(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range counts {
		if c.ProjectID == r.p.ID {
			found = true
			if c.Requests != 1 || c.Threads != 1 {
				t.Fatalf("owner counts = %+v", c)
			}
		}
		if c.ProjectID == other.ID && (c.Requests != 0 || c.Threads != 0) {
			t.Fatalf("another project's counts = %+v", c)
		}
	}
	if !found {
		t.Fatal("project missing")
	}
	if _, _, err := f.EndSession(f.ctx, r.worker.LaneID, store.EndParams{Reason: "exited"}); err != nil {
		t.Fatal(err)
	}
	sessions, err := f.ProjectSessionCounts(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, c := range sessions {
		if c.ProjectID == r.p.ID {
			total += c.Count
			if c.Role != store.RoleCoordinator {
				t.Fatalf("ended worker counted: %+v", c)
			}
		}
	}
	if total != 1 {
		t.Fatalf("live count = %d", total)
	}
}

func TestWorkSummaryRefreshSettingDefaultsAndReset(t *testing.T) {
	f := newFixture(t)
	for _, value := range []any{false, true, nil} {
		if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingWorkSummariesAutoRefresh: value}, owner, nil); err != nil {
			t.Fatal(err)
		}
		settings, err := f.GetSettings(f.ctx)
		want := value != false
		if err != nil || settings.WorkSummariesAutoRefresh != want {
			t.Fatalf("setting = %v, %v", settings.WorkSummariesAutoRefresh, err)
		}
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingWorkSummariesAutoRefresh: "false"}, owner, nil); err == nil {
		t.Fatal("accepted a string")
	}
}
