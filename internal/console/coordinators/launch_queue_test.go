package coordinators_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestQueueableLaunchBlocks(t *testing.T) {
	for _, code := range []string{"unreachable", "no_report", "no_capacity", "memory_low", "memory_pressure", "disk_low", "worker_cap", "max_workers", "max_sessions", "launches_per_hour", "subscription_ceiling", "limit_reached"} {
		if !coordinators.QueueableBlock(code) {
			t.Errorf("%s must queue", code)
		}
	}
	for _, code := range []string{"invalid", "forbidden", "paused", "manual", "not_found", "tmux_missing", "cli_missing", "checkout_missing", "machine_not_allowed", "labd_outdated", "launch_options_unsupported", ""} {
		if coordinators.QueueableBlock(code) {
			t.Errorf("%s must not queue", code)
		}
	}
}

func queueProject(r *rig, maxWorkers int) (coordinators.ProjectView, *machine, store.Session) {
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "queue", "name": "Queue", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "max_workers": maxWorkers, "launches_per_hour": 0})
	return p, alpha, r.coordinator(alpha, p.ID)
}

func queueInput() protocol.LabLaunch {
	return protocol.LabLaunch{LaunchID: protocol.NewULID(), Machine: "alpha", Provider: "claude", Mode: "checkout", Prompt: "Implement a small change", Queue: true, TTL: "1m"}
}

