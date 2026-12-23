package link_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The two reads go to the machine routes of the spec, with the bearer credential and the epoch, and `runs` rides as
// a query only when it is asked for; a schedule's name is escaped into its path.
func TestScheduleCallsUseTheMachineRoutes(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternMachineSchedules, func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.ScheduleList{
			Schedules: []protocol.Schedule{{ID: "01JG2", Name: "nightly-review", TimingText: "At 22:30", Action: map[string]any{"kind": "send", "body_bytes": 5}}},
			TimeZone:  "America/New_York",
		})
	})
	console.handle(protocol.PatternMachineSchedule, func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("schedule") == "missing" {
			protocol.WriteError(w, protocol.NewError(protocol.CodeNotFound, "no schedule missing"))
			return
		}
		protocol.WriteJSON(w, http.StatusOK, protocol.ScheduleDetail{
			Schedule: protocol.Schedule{ID: "01JG2", Name: r.PathValue("schedule")},
			Runs:     []protocol.ScheduleRun{{ID: "01JG3", Outcome: protocol.RunDone, MessageIDs: []string{"01JG4"}}},
		})
	})
	client := newClient(t, console.serve(t).URL)
	ctx := context.Background()

	list, err := client.Schedules(ctx, 7)
	if err != nil || len(list.Schedules) != 1 || list.Schedules[0].Name != "nightly-review" || list.TimeZone != "America/New_York" {
		t.Fatalf("schedules: %+v, %v", list, err)
	}
	if seen := console.last(t); seen.Method != http.MethodGet || seen.Path != "/v1/machines/"+testMachine+"/schedules" || seen.Query != "" ||
		seen.Authorization != "Bearer "+testCredential || seen.Epoch != "7" {
		t.Errorf("schedules went to %+v", seen)
	}

	detail, err := client.Schedule(ctx, 7, "nightly-review", 0)
	if err != nil || detail.Schedule.Name != "nightly-review" || len(detail.Runs) != 1 || detail.Runs[0].MessageIDs[0] != "01JG4" {
		t.Fatalf("schedule: %+v, %v", detail, err)
	}
	if seen := console.last(t); seen.Path != "/v1/machines/"+testMachine+"/schedules/nightly-review" || seen.Query != "" || seen.Epoch != "7" || seen.Authorization != "Bearer "+testCredential {
		t.Errorf("schedule went to %+v", seen)
	}

	if _, err := client.Schedule(ctx, 7, "01JG2", 5); err != nil {
		t.Fatal(err)
	}
	if seen := console.last(t); seen.Query != "runs=5" {
		t.Errorf("schedule with runs went to %+v", seen)
	}

	if _, err := client.Schedule(ctx, 7, "a b/c", 1); err != nil {
		t.Fatal(err)
	}
	if seen := console.last(t); seen.Path != "/v1/machines/"+testMachine+"/schedules/a b/c" {
		// The server decodes the path; a "/" in a name must not have split it into two segments.
		t.Errorf("an escaped name went to %+v", seen)
	}

	if _, err := client.Schedule(ctx, 7, "missing", 0); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Errorf("an unknown schedule: %v", err)
	}
}
