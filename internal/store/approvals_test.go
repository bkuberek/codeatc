package store_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func newApproval(t *testing.T, f *fixture, p store.Project, launchID string, lane string) store.Approval {
	t.Helper()
	a, created, err := f.CreateApproval(f.ctx, store.NewApproval{
		ProjectID: p.ID, RequestedByLaneID: lane, LaunchID: launchID, Provider: "codex", IssueRef: "cfg-1",
		Request: json.RawMessage(`{"provider":"codex","issue":"cfg-1"}`),
	})
	if err != nil || !created {
		t.Fatalf("CreateApproval: created=%v err=%v", created, err)
	}
	return a
}

func TestCreateApproval(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	coord := f.started(t, m.ID, p.ID, 1)

	a := newApproval(t, f, p, "launch-1", coord.LaneID)
	if a.State != store.ApprovalPending || a.Kind != "launch" || a.ExpiresAt != a.CreatedAt+store.ApprovalTTL.Milliseconds() ||
		*a.RequestedByLaneID != coord.LaneID || a.DecidedAt != nil {
		t.Fatalf("approval = %+v", a)
	}
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectApproval, ID: a.ID}, 0, 10)
	if len(evs) != 1 || evs[0].Type != "approval.requested" || evs[0].ActorKind != store.ActorSession ||
		jsonField(t, evs[0].Data, "issue_ref") != "cfg-1" {
		t.Fatalf("events = %+v", evs)
	}

	again, created, err := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: "launch-1", Request: json.RawMessage(`{}`)})
	if err != nil || created || again.ID != a.ID {
		t.Fatalf("retry = %v created=%v err=%v", again.ID, created, err)
	}
	if n := f.countEvents(t, "approval.requested"); n != 1 {
		t.Fatalf("requested events = %d, want 1", n)
	}
	if _, _, err := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("no launch id: %v", err)
	}
	if got, err := f.GetApprovalByLaunchID(f.ctx, "launch-1"); err != nil || got.ID != a.ID {
		t.Fatalf("by launch: %v, %v", got.ID, err)
	}
}