func TestQueueFIFOExpiryAndNoticesWithClock(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := queueProject(r, 1)
	launch, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Mode: "checkout"})
	if err != nil {
		t.Fatal(err)
	}
	firstIn := queueInput()
	first, err := alpha.launch(coord.LaneID, firstIn)
	if err != nil || !first.Queued || first.Position != 1 || len(first.Reasons) == 0 {
		t.Fatalf("first = %+v, %v", first, err)
	}
	r.clock.Advance(time.Millisecond)
	second, err := alpha.launch(coord.LaneID, queueInput())
	if err != nil || !second.Queued || second.Position != 2 {
		t.Fatalf("second = %+v, %v", second, err)
	}
	// Queued work consumes no sessions or worker slots.
	if count, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Kind: store.KindManaged, Live: true}); err != nil || count != 1 {
		t.Fatalf("live workers = %d, %v", count, err)
	}
	again, err := alpha.launch(coord.LaneID, firstIn)
	if err != nil || again.QueueID != first.QueueID {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	firstIn.Prompt = "A different task"
	if _, err := alpha.launch(coord.LaneID, firstIn); codeOf(err) != protocol.CodeLaunchIDConflict {
		t.Fatalf("changed request = %v", err)
	}
	if _, _, err := r.st.EndSession(t.Context(), launch.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	started, err := r.st.GetQueuedLaunch(t.Context(), first.QueueID)
	if err != nil || started.State != "started" || started.LaneID == nil {
		t.Fatalf("first after room = %+v, %v", started, err)
	}
	waiting, err := r.st.GetQueuedLaunch(t.Context(), second.QueueID)
	if err != nil || waiting.State != "queued" {
		t.Fatalf("younger = %+v, %v", waiting, err)
	}
	r.clock.Advance(time.Minute)
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	expired, err := r.st.GetQueuedLaunch(t.Context(), second.QueueID)
	if err != nil || expired.State != "expired" {
		t.Fatalf("expiry = %+v, %v", expired, err)
	}
	messages, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	var startNotice, expiryNotice int
	for _, msg := range messages {
		if strings.Contains(msg.Body, "queued session") && strings.Contains(msg.Body, "started on alpha") {
			startNotice++
		}
		if strings.Contains(msg.Body, "did not start on alpha within 1m0s") {
			expiryNotice++
		}
	}
	if startNotice != 1 || expiryNotice != 1 {
		t.Fatalf("notices start=%d expiry=%d: %+v", startNotice, expiryNotice, messages)
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	events, _ := r.st.EventsOfType(t.Context(), protocol.EventLaunchDequeued, 0, 100)
	if len(events) != 2 {
		t.Fatalf("duplicate or missing dequeue events: %d", len(events))
	}
}

func TestQueueValidationAndSupervisedApprovalFirst(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := queueProject(r, 0)
	in := queueInput()
	in.Branch = "bad branch"
	if _, err := alpha.launch(coord.LaneID, in); codeOf(err) != protocol.CodeInvalid {
		t.Fatalf("bad branch must refuse before limits: %v", err)
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 0 {
		t.Fatal("invalid launch queued")
	}
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
		t.Fatalf("supervised: %d %s", got.status, got.body)
	}
	in = queueInput()
	approval, err := alpha.launch(coord.LaneID, in)
	if err != nil || approval.Status != protocol.LabAwaitingApproval {
		t.Fatalf("approval first = %+v, %v", approval, err)
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 0 {
		t.Fatal("queued before approval")
	}
	repeated, err := alpha.launch(coord.LaneID, in)
	if err != nil || repeated.ApprovalID != approval.ApprovalID {
		t.Fatalf("approval retry = %+v, %v", repeated, err)
	}
	decided := r.do(http.MethodPost, "/v1/approvals/"+approval.ApprovalID+"/approve", nil)
	if decided.status != http.StatusOK && decided.status != http.StatusAccepted {
		t.Fatalf("approve = %d %s", decided.status, decided.body)
	}
	entry, err := r.st.GetQueuedLaunchByLaunchID(t.Context(), in.LaunchID)
	if err != nil || deref(entry.ApprovalID) != approval.ApprovalID {
		t.Fatalf("approved queue = %+v, %v", entry, err)
	}
	a, _ := r.st.GetApproval(t.Context(), approval.ApprovalID)
	if a.State != store.ApprovalApproved {
		t.Fatalf("approval = %+v", a)
	}
	if result := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"max_workers": 1}); result.status != http.StatusOK {
		t.Fatal(string(result.body))
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	a, err = r.st.GetApproval(t.Context(), approval.ApprovalID)
	if err != nil || a.ResultingLaneID == nil {
		t.Fatalf("started queue did not link approval: %+v %v", a, err)
	}
	repeated, err = alpha.launch(coord.LaneID, in)
	if err != nil || repeated.LaneID != *a.ResultingLaneID || repeated.Queued {
		t.Fatalf("approved queue retry = %+v %v", repeated, err)
	}
}

func TestQueueHoldsAndEndedCoordinatorFallback(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := queueProject(r, 0)
	reply, err := alpha.launch(coord.LaneID, queueInput())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPost, "/v1/projects/queue/pause", nil); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	if _, _, err := r.st.EndSession(t.Context(), coord.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	successor := r.coordinator(alpha, p.ID)
	if err := r.st.SetProjectCoordinator(t.Context(), p.ID, successor.LaneID, true, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"max_workers": 1}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	if entry, _ := r.st.GetQueuedLaunch(t.Context(), reply.QueueID); entry.State != "queued" {
		t.Fatalf("pause must hold: %+v", entry)
	}
	if got := r.do(http.MethodPost, "/v1/projects/queue/resume", nil); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	entry, err := r.st.GetQueuedLaunch(t.Context(), reply.QueueID)
	if err != nil || entry.State != "started" {
		t.Fatalf("ended coordinator's work = %+v, %v", entry, err)
	}
	s, _ := r.st.GetSession(t.Context(), deref(entry.LaneID))
	if deref(s.CoordinatorLaneID) != coord.LaneID {
		t.Fatal("original coordinator link lost")
	}
	messages, err := r.st.ListOpenMessages(t.Context(), successor.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range messages {
		if strings.Contains(msg.Body, "queued session") {
			found = true
		}
	}
	if !found {
		t.Fatal("successor received no start notice")
	}
}

func TestQueueListCancelAndOwnerAPI(t *testing.T) {
	r := newRig(t)
	p, alpha, coord := queueProject(r, 0)
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 0}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	body := map[string]any{"machine": "alpha", "project": p.Slug, "provider": "claude", "mode": "checkout", "queue": true, "ttl": "15m", "prompt": "A task\nPrivate second line"}
	result := r.do(http.MethodPost, "/v1/launches", body)
	if result.status != http.StatusAccepted {
		t.Fatalf("browser queue = %d %s", result.status, result.body)
	}
	var queued protocol.LabLaunchReply
	result.json(t, &queued)
	listed := r.do(http.MethodGet, "/v1/launch-queue?project=queue&machine=alpha", nil)
	if listed.status != http.StatusOK || strings.Contains(string(listed.body), "Private second line") {
		t.Fatalf("list = %d %s", listed.status, listed.body)
	}
	var list protocol.QueueReply
	listed.json(t, &list)
	if len(list.Entries) != 1 || list.Entries[0].Label != "A task" {
		t.Fatalf("entries = %+v", list)
	}
	canceled, err := alpha.client.LabQueue(t.Context(), protocol.LabQueueRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}, LabQueue: protocol.LabQueue{ID: queued.QueueID}})
	if err != nil || !canceled.Canceled {
		t.Fatalf("cancel = %+v %v", canceled, err)
	}
	if again := r.do(http.MethodDelete, "/v1/launch-queue/"+queued.QueueID, nil); again.status != http.StatusOK {
		t.Fatal(string(again.body))
	}
	entry, _ := r.st.GetQueuedLaunch(t.Context(), queued.QueueID)
	if entry.State != "canceled" {
		t.Fatal(entry.State)
	}
	notices, err := r.st.ListInbox(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range notices {
		if strings.Contains(msg.Body, "was canceled") {
			found = true
		}
	}
	if !found {
		raw, _ := json.Marshal(notices)
		t.Fatalf("no cancellation notice: %s", raw)
	}
}

func TestQueuedRoleKeepsItsProviderAndUsesRoleLimit(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour), coordinators.WithRoleRandomSource(func(int) int { return 1 }))
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "lyra", "autonomous", map[string]any{"max_workers": 0})
	coordinator := r.coordinator(alpha, p.ID)
	r.role("lyra", map[string]any{"slug": "auditor", "name": "Auditor", "lifecycle": "on_demand", "home": "lyra", "provider": "random", "max_sessions": 1})
	in := protocol.LabLaunch{LaunchID: protocol.NewULID(), Role: "auditor", Queue: true, TTL: "1m", Prompt: "Audit a small change"}
	first, err := alpha.launch(coordinator.LaneID, in)
	if err != nil || first.Queued || first.LaneID == "" {
		t.Fatalf("first role=%+v %v", first, err)
	}
	in.LaunchID = protocol.NewULID()
	second, err := alpha.launch(coordinator.LaneID, in)
	if err != nil || !second.Queued {
		t.Fatalf("queued role=%+v %v", second, err)
	}
	if _, _, err := r.st.EndSession(t.Context(), first.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	entry, err := r.st.GetQueuedLaunch(t.Context(), second.QueueID)
	if err != nil || entry.State != "started" {
		t.Fatalf("role start=%+v %v", entry, err)
	}
	session, err := r.st.GetSession(t.Context(), deref(entry.LaneID))
	if err != nil || session.Role != "auditor" || session.Provider != protocol.ProviderCodex {
		t.Fatalf("role=%+v %v", session, err)
	}
}

