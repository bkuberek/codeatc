package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// streamAt reads a stream through the owner's route.
func (r *rig) streamAt(project, stream string) coordinators.StreamView {
	r.t.Helper()
	got := r.do(http.MethodGet, "/v1/projects/"+project+"/streams/"+stream, nil)
	if got.status != http.StatusOK {
		r.t.Fatalf("get stream = %d %s", got.status, got.body)
	}
	var out streamAnswer
	got.json(r.t, &out)
	return out.Stream
}

// startedLane is what a start route answers.
type startedLane struct {
	LaneID string `json:"lane_id"`
	Handle string `json:"handle"`
}

// The owner starts a standing stream's coordinator: a lane with the role coordinator and the stream, its brief as its
// opening prompt, recorded on the stream; the supervisor restarts it as the lane's next generation, which keeps the
// stream, and the owner's release lets it go (coordinators.md, "Streams").
func TestAStreamCoordinatorStartsRestartsAndIsReleased(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	p := roleProject(r, "shop", "autonomous", map[string]any{"coordinator_brief": "Ship billing.", "coordinator_prompt": "The project's own prompt."})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "lead": "standing",
		"notes": map[string]any{"root": "shop", "path": "docs/streams/billing.md"}})
	r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}})
	if got := r.do(http.MethodPost, "/v1/projects/shop/streams/web/start", map[string]any{}); got.status != http.StatusBadRequest {
		t.Errorf("start a stream whose lead is none = %d %s", got.status, got.body)
	}

	started := r.do(http.MethodPost, "/v1/projects/shop/streams/billing/start", map[string]any{})
	if started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	var lane startedLane
	started.json(t, &lane)
	s, err := r.st.GetSession(t.Context(), lane.LaneID)
	if err != nil || s.Role != store.RoleCoordinator || deref(s.StreamID) != billing.ID || s.Handle != "shop-billing-coordinator-1" || s.CoordinatorLaneID != nil {
		t.Fatalf("stream coordinator = %+v, %v", s, err)
	}
	project, err := r.st.GetProject(t.Context(), p.ID)
	if err != nil || project.CoordinatorLaneID != nil || s.CoordinatedStream(project) != billing.ID {
		t.Fatalf("it is not scoped to its stream: project %+v, %v", project.CoordinatorLaneID, err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"You are the coordinator of the stream Billing (billing) of the project shop (shop)", "Other sessions reach you at coordinator:shop/billing",
		"## Your stream", "docs/streams/billing.md in shop. Read it first.", "Ship billing.", "the worker sends answer to coordinator:shop/billing",
		"- Work only on this stream's items and paths, and agree with the owning coordinator before touching another stream's paths.",
	} {
		if !strings.Contains(item.Prompt, text) {
			t.Errorf("the opening prompt lacks %q", text)
		}
	}
	if strings.Contains(item.Prompt, "The project's own prompt.") {
		t.Error("the stream's coordinator got the project coordinator's prompt")
	}
	view := r.streamAt("shop", "billing")
	if deref(view.CoordinatorLaneID) != lane.LaneID || view.CoordinatorAdopted || view.State != store.StatePending || view.LiveCoordinator != lane.Handle {
		t.Fatalf("stream = %+v", view)
	}
	if again := r.do(http.MethodPost, "/v1/projects/shop/streams/billing/start", map[string]any{}); again.status != http.StatusBadRequest {
		t.Errorf("a second start while it runs = %d %s", again.status, again.body)
	}

	// The supervisor restarts it; the next generation keeps the stream and its prompt.
	if _, _, err := r.st.EndSession(t.Context(), lane.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the stream's coordinator to be restarted", func() bool {
		s, err := r.st.GetSession(t.Context(), lane.LaneID)
		return err == nil && s.Generation == 2 && s.State == store.StatePending
	})
	s, _ = r.st.GetSession(t.Context(), lane.LaneID)
	if deref(s.StreamID) != billing.ID || s.Role != store.RoleCoordinator {
		t.Fatalf("the restarted generation = %+v", s)
	}

	// Release lets it go without stopping it: it goes back to worker, keeps its stream, and the stream names none.
	r.inPane(lane.LaneID, 4242)
	if got := r.do(http.MethodDelete, "/v1/projects/shop/streams/billing/session", nil); got.status != http.StatusOK {
		t.Fatalf("release = %d %s", got.status, got.body)
	}
	s, _ = r.st.GetSession(t.Context(), lane.LaneID)
	if s.Role != store.RoleWorker || deref(s.StreamID) != billing.ID || s.State == store.StateEnded || s.StopRequestedAt != nil {
		t.Fatalf("released = %+v", s)
	}
	if view := r.streamAt("shop", "billing"); view.CoordinatorLaneID != nil || view.State != "" {
		t.Fatalf("stream after release = %+v", view)
	}
	// Released, the stream can change its lead again.
	if got := r.do(http.MethodPatch, "/v1/projects/shop/streams/billing", map[string]any{"lead": "none"}); got.status != http.StatusOK {
		t.Errorf("a lead change once released = %d %s", got.status, got.body)
	}
}

