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
	}, 4, nil), streamSet{})
	if s.Counts[protocol.WorkTodo] != 2 || s.Ready != 1 || s.Unknown != 1 || s.Dropped != 4 || s.Total != 7 {
		t.Fatalf("summary = %+v", s)
	}
	if canonical([]byte(`{"total": 7, "counts": {"todo": 2}}`)) != canonical([]byte(`{"counts":{"todo":2},"total":7}`)) {
		t.Fatal("two spellings of one summary differ")
	}
}

// Open requests attach to the item they name and to every item that waits on the owner item they name, ignoring case
// and spacing; a closed request, and one that names no item of the view, attach nowhere.
func TestRequestsAttachToTheirItemAndWhatWaitsOnIt(t *testing.T) {
	items := []protocol.WorkItem{
		{ID: "Print-budget", Kind: protocol.WorkKindOwner, State: protocol.WorkBlocked},
		{ID: "Mailing-list-consent", Kind: protocol.WorkKindOwner, State: protocol.WorkBlocked},
		{ID: "K1", State: protocol.WorkBlocked, BlockedBy: []string{"Print-budget"}, WaitsOnOwner: []string{"Print-budget"}},
		{ID: "K3", State: protocol.WorkBlocked, BlockedBy: []string{"Mailing-list-consent", "Print-budget"}, WaitsOnOwner: []string{"Mailing-list-consent", "Print-budget"}},
		{ID: "K9", State: protocol.WorkTodo},
	}
	open := func(id, item string, at int64) store.Request {
		return store.Request{ID: id, Item: ptr(item), Kind: protocol.RequestDecision, Question: "q " + id, Options: []string{"Yes", "No"},
			State: store.RequestAtOwner, CreatedAt: at, ExpiresAt: at + 1000}
	}
	closed := open("r-closed", "K9", 4)
	closed.State = store.RequestAnswered
	requests := []store.Request{
		open("r-budget", "print budget", 1), // spaced and in lowercase: the owner item Print-budget
		open("r-k3", "K3", 2),
		open("r-consent", "Mailing-list-consent", 3),
		closed,
		open("r-other", "Z1", 5),
		{ID: "r-none", State: store.RequestAtOwner},
	}
	views, _ := join(items, nil, map[string]string{})
	attachRequests(views, requests)
	want := map[string][]string{
		"Print-budget": {"r-budget"}, "Mailing-list-consent": {"r-consent"}, "K1": {"r-budget"},
		"K3": {"r-k3", "r-consent", "r-budget"}, "K9": nil,
	}
	for _, v := range views {
		var got []string
		for _, r := range v.Requests {
			got = append(got, r.ID)
		}
		if len(got) != len(want[v.ID]) {
			t.Errorf("%s: requests %v, want %v", v.ID, got, want[v.ID])
			continue
		}
		for i := range got {
			if got[i] != want[v.ID][i] {
				t.Errorf("%s: requests %v, want %v", v.ID, got, want[v.ID])
			}
		}
	}
	if r := views[0].Requests[0]; r.Question != "q r-budget" || len(r.Options) != 2 || r.ExpiresAt != 1001 || r.Kind != protocol.RequestDecision {
		t.Errorf("the attached request = %+v", r)
	}
}

func TestGitHubBranchesJoinOnlyUnambiguousIssueNumbers(t *testing.T) {
	items := []protocol.WorkItem{{ID: "#1", State: protocol.WorkTodo}, {ID: "example/other#2", State: protocol.WorkTodo}, {ID: "#3", State: protocol.WorkTodo}, {ID: "example/other#3", State: protocol.WorkTodo}}
	sessions := []store.Session{
		{LaneID: "local", Branch: ptr("lab/issue-1"), State: "working"},
		{LaneID: "qualified", Branch: ptr("lab/issue-2-fix"), State: "working"},
		{LaneID: "ambiguous", Branch: ptr("lab/issue-3"), State: "working"},
		{LaneID: "explicit", IssueRef: ptr("example/other#3"), Branch: ptr("lab/issue-3"), State: "working"},
	}
	views, free := join(items, sessions, nil)
	if len(views[0].Sessions) != 1 || len(views[1].Sessions) != 1 || len(views[2].Sessions) != 0 || len(views[3].Sessions) != 1 || len(free) != 1 || free[0].LaneID != "ambiguous" {
		t.Fatalf("GitHub join: %+v free %+v", views, free)
	}
}

// work.md, "Sessions on an item": within the assignee rule a session is on the item with the longest ID.
func TestJoinAssigneeRulePicksTheLongestID(t *testing.T) {
	items := []protocol.WorkItem{
		{ID: "B4", State: protocol.WorkTodo, Assignee: "demo-worker-1"},
		{ID: "B4-parser", State: protocol.WorkInProgress, Assignee: "demo-worker-1"},
	}
	sessions := []store.Session{{LaneID: "lane", Handle: "demo-worker-1", State: "working"}}
	views, _ := join(items, sessions, map[string]string{})
	if len(views[0].Sessions) != 0 || len(views[1].Sessions) != 1 {
		t.Errorf("sessions on B4: %d, on B4-parser: %d; want 0 and 1", len(views[0].Sessions), len(views[1].Sessions))
	}
}

// A tie in length goes to the smaller ID, whatever order the items come in.
func TestJoinAssigneeRuleTieGoesToTheSmallerID(t *testing.T) {
	items := []protocol.WorkItem{
		{ID: "B5", State: protocol.WorkTodo, Assignee: "demo-worker-1"},
		{ID: "B4", State: protocol.WorkTodo, Assignee: "demo-worker-1"},
	}
	sessions := []store.Session{{LaneID: "lane", Handle: "demo-worker-1", State: "working"}}
	views, _ := join(items, sessions, map[string]string{})
	if len(views[0].Sessions) != 0 || len(views[1].Sessions) != 1 {
		t.Errorf("sessions on B5: %d, on B4: %d; want 0 and 1", len(views[0].Sessions), len(views[1].Sessions))
	}
}
