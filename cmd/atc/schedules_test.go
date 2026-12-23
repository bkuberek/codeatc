package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// scheduleLabd is an atcd's local socket that answers the schedule routes, over a real Unix socket, and keeps what it
// was asked. It has no other route: a request for any other is the router's plain 404.
type scheduleLabd struct {
	mu       sync.Mutex
	requests []string // "GET /v1/schedules/x?runs=5"
	list     protocol.ScheduleList
	detail   protocol.ScheduleDetail
}

func ptr[T any](v T) *T { return &v }

const (
	nightlyID = "01JG2000000000000000000001"
	onceID    = "01JG2000000000000000000002"
	launchID  = "01JG2000000000000000000003"
	coordID   = "01JG2000000000000000000004"
	resumeID  = "01JG2000000000000000000005"
)

func sampleSchedules() []protocol.Schedule {
	// 2025-12-21 03:30 UTC is 22:30 the evening before in New York.
	next := time.Date(2025, time.December, 22, 3, 30, 0, 0, time.UTC).UnixMilli()
	last := time.Date(2025, time.December, 20, 3, 30, 0, 0, time.UTC).UnixMilli()
	at := time.Date(2026, time.December, 24, 14, 0, 0, 0, time.UTC).UnixMilli()
	return []protocol.Schedule{
		{
			ID: nightlyID, Name: "nightly-review", Cron: ptr("30 22 * * 1-5"), TimeZone: "America/New_York",
			TimingText: "At 22:30, Monday through Friday", NextRunAt: &next, LastRunAt: &last, LastOutcome: ptr(protocol.RunDone),
			Action: map[string]any{"kind": "send", "to": "lane:01JFLANE0000000000000000AA", "to_handle": "codeatc-worker-3", "body_bytes": float64(120)},
		},
		{
			ID: onceID, Name: "christmas-eve", At: &at, TimeZone: "America/New_York", TimingText: "Once, on December 24 at 09:00", Paused: true,
			Action: map[string]any{"kind": "send", "to": "coordinator:codeatc", "body_bytes": float64(40)},
		},
		{
			ID: launchID, Name: "morning-launch", Cron: ptr("0 9 * * *"), TimeZone: "America/New_York", TimingText: "At 09:00", NextRunAt: &next,
			LastOutcome: ptr(protocol.RunSkipped),
			Action: map[string]any{"kind": "launch", "machine": "01JE4", "machine_name": "beta", "project": "01JE0", "project_slug": "codeatc",
				"provider": "codex", "mode": "worktree", "prompt_bytes": float64(900)},
		},
		{
			ID: coordID, Name: "wake-coordinator", Cron: ptr("0 8 * * 1"), TimeZone: "America/New_York", TimingText: "At 08:00, only on Monday", NextRunAt: &next,
			Action: map[string]any{"kind": "coordinator", "project": "01JE0", "project_slug": "codeatc", "if_running": "skip", "prompt_bytes": float64(10)},
		},
		{
			ID: resumeID, Name: "resume-twelve", Cron: ptr("0 7 * * *"), TimeZone: "America/New_York", TimingText: "At 07:00", NextRunAt: &next,
			Action: map[string]any{"kind": "resume", "lane_id": "01JFLANE0000000000000000BB", "handle": "codeatc-worker-12", "if_running": "skip"},
		},
	}
}

