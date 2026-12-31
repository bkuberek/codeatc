package metrics

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestWakeClassFollowsTheQuietCoordinatorsTable(t *testing.T) {
	for _, tc := range []struct {
		from, kind, notice string
		request            bool
		want               string
	}{
		{store.FromOwner, store.MsgInstruction, "", false, ClassWake},
		{store.FromOwner, store.MsgNotice, "", false, ClassWake},
		{store.FromSession, store.MsgInstruction, "", false, ClassWake},
		{store.FromSession, store.MsgAnswer, "", false, ClassWake},
		{store.FromSession, store.MsgNotice, "", false, ClassDigest},
		{store.FromSystem, store.MsgNotice, store.NoticeAcknowledgement, false, ClassWake},
		{store.FromSystem, store.MsgNotice, "", true, ClassWake},
		{store.FromSystem, store.MsgNotice, "", false, ClassConsole},
		// Unsent terminal input asks for no reply.
		{store.FromSystem, store.MsgNotice, store.NoticeInputWaiting, false, ClassConsole},
		{store.FromSystem, store.MsgNotice, store.NoticeInputWaiting, true, ClassWake},
	} {
		if got := WakeClass(tc.from, tc.kind, tc.notice, tc.request); got != tc.want {
			t.Errorf("WakeClass(%s, %s, %q, %v) = %s, want %s", tc.from, tc.kind, tc.notice, tc.request, got, tc.want)
		}
	}
}

func TestBuildTasksCountsTiersRetriesAndDropsStrayReviews(t *testing.T) {
	issue := func(s string) *string { return &s }
	ended := int64(500)
	rows := []store.LedgerSession{
		{LaneID: "A", Project: "example", IssueRef: issue("bd-1"), Tier: "light", State: store.StateEnded, CreatedAt: 100, EndedAt: &ended},
		{LaneID: "B", Project: "example", IssueRef: issue("bd-1"), Tier: "standard", State: store.StateEnded, CreatedAt: 200, EndedAt: &ended},
		{LaneID: "C", Project: "example", IssueRef: issue("bd-1"), Tier: "standard", State: store.StateEnded, CreatedAt: 300, EndedAt: &ended},
		// A review of a lane on no item of the range counts nowhere.
		{LaneID: "R", Project: "example", ForLane: issue("ELSEWHERE"), State: store.StateEnded, CreatedAt: 400, EndedAt: &ended},
	}
	tasks := buildTasks(rows, nil)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v", tasks)
	}
	got := tasks[0]
	if got.Attempts != 3 || got.SameTierRetries != 1 || got.Reviews != 0 || len(got.Tiers) != 2 {
		t.Errorf("task = attempts %d retries %d reviews %d tiers %q, want 3, 1, 0 and light, standard", got.Attempts, got.SameTierRetries, got.Reviews, got.Tiers)
	}
	if got.Outcome != OutcomeAbandoned || got.Report != nil || got.CostUSD != nil {
		t.Errorf("task = %q report %v estimate %v, want abandoned with no report and no estimate", got.Outcome, got.Report, got.CostUSD)
	}
	projects := buildProjects(tasks, nil, nil)
	if len(projects) != 1 || projects[0].Delivered != 0 || projects[0].CostPerDelivered != nil || projects[0].WakesPerDelivered != nil || projects[0].TaskCostUSD != nil {
		t.Errorf("projects = %+v, want no per-delivered figure without a delivered task", projects)
	}
}

func TestSlotSpendTakesTheSlotsOfAPeriod(t *testing.T) {
	one := 1.0
	slots := []store.SlotSpend{{SlotAt: 0, CostUSD: &one}, {SlotAt: 900000, CostUSD: &one}, {SlotAt: 1800000}, {SlotAt: 2700000, CostUSD: &one}}
	if got := slotSpend(slots, 100, 1800000); got != 2 {
		t.Errorf("slotSpend = %v, want 2: the slot that holds the first reading, the next, and an unpriced one", got)
	}
}

func TestBuildTasksKeepsDeliveredAfterAReviewersReport(t *testing.T) {
	issue := func(s string) *string { return &s }
	ended, inReview, later := int64(500), int64(400), int64(600)
	rows := []store.LedgerSession{
		{LaneID: "W", Project: "example", Handle: "example-worker-1", IssueRef: issue("bd-1"), State: store.StateEnded, CreatedAt: 100,
			EndedAt: &ended, WorkState: issue("in_review"), WorkAt: &inReview},
		// A reviewer with the item's issue_ref and no for_lane, reporting later and ending blocked.
		{LaneID: "R", Project: "example", Handle: "example-bd-1-review", IssueRef: issue("bd-1"), State: store.StateEnded, CreatedAt: 450,
			EndedAt: &later, WorkState: issue("blocked"), WorkAt: &later},
		// A review by issue of an item with no attempt in the range counts nowhere.
		{LaneID: "S", Project: "example", Handle: "example-worker-9", RoleReviews: true, IssueRef: issue("bd-9"), State: store.StateEnded,
			CreatedAt: 450, EndedAt: &later},
	}
	tasks := buildTasks(rows, nil)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v, want bd-1 alone", tasks)
	}
	got := tasks[0]
	if got.Attempts != 1 || got.Reviews != 1 || got.SameTierRetries != 0 {
		t.Errorf("task = attempts %d reviews %d retries %d, want 1, 1, 0", got.Attempts, got.Reviews, got.SameTierRetries)
	}
	if got.Outcome != OutcomeDelivered || got.Report == nil || *got.Report != "in_review" {
		t.Errorf("task = %q report %v, want delivered by the attempt's in_review", got.Outcome, got.Report)
	}
}