func TestQueueScopeReservedLaunchIDAndPermanentFailure(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coordinator := queueProject(r, 0)
	in := queueInput()
	queued, err := alpha.launch(coordinator.LaneID, in)
	if err != nil {
		t.Fatal(err)
	}
	other := r.project(map[string]any{"slug": "other", "name": "Other", "autonomy": "autonomous"})
	otherCoordinator := r.coordinator(alpha, other.ID)
	from := protocol.SendFrom{Kind: protocol.FromSession, LaneID: otherCoordinator.LaneID}
	if _, err := alpha.client.LabQueue(t.Context(), protocol.LabQueueRequest{Epoch: alpha.epoch, From: from, LabQueue: protocol.LabQueue{ID: queued.QueueID}}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("other project's cancel=%v", err)
	}
	listed, err := alpha.client.LabQueue(t.Context(), protocol.LabQueueRequest{Epoch: alpha.epoch, From: from})
	if err != nil || len(listed.Entries) != 0 {
		t.Fatalf("project-scoped list=%+v %v", listed, err)
	}
	// An ordinary launch cannot consume a launch ID that the queue reserved for another actor.
	conflict := r.do(http.MethodPost, "/v1/launches", map[string]any{"launch_id": in.LaunchID, "machine": "alpha", "project": p.Slug, "provider": "claude", "mode": "checkout"})
	if conflict.status != http.StatusConflict || refusal(t, conflict).Code != protocol.CodeLaunchIDConflict {
		t.Fatalf("reserved launch ID=%d %s", conflict.status, conflict.body)
	}
	if result := r.do(http.MethodDelete, "/v1/projects/queue", nil); result.status != http.StatusOK {
		t.Fatal(string(result.body))
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	entry, err := r.st.GetQueuedLaunch(t.Context(), queued.QueueID)
	if err != nil || entry.State != "failed" {
		t.Fatalf("permanent failure=%+v %v", entry, err)
	}
}

func TestOwnerQueueBypassesProjectPolicy(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, _ := queueProject(r, 0)
	for _, autonomy := range []string{"manual", "autonomous"} {
		if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"autonomy": autonomy}); got.status != http.StatusOK {
			t.Fatal(string(got.body))
		}
		got := r.do(http.MethodPost, "/v1/launches", map[string]any{"project": p.Slug, "machine": "alpha", "provider": "claude", "mode": "checkout", "queue": true})
		if got.status != http.StatusCreated {
			t.Fatalf("owner at %s = %d %s", autonomy, got.status, got.body)
		}
		in := queueInput()
		in.Project = p.Slug
		reply, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner}, LabLaunch: in})
		if err != nil || reply.Queued {
			t.Fatalf("owner CLI at %s: %+v %v", autonomy, reply, err)
		}
	}
}