func TestApprovingCreatesThePendingSessionInTheSameTransaction(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	coord := f.started(t, m.ID, p.ID, 1)
	a := newApproval(t, f, p, "launch-1", coord.LaneID)

	got, s, err := f.DecideApproval(f.ctx, a.ID, store.Decision{
		Approve: true, By: owner, Note: "go ahead", Launch: store.LaunchRequest{
			MachineID: m.ID, Provider: store.ProviderCodex, Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"x"}`),
			CoordinatorLaneID: coord.LaneID, IssueRef: "cfg-1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.ApprovalApproved || *got.DecidedBy != owner || *got.Note != "go ahead" || got.DecidedAt == nil ||
		s == nil || *got.ResultingLaneID != s.LaneID {
		t.Fatalf("approval = %+v session = %+v", got, s)
	}
	if s.State != store.StatePending || *s.LaunchID != "launch-1" || *s.ApprovalID != a.ID || *s.ProjectID != p.ID || *s.CoordinatorLaneID != coord.LaneID {
		t.Fatalf("session = %+v", s)
	}
	f.hasEvents(t, store.SubjectApproval, a.ID, "approval.requested", "approval.decided")
	f.hasEvents(t, store.SubjectSession, s.LaneID, "session.launch_requested")

	if _, _, err := f.DecideApproval(f.ctx, a.ID, store.Decision{Approve: false, By: owner}); !errors.Is(err, store.ErrApprovalNotPending) {
		t.Fatalf("second decision: %v, want ErrApprovalNotPending", err)
	}
	if n := f.countEvents(t, "approval.decided"); n != 1 {
		t.Fatalf("decided events = %d, want 1", n)
	}
}

func TestApprovalLaunchFailureRollsTheDecisionBack(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "ropeshift")
	a := newApproval(t, f, p, "launch-1", "")
	// The launch names a machine that does not exist: nothing may be half done.
	_, _, err := f.DecideApproval(f.ctx, a.ID, store.Decision{
		Approve: true, By: owner, Launch: store.LaunchRequest{MachineID: "missing", Provider: "codex", Role: store.RoleWorker},
	})
	if err == nil {
		t.Fatal("DecideApproval succeeded with an unknown machine")
	}
	got, _ := f.GetApproval(f.ctx, a.ID)
	if got.State != store.ApprovalPending || got.ResultingLaneID != nil {
		t.Fatalf("approval = %+v, want it still pending", got)
	}
	if n, _ := f.CountSessions(f.ctx, store.SessionFilter{}); n != 0 {
		t.Fatalf("sessions = %d, want none", n)
	}
	if n := f.countEvents(t, "approval.decided"); n != 0 {
		t.Fatalf("decided events = %d", n)
	}
}

func TestDenyApproval(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "ropeshift")
	a := newApproval(t, f, p, "launch-1", "")
	got, s, err := f.DecideApproval(f.ctx, a.ID, store.Decision{Approve: false, By: owner, Note: "not now"})
	if err != nil || s != nil || got.State != store.ApprovalDenied || *got.Note != "not now" || got.ResultingLaneID != nil {
		t.Fatalf("deny = %+v session=%v err=%v", got, s, err)
	}
	evs, _ := f.EventsOfType(f.ctx, "approval.decided", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "state") != "denied" {
		t.Fatalf("events = %+v", evs)
	}
	if n, _ := f.CountSessions(f.ctx, store.SessionFilter{}); n != 0 {
		t.Fatalf("a denied approval made %d sessions", n)
	}
	if _, _, err := f.DecideApproval(f.ctx, "missing", store.Decision{By: owner}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing approval: %v", err)
	}
}

func TestDecidingAnExpiredApprovalExpiresIt(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "ropeshift")
	a := newApproval(t, f, p, "launch-1", "")
	f.clock.Advance(store.ApprovalTTL + time.Second)

	_, s, err := f.DecideApproval(f.ctx, a.ID, store.Decision{
		Approve: true, By: owner, Launch: store.LaunchRequest{MachineID: m.ID, Provider: "codex", Role: store.RoleWorker},
	})
	if !errors.Is(err, store.ErrApprovalExpired) || s != nil {
		t.Fatalf("decision after expiry = %v session=%v, want ErrApprovalExpired", err, s)
	}
	got, _ := f.GetApproval(f.ctx, a.ID)
	if got.State != store.ApprovalExpired || got.DecidedAt != nil {
		t.Fatalf("approval = %+v, want expired and persisted as such", got)
	}
	f.hasEvents(t, store.SubjectApproval, a.ID, "approval.requested", "approval.expired")
	if n, _ := f.CountSessions(f.ctx, store.SessionFilter{}); n != 0 {
		t.Fatalf("sessions = %d", n)
	}
}

func TestExpireApprovals(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "ropeshift")
	old := newApproval(t, f, p, "old", "")
	f.clock.Advance(time.Hour)
	fresh := newApproval(t, f, p, "fresh", "")
	if n, err := f.ExpireApprovals(f.ctx); err != nil || n != 0 {
		t.Fatalf("too early: %d, %v", n, err)
	}
	f.clock.Advance(time.Hour + time.Minute) // old is past two hours, fresh is not
	n, err := f.ExpireApprovals(f.ctx)
	if err != nil || n != 1 {
		t.Fatalf("ExpireApprovals = %d, %v, want 1", n, err)
	}
	if got, _ := f.GetApproval(f.ctx, old.ID); got.State != store.ApprovalExpired {
		t.Fatalf("old = %s", got.State)
	}
	if got, _ := f.GetApproval(f.ctx, fresh.ID); got.State != store.ApprovalPending {
		t.Fatalf("fresh = %s", got.State)
	}
	if n, _ := f.ExpireApprovals(f.ctx); n != 0 {
		t.Fatalf("second run expired %d", n)
	}
}

func TestListApprovalsNewestFirstAndSettledSince(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "one")
	old := newApproval(t, f, p, "n1", "")
	f.clock.Advance(time.Minute)
	mid := newApproval(t, f, p, "n2", "")
	f.clock.Advance(time.Minute)
	latest := newApproval(t, f, p, "n3", "")
	f.clock.Advance(time.Minute)
	pending := newApproval(t, f, p, "n4", "")
	if _, _, err := f.DecideApproval(f.ctx, old.ID, store.Decision{By: owner}); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	since := f.ms()
	f.clock.Advance(time.Minute)
	if _, _, err := f.DecideApproval(f.ctx, latest.ID, store.Decision{By: owner}); err != nil {
		t.Fatal(err)
	}
	ids := func(filter store.ApprovalFilter) []string {
		got, err := f.ListApprovals(f.ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(got))
		for _, a := range got {
			out = append(out, a.ID)
		}
		return out
	}
	want := func(name string, got []string, ids ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(ids, ",") {
			t.Fatalf("%s = %v, want %v", name, got, ids)
		}
	}
	want("oldest first", ids(store.ApprovalFilter{}), old.ID, mid.ID, latest.ID, pending.ID)
	want("newest first", ids(store.ApprovalFilter{Newest: true}), pending.ID, latest.ID, mid.ID, old.ID)
	want("newest first, limited", ids(store.ApprovalFilter{Newest: true, Limit: 2}), pending.ID, latest.ID)
	want("settled since, newest first", ids(store.ApprovalFilter{Newest: true, SettledSince: since}), latest.ID)
	want("settled since the start", ids(store.ApprovalFilter{Newest: true, SettledSince: 1}), latest.ID, old.ID)
}

func TestListApprovals(t *testing.T) {
	f := newFixture(t)
	p, q := f.project(t, "one"), f.project(t, "two")
	a := newApproval(t, f, p, "l1", "")
	newApproval(t, f, p, "l2", "")
	newApproval(t, f, q, "l3", "")
	if _, _, err := f.DecideApproval(f.ctx, a.ID, store.Decision{By: owner}); err != nil {
		t.Fatal(err)
	}
	count := func(filter store.ApprovalFilter) int {
		got, err := f.ListApprovals(f.ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if n := count(store.ApprovalFilter{}); n != 3 {
		t.Fatalf("all = %d", n)
	}
	if n := count(store.ApprovalFilter{State: store.ApprovalPending}); n != 2 {
		t.Fatalf("pending = %d", n)
	}
	if n := count(store.ApprovalFilter{ProjectID: p.ID, State: store.ApprovalPending}); n != 1 {
		t.Fatalf("pending of one project = %d", n)
	}
}
