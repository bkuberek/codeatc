package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// stream adds a stream to a project through the owner's route.
func (r *rig) stream(project string, body map[string]any) coordinators.StreamView {
	r.t.Helper()
	got := r.do(http.MethodPost, "/v1/projects/"+project+"/streams", body)
	if got.status != http.StatusCreated {
		r.t.Fatalf("create stream = %d %s", got.status, got.body)
	}
	var out streamAnswer
	got.json(r.t, &out)
	return out.Stream
}

// A coordinator's atc_launch {stream} stores the stream on the session, gives the worker the stream block, and the
// session carries it through a relaunch, to a role session that serves it, and into the views (coordinators.md,
// "Streams").
func TestLaunchesCarryTheirStream(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "shop", "autonomous", map[string]any{"worker_prompt": "Run the tests before you report.", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	r.inPane(coord.LaneID, 10)
	r.role("shop", map[string]any{
		"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "shop", "mode": "worktree", "provider": "other", "reviews": true,
	})
	billing := r.stream("shop", map[string]any{
		"name": "Billing", "paths": []string{"services/api/billing/", "services/worker/"}, "notes": map[string]any{"root": "shop", "path": "docs/streams/billing.md"},
	})
	web := r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}})

	worker, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Prompt: "Fix the invoice total."})
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.st.GetSession(t.Context(), worker.LaneID)
	if err != nil || deref(s.StreamID) != billing.ID {
		t.Fatalf("worker's stream = %v, %v", s.StreamID, err)
	}
	want := "Run the tests before you report.\n\n" +
		"You work for the stream Billing (billing) of the project shop. Report to coordinator:shop/billing. " +
		"Read the stream's notes first: docs/streams/billing.md in shop (atc_project lists where it is); read them, never write them.\n" +
		"The stream owns these paths; agree with its coordinator before you change a file outside them:\n- services/api/billing/\n- services/worker/\n\n" +
		"Fix the invoice total."
	if got := itemOf(t, s).Prompt; got != want {
		t.Fatalf("worker's opening prompt =\n%s\nwant\n%s", got, want)
	}
	if ev := r.lastLaunchRequested(worker.LaneID); ev.StreamID != billing.ID {
		t.Errorf("session.launch_requested stream_id = %q", ev.StreamID)
	}

	// A stream the project lacks is not_found, and stores nothing.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "search", Prompt: "x"}); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("unknown stream = %v", err)
	}
	// A launch without a stream has none, and its prompt has no block.
	plain, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Tidy the docs."})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := r.st.GetSession(t.Context(), plain.LaneID); s.StreamID != nil || strings.Contains(itemOf(t, s).Prompt, "stream") {
		t.Fatalf("a launch without a stream = %v %q", s.StreamID, itemOf(t, s).Prompt)
	}

	// A role session that serves the worker takes its stream; naming another is refused.
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: worker.Handle, Stream: "web", Prompt: "Review it."}); codeOf(err) != protocol.CodeInvalid {
		t.Fatalf("a served lane's other stream = %v", err)
	}
	reviewer, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: worker.Handle, Prompt: "Review it."})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := r.st.GetSession(t.Context(), reviewer.LaneID); deref(s.StreamID) != billing.ID || strings.Contains(itemOf(t, s).Prompt, "You work for the stream") {
		t.Fatalf("reviewer's stream = %v, prompt %q", s.StreamID, itemOf(t, s).Prompt)
	}

	// The views name the stream, and ?stream= filters by it.
	var list struct {
		Sessions []struct {
			LaneID string `json:"lane_id"`
			Stream *struct {
				ID, Slug, Name string
			} `json:"stream"`
		} `json:"sessions"`
	}
	r.do(http.MethodGet, "/v1/sessions?project="+p.ID+"&stream=billing", nil).json(t, &list)
	if len(list.Sessions) != 2 || list.Sessions[0].LaneID != worker.LaneID || list.Sessions[1].LaneID != reviewer.LaneID ||
		list.Sessions[0].Stream == nil || list.Sessions[0].Stream.Slug != "billing" || list.Sessions[0].Stream.Name != "Billing" {
		t.Fatalf("sessions of billing = %+v", list.Sessions)
	}
	if got := r.do(http.MethodGet, "/v1/sessions?stream="+web.ID, nil); got.status != http.StatusOK || strings.Contains(string(got.body), worker.LaneID) {
		t.Fatalf("sessions of web = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodGet, "/v1/sessions?project="+p.ID+"&stream=search", nil); got.status != http.StatusNotFound {
		t.Fatalf("sessions of an unknown stream = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodGet, "/v1/sessions?stream=billing", nil); got.status != http.StatusBadRequest {
		t.Fatalf("a stream slug without its project = %d %s", got.status, got.body)
	}

	// The stream's JSON has its addresses, the coordinator that answers it and its live sessions.
	var one streamAnswer
	r.do(http.MethodGet, "/v1/projects/shop/streams/billing", nil).json(t, &one)
	if one.Stream.Address != "coordinator:shop/billing" || one.Stream.Broadcast != "project:shop/billing" || one.Stream.LiveCoordinator != coord.Handle ||
		len(one.Stream.Sessions) != 2 || one.Stream.Sessions[0].LaneID != worker.LaneID {
		t.Fatalf("billing = %+v", one.Stream)
	}
	// atc_project lists the streams with their addresses.
	settings, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}})
	if err != nil || len(settings.Streams) != 2 || settings.Streams[0].Slug != "billing" || settings.Streams[0].Address != "coordinator:shop/billing" ||
		settings.Streams[0].NotesPath != "docs/streams/billing.md" || len(settings.Streams[0].Paths) != 2 {
		t.Fatalf("atc_project streams = %+v, %v", settings.Streams, err)
	}

	// The owner's launch names a stream by ID; a process the console adopts again after its launch ended keeps the
	// launch's stream, as it keeps its role.
	made := r.do(http.MethodPost, "/v1/launches", map[string]any{"machine": "alpha", "project": "shop", "provider": "codex", "stream": web.ID, "prompt": "Restyle the cart."})
	var owned struct {
		LaneID string `json:"lane_id"`
	}
	made.json(t, &owned)
	if made.status != http.StatusCreated {
		t.Fatalf("owner launch = %d %s", made.status, made.body)
	}
	if s, _ := r.st.GetSession(t.Context(), owned.LaneID); deref(s.StreamID) != web.ID {
		t.Fatalf("owner launch stream = %v", s.StreamID)
	}
	front, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Stream: "web", Prompt: "Fix the header."})
	if err != nil {
		t.Fatal(err)
	}
	if adopted := r.outlive(alpha, r.started(front, "idle", "turn_finished")); deref(adopted.StreamID) != web.ID || adopted.Role != "worker" {
		t.Fatalf("adopted process = role %s stream %v", adopted.Role, adopted.StreamID)
	}

	// A stream with a live session is in use; a relaunch keeps the lane's stream.
	if got := r.do(http.MethodDelete, "/v1/projects/shop/streams/billing", nil); got.status != http.StatusConflict {
		t.Fatalf("delete a stream in use = %d %s", got.status, got.body)
	}
	r.end(reviewer.LaneID)
	r.end(worker.LaneID)
	if got := r.do(http.MethodPost, "/v1/sessions/"+worker.LaneID+"/relaunch", map[string]any{}); got.status != http.StatusCreated {
		t.Fatalf("relaunch = %d %s", got.status, got.body)
	}
	if s, _ := r.st.GetSession(t.Context(), worker.LaneID); s.Generation != 2 || deref(s.StreamID) != billing.ID {
		t.Fatalf("relaunched worker = generation %d stream %v", s.Generation, s.StreamID)
	}
	if s, _ := r.st.GetSession(t.Context(), worker.LaneID); itemOf(t, s).Prompt != want {
		t.Fatalf("relaunched worker's prompt =\n%s\nwant\n%s", itemOf(t, s).Prompt, want)
	}
	// A relaunch after its stream was deleted has no stream, and its prompt loses the stream block, which would name
	// an address that answers not_found.
	r.end(worker.LaneID)
	if got := r.do(http.MethodDelete, "/v1/projects/shop/streams/billing", nil); got.status != http.StatusNoContent && got.status != http.StatusOK {
		t.Fatalf("delete billing = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, "/v1/sessions/"+worker.LaneID+"/relaunch", map[string]any{}); got.status != http.StatusCreated {
		t.Fatalf("relaunch after the delete = %d %s", got.status, got.body)
	}
	s, _ = r.st.GetSession(t.Context(), worker.LaneID)
	if want := "Run the tests before you report.\n\nFix the invoice total."; s.StreamID != nil || itemOf(t, s).Prompt != want {
		t.Fatalf("relaunched after the delete = stream %v, prompt\n%s\nwant\n%s", s.StreamID, itemOf(t, s).Prompt, want)
	}
}