func startScheduleLabd(t *testing.T) *scheduleLabd {
	t.Helper()
	paths := stateDir(t)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	schedules := sampleSchedules()
	fired := time.Date(2025, time.December, 20, 3, 30, 1, 0, time.UTC).UnixMilli()
	due := time.Date(2025, time.December, 20, 3, 30, 0, 0, time.UTC).UnixMilli()
	f := &scheduleLabd{
		list: protocol.ScheduleList{Schedules: schedules, TimeZone: "America/New_York"},
		detail: protocol.ScheduleDetail{Schedule: schedules[0], Runs: []protocol.ScheduleRun{
			{ID: "01JG5000000000000000000001", ScheduleID: nightlyID, Trigger: protocol.TriggerSchedule, DueAt: due, FiredAt: fired, Outcome: protocol.RunDone,
				MessageIDs: []string{"01JG4000000000000000000001"}},
			{ID: "01JG5000000000000000000002", ScheduleID: nightlyID, Trigger: protocol.TriggerManual, DueAt: due, FiredAt: fired, Outcome: protocol.RunSkipped,
				Reason: ptr(protocol.SkipHandsOff), Detail: ptr("hands-off is on")},
			{ID: "01JG5000000000000000000003", ScheduleID: nightlyID, Trigger: protocol.TriggerSchedule, DueAt: due, FiredAt: fired, Outcome: protocol.RunFailed,
				Reason: ptr(protocol.CodeNotFound), Detail: ptr("no session"), LaneID: ptr("01JFLANE0000000000000000AA"), LaunchID: ptr("01JG6000000000000000000001")},
		}},
	}
	mux := http.NewServeMux()
	record := func(r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		line := r.Method + " " + r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			line += "?" + r.URL.RawQuery
		}
		f.requests = append(f.requests, line)
	}
	mux.HandleFunc("GET "+localapi.PathSchedules, func(w http.ResponseWriter, r *http.Request) {
		record(r)
		protocol.WriteJSON(w, http.StatusOK, f.list)
	})
	mux.HandleFunc("GET "+localapi.PathSchedules+"/{schedule}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if r.PathValue("schedule") == "nope" {
			protocol.WriteError(w, protocol.NewError(protocol.CodeNotFound, "no schedule nope"))
			return
		}
		protocol.WriteJSON(w, http.StatusOK, f.detail)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func (f *scheduleLabd) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

// The list names each schedule with its timing in words and its expression or instant in the zone, its action in
// one line, its next run in the zone or "paused", and its last outcome.
func TestScheduleListText(t *testing.T) {
	f := startScheduleLabd(t)
	status, stdout, stderr := atc("schedule", "list")
	if status != exitOK || stderr != "" {
		t.Fatalf("atc schedule list = %d %q %q", status, stdout, stderr)
	}
	for _, want := range []string{
		"times in America/New_York",
		"nightly-review", "At 22:30, Monday through Friday (30 22 * * 1-5)", "send → handle:codeatc-worker-3", "2025-12-21 22:30 EST", "done 2025-12-19 22:30 EST",
		"christmas-eve", "Once, on December 24 at 09:00 (2026-12-24 09:00 EST)", "send → coordinator:codeatc", "paused",
		"launch codex on beta in codeatc", "skipped",
		"start the codeatc coordinator",
		"resume codeatc-worker-12", "never ran",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the list lacks %q:\n%s", want, stdout)
		}
	}
	for _, leak := range []string{"body", "prompt", "lane:01JFLANE"} {
		if strings.Contains(stdout, leak) {
			t.Errorf("the list shows %q:\n%s", leak, stdout)
		}
	}
	if got := f.asked(); len(got) != 1 || got[0] != "GET /v1/schedules" {
		t.Errorf("atcd was asked %v", got)
	}
}

func TestScheduleListJSON(t *testing.T) {
	startScheduleLabd(t)
	status, stdout, stderr := atc("schedule", "list", "--json")
	var list protocol.ScheduleList
	if status != exitOK || stderr != "" || json.Unmarshal([]byte(stdout), &list) != nil || len(list.Schedules) != 5 || list.TimeZone != "America/New_York" {
		t.Fatalf("atc schedule list --json = %d %q %q", status, stdout, stderr)
	}
}

func TestScheduleListWithNoSchedules(t *testing.T) {
	f := startScheduleLabd(t)
	f.list = protocol.ScheduleList{Schedules: []protocol.Schedule{}, TimeZone: "UTC"}
	if status, stdout, _ := atc("schedule", "list"); status != exitOK || stdout != "no schedules\n" {
		t.Errorf("an empty list = %d %q", status, stdout)
	}
}

// Show gives the action's fields, with sizes and no text, and the runs with their slot, trigger, time, outcome,
// reason, detail and what they made.
func TestScheduleShowText(t *testing.T) {
	f := startScheduleLabd(t)
	status, stdout, stderr := atc("schedule", "show", "--runs", "3", "nightly-review")
	if status != exitOK || stderr != "" {
		t.Fatalf("atc schedule show = %d %q %q", status, stdout, stderr)
	}
	for _, want := range []string{
		"nightly-review  (" + nightlyID + ")", "At 22:30, Monday through Friday (30 22 * * 1-5)", "zone      America/New_York",
		"action    send → handle:codeatc-worker-3", "to: lane:01JFLANE0000000000000000AA", "to_handle: codeatc-worker-3", "body_bytes: 120",
		"next run  2025-12-21 22:30 EST", "last run  done 2025-12-19 22:30 EST",
		"the newest 3 run(s)",
		"slot 2025-12-19 22:30 EST  schedule  fired 2025-12-19 22:30 EST  done",
		"messages 01JG4000000000000000000001",
		"manual", "skipped: hands_off", "detail   hands-off is on",
		"failed: not_found", "detail   no session", "lane     01JFLANE0000000000000000AA", "launch   01JG6000000000000000000001",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("show lacks %q:\n%s", want, stdout)
		}
	}
	if got := f.asked(); len(got) != 1 || got[0] != "GET /v1/schedules/nightly-review?runs=3" {
		t.Errorf("atcd was asked %v", got)
	}
}

