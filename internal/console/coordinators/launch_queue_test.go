package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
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
		if strings.Contains(msg.Body, "queued worker") && strings.Contains(msg.Body, "started on alpha") {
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
		if strings.Contains(msg.Body, "queued worker") {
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
