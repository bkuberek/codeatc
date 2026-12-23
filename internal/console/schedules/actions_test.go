package schedules

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A send to a handle is stored as the handle's lane, so a rename cannot point it at another session: the prompt
// still reaches the lane, as the owner's message with the schedule's ID, and atcd's desired state names the
// schedule for the wrapper line.
func TestSendToAHandleKeepsItsLaneAcrossARename(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", nil)
	w := r.launched(beta, p.ID, store.RoleWorker, "reviewer")
	s := r.create(map[string]any{"name": "nightly-review", "cron": "30 22 * * 1-5",
		"action": map[string]any{"kind": "send", "to": w.Handle, "body": "Review today's pull requests."}})
	if s.Action["to"] != "lane:"+w.LaneID || s.Action["to_handle"] != w.Handle || s.Action["message_kind"] != "instruction" {
		t.Fatalf("stored action = %v", s.Action)
	}
	if s.TimingText != "At 22:30, Monday through Friday" || s.TimeZone != "Europe/Paris" {
		t.Errorf("timing = %q in %q", s.TimingText, s.TimeZone)
	}
	if want := paris(t, "2026-12-21T22:30").UnixMilli(); s.NextRunAt == nil || *s.NextRunAt != want {
		t.Fatalf("next_run_at = %v, want %d", s.NextRunAt, want)
	}

	// Another session takes the old handle after a rename: the schedule still reaches its lane.
	if _, _, err := r.st.SetHandle(t.Context(), w.LaneID, "renamed", store.OwnerActor(ownerLogin)); err != nil {
		t.Fatal(err)
	}
	other := r.launched(beta, p.ID, store.RoleWorker, w.Handle)
	if other.Handle != w.Handle {
		t.Fatalf("the other session's handle = %s", other.Handle)
	}
	r.clock.Set(paris(t, "2026-12-21T22:31"))
	runs := r.mustFire(s.ID)
	if len(runs) != 1 || runs[0].Outcome != protocol.RunDone || runs[0].MessageIDs == nil {
		t.Fatalf("runs = %+v", runs)
	}
	var ids []string
	_ = json.Unmarshal([]byte(*runs[0].MessageIDs), &ids)
	msg, err := r.st.GetMessage(t.Context(), ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if deref(msg.ToLaneID) != w.LaneID || msg.FromKind != store.FromOwner || deref(msg.ScheduleID) != s.ID {
		t.Errorf("message to %s from %s schedule %v", deref(msg.ToLaneID), msg.FromKind, msg.ScheduleID)
	}
	desired, err := beta.client.Desired(t.Context(), beta.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range desired.Messages {
		if item.ID == msg.ID {
			found = item.Schedule == "nightly-review" && item.From.Kind == protocol.FromOwner
		}
	}
	if !found {
		t.Errorf("desired state has no message %s from the owner naming the schedule: %+v", msg.ID, desired.Messages)
	}
	fired := r.fired(s.ID)
	if len(fired) != 1 || fired[0].Action != "send" || fired[0].Outcome != "done" || len(fired[0].MessageIDs) != 1 || fired[0].LateMs != time.Minute.Milliseconds() {
		t.Errorf("schedule.fired = %+v", fired)
	}
	// The next slot is the next weekday at 22:30.
	got := r.schedule(s.ID)
	if want := paris(t, "2026-12-22T22:30").UnixMilli(); got.NextRunAt == nil || *got.NextRunAt != want || deref(got.LastOutcome) != "done" {
		t.Errorf("after the firing: next %v, last %v %v", got.NextRunAt, got.LastRunAt, got.LastOutcome)
	}
}

// The other addresses: coordinator:<slug> through the project's ID, name: at the firing, and lane:.
func TestSendToEachAddress(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", nil)
	coord := r.launched(beta, p.ID, store.RoleCoordinator, "")
	if err := r.st.SetProjectCoordinator(t.Context(), p.ID, coord.LaneID, false, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	w := r.launched(beta, p.ID, store.RoleWorker, "builder")
	for _, c := range []struct{ to, lane string }{
		{"coordinator:lyra", coord.LaneID}, {"lane:" + w.LaneID, w.LaneID}, {"name:builder", w.LaneID},
	} {
		s := r.create(map[string]any{"name": "to-" + strings.ReplaceAll(strings.Split(c.to, ":")[0], "_", "-"), "cron": "@hourly",
			"action": map[string]any{"kind": "send", "to": c.to, "body": "hello", "message_kind": "notice"}})
		r.clock.Set(time.UnixMilli(*s.NextRunAt))
		runs := r.mustFire(s.ID)
		var ids []string
		_ = json.Unmarshal([]byte(deref(runs[0].MessageIDs)), &ids)
		if runs[0].Outcome != "done" || len(ids) != 1 {
			t.Fatalf("%s: run = %+v", c.to, runs[0])
		}
		msg, _ := r.st.GetMessage(t.Context(), ids[0])
		if deref(msg.ToLaneID) != c.lane || msg.Kind != "notice" {
			t.Errorf("%s: message to %s kind %s", c.to, deref(msg.ToLaneID), msg.Kind)
		}
	}
}

// The stored checks of a send: the owner and project: are refused, an unknown handle is 404, an ended one 409.
func TestSendIsCheckedWhenStored(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	p := r.project("lyra", nil)
	ended := r.end(r.launched(beta, p.ID, store.RoleWorker, "gone"), "")
	for _, c := range []struct {
		to     any
		status int
		code   string
	}{
		{"owner", 400, "invalid"}, {"project:lyra", 400, "invalid"}, {"nobody-here", 404, "not_found"},
		{ended.Handle, 409, "lane_ended"}, {"coordinator:nope", 404, "not_found"}, {"lane:" + ended.LaneID, 409, "lane_ended"},
	} {
		got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "x", "cron": "@daily",
			"action": map[string]any{"kind": "send", "to": c.to, "body": "hi"}})
		if got.status != c.status || got.code() != c.code {
			t.Errorf("to %v = %d %s, want %d %s", c.to, got.status, got.body, c.status, c.code)
		}
	}
	got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "x", "cron": "@daily",
		"action": map[string]any{"kind": "send", "to": "name:x", "body": strings.Repeat("a", 8193)}})
	if got.status != 413 && got.code() != "too_large" {
		t.Errorf("a long body = %d %s", got.status, got.body)
	}
	got = r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "x", "cron": "@daily",
		"action": map[string]any{"kind": "send", "to": "name:x", "body": "hi", "to_handle": "forged"}})
	if got.code() != "invalid" {
		t.Errorf("a derived field from the owner = %d %s", got.status, got.body)
	}
}
