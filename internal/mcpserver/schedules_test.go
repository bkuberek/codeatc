package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fakeSchedules is the socket of atcd, as atc_schedules sees it.
type fakeSchedules struct {
	lists   int
	asked   []string
	runs    []int
	err     error
	detail  protocol.ScheduleDetail
	summary protocol.ScheduleList
}

func (f *fakeSchedules) Schedules(context.Context) (protocol.ScheduleList, error) {
	f.lists++
	return f.summary, f.err
}

func (f *fakeSchedules) Schedule(_ context.Context, name string, runs int) (protocol.ScheduleDetail, error) {
	f.asked, f.runs = append(f.asked, name), append(f.runs, runs)
	return f.detail, f.err
}

func scheduleServer(f *fakeSchedules) *mcpserver.Server {
	s := mcpserver.New("atc", "1", "")
	mcpserver.AddScheduleTools(s, f, func(err error) string { return "described: " + err.Error() })
	return s
}

func newFakeSchedules() *fakeSchedules {
	cron := "30 22 * * 1-5"
	outcome := protocol.RunDone
	schedule := protocol.Schedule{
		ID: "01JG2000000000000000000001", Name: "nightly-review", Cron: &cron, TimeZone: "America/New_York",
		TimingText: "At 22:30, Monday through Friday", LastOutcome: &outcome,
		Action: map[string]any{"kind": protocol.ScheduleSend, "to": "coordinator:codeatc", "body_bytes": 120},
	}
	return &fakeSchedules{
		summary: protocol.ScheduleList{Schedules: []protocol.Schedule{schedule}, TimeZone: "America/New_York"},
		detail: protocol.ScheduleDetail{Schedule: schedule, Runs: []protocol.ScheduleRun{
			{ID: "01JG3000000000000000000001", ScheduleID: schedule.ID, Trigger: protocol.TriggerSchedule, Outcome: protocol.RunDone, MessageIDs: []string{"01JG4000000000000000000001"}},
		}},
	}
}

// atc_schedules only reads, and its description says who changes a schedule.
func TestScheduleToolIsListedAsReadOnly(t *testing.T) {
	answers := serve(t, scheduleServer(newFakeSchedules()), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := result(t, answers[0])["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %v", tools)
	}
	tool := tools[0].(map[string]any)
	if tool["name"] != "atc_schedules" {
		t.Fatalf("name = %v", tool["name"])
	}
	for _, phrase := range []string{"only reads", "by the owner in the console's browser page", "20 by default, at most 100", "only its size"} {
		if !strings.Contains(tool["description"].(string), phrase) {
			t.Errorf("the description does not say %q:\n%s", phrase, tool["description"])
		}
	}
	schema := mustMarshal(t, tool["inputSchema"])
	for _, key := range []string{`"schedule"`, `"runs"`} {
		if !strings.Contains(schema, key) {
			t.Errorf("the schema lacks %s: %s", key, schema)
		}
	}
	if strings.Contains(schema, `"required"`) {
		t.Errorf("no argument is required: %s", schema)
	}
}

// Without a schedule it lists; with one it shows it and its runs, the number asked for or none to leave it to the
// default.
func TestScheduleToolListsAndShows(t *testing.T) {
	f := newFakeSchedules()
	answers := serve(t, scheduleServer(f),
		call(1, "atc_schedules", map[string]any{}),
		call(2, "atc_schedules", map[string]any{"schedule": "nightly-review"}),
		call(3, "atc_schedules", map[string]any{"schedule": "nightly-review", "runs": 5}))
	if len(answers) != 3 {
		t.Fatalf("answers = %v", answers)
	}
	for i, answer := range answers {
		if text, isError := toolResult(t, answer); isError {
			t.Fatalf("call %d failed: %s", i+1, text)
		}
	}
	text, _ := toolResult(t, answers[0])
	var list protocol.ScheduleList
	if err := json.Unmarshal([]byte(text), &list); err != nil || len(list.Schedules) != 1 || list.Schedules[0].Name != "nightly-review" || list.TimeZone != "America/New_York" {
		t.Fatalf("the list = %s (%v)", text, err)
	}
	text, _ = toolResult(t, answers[1])
	var detail protocol.ScheduleDetail
	if err := json.Unmarshal([]byte(text), &detail); err != nil || len(detail.Runs) != 1 || detail.Schedule.Action["body_bytes"] != float64(120) {
		t.Fatalf("the detail = %s (%v)", text, err)
	}
	if strings.Contains(text, `"body":`) || strings.Contains(text, `"prompt":`) {
		t.Errorf("the answer carries a body or a prompt: %s", text)
	}
	if f.lists != 1 || len(f.asked) != 2 || f.asked[0] != "nightly-review" || f.runs[0] != 0 || f.runs[1] != 5 {
		t.Errorf("atcd was asked: %d lists, %v with runs %v", f.lists, f.asked, f.runs)
	}
}

// A mistake of the arguments never reaches atcd, and a refusal of atcd is told as atcd said it.
func TestScheduleToolRefusesWhatIsOfNoShape(t *testing.T) {
	f := newFakeSchedules()
	for name, args := range map[string]any{
		"no runs":              map[string]any{"schedule": "x", "runs": 0},
		"negative runs":        map[string]any{"schedule": "x", "runs": -3},
		"more than the limit":  map[string]any{"schedule": "x", "runs": 101},
		"runs of the list":     map[string]any{"runs": 5},
		"a schedule that is 3": map[string]any{"schedule": 3},
	} {
		text, isError := toolResult(t, serve(t, scheduleServer(f), call(1, "atc_schedules", args))[0])
		if !isError || text == "" {
			t.Errorf("%s: %q, isError %v", name, text, isError)
		}
	}
	if f.lists != 0 || len(f.asked) != 0 {
		t.Errorf("atcd was asked: %d lists, %v", f.lists, f.asked)
	}
	f.err = errors.New("not_found: no schedule nightly")
	text, isError := toolResult(t, serve(t, scheduleServer(f), call(1, "atc_schedules", map[string]any{"schedule": "nightly"}))[0])
	if !isError || text != "described: not_found: no schedule nightly" {
		t.Errorf("a refusal: %q, isError %v", text, isError)
	}
	// The limit itself is allowed.
	f.err = nil
	if text, isError := toolResult(t, serve(t, scheduleServer(f), call(1, "atc_schedules", map[string]any{"schedule": "x", "runs": protocol.MaxScheduleRuns}))[0]); isError {
		t.Errorf("runs at the limit: %s", text)
	}
}