// With standing_leads_allowed off a stream cannot become standing, and a standing stream gets no new coordinator: Start
// and Adopt refuse, and the supervisor restarts none; a live one keeps running and stays the stream's.
func TestTheSettingKeepsALiveStreamCoordinatorAndStartsNone(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := roleProject(r, "shop", "autonomous", nil)
	if got := r.do(http.MethodPatch, "/v1/projects/shop", map[string]any{"standing_leads_allowed": false}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	if got := r.do(http.MethodPost, "/v1/projects/shop/streams", map[string]any{"name": "Billing", "paths": []string{"a/"}, "lead": "standing"}); got.status != http.StatusBadRequest {
		t.Fatalf("a standing stream with the setting off = %d %s", got.status, got.body)
	}
	r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"a/"}})
	if got := r.do(http.MethodPatch, "/v1/projects/shop/streams/billing", map[string]any{"lead": "standing"}); got.status != http.StatusBadRequest {
		t.Fatalf("a change to standing with the setting off = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/shop", map[string]any{"standing_leads_allowed": true}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	if got := r.do(http.MethodPatch, "/v1/projects/shop/streams/billing", map[string]any{"lead": "standing"}); got.status != http.StatusOK {
		t.Fatalf("a change to standing with the setting on = %d %s", got.status, got.body)
	}
	started := r.do(http.MethodPost, "/v1/projects/shop/streams/billing/start", map[string]any{})
	if started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	var lane startedLane
	started.json(t, &lane)
	r.inPane(lane.LaneID, 4242)

	if got := r.do(http.MethodPatch, "/v1/projects/shop", map[string]any{"standing_leads_allowed": false}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	coordinators.StopSupervisor(r.coord)
	coordinators.SuperviseAll(t.Context(), r.coord)
	if s, _ := r.st.GetSession(t.Context(), lane.LaneID); s.State == store.StateEnded || s.StopRequestedAt != nil || s.Role != store.RoleCoordinator {
		t.Fatalf("turning the setting off touched the live coordinator: %+v", s)
	}
	if view := r.streamAt("shop", "billing"); deref(view.CoordinatorLaneID) != lane.LaneID {
		t.Fatalf("the stream let its live coordinator go: %+v", view)
	}
	row := r.observedRow(100, p.ID)
	worker := alpha.beat(row)[100]
	if got := r.do(http.MethodPut, "/v1/projects/shop/streams/billing/session", map[string]string{"lane_id": worker}); got.status != http.StatusBadRequest {
		t.Errorf("adopt with the setting off = %d %s", got.status, got.body)
	}
	// It ends: the supervisor restarts none, and the owner's start is refused.
	if _, _, err := r.st.EndSession(t.Context(), lane.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	coordinators.SuperviseAll(t.Context(), r.coord)
	if s, _ := r.st.GetSession(t.Context(), lane.LaneID); s.State != store.StateEnded || s.Generation != 1 {
		t.Fatalf("the supervisor restarted it with the setting off: %+v", s)
	}
	if got := r.do(http.MethodPost, "/v1/projects/shop/streams/billing/start", map[string]any{}); got.status != http.StatusBadRequest {
		t.Errorf("start with the setting off = %d %s", got.status, got.body)
	}
}

// The owner adopts a session into a stream's coordinator: its role and stream change in one transaction, the brief
// goes as the owner's message, and the session is the stream's address. A session of another stream, a coordinator
// and a role's session are refused, and the project's coordinator is not adopted from a stream's. An adopted one that
// ends is let go and the owner told once.
func TestAdoptAndReleaseAStreamCoordinator(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "shop", "supervised", nil)
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"a/"}, "lead": "standing"})
	web := r.stream("shop", map[string]any{"name": "Web", "paths": []string{"b/"}})

	lanes := alpha.beat(r.observedRow(100, p.ID), r.observedRow(101, p.ID))
	lane, other := lanes[100], lanes[101]
	if err := r.st.RawExec(t.Context(), "UPDATE sessions SET stream_id = $1 WHERE lane_id = $2", web.ID, other); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPut, "/v1/projects/shop/streams/billing/session", map[string]string{"lane_id": other}); got.status != http.StatusBadRequest {
		t.Errorf("adopt a session of another stream = %d %s", got.status, got.body)
	}
	coord := r.coordinator(alpha, p.ID)
	if got := r.do(http.MethodPut, "/v1/projects/shop/streams/billing/session", map[string]string{"lane_id": coord.LaneID}); got.status != http.StatusBadRequest {
		t.Errorf("adopt a coordinator = %d %s", got.status, got.body)
	}
	brief := r.do(http.MethodGet, "/v1/projects/shop/streams/billing/brief?lane="+lane, nil)
	if brief.status != http.StatusOK || !strings.Contains(string(brief.body), "The owner made this session the coordinator of the stream Billing") {
		t.Fatalf("brief = %d %s", brief.status, brief.body)
	}
	got := r.do(http.MethodPut, "/v1/projects/shop/streams/billing/session", map[string]string{"lane_id": lane, "brief": "You coordinate billing."})
	if got.status != http.StatusOK {
		t.Fatalf("adopt = %d %s", got.status, got.body)
	}
	var adopted struct {
		Stream     coordinators.StreamView `json:"stream"`
		MessageIDs []string                `json:"message_ids"`
	}
	got.json(t, &adopted)
	if !adopted.Stream.CoordinatorAdopted || deref(adopted.Stream.CoordinatorLaneID) != lane || len(adopted.MessageIDs) != 1 {
		t.Fatalf("adopted = %+v", adopted)
	}
	s, _ := r.st.GetSession(t.Context(), lane)
	project, _ := r.st.GetProject(t.Context(), p.ID)
	if s.Role != store.RoleCoordinator || deref(s.StreamID) != billing.ID || s.CoordinatedStream(project) != billing.ID {
		t.Fatalf("adopted session = %+v", s)
	}
	if adopted.Stream.LiveCoordinator != s.Handle {
		t.Errorf("the stream's address answers %q, want %q", adopted.Stream.LiveCoordinator, s.Handle)
	}
	// The project's coordinator is not adopted from a stream's.
	if got := r.do(http.MethodPut, "/v1/projects/shop/coordinator", map[string]string{"lane_id": lane}); got.status != http.StatusBadRequest {
		t.Errorf("adopt a stream's coordinator as the project's = %d %s", got.status, got.body)
	}

	// Release gives it its earlier role back, keeps its stream, and tells it.
	if got := r.do(http.MethodDelete, "/v1/projects/shop/streams/billing/session", nil); got.status != http.StatusOK {
		t.Fatalf("release = %d %s", got.status, got.body)
	}
	if s, _ := r.st.GetSession(t.Context(), lane); s.Role != store.RoleDriven || deref(s.StreamID) != billing.ID {
		t.Fatalf("released = %s %v", s.Role, s.StreamID)
	}
	// Adopted again, then it ends: the console lets it go and tells the owner once.
	if got := r.do(http.MethodPut, "/v1/projects/shop/streams/billing/session", map[string]string{"lane_id": lane}); got.status != http.StatusOK {
		t.Fatalf("adopt again = %d %s", got.status, got.body)
	}
	if _, _, err := r.st.EndSession(t.Context(), lane, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the adopted stream coordinator to be let go and the owner told", func() bool {
		view := r.streamAt("shop", "billing")
		return view.CoordinatorLaneID == nil && r.noticesWith("The coordinator of the stream billing of shop") == 1
	})
	if s, _ := r.st.GetSession(t.Context(), lane); s.Role != store.RoleDriven || s.State != store.StateEnded {
		t.Errorf("ended adopted session = %s %s", s.Role, s.State)
	}
}

// A standing stream's coordinator starts as the project's coordinator does: at the coordinator tier's model and
// effort, recorded as the coordinator tier, when the project names no coordinator_model or coordinator_effort
// (coordinators.md, "The coordinator's tier" and "Streams").
func TestAStreamCoordinatorStartsAtTheCoordinatorTier(t *testing.T) {
	r := newRig(t)
	r.machine("alpha", protocol.FeatureLaunchEffort)
	roleProject(r, "shop", "autonomous", nil)
	r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "lead": "standing"})
	started := r.do(http.MethodPost, "/v1/projects/shop/streams/billing/start", map[string]any{})
	if started.status != http.StatusCreated {
		t.Fatalf("start = %d %s", started.status, started.body)
	}
	var lane startedLane
	started.json(t, &lane)
	s, err := r.st.GetSession(t.Context(), lane.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if item := itemOf(t, s); s.Tier != protocol.TierCoordinator || item.Model != "sonnet" || item.Effort != "medium" {
		t.Fatalf("stream coordinator: tier %q, item %s/%s, want coordinator at sonnet/medium", s.Tier, item.Model, item.Effort)
	}
}
