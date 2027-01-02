package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func notificationDestination(t *testing.T, f *fixture) store.NotificationDestination {
	t.Helper()
	d := store.NotificationDestination{ID: f.NewID(), Provider: "webhook", Label: "Example bridge", Enabled: true, Primary: true, Secret: "encrypted configuration"}
	if err := f.SaveNotificationDestination(f.ctx, d, false, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	return d
}
func TestNotificationsEnqueueWithSourceAndDeduplicateDecisions(t *testing.T) {
	f := newFixture(t)
	notificationDestination(t, f)
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	lane := f.started(t, m.ID, p.ID, 1)
	approval, created, err := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: "example-launch", Request: json.RawMessage(`{}`)})
	if err != nil || !created {
		t.Fatal("create approval", err)
	}
	_, _, err = f.CreateMessage(f.ctx, store.NewMessage{ID: approval.ID, Address: "owner", FromKind: store.FromSession, FromID: lane.LaneID, SenderSeq: 1, Kind: store.MsgInstruction, Body: "Pending launch"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.CreateRequest(f.ctx, store.NewRequest{ID: f.NewID(), AskerLaneID: lane.LaneID, AskerGeneration: lane.Generation, ProjectID: p.ID, Kind: "decision", Question: "Review the plan?", Options: []string{"Yes", "No"}, ExpiresAt: f.ms() + time.Hour.Milliseconds()})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := f.DueNotificationJobs(f.ctx, f.ms()+15000)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs for two decisions", len(jobs))
	}
	for _, j := range jobs {
		if j.Kind == "message" {
			t.Fatal("duplicate inbox alert for a decision")
		}
	}
	if err := f.AcknowledgeNotification(f.ctx, "request", r.Request.ID, store.OwnerActor("owner")); err != nil {
		t.Fatal(err)
	}
	if err := f.AcknowledgeNotification(f.ctx, "approval", approval.ID, store.OwnerActor("owner")); err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		_, _, active, err := f.NotificationSource(f.ctx, j)
		if err != nil || active {
			t.Fatal("seen decision still active", err)
		}
	}
	current, err := f.GetApproval(f.ctx, approval.ID)
	if err != nil || current.State != store.ApprovalPending {
		t.Fatal("attention changed approval state")
	}
	request, err := f.GetRequest(f.ctx, r.Request.ID)
	if err != nil || request.State != store.RequestAtOwner {
		t.Fatal("attention changed request state")
	}
}
func TestNotificationsRollbackClaimsRetentionAndQuietBound(t *testing.T) {
	f := newFixture(t)
	d := notificationDestination(t, f)
	stop := errors.New("rollback")
	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		_, _, err := tx.CreateMessage(ctx, store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 1, Kind: store.MsgInstruction, Body: "example"})
		if err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	pending, _, err := f.NotificationCounts(f.ctx)
	if err != nil || pending != 0 {
		t.Fatal("rolled back job persisted", err)
	}
	_, _, err = f.CreateMessage(f.ctx, store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 2, Kind: store.MsgInstruction, Body: "example"})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(15 * time.Second)
	jobs, err := f.DueNotificationJobs(f.ctx, f.ms())
	if err != nil || len(jobs) != 1 {
		t.Fatal("missing job", err)
	}
	claimed, err := f.ClaimNotificationJobs(f.ctx, jobs, "example-batch", f.ms())
	if err != nil || len(claimed) != 1 {
		t.Fatal("claim failed", err)
	}
	again, err := f.ClaimNotificationJobs(f.ctx, jobs, "other-batch", f.ms())
	if err != nil || len(again) != 0 {
		t.Fatal("claim stolen", err)
	}
	f.clock.Advance(time.Minute)
	again, err = f.ClaimNotificationJobs(f.ctx, jobs, "example-batch", f.ms())
	if err != nil || len(again) != 1 {
		t.Fatal("expired lease not recovered", err)
	}
	if err := f.FinishNotificationJob(f.ctx, again[0], d.Label, "accepted", 204, "", 0); err != nil {
		t.Fatal(err)
	}
	entries, err := f.NotificationLog(f.ctx, "accepted", "message", d.ID)
	if err != nil || len(entries) != 1 {
		t.Fatal("metadata log missing", err)
	}
	f.clock.Advance(31 * 24 * time.Hour)
	if err := f.PruneNotificationLog(f.ctx); err != nil {
		t.Fatal(err)
	}
	entries, err = f.NotificationLog(f.ctx, "", "", "")
	if err != nil || len(entries) != 0 {
		t.Fatal("log retention failed", err)
	}
}

func TestApprovalNotificationNamesWhatItLaunches(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	for _, tc := range []struct{ name, role, want string }{
		{"prototype", "reviewer", "prototype"}, {"", "reviewer", "reviewer"}, {"", "", "worker"},
	} {
		raw, err := json.Marshal(map[string]string{"name": tc.name, "role": tc.role, "machine_name": "alpha", "prompt": "private launch instructions"})
		if err != nil {
			t.Fatal(err)
		}
		a, _, err := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: f.NewID(), Request: raw})
		if err != nil {
			t.Fatal(err)
		}
		text, sender, active, err := f.NotificationSource(f.ctx, store.NotificationJob{Kind: "approval", SourceID: a.ID})
		want := "Launch " + tc.want + " for example on alpha is waiting for approval"
		if err != nil || !active || sender != "coordinator" || text != want {
			t.Fatalf("source = %q, %q, %v, %v; want %q", text, sender, active, err, want)
		}
	}
}

func TestRelaunchNotificationNamesTheWorker(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	a, _, err := f.CreateApproval(f.ctx, store.NewApproval{ProjectID: p.ID, LaunchID: f.NewID(), Kind: store.ApprovalKindRelaunch,
		Request: json.RawMessage(`{"handle":"prototype","machine_name":"alpha","prompt":"private instructions"}`)})
	if err != nil {
		t.Fatal(err)
	}
	text, _, active, err := f.NotificationSource(f.ctx, store.NotificationJob{Kind: "approval", SourceID: a.ID})
	if err != nil || !active || text != "Relaunch prototype for example on alpha is waiting for approval" {
		t.Fatalf("relaunch alert = %q, active %v, err %v", text, active, err)
	}
}
