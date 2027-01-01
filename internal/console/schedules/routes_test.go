package schedules

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Run now runs a schedule once beside its slots, with the gates, on a paused one too, and leaves its next run, its
// last run and its outcome alone; two requests in one millisecond make one run.
func TestRunNow(t *testing.T) {
	r := newRig(t)
	s, w := r.sendSchedule("adhoc", "0 * * * *")
	next := *s.NextRunAt
	got := r.do(http.MethodPost, "/v1/schedules/adhoc/run", nil)
	var out struct {
		Run protocol.ScheduleRun `json:"run"`
	}
	got.json(t, &out)
	if got.status != 200 || out.Run.Trigger != "manual" || out.Run.Outcome != "done" || len(out.Run.MessageIDs) != 1 || out.Run.DueAt != r.clock.Now().UnixMilli() {
		t.Fatalf("run now = %d %s", got.status, got.body)
	}
	if msg, _ := r.st.GetMessage(t.Context(), out.Run.MessageIDs[0]); deref(msg.ToLaneID) != w.LaneID {
		t.Errorf("message to %v", msg.ToLaneID)
	}
	after := r.schedule(s.ID)
	if *after.NextRunAt != next || after.LastRunAt != nil || after.LastOutcome != nil {
		t.Errorf("run now moved the schedule: %+v", after)
	}
	fired := r.events(store.SubjectSchedule, s.ID, protocol.EventScheduleFired)
	if len(fired) != 1 || fired[0].ActorKind != store.ActorOwner || !strings.Contains(string(fired[0].Data), `"trigger": "manual"`) {
		t.Errorf("fired = %+v", fired)
	}

	// Two in one millisecond: one run, both answered with it.
	r.clock.Advance(time.Millisecond)
	var wg sync.WaitGroup
	answers := make([]answer, 2)
	for i := range answers {
		wg.Add(1)
		go func() { defer wg.Done(); answers[i] = r.do(http.MethodPost, "/v1/schedules/adhoc/run", nil) }()
	}
	wg.Wait()
	var a, b struct {
		Run protocol.ScheduleRun `json:"run"`
	}
	answers[0].json(t, &a)
	answers[1].json(t, &b)
	if a.Run.ID == "" || a.Run.ID != b.Run.ID {
		t.Errorf("two runs in a millisecond: %s and %s", answers[0].body, answers[1].body)
	}
	if n := len(r.runs(s.ID)); n != 2 {
		t.Errorf("runs = %d, want 2", n)
	}

	// Beside a slot: the slot fires as well.
	r.clock.Set(time.UnixMilli(next))
	if got := r.do(http.MethodPost, "/v1/schedules/adhoc/run", nil); got.status != 200 {
		t.Fatalf("run now at the slot = %d %s", got.status, got.body)
	}
	runs := r.mustFire(s.ID)
	if len(runs) != 4 || runs[0].Trigger == runs[1].Trigger || runs[0].DueAt != runs[1].DueAt {
		t.Errorf("a manual run beside a slot: %+v", runs[:2])
	}

	// Paused and hands-off: it runs, and the gate skips it; no notice.
	r.clock.Advance(time.Minute)
	r.do(http.MethodPost, "/v1/schedules/adhoc/pause", nil)
	if err := r.st.SetHandsOff(t.Context(), true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	got = r.do(http.MethodPost, "/v1/schedules/adhoc/run", nil)
	got.json(t, &out)
	if out.Run.Outcome != "skipped" || deref(out.Run.Reason) != "hands_off" {
		t.Errorf("run now with hands-off = %s", got.body)
	}
	if r.schedule(s.ID).NextRunAt != nil {
		t.Errorf("run now resumed a paused schedule")
	}
}

// A change of the time zone moves every cron schedule that is not paused to its next slot in the new zone, inside
// the settings transaction; once-schedules keep their instant; a hook that fails rolls the change back.
func TestTimeZoneChangeRecomputesNextRuns(t *testing.T) {
	r := newRig(t)
	if err := r.st.AddUsageMinute(t.Context(), store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: t0.UnixMilli() / 60000 * 60000, InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.RollupUsageDaily(t.Context()); err != nil {
		t.Fatal(err)
	}
	cron, _ := r.sendSchedule("nine", "0 9 * * *")
	once := r.create(map[string]any{"name": "once", "at": "2026-12-24T09:00",
		"action": map[string]any{"kind": "send", "to": "name:x", "body": "x"}})
	paused := r.create(map[string]any{"name": "paused", "cron": "0 9 * * *", "paused": true,
		"action": map[string]any{"kind": "send", "to": "name:x", "body": "x"}})
	if got := r.do(http.MethodPatch, "/v1/settings", map[string]any{"time_zone": "America/New_York"}); got.status != 200 {
		t.Fatalf("settings = %d %s", got.status, got.body)
	}
	ny, _ := time.LoadLocation("America/New_York")
	if got := r.schedule(cron.ID); *got.NextRunAt != time.Date(2026, 12, 22, 9, 0, 0, 0, ny).UnixMilli() {
		t.Errorf("cron next = %v", time.UnixMilli(*got.NextRunAt).In(ny))
	}
	if got := r.schedule(once.ID); *got.NextRunAt != *once.At {
		t.Errorf("once moved")
	}
	if got := r.schedule(paused.ID); got.NextRunAt != nil {
		t.Errorf("paused got a next run")
	}
	if got := r.do(http.MethodGet, protocol.PathSchedules, nil); !strings.Contains(string(got.body), `"time_zone":"America/New_York"`) {
		t.Errorf("list = %s", got.body)
	}

	// A stored expression the hook cannot read fails it: the zone stays.
	if _, err := r.st.CreateSchedule(t.Context(), store.NewSchedule{Name: "broken", Cron: "not cron", Action: json.RawMessage(`{"kind":"send"}`)},
		map[string]any{}, store.OwnerActor(ownerLogin)); err != nil {
		t.Fatal(err)
	}
	before := r.schedule(cron.ID)
	if got := r.do(http.MethodPatch, "/v1/settings", map[string]any{"time_zone": "Europe/London"}); got.status < 400 {
		t.Fatalf("a failing hook = %d %s", got.status, got.body)
	}
	settings, _ := r.st.GetSettings(t.Context())
	if settings.TimeZone != "America/New_York" || *r.schedule(cron.ID).NextRunAt != *before.NextRunAt {
		t.Errorf("a failed hook left zone %s", settings.TimeZone)
	}
}

// Every changing route needs the owner's browser session; the machine routes only read, without bodies and
// prompts; no machine route changes a schedule.
func TestAccess(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	r.project("lyra", nil)
	s := r.create(map[string]any{"name": "secret", "cron": "@daily", "action": launchAction("beta", "lyra", map[string]any{"prompt": "the plan is secret"})})
	for _, c := range []struct{ method, path string }{
		{"POST", "/v1/schedules"}, {"PATCH", "/v1/schedules/secret"}, {"POST", "/v1/schedules/secret/pause"},
		{"POST", "/v1/schedules/secret/resume"}, {"POST", "/v1/schedules/secret/run"}, {"DELETE", "/v1/schedules/secret"},
		{"GET", "/v1/schedules"},
	} {
		if got := r.call(c.method, c.path, map[string]any{}, false); got.status != http.StatusUnauthorized {
			t.Errorf("%s %s without a session = %d", c.method, c.path, got.status)
		}
	}
	list, err := beta.client.Schedules(t.Context(), beta.epoch)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list)
	if len(list.Schedules) != 1 || strings.Contains(string(raw), "secret\"") && strings.Contains(string(raw), "the plan is secret") || list.Schedules[0].Action["prompt_bytes"] != float64(18) {
		t.Errorf("machine list = %s", raw)
	}
	one, err := beta.client.Schedule(t.Context(), beta.epoch, "secret", 5)
	if err != nil || one.Schedule.ID != s.ID || one.Schedule.Action["prompt"] != nil {
		t.Errorf("machine show = %+v %v", one, err)
	}
	for _, method := range []string{"POST", "PATCH", "DELETE", "PUT"} {
		req, _ := http.NewRequestWithContext(t.Context(), method, r.srv.URL+"/v1/machines/"+beta.id+"/schedules/secret", strings.NewReader("{}"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Errorf("%s on the machine route = %d", method, resp.StatusCode)
		}
	}
}

// Archiving a project pauses the schedules whose action names it; revoking a machine pauses its launch and resume
// schedules; each with schedule.paused by the system and its reason.
func TestArchiveAndRevokePauseSchedules(t *testing.T) {
	r := newRig(t)
	beta := r.machine("beta")
	other := r.machine("other")
	p := r.project("lyra", nil)
	r.project("vega", nil)
	w := r.end(r.launched(beta, p.ID, store.RoleWorker, "w"), "psid")
	launch := r.create(map[string]any{"name": "launch", "cron": "@daily", "action": launchAction("beta", "lyra", nil)})
	launchVega := r.create(map[string]any{"name": "launch-vega", "cron": "@daily", "action": launchAction("other", "vega", nil)})
	coord := r.create(map[string]any{"name": "coord", "cron": "@daily", "action": map[string]any{"kind": "coordinator", "project": "lyra"}})
	send := r.create(map[string]any{"name": "send", "cron": "@daily", "action": map[string]any{"kind": "send", "to": "coordinator:lyra", "body": "hi"}})
	resume := r.create(map[string]any{"name": "resume", "cron": "@daily", "action": map[string]any{"kind": "resume", "lane": "lane:" + w.LaneID}})

	if err := r.st.ArchiveProject(t.Context(), p.ID, ownerLogin); err != nil {
		t.Fatal(err)
	}
	for _, s := range []scheduleView{launch, coord, send, resume} {
		got := r.schedule(s.ID)
		ev := r.events(store.SubjectSchedule, s.ID, protocol.EventSchedulePaused)
		if !got.Paused || got.NextRunAt != nil || len(ev) != 1 || ev[0].ActorKind != store.ActorSystem || !strings.Contains(string(ev[0].Data), "project_archived") {
			t.Errorf("%s after the archive: paused %v, events %+v", s.Name, got.Paused, ev)
		}
	}
	if r.schedule(launchVega.ID).Paused {
		t.Errorf("another project's schedule was paused")
	}
	if err := r.st.RevokeMachine(t.Context(), other.id, ownerLogin); err != nil {
		t.Fatal(err)
	}
	ev := r.events(store.SubjectSchedule, launchVega.ID, protocol.EventSchedulePaused)
	if !r.schedule(launchVega.ID).Paused || len(ev) != 1 || !strings.Contains(string(ev[0].Data), "machine_revoked") {
		t.Errorf("after the revoke: %+v", ev)
	}
}

// The owner's routes: preview reads no table, a name in use is 409, a change records a prompt as its size, the
// kind cannot change, delete takes the runs, and the runs page with a cursor.
func TestOwnerRoutes(t *testing.T) {
	r := newRig(t)
	got := r.do(http.MethodPost, "/v1/schedules/preview", map[string]any{"cron": "30 22 * * 1-5"})
	var preview struct {
		TimeZone   string  `json:"time_zone"`
		TimingText string  `json:"timing_text"`
		Next       []int64 `json:"next"`
	}
	got.json(t, &preview)
	if preview.TimeZone != "Europe/Paris" || preview.TimingText != "At 22:30, Monday through Friday" || len(preview.Next) != 5 ||
		preview.Next[0] != paris(t, "2026-12-21T22:30").UnixMilli() || preview.Next[4] != paris(t, "2026-12-25T22:30").UnixMilli() {
		t.Errorf("preview = %s", got.body)
	}
	if got := r.do(http.MethodPost, "/v1/schedules/preview", map[string]any{"cron": "@every 1h"}); got.code() != "invalid" {
		t.Errorf("preview of @every = %s", got.body)
	}

	s, _ := r.sendSchedule("first", "*/5 * * * *")
	if got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "first", "cron": "@daily",
		"action": map[string]any{"kind": "send", "to": "name:x", "body": "x"}}); got.status != 409 || got.code() != "name_taken" {
		t.Errorf("a name in use = %d %s", got.status, got.body)
	}
	if got := r.do(http.MethodPost, protocol.PathSchedules, map[string]any{"name": "Bad Name", "cron": "@daily",
		"action": map[string]any{"kind": "send", "to": "name:x", "body": "x"}}); got.code() != "invalid" {
		t.Errorf("a bad name = %s", got.body)
	}
	if got := r.do(http.MethodPatch, "/v1/schedules/first", map[string]any{"name": "renamed", "action": map[string]any{"body": "a secret body"}}); got.status != 200 {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	updated := r.events(store.SubjectSchedule, s.ID, protocol.EventScheduleUpdated)
	if len(updated) != 1 || strings.Contains(string(updated[0].Data), "secret") || !strings.Contains(string(updated[0].Data), `"body_bytes": 13`) ||
		!strings.Contains(string(updated[0].Data), `"name": "renamed"`) {
		t.Errorf("schedule.updated = %+v", updated)
	}
	created := r.events(store.SubjectSchedule, s.ID, protocol.EventScheduleCreated)
	if len(created) != 1 || strings.Contains(string(created[0].Data), "ping") {
		t.Errorf("schedule.created = %s", created[0].Data)
	}
	if got := r.do(http.MethodPatch, "/v1/schedules/renamed", map[string]any{"action": map[string]any{"kind": "launch"}}); got.code() != "invalid" {
		t.Errorf("a change of kind = %s", got.body)
	}
	// A patch that changes nothing writes nothing.
	r.do(http.MethodPatch, "/v1/schedules/renamed", map[string]any{"name": "renamed"})
	if n := len(r.events(store.SubjectSchedule, s.ID, protocol.EventScheduleUpdated)); n != 1 {
		t.Errorf("an empty patch wrote %d events", n)
	}

	// Runs: a page and the next.
	for range 5 {
		r.fireNext(s.ID)
	}
	got = r.do(http.MethodGet, "/v1/schedules/renamed/runs?limit=3", nil)
	var page protocol.ScheduleRuns
	got.json(t, &page)
	if len(page.Runs) != 3 || page.Next == "" {
		t.Fatalf("page 1 = %s", got.body)
	}
	got = r.do(http.MethodGet, "/v1/schedules/renamed/runs?limit=3&cursor="+page.Next, nil)
	var page2 protocol.ScheduleRuns
	got.json(t, &page2)
	if len(page2.Runs) != 2 || page2.Next != "" || page2.Runs[0].DueAt >= page.Runs[2].DueAt {
		t.Errorf("page 2 = %s", got.body)
	}
	var detail struct {
		Schedule scheduleView           `json:"schedule"`
		Runs     []protocol.ScheduleRun `json:"runs"`
	}
	r.do(http.MethodGet, "/v1/schedules/"+s.ID, nil).json(t, &detail)
	if detail.Schedule.Name != "renamed" || len(detail.Runs) != 5 || deref(detail.Schedule.LastOutcome) != "done" {
		t.Errorf("detail = %+v", detail)
	}

	if got := r.do(http.MethodDelete, "/v1/schedules/renamed", nil); got.status != 200 || !strings.Contains(string(got.body), s.ID) {
		t.Fatalf("delete = %d %s", got.status, got.body)
	}
	if runs := r.runs(s.ID); len(runs) != 0 {
		t.Errorf("delete left %d runs", len(runs))
	}
	if deleted := r.events(store.SubjectSchedule, s.ID, protocol.EventScheduleDeleted); len(deleted) != 1 || !strings.Contains(string(deleted[0].Data), "renamed") {
		t.Errorf("schedule.deleted = %+v", deleted)
	}
	if got := r.do(http.MethodGet, "/v1/schedules/renamed", nil); got.status != 404 {
		t.Errorf("after delete = %d", got.status)
	}
}

// Retention deletes runs past 90 days and beyond the newest 1,000 of a schedule.
func TestRetentionOfRuns(t *testing.T) {
	r := newRig(t)
	s, _ := r.sendSchedule("many", "* * * * *")
	// 1,200 old missed slots and the one that fires.
	first := time.UnixMilli(*s.NextRunAt)
	r.clock.Set(first.Add(1200 * time.Minute))
	if n := len(r.mustFire(s.ID)); n != 1002 {
		t.Fatalf("runs = %d", n)
	}
	// Another firing adds 999 more, within the cap.
	r.clock.Advance(999 * time.Minute)
	if n := len(r.mustFire(s.ID)); n != 2001 {
		t.Fatalf("runs = %d", n)
	}
	if _, err := r.st.RunRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	runs := r.runs(s.ID)
	if len(runs) != store.ScheduleRunsKept || runs[0].DueAt != r.clock.Now().UnixMilli() {
		t.Errorf("after retention: %d runs, newest %d", len(runs), runs[0].DueAt)
	}
	r.clock.Advance(91 * 24 * time.Hour)
	if _, err := r.st.RunRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	if runs := r.runs(s.ID); len(runs) != 0 {
		t.Errorf("runs past 90 days: %d", len(runs))
	}
}

// A PATCH decides whether anything changes on the row it writes: a change committed between its request and its
// transaction is not hidden by a no-change check against an older read (schedules.md, "Routes").
func TestPatchChecksNoChangeOnTheLockedRow(t *testing.T) {
	r := newRig(t)
	r.sendSchedule("nine", "0 9 * * *")
	r.sched.beforePatchTx = func() {
		// Another owner request commits first: the schedule now runs at 09:30.
		next := time.UnixMilli(*r.schedule(r.byName("nine")).NextRunAt).Add(30 * time.Minute).UnixMilli()
		if _, err := r.st.UpdateSchedule(t.Context(), r.byName("nine"), store.ScheduleUpdate{Timing: true, Cron: "30 9 * * *", Next: func(store.Schedule, *time.Location) (*int64, error) { return &next, nil }},
			map[string]any{"cron": "30 9 * * *"}, store.OwnerActor(ownerLogin)); err != nil {
			t.Error(err)
		}
	}
	// The request asks for the expression the schedule had when it was made: it changes the row as it is now.
	if got := r.do(http.MethodPatch, "/v1/schedules/nine", map[string]any{"cron": "0 9 * * *"}); got.status != 200 {
		t.Fatalf("patch = %d %s", got.status, got.body)
	}
	if s := r.schedule(r.byName("nine")); s.Cron == nil || *s.Cron != "0 9 * * *" {
		t.Errorf("cron = %q, want 0 9 * * *", deref(s.Cron))
	}
}