func TestQueuePolicyHoldDoesNotBlockAnotherProject(t *testing.T) {
	for _, policy := range []string{"limit", "paused", "manual", "supervised"} {
		t.Run(policy, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour))
			_, alpha, coord := queueProject(r, 0)
			first, err := alpha.launch(coord.LaneID, queueInput())
			if err != nil || !first.Queued {
				t.Fatalf("queue = %+v %v", first, err)
			}
			other := r.project(map[string]any{"slug": "other", "name": "Other", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous", "max_workers": 0, "launches_per_hour": 0})
			otherCoord := r.coordinator(alpha, other.ID)
			second, err := alpha.launch(otherCoord.LaneID, queueInput())
			if err != nil || !second.Queued {
				t.Fatalf("other queue = %+v %v", second, err)
			}
			if got := r.do(http.MethodPatch, "/v1/projects/other", map[string]any{"max_workers": 1}); got.status != http.StatusOK {
				t.Fatal(string(got.body))
			}
			if policy == "paused" {
				r.do(http.MethodPost, "/v1/projects/queue/pause", nil)
			}
			if policy == "manual" || policy == "supervised" {
				r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"autonomy": policy, "max_workers": 1})
			}
			coordinators.RunLaunchQueue(t.Context(), r.coord)
			a, err := r.st.GetQueuedLaunch(t.Context(), first.QueueID)
			if err != nil || a.State != "queued" {
				t.Fatalf("policy entry = %s %v", a.State, err)
			}
			b, err := r.st.GetQueuedLaunch(t.Context(), second.QueueID)
			if err != nil || b.State != "started" {
				t.Fatalf("other entry = %s %v", b.State, err)
			}
		})
	}
}

