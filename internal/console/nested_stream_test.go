package console_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A nested session takes its parent's stream with its parent's project, at discovery (checked alone, without the
// heartbeat's patch that follows it) and at a later heartbeat once the parent has one, a nested coordinator takes
// none, and the owner's view names it (session-discovery.md, "Nested sessions").
func TestNestedSessionTakesItsParentsStream(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	parent, _ := startedClaude(h, d)
	project, err := h.st.CreateProject(h.ctx(), store.NewProject{Slug: "shop", Name: "Shop", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	billing, err := h.st.CreateStream(h.ctx(), project.ID, store.NewStream{Name: "Billing", Paths: []string{"services/api/billing/"}}, store.OwnerActor("owner"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.st.UpdateSession(h.ctx(), parent.LaneID, store.SessionUpdate{ProjectID: &project.ID}); err != nil {
		t.Fatal(err)
	}

	// Discovered while the parent has no stream: none.
	early := h.row(5000)
	early.ParentLaneID, early.CWD = parent.LaneID, "/tmp/disposable"
	reply := d.upload(d.event(protocol.EventSessionUpdated, "", 0, early))
	if len(reply.Rejected) != 0 || len(reply.Lanes) != 1 {
		t.Fatalf("child was not accepted: %+v", reply)
	}
	earlyLane := reply.Lanes[0].LaneID
	if s, _ := h.st.GetSession(h.ctx(), earlyLane); s.StreamID != nil {
		t.Fatalf("a child of a parent without a stream has %v", s.StreamID)
	}
	// A second early child the owner makes a coordinator: a coordinator nested under another session takes none.
	nestedCoord := h.row(5002)
	nestedCoord.ParentLaneID, nestedCoord.CWD = parent.LaneID, "/tmp/disposable"
	reply = d.upload(d.event(protocol.EventSessionUpdated, "", 0, nestedCoord))
	coordLane := ""
	for _, l := range reply.Lanes {
		if l.PID == 5002 {
			coordLane = l.LaneID
		}
	}
	if len(reply.Rejected) != 0 || coordLane == "" {
		t.Fatalf("the nested coordinator was not accepted: %+v", reply)
	}
	if err := h.st.RawExec(h.ctx(), "UPDATE sessions SET role = $2 WHERE lane_id = $1", coordLane, store.RoleCoordinator); err != nil {
		t.Fatal(err)
	}

	if err := h.st.RawExec(h.ctx(), "UPDATE sessions SET stream_id = $2 WHERE lane_id = $1", parent.LaneID, billing.ID); err != nil {
		t.Fatal(err)
	}
	late := h.row(5001)
	late.ParentLaneID, late.CWD = parent.LaneID, "/tmp/disposable"
	reply = d.upload(d.event(protocol.EventSessionUpdated, "", 0, late))
	lateLane := ""
	for _, l := range reply.Lanes {
		if l.PID == 5001 {
			lateLane = l.LaneID
		}
	}
	if len(reply.Rejected) != 0 || lateLane == "" {
		t.Fatalf("second child was not accepted: %+v", reply)
	}
	if s, _ := h.st.GetSession(h.ctx(), lateLane); deref(s.StreamID) != billing.ID || deref(s.ProjectID) != project.ID {
		t.Fatalf("a child discovered under a parent with a stream = stream %v project %v", s.StreamID, s.ProjectID)
	}
	// Discovery alone, without the heartbeat's patch that follows it in an upload, stores the parent's stream.
	alone := h.row(5003)
	alone.ParentLaneID, alone.CWD = parent.LaneID, "/tmp/disposable"
	discovered, err := console.DiscoverRow(h.ctx(), h.con, d.machineID, alone)
	if err != nil || deref(discovered.StreamID) != billing.ID || deref(discovered.ProjectID) != project.ID {
		t.Fatalf("discovery alone = stream %v project %v, %v", discovered.StreamID, discovered.ProjectID, err)
	}

	// The earlier child takes the stream at its next heartbeat.
	early.LaneID, early.ParentLaneID = protocol.NullString(earlyLane), ""
	early.StateSource, early.StateAt = protocol.SourceRegistry, h.nowMs()+10
	d.mustBeat(nil, []protocol.SessionRow{early})
	if s, _ := h.st.GetSession(h.ctx(), earlyLane); deref(s.StreamID) != billing.ID {
		t.Fatalf("the earlier child after a heartbeat = %v", s.StreamID)
	}
	nestedCoord.LaneID, nestedCoord.ParentLaneID = protocol.NullString(coordLane), ""
	nestedCoord.StateSource, nestedCoord.StateAt = protocol.SourceRegistry, h.nowMs()+10
	d.mustBeat(nil, []protocol.SessionRow{nestedCoord})
	if s, _ := h.st.GetSession(h.ctx(), coordLane); s.StreamID != nil {
		t.Fatalf("the nested coordinator after a heartbeat = %v", s.StreamID)
	}
	var body struct {
		Session struct {
			Stream *struct {
				ID   string `json:"id"`
				Slug string `json:"slug"`
			} `json:"stream"`
		} `json:"session"`
	}
	h.owner().get("/v1/sessions/"+earlyLane).json(t, &body)
	if body.Session.Stream == nil || body.Session.Stream.ID != billing.ID || body.Session.Stream.Slug != "billing" {
		t.Fatalf("the owner's view of the child's stream = %+v", body.Session.Stream)
	}
}