// Without --runs, atcd is asked for none, which leaves the default of 20 to the console.
func TestScheduleShowAsksNoRunsByDefaultAndEscapesTheName(t *testing.T) {
	f := startScheduleLabd(t)
	if status, _, stderr := atc("schedule", "show", "--json", "a b"); status != exitOK {
		t.Fatalf("atc schedule show = %d %q", status, stderr)
	}
	if status, stdout, _ := atc("schedule", "show", "nightly-review", "--json", "--runs", "100"); status != exitOK {
		t.Fatalf("atc schedule show = %d", status)
	} else {
		var detail protocol.ScheduleDetail
		if err := json.Unmarshal([]byte(stdout), &detail); err != nil || len(detail.Runs) != 3 || detail.Schedule.Name != "nightly-review" {
			t.Errorf("--json = %q (%v)", stdout, err)
		}
	}
	got := f.asked()
	if len(got) != 2 || got[0] != "GET /v1/schedules/a%20b" || got[1] != "GET /v1/schedules/nightly-review?runs=100" {
		t.Errorf("atcd was asked %v", got)
	}
}

// --runs is 1 to 100, and a command line of no shape never reaches atcd.
func TestScheduleShowRefusesWhatIsOfNoShape(t *testing.T) {
	f := startScheduleLabd(t)
	for name, args := range map[string][]string{
		"runs 0":       {"schedule", "show", "--runs", "0", "x"},
		"runs 101":     {"schedule", "show", "--runs", "101", "x"},
		"runs -1":      {"schedule", "show", "--runs=-1", "x"},
		"runs of text": {"schedule", "show", "--runs", "many", "x"},
		"no schedule":  {"schedule", "show"},
		"two":          {"schedule", "show", "a", "b"},
		"list + name":  {"schedule", "list", "x"},
		"unknown flag": {"schedule", "list", "--runs", "3"},
	} {
		if status, _, stderr := atc(args...); status != exitUsage || stderr == "" {
			t.Errorf("%s: status %d, stderr %q", name, status, stderr)
		}
	}
	if got := f.asked(); len(got) != 0 {
		t.Errorf("atcd was asked %v", got)
	}
}

// Any other command of atc schedule is an error that says where schedules change, and reaches no one.
func TestScheduleChangesAreRefused(t *testing.T) {
	f := startScheduleLabd(t)
	for _, sub := range []string{"create", "new", "add", "edit", "update", "pause", "resume", "run", "delete", "rm", "enable"} {
		status, stdout, stderr := atc("schedule", sub, "nightly-review")
		if status != exitUsage || stdout != "" || !strings.Contains(stderr, "schedules change only in the console's browser page") {
			t.Errorf("schedule %s = %d %q %q", sub, status, stdout, stderr)
		}
	}
	if status, _, stderr := atc("schedule"); status != exitUsage || !strings.Contains(stderr, "list or show") {
		t.Errorf("atc schedule = %d %q", status, stderr)
	}
	if got := f.asked(); len(got) != 0 {
		t.Errorf("atcd was asked %v", got)
	}
}

func TestScheduleHelpNamesTheOnlyPlaceToChange(t *testing.T) {
	status, stdout, _ := atc("schedule", "--help")
	if status != exitOK || !strings.Contains(stdout, "atc schedule list") || !strings.Contains(stdout, "browser page") {
		t.Errorf("atc schedule --help = %d %q", status, stdout)
	}
	if _, stdout, _ := atc("help"); !strings.Contains(stdout, "atc schedule list | show") {
		t.Errorf("the usage does not list atc schedule:\n%s", stdout)
	}
}

func TestScheduleShowOfAnUnknownScheduleSaysSo(t *testing.T) {
	startScheduleLabd(t)
	status, _, stderr := atc("schedule", "show", "nope")
	if status != exitFailure || !strings.Contains(stderr, "not_found") || !strings.Contains(stderr, "no schedule nope") {
		t.Errorf("atc schedule show nope = %d %q", status, stderr)
	}
}