func TestHubWakeRunsOnlyLaunchQueue(t *testing.T) {
	var scans, expirations atomic.Int64
	r := newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, sql string, _ []any) {
		if strings.Contains(sql, "FROM launch_queue") && strings.Contains(sql, "ORDER BY created_at") {
			scans.Add(1)
		}
		if strings.Contains(sql, "UPDATE approvals SET state") {
			expirations.Add(1)
		}
	})}, coordinators.WithTick(time.Hour))
	eventually(t, "initial supervision", func() bool { return expirations.Load() > 0 })
	// The transaction barrier lets the initial expiry transaction complete.
	if err := r.st.InTx(t.Context(), func(context.Context, *store.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	baseline := expirations.Load()
	for range 2 {
		before := scans.Load()
		coordinators.PokeHub(r.coord)
		eventually(t, "hub-triggered queue scan", func() bool { coordinators.PokeHub(r.coord); return scans.Load() > before })
	}
	if got := expirations.Load(); got != baseline {
		t.Fatalf("hub wakes reran approval expiry: %d -> %d", baseline, got)
	}
}

func TestOwnerQueuedEntryIgnoresEarlierProjectHold(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := queueProject(r, 0)
	if reply, err := alpha.launch(coord.LaneID, queueInput()); err != nil || !reply.Queued {
		t.Fatalf("coordinator queue: %+v %v", reply, err)
	}
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 0}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	got := r.do(http.MethodPost, "/v1/launches", map[string]any{"project": p.Slug, "machine": "alpha", "provider": "claude", "mode": "checkout", "queue": true})
	if got.status != http.StatusAccepted {
		t.Fatalf("owner machine safety queue: %d %s", got.status, got.body)
	}
	var queued protocol.LabLaunchReply
	got.json(t, &queued)
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 6}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	entry, err := r.st.GetQueuedLaunch(t.Context(), queued.QueueID)
	if err != nil || entry.State != "started" {
		t.Fatalf("owner held by project policy: %s %v", entry.State, err)
	}
}

