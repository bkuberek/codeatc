package daemon_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// scheduleRead is one read of the console's schedule routes that atcd made.
type scheduleRead struct {
	epoch    int64
	schedule string // empty for the list
	runs     int
}

// scheduleReads is what a link stub answers the schedule routes with, and what it was asked.
type scheduleReads struct {
	list   protocol.ScheduleList
	detail protocol.ScheduleDetail
	err    error
	reads  []scheduleRead
}

func (l *reqLink) Schedules(_ context.Context, epoch int64) (protocol.ScheduleList, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.schedules.reads = append(l.schedules.reads, scheduleRead{epoch: epoch})
	return l.schedules.list, l.schedules.err
}

func (l *reqLink) Schedule(_ context.Context, epoch int64, schedule string, runs int) (protocol.ScheduleDetail, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.schedules.reads = append(l.schedules.reads, scheduleRead{epoch: epoch, schedule: schedule, runs: runs})
	return l.schedules.detail, l.schedules.err
}

func (l *reqLink) scheduleReads() []scheduleRead {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]scheduleRead(nil), l.schedules.reads...)
}

func sampleScheduleReads() scheduleReads {
	schedule := protocol.Schedule{ID: "01JG2000000000000000000001", Name: "nightly-review", TimingText: "At 22:30", TimeZone: "America/New_York",
		Action: map[string]any{"kind": "send", "to": "coordinator:codeatc", "body_bytes": float64(120)}}
	return scheduleReads{
		list: protocol.ScheduleList{Schedules: []protocol.Schedule{schedule}, TimeZone: "America/New_York"},
		detail: protocol.ScheduleDetail{Schedule: schedule, Runs: []protocol.ScheduleRun{
			{ID: "01JG3000000000000000000001", ScheduleID: schedule.ID, Trigger: protocol.TriggerSchedule, Outcome: protocol.RunDone, MessageIDs: []string{"01JG4000000000000000000001"}},
		}},
	}
}

// atcd forwards the list and one schedule with its own credential's epoch and no identity, whoever asks: a session
// of a lane, a session with none yet, or the owner at a terminal.
func TestLocalSchedulesForwardForAnyCaller(t *testing.T) {
	for name, rr := range map[string]*requestRig{
		"a session":               startRequests(t, true, protocol.NewULID(), "work"),
		"a session with no lane":  startRequests(t, true, "", "work"),
		"the owner at a terminal": startRequests(t, false, "", ""),
	} {
		t.Run(name, func(t *testing.T) {
			rr.stub.schedules = sampleScheduleReads()
			ctx := context.Background()
			list, err := rr.client.Schedules(ctx)
			if err != nil || len(list.Schedules) != 1 || list.Schedules[0].Name != "nightly-review" || list.TimeZone != "America/New_York" {
				t.Fatalf("list: %+v, %v", list, err)
			}
			detail, err := rr.client.Schedule(ctx, "nightly-review", 0)
			if err != nil || detail.Schedule.Name != "nightly-review" || len(detail.Runs) != 1 {
				t.Fatalf("detail: %+v, %v", detail, err)
			}
			if _, err := rr.client.Schedule(ctx, "01JG2000000000000000000001", 50); err != nil {
				t.Fatal(err)
			}
			if _, err := rr.client.Schedule(ctx, "a b", 100); err != nil {
				t.Fatal(err)
			}
			want := []scheduleRead{{epoch: 1}, {epoch: 1, schedule: "nightly-review"}, {epoch: 1, schedule: "01JG2000000000000000000001", runs: 50}, {epoch: 1, schedule: "a b", runs: 100}}
			if got := rr.stub.scheduleReads(); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
				t.Errorf("the console was asked %+v, want %+v", got, want)
			}
		})
	}
}

// A `runs` that is not 1 to 100 never leaves atcd.
func TestLocalScheduleRefusesRunsOutOfRange(t *testing.T) {
	rr := startRequests(t, false, "", "")
	rr.stub.schedules = sampleScheduleReads()
	for _, runs := range []string{"0", "-1", "101", "many", "1.5"} {
		err := rr.client.Call(context.Background(), http.MethodGet, localapi.PathSchedules+"/nightly-review?runs="+runs, nil, &protocol.ScheduleDetail{})
		if !protocol.IsCode(err, protocol.CodeInvalid) {
			t.Errorf("runs=%s: %v, want invalid", runs, err)
		}
	}
	if got := rr.stub.scheduleReads(); len(got) != 0 {
		t.Errorf("the console was asked %+v", got)
	}
}

// What the console refuses passes through as it said it.
func TestLocalScheduleRefusalsPassThrough(t *testing.T) {
	rr := startRequests(t, false, "", "")
	rr.stub.schedules = scheduleReads{err: protocol.NewError(protocol.CodeNotFound, "no schedule nightly")}
	_, err := rr.client.Schedule(context.Background(), "nightly", 0)
	if refused := refusalOf(t, err); refused.Detail.Code != protocol.CodeNotFound || !strings.Contains(refused.Detail.Message, "no schedule nightly") {
		t.Errorf("refusal = %+v", refused.Detail)
	}
}

// The socket only reads schedules: nothing creates, changes, pauses, runs or deletes one, for any caller.
func TestLocalSocketHasNoRouteThatChangesASchedule(t *testing.T) {
	rr := startRequests(t, false, "", "")
	rr.stub.schedules = sampleScheduleReads()
	ctx := context.Background()
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, localapi.PathSchedules},
		{http.MethodPost, localapi.PathSchedules + "/preview"},
		{http.MethodPut, localapi.PathSchedules},
		{http.MethodPatch, localapi.PathSchedules + "/nightly-review"},
		{http.MethodPut, localapi.PathSchedules + "/nightly-review"},
		{http.MethodDelete, localapi.PathSchedules + "/nightly-review"},
		{http.MethodPost, localapi.PathSchedules + "/nightly-review"},
		{http.MethodPost, localapi.PathSchedules + "/nightly-review/pause"},
		{http.MethodPost, localapi.PathSchedules + "/nightly-review/resume"},
		{http.MethodPost, localapi.PathSchedules + "/nightly-review/run"},
		{http.MethodGet, localapi.PathSchedules + "/nightly-review/runs"},
	} {
		err := rr.client.Call(ctx, tc.method, tc.path, map[string]any{"name": "x", "cron": "* * * * *"}, &map[string]any{})
		var refused *protocol.Error
		if !errors.As(err, &refused) || refused.Status < 400 || refused.Status >= 500 {
			t.Errorf("%s %s = %v, want a refusal of the router", tc.method, tc.path, err)
		}
	}
	if got := rr.stub.scheduleReads(); len(got) != 0 {
		t.Errorf("the console was asked %+v", got)
	}
}