// An atcd older than schedules has no route: its answer is the router's plain 404, and atc says to upgrade.
func TestScheduleAgainstAnOlderLabd(t *testing.T) {
	startFakeLabd(t)
	status, _, stderr := atc("schedule", "list")
	if status != exitFailure || !strings.Contains(stderr, "older than schedules: upgrade atcd") {
		t.Errorf("atc schedule list = %d %q", status, stderr)
	}
	status, _, stderr = atc("schedule", "show", "x")
	if status != exitFailure || !strings.Contains(stderr, "older than schedules: upgrade atcd") {
		t.Errorf("atc schedule show = %d %q", status, stderr)
	}
}

func TestActionLine(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action map[string]any
		want   string
	}{
		{"send to a handle", map[string]any{"kind": "send", "to": "lane:01J", "to_handle": "codeatc-worker-3"}, "send → handle:codeatc-worker-3"},
		{"send to a handle written as an address", map[string]any{"kind": "send", "to": "lane:01J", "to_handle": "handle:codeatc-worker-3"}, "send → handle:codeatc-worker-3"},
		{"send to an address", map[string]any{"kind": "send", "to": "coordinator:codeatc"}, "send → coordinator:codeatc"},
		{"launch", map[string]any{"kind": "launch", "provider": "codex", "machine_name": "beta", "project_slug": "codeatc", "machine": "01J", "project": "01K"}, "launch codex on beta in codeatc"},
		{"launch by ID", map[string]any{"kind": "launch", "provider": "claude", "machine": "01J", "project": "01K"}, "launch claude on 01J in 01K"},
		{"coordinator", map[string]any{"kind": "coordinator", "project_slug": "codeatc"}, "start the codeatc coordinator"},
		{"resume by handle", map[string]any{"kind": "resume", "handle": "codeatc-worker-12", "lane_id": "01J"}, "resume codeatc-worker-12"},
		{"resume by lane", map[string]any{"kind": "resume", "lane_id": "01J"}, "resume lane:01J"},
		{"a kind this atc does not know", map[string]any{"kind": "ping"}, "ping"},
	} {
		if got := actionLine(tc.action); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A body or a prompt that reached atc, which no route sends, is shown as its size and never as text.
func TestActionFieldsNeverShowABodyOrAPrompt(t *testing.T) {
	lines := actionFields(map[string]any{"kind": "send", "to": "owner", "body": "secret words", "prompt": "more secret", "expires_in_ms": float64(5)})
	got := strings.Join(lines, "\n")
	if strings.Contains(got, "secret") || !strings.Contains(got, "body_bytes: 12") || !strings.Contains(got, "prompt_bytes: 11") {
		t.Errorf("fields:\n%s", got)
	}
}

func TestZoneFallsBackToUTC(t *testing.T) {
	if got := zoned(0, zoneOf("Not/AZone", "")); got != "1970-01-01 00:00 UTC" {
		t.Errorf("zoned = %q", got)
	}
}

func TestMCPScheduleTool(t *testing.T) {
	f := startScheduleLabd(t)
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_schedules","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_schedules","arguments":{"schedule":"nightly-review","runs":2}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atc_schedules","arguments":{"schedule":"nope"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"atc_schedules","arguments":{"schedule":"x","runs":101}}}`)
	if len(answers) != 5 {
		t.Fatalf("answers = %v", answers)
	}
	if text, isError := toolText(t, answers[1]); isError || !strings.Contains(text, `"name": "nightly-review"`) || !strings.Contains(text, `"time_zone": "America/New_York"`) {
		t.Errorf("the list = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[2]); isError || !strings.Contains(text, `"runs"`) || strings.Contains(text, `"body":`) {
		t.Errorf("the schedule = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[3]); !isError || !strings.Contains(text, "not_found") {
		t.Errorf("an unknown schedule = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[4]); !isError || !strings.Contains(text, "1 to 100") {
		t.Errorf("runs past the limit = %v %q", isError, text)
	}
	got := f.asked()
	if len(got) != 3 || got[0] != "GET /v1/schedules" || got[1] != "GET /v1/schedules/nightly-review?runs=2" || got[2] != "GET /v1/schedules/nope" {
		t.Errorf("atcd was asked %v", got)
	}
}