func TestHubWakeDuringQueueReadIsRetained(t *testing.T) {
	var scans, expirations atomic.Int64
	var armed atomic.Bool
	var module *coordinators.Module
	r := newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, sql string, _ []any) {
		if strings.Contains(sql, "FROM launch_queue") && strings.Contains(sql, "ORDER BY created_at") {
			scans.Add(1)
			if armed.Swap(false) {
				coordinators.PokeHub(module)
			}
		}
		if strings.Contains(sql, "UPDATE approvals SET state") {
			expirations.Add(1)
		}
	})}, coordinators.WithTick(time.Hour))
	eventually(t, "initial supervision", func() bool { return expirations.Load() > 0 })
	if err := r.st.InTx(t.Context(), func(context.Context, *store.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	module = r.coord
	before := scans.Load()
	armed.Store(true)
	coordinators.PokeHub(module)
	eventually(t, "second queue pass for the mid-read notification", func() bool { return scans.Load() >= before+2 })
}

func TestSupervisedUnapprovedQueueDoesNotHoldApprovedYoungerEntry(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	_, alpha, coord := queueProject(r, 0)
	in := queueInput()
	in.TTL = "24h"
	older, err := alpha.launch(coord.LaneID, in)
	if err != nil || !older.Queued {
		t.Fatalf("older queue: %+v %v", older, err)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	younger, err := alpha.launch(coord.LaneID, queueInput())
	if err != nil || younger.ApprovalID == "" {
		t.Fatalf("younger approval: %+v %v", younger, err)
	}
	if got := r.do(http.MethodPost, "/v1/approvals/"+younger.ApprovalID+"/approve", nil); got.status != http.StatusOK && got.status != http.StatusAccepted {
		t.Fatal(string(got.body))
	}
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"max_workers": 1}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	old, err := r.st.GetQueuedLaunch(t.Context(), older.QueueID)
	if err != nil || old.State != "queued" {
		t.Fatalf("unapproved entry: %+v %v", old, err)
	}
	var blocks []protocol.LaunchBlock
	if err := json.Unmarshal(old.LastReasons, &blocks); err != nil || len(blocks) != 1 || blocks[0].Code != protocol.BlockApprovalRequired || strings.Contains(blocks[0].Message, "approval_required:") {
		t.Fatalf("policy block: %+v %v", blocks, err)
	}
	approved, err := r.st.GetQueuedLaunchByLaunchID(t.Context(), younger.LaunchID)
	if err != nil || approved.State != "started" {
		t.Fatalf("approved younger entry: %+v %v", approved, err)
	}
}

func TestQueuePolicyDoesNotRewriteUnchangedReasons(t *testing.T) {
	var writes atomic.Int64
	r := newRigWithStore(t, []store.Option{store.WithQueryHook(func(_ context.Context, sql string, _ []any) {
		if strings.Contains(sql, "UPDATE launch_queue SET last_reasons") {
			writes.Add(1)
		}
	})}, coordinators.WithTick(time.Hour))
	_, alpha, coord := queueProject(r, 0)
	queued, err := alpha.launch(coord.LaneID, queueInput())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	before, err := r.st.GetQueuedLaunch(t.Context(), queued.QueueID)
	if err != nil || before.LastCheckedAt == nil {
		t.Fatalf("initial hold: %+v %v", before, err)
	}
	count := writes.Load()
	r.clock.Advance(time.Second)
	coordinators.RunLaunchQueue(t.Context(), r.coord)
	after, err := r.st.GetQueuedLaunch(t.Context(), queued.QueueID)
	if err != nil || after.LastCheckedAt == nil || *after.LastCheckedAt != *before.LastCheckedAt || writes.Load() != count {
		t.Fatalf("unchanged policy rewrote entry: writes %d -> %d, before %+v after %+v err %v", count, writes.Load(), before.LastCheckedAt, after.LastCheckedAt, err)
	}
}

func TestQueueSubmissionRechecksActualApproval(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := queueProject(r, 1)
	if got := r.do(http.MethodPatch, "/v1/projects/queue", map[string]any{"autonomy": "supervised"}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	launch := terminal.LaunchRequest{LaunchID: protocol.NewULID(), Machine: alpha.id, Project: p.ID, Provider: "claude", Role: protocol.RoleWorker, Mode: protocol.ModeCheckout, CoordinatorLaneID: coord.LaneID}
	_, err := coordinators.SubmitQueueWithoutApproval(t.Context(), r.coord, launch, store.SessionActor(coord.LaneID))
	if codeOf(err) != protocol.CodeApprovalRequired {
		t.Fatalf("unapproved transactional submission: %v", err)
	}
	if _, err := r.st.GetSessionByLaunchID(t.Context(), launch.LaunchID); err == nil {
		t.Fatal("unapproved launch was created")
	}
}

// A project queues at most 20 launches (coordinators.md, "Launch queue"): the 21st is 400 limit_reached, from the
// owner's route and from a coordinator's alike, though the store's own refusal is a conflict-shaped error.
func TestLaunchQueueFullIsLimitReachedOverHTTP(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p, alpha, coord := queueProject(r, 0)
	body := map[string]any{"project": p.Slug, "machine": "alpha", "provider": "claude", "mode": "checkout", "queue": true}
	// The machine runs 6 workers at most: the owner's launches start until it is full, then queue.
	for queued := 0; queued < 20; {
		got := r.do(http.MethodPost, "/v1/launches", body)
		switch got.status {
		case http.StatusCreated:
		case http.StatusAccepted:
			queued++
		default:
			t.Fatalf("launch with %d queued = %d %s", queued, got.status, got.body)
		}
	}
	got := r.do(http.MethodPost, "/v1/launches", body)
	var refusal protocol.ErrorBody
	got.json(t, &refusal)
	if got.status != http.StatusBadRequest || refusal.Error.Code != protocol.CodeLimitReached {
		t.Fatalf("the 21st queued launch of the owner = %d %s, want 400 %s", got.status, got.body, protocol.CodeLimitReached)
	}
	_, err := alpha.launch(coord.LaneID, queueInput())
	var refused *protocol.Error
	if !errors.As(err, &refused) || refused.Status != http.StatusBadRequest || refused.Detail.Code != protocol.CodeLimitReached {
		t.Fatalf("the 21st queued launch of a coordinator = %v, want 400 %s", err, protocol.CodeLimitReached)
	}
	entries, err := r.st.ListLaunchQueue(t.Context(), p.ID, "")
	if err != nil || len(entries) != 20 {
		t.Fatalf("queued after the refusals = %d, %v; want 20", len(entries), err)
	}
}
