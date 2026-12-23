package work

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func ptr[T any](v T) *T { return &v }

func TestSessionsJoinOntoItemsInOrder(t *testing.T) {
	items := []protocol.WorkItem{
		{ID: "bd-42", State: protocol.WorkInProgress, Assignee: "demo-worker-1"},
		{ID: "bd-4", State: protocol.WorkTodo},
		{ID: "T9-coordinators", State: protocol.WorkUnknown},
		{ID: "B4", State: protocol.WorkTodo},
	}
	sessions := []store.Session{
		{LaneID: "issue", Handle: "demo-worker-2", IssueRef: ptr("bd-4"), Branch: ptr("lab/bd-42"), State: "working"},
		{LaneID: "claim", Handle: "demo-worker-1", State: "idle"},
		{LaneID: "branch", Handle: "x", Branch: ptr("lab/bd-42"), State: "working"},
		{LaneID: "slug", Handle: "y", Branch: ptr("t9-coordinators-fix-it"), State: "working"},
		{LaneID: "short", Handle: "z", Branch: ptr("b4"), State: "working"},
		{LaneID: "free", Handle: "w", Branch: ptr("main"), State: "working"},
		{LaneID: "gone", Handle: "v", Branch: ptr("main"), State: store.StateEnded},
	}
	views, free := join(items, sessions, map[string]string{})
	want := map[string][]string{"bd-42": {"claim", "branch"}, "bd-4": {"issue"}, "T9-coordinators": {"slug"}, "B4": {}}
	for _, v := range views {
		var got []string
		for _, s := range v.Sessions {
			got = append(got, s.LaneID)
		}
		if len(got) != len(want[v.ID]) {
			t.Errorf("%s: sessions %v, want %v", v.ID, got, want[v.ID])
			continue
		}
		for i := range got {
			if got[i] != want[v.ID][i] {
				t.Errorf("%s: sessions %v, want %v", v.ID, got, want[v.ID])
			}
		}
	}
	if views[0].Sessions[0].Via != ViaAssignee || views[0].Sessions[1].Via != ViaBranch || views[1].Sessions[0].Via != ViaIssue {
		t.Errorf("via = %+v", views)
	}
	// An ID shorter than 3 characters joins no branch; an ended session on no item is not listed.
	if len(free) != 2 || free[0].LaneID != "short" || free[1].LaneID != "free" {
		t.Errorf("free = %+v", free)
	}
}

func TestAProjectWithNoTrackerShowsWhatItsSessionsReported(t *testing.T) {
	sessions := []store.Session{
		{LaneID: "a", IssueRef: ptr("login"), WorkState: ptr(protocol.WorkInReview), WorkAt: ptr(int64(2))},
		{LaneID: "b", IssueRef: ptr("login"), WorkState: ptr(protocol.WorkBlocked), WorkAt: ptr(int64(1))},
		{LaneID: "c", IssueRef: ptr("api")},
		{LaneID: "d"},
	}
	items := reportedItems(sessions)
	if len(items) != 2 || items[0].ID != "api" || items[0].State != protocol.WorkInProgress || items[1].ID != "login" || items[1].State != protocol.WorkInReview {
		t.Fatalf("items = %+v", items)
	}
	views, free := join(items, sessions, nil)
	if len(views[1].Sessions) != 2 || len(free) != 1 {
		t.Fatalf("views = %+v, free = %+v", views, free)
	}
}

func TestProgressIsLimitedPerLaneAndHour(t *testing.T) {
	l := newRateLimiter(ProgressPerHour, time.Hour)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for i := range ProgressPerHour {
		if !l.allow("a", now.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("call %d refused", i+1)
		}
	}
	if l.allow("a", now.Add(2*time.Minute)) {
		t.Fatal("call 61 within the hour was allowed")
	}
	if !l.allow("b", now.Add(2*time.Minute)) {
		t.Fatal("another lane was refused")
	}
	if !l.allow("a", now.Add(time.Hour+time.Second)) {
		t.Fatal("a call an hour later was refused")
	}
}

func TestASummaryCountsTheSnapshot(t *testing.T) {
	s := summarize(protocol.NewWorkSnapshot(1, []protocol.WorkItem{
		{ID: "a", State: protocol.WorkTodo, Ready: true}, {ID: "b", State: protocol.WorkUnknown}, {ID: "c", State: protocol.WorkTodo},
	}, 4, nil))
	if s.Counts[protocol.WorkTodo] != 2 || s.Ready != 1 || s.Unknown != 1 || s.Dropped != 4 || s.Total != 7 {
		t.Fatalf("summary = %+v", s)
	}
	if canonical([]byte(`{"total": 7, "counts": {"todo": 2}}`)) != canonical([]byte(`{"counts":{"todo":2},"total":7}`)) {
		t.Fatal("two spellings of one summary differ")
	}
}
