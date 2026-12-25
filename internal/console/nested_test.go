package console_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestNestedSessionInheritsProjectAndKeepsParent(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	parent, _ := startedClaude(h, d)
	project, err := h.st.CreateProject(h.ctx(), store.NewProject{Slug: "example", Name: "Example", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.st.UpdateSession(h.ctx(), parent.LaneID, store.SessionUpdate{ProjectID: &project.ID}); err != nil {
		t.Fatal(err)
	}
	child := h.row(5000)
	child.ParentLaneID, child.CWD = parent.LaneID, "/tmp/disposable"
	child.State, child.StateReason, child.StateSource, child.StateAt = protocol.StateIdle, "no_transcript", protocol.SourceProcess, h.nowMs()+5
	reply := d.upload(d.event(protocol.EventSessionUpdated, "", 0, child))
	if len(reply.Rejected) != 0 || len(reply.Lanes) != 1 {
		t.Fatalf("child was not accepted: %+v", reply)
	}
	lane := reply.Lanes[0].LaneID
	s, err := h.st.GetSession(h.ctx(), lane)
	if err != nil || deref(s.ParentLaneID) != parent.LaneID || deref(s.ProjectID) != project.ID || s.Kind != store.KindObserved {
		t.Fatalf("parent attribution failed: %v", err)
	}
	// Even if adopted as a coordinator or assigned a role later, nesting excludes it from caps.
	if err := h.st.RawExec(h.ctx(), "UPDATE sessions SET role = 'worker' WHERE lane_id = $1", lane); err != nil {
		t.Fatal(err)
	}
	if n, err := h.st.CountSessions(h.ctx(), store.SessionFilter{MachineID: d.machineID, Live: true, CapCounted: true}); err != nil || n != 1 {
		t.Fatalf("worker cap count %d: %v", n, err)
	}
	child.LaneID, child.ParentLaneID, child.ProjectID = protocol.NullString(lane), "", ""
	child.StateReason, child.StateSource, child.StateAt = "", protocol.SourceRegistry, h.nowMs()+10
	d.mustBeat(nil, []protocol.SessionRow{child})
	s, err = h.st.GetSession(h.ctx(), lane)
	if err != nil || deref(s.ParentLaneID) != parent.LaneID || deref(s.ProjectID) != project.ID || deref(s.StateReason) != "" {
		t.Fatal("heartbeat lost the parent/project or kept the no-transcript diagnostic")
	}
	view := h.owner().get("/v1/sessions/" + lane)
	if view.StatusCode != 200 {
		t.Fatalf("session detail: %d", view.StatusCode)
	}
	var body map[string]any
	view.json(t, &body)
	session := body["session"].(map[string]any)
	if session["parent_lane_id"] != parent.LaneID || session["parent_handle"] != parent.Handle {
		t.Fatal("owner API lost parent fields")
	}
}

func TestNestedSessionRejectsParentFromAnotherMachine(t *testing.T) {
	h := newHarness(t)
	alpha, beta := h.joined("alpha"), h.joined("beta")
	parent, _ := startedClaude(h, alpha)
	child := h.row(5000)
	child.ParentLaneID = parent.LaneID
	reply := beta.upload(beta.event(protocol.EventSessionUpdated, "", 0, child))
	if len(reply.Lanes) != 1 || len(reply.Rejected) != 0 {
		t.Fatalf("ordinary discovery failed: %+v", reply)
	}
	s, err := h.st.GetSession(h.ctx(), reply.Lanes[0].LaneID)
	if err != nil || s.ParentLaneID != nil {
		t.Fatal("cross-machine parent was accepted")
	}
}

func TestNestedSessionKeepsCWDProjectWhenParentHasNone(t *testing.T) {
	h := newHarness(t)
	d := h.joined("alpha")
	parent, _ := startedClaude(h, d)
	project, err := h.st.CreateProject(h.ctx(), store.NewProject{Slug: "example", Name: "Example", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo.git"}}}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.RawExec(h.ctx(), "UPDATE sessions SET project_id = NULL WHERE lane_id = $1", parent.LaneID); err != nil {
		t.Fatal(err)
	}
	child := h.row(5000)
	child.ParentLaneID, child.ProjectID = parent.LaneID, project.ID
	reply := d.upload(d.event(protocol.EventSessionUpdated, "", 0, child))
	if len(reply.Rejected) != 0 || len(reply.Lanes) != 1 {
		t.Fatalf("discovery failed: %+v", reply)
	}
	lane := reply.Lanes[0].LaneID
	check := func() {
		s, err := h.st.GetSession(h.ctx(), lane)
		if err != nil || deref(s.ParentLaneID) != parent.LaneID || deref(s.ProjectID) != project.ID {
			t.Fatalf("lost cwd project or parent: %+v, %v", s, err)
		}
	}
	check()
	child.LaneID = protocol.NullString(lane)
	d.mustBeat(nil, []protocol.SessionRow{child})
	check()
}