// A supervised project's launch into a stream waits for the owner with the stream in its approval, which the inbox
// message names, and the approved launch stores it.
func TestASupervisedLaunchNamesItsStream(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "shop", "supervised", nil)
	coord := r.coordinator(alpha, p.ID)
	r.inPane(coord.LaneID, 10)
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}})

	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "search", Prompt: "x"}); codeOf(err) != protocol.CodeNotFound {
		t.Fatalf("an unknown stream makes no approval: %v", err)
	}
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Prompt: "Fix the invoice total."})
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("supervised launch = %+v, %v", reply, err)
	}
	a, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Stream string `json:"stream"`
	}
	if err := json.Unmarshal(a.Request, &request); err != nil || request.Stream != "billing" {
		t.Fatalf("approval request stream = %q, %v", request.Stream, err)
	}
	if n := r.noticesWith(", for the stream Billing (billing)."); n != 1 {
		t.Fatalf("inbox messages naming the stream = %d", n)
	}
	if got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", nil); got.status != http.StatusOK && got.status != http.StatusCreated {
		t.Fatalf("approve = %d %s", got.status, got.body)
	}
	a, err = r.st.GetApproval(t.Context(), reply.ApprovalID)
	if err != nil || a.ResultingLaneID == nil {
		t.Fatalf("approved = %+v, %v", a, err)
	}
	if s, _ := r.st.GetSession(t.Context(), *a.ResultingLaneID); deref(s.StreamID) != billing.ID || !strings.Contains(itemOf(t, s).Prompt, "Report to coordinator:shop/billing.") {
		t.Fatalf("approved worker = stream %v prompt %q", s.StreamID, itemOf(t, s).Prompt)
	}
	worker, err := r.st.GetSession(t.Context(), *a.ResultingLaneID)
	if err != nil {
		t.Fatal(err)
	}

	// A stream named by its ID is stored by its slug, so the approval card and the inbox never show a ULID.
	byID, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: billing.ID, Prompt: "Fix the tax line."})
	if err != nil || byID.Status != protocol.LabAwaitingApproval {
		t.Fatalf("supervised launch by stream ID = %+v, %v", byID, err)
	}
	if a, err = r.st.GetApproval(t.Context(), byID.ApprovalID); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(a.Request, &request); err != nil || request.Stream != "billing" {
		t.Fatalf("approval request stream by ID = %q, %v", request.Stream, err)
	}
	if n := r.noticesWith(billing.ID); n != 0 {
		t.Fatalf("inbox messages with the stream's ID = %d", n)
	}

	// A role session that serves the worker inherits its stream, which the inbox message names.
	r.role("shop", map[string]any{
		"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "shop", "mode": "worktree", "provider": "other", "reviews": true,
	})
	served, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: worker.Handle, Prompt: "Review it."})
	if err != nil || served.Status != protocol.LabAwaitingApproval {
		t.Fatalf("supervised role launch = %+v, %v", served, err)
	}
	if n := r.noticesWith(", for the stream Billing (billing) of the session it serves"); n != 1 {
		t.Fatalf("inbox messages naming the inherited stream = %d", n)
	}
}
