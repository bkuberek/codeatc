package console_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// sessionSubagents reads a session's subagent_list through the owner's API.
func sessionSubagents(t *testing.T, h *harness, lane string) []any {
	t.Helper()
	view := h.owner().get("/v1/sessions/" + lane)
	if view.StatusCode != 200 {
		t.Fatalf("session detail: %d", view.StatusCode)
	}
	var body map[string]any
	view.json(t, &body)
	list, ok := body["session"].(map[string]any)["subagent_list"].([]any)
	if !ok {
		t.Fatalf("subagent_list = %v", body["session"].(map[string]any)["subagent_list"])
	}
	return list
}

// A row's subagent_list is stored with the session and served in its view; the same list again writes nothing, and
// the final row leaves none active (session-discovery.md, "Subagents").
func TestASessionKeepsItsSubagents(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	row := h.row(100)
	lane := d.mustBeat(report(), []protocol.SessionRow{row}).Lanes[0].LaneID
	row.LaneID = protocol.NullString(lane)
	if list := sessionSubagents(t, h, lane); len(list) != 0 {
		t.Fatalf("a session without subagents lists %v", list)
	}

	h.clock.Advance(time.Minute)
	row.Subagents = 2
	row.SubagentList = []protocol.Subagent{
		{ID: "a1", Type: "Explore", Task: "Find the radar tests", StartedAt: h.nowMs() - 60_000, LastActivityAt: h.nowMs(), Active: true},
		{ID: "b2", Type: "general-purpose", Task: "Read the spec", StartedAt: h.nowMs() - 300_000, LastActivityAt: h.nowMs() - 120_000},
	}
	d.mustBeat(nil, []protocol.SessionRow{row})
	list := sessionSubagents(t, h, lane)
	if len(list) != 2 {
		t.Fatalf("subagent_list = %v", list)
	}
	first := list[0].(map[string]any)
	if first["id"] != "a1" || first["type"] != "Explore" || first["task"] != "Find the radar tests" || first["active"] != true ||
		first["started_at"] != float64(h.nowMs()-60_000) {
		t.Errorf("first = %v", first)
	}

	h.clock.Advance(time.Minute)
	before, _ := h.st.GetSession(h.ctx(), lane)
	d.mustBeat(nil, []protocol.SessionRow{row})
	if after, _ := h.st.GetSession(h.ctx(), lane); after.UpdatedAt != before.UpdatedAt {
		t.Error("the same subagent_list rewrote the session")
	}

	ended := row
	ended.State, ended.StateAt = protocol.StateEnded, h.nowMs()
	ended.SubagentList = []protocol.Subagent{row.SubagentList[0], row.SubagentList[1]}
	ended.SubagentList[0].Active = false
	d.upload(d.event(protocol.EventSessionEnded, lane, 1, protocol.SessionEnded{SessionRow: ended,
		SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndProcessGone}}))
	for _, s := range sessionSubagents(t, h, lane) {
		if s.(map[string]any)["active"] != false {
			t.Errorf("an ended session lists an active subagent: %v", s)
		}
	}
}
