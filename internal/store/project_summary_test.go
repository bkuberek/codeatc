package store_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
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
			if c.Requests != 1 || c.Threads != 0 { // the owner request has no Inbox copy: approvals_in_inbox is off by default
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

func TestProjectWaitingCountsGroupRetainedMessagesOnce(t *testing.T) {
	f, projectID := waitingPlanFixture(t)
	plan, err := f.ProjectWaitingPlan(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(strings.Join(plan, "\n"))
	if f.Backend() == "sqlite" {
		if !strings.Contains(strings.Join(plan, "\n"), "MATERIALIZE threads") {
			t.Fatal("waiting threads are not grouped before joining projects")
		}
	} else {
		var nodes []map[string]any
		if err := json.Unmarshal([]byte(plan[0]), &nodes); err != nil {
			t.Fatal(err)
		}
		var inspect func(map[string]any)
		inspect = func(n map[string]any) {
			cond, _ := n["Index Cond"].(string)
			// Indexed lookups for a particular lane/thread are bounded joins,
			// unlike revisiting every session message once per project.
			bounded := strings.Contains(cond, "lane_id") || strings.Contains(cond, "thread_id") || strings.Contains(cond, "from_id")
			if n["Relation Name"] == "messages" && n["Actual Loops"].(float64) > 1 && !bounded {
				t.Fatalf("messages scanned per project: %v", n)
			}
			if children, ok := n["Plans"].([]any); ok {
				for _, child := range children {
					inspect(child.(map[string]any))
				}
			}
		}
		inspect(nodes[0]["Plan"].(map[string]any))
	}
	counts, err := f.ProjectWaitingCounts(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 100 {
		t.Fatalf("projects = %d", len(counts))
	}
	for _, c := range counts {
		if c.ProjectID == projectID && (c.Requests != 1 || c.Threads != 0) { // no Inbox copy of the request by default
			t.Fatalf("counts = %+v", c)
		}
	}
}

// Repeated plan checks use independent databases copied from the same populated
// SQLite template, as storetest does for the migrated schema. This keeps the
// stress gate focused on the query rather than rebuilding 100,000 index entries.
var waitingPlanTemplate struct {
	sync.Mutex
	data      []byte
	projectID string
}

func waitingPlanFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	if f.Backend() != "sqlite" {
		return f, seedWaitingPlan(t, f)
	}
	waitingPlanTemplate.Lock()
	defer waitingPlanTemplate.Unlock()
	url := f.DatabaseURL()
	path, ok := store.SQLitePath(url)
	if !ok {
		t.Fatal("SQLite fixture has no file")
	}
	if waitingPlanTemplate.data == nil {
		waitingPlanTemplate.projectID = seedWaitingPlan(t, f)
		f.Close() // Checkpoint the complete seed before copying its database file.
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		waitingPlanTemplate.data = data
	} else {
		f.Close()
		if err := os.WriteFile(path, waitingPlanTemplate.data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(f.ctx, url, store.WithClock(f.clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	f.Store = st
	t.Cleanup(st.Close)
	return f, waitingPlanTemplate.projectID
}

func seedWaitingPlan(t *testing.T, f *fixture) string {
	t.Helper()
	r := newRequestRig(t, f)
	r.ask(t, f, false)
	for i := range 99 {
		f.project(t, fmt.Sprintf("project-%d", i))
	}
	if err := f.RawExec(f.ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<100000)
 INSERT INTO messages (id,address,thread_id,from_kind,from_id,sender_seq,kind,body,created_at,stale_at,expires_at,state,updated_at)
 SELECT 'retained-' || CAST(i AS TEXT), 'project:lab', 'retained-' || CAST(i AS TEXT), 'session', $1, i+1000,
 'instruction', 'Example', 1, 2, 3, 'replied', 1 FROM n`, r.worker.LaneID); err != nil {
		t.Fatal(err)
	}
	if f.Backend() == "sqlite" {
		// Bound statistics sampling while retaining representative cardinalities.
		if err := f.RawExec(f.ctx, "PRAGMA analysis_limit=1000"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.RawExec(f.ctx, "ANALYZE"); err != nil {
		t.Fatal(err)
	}
	return r.p.ID
}
