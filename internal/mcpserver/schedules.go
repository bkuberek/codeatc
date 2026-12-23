package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// ScheduleClient is what atc_schedules calls: atcd's local socket, which only reads schedules.
// *localapi.Client implements it.
type ScheduleClient interface {
	Schedules(ctx context.Context) (protocol.ScheduleList, error)
	Schedule(ctx context.Context, name string, runs int) (protocol.ScheduleDetail, error)
}

var _ ScheduleClient = (*localapi.Client)(nil)

// schedulesSchema is the arguments of atc_schedules (schedules.md, "Reading from a shell or an agent").
const schedulesSchema = `{"type":"object","properties":{
"schedule":{"type":"string","description":"A schedule's name or ID. Absent: every schedule."},
"runs":{"type":"integer","minimum":1,"maximum":100,"description":"With schedule: how many of its newest runs to give; 20 by default."}}}`

// AddScheduleTools registers atc_schedules. It only reads: atcd's socket has no route that changes a schedule, and
// the owner changes them in the console's browser page. describe turns a refusal into the words a model can act on.
func AddScheduleTools(s *Server, client ScheduleClient, describe func(error) string) {
	s.Add(Tool{
		Name: "atc_schedules",
		Description: "Read the owner's schedules, which send a message, launch a worker, start a project's coordinator or resume a session on a timer. " +
			"Without schedule it lists them: each one's name, timing, action, next run and last outcome. With schedule (a name or ID) it gives that " +
			"schedule and its newest runs (runs of them: 20 by default, at most 100), each with its slot, trigger, outcome and reason. A message or " +
			"prompt a schedule carries is not shown, only its size. This tool only reads: schedules are created, changed, paused, run and deleted " +
			"by the owner in the console's browser page, and nothing here or in atc can do it.",
		InputSchema: json.RawMessage(schedulesSchema),
		Handler: func(ctx context.Context, args json.RawMessage) Result {
			return labSchedules(ctx, client, describe, args)
		},
	})
}

func labSchedules(ctx context.Context, client ScheduleClient, describe func(error) string, raw json.RawMessage) Result {
	var in struct {
		Schedule string `json:"schedule"`
		Runs     *int   `json:"runs"`
	}
	if err := decode(raw, &in); err != nil {
		return failed("the arguments are schedule, a string, and runs, a number from 1 to " + fmt.Sprint(protocol.MaxScheduleRuns))
	}
	runs := 0
	if in.Runs != nil {
		if in.Schedule == "" {
			return failed("runs goes with schedule: it says how many runs of that schedule to give")
		}
		runs = *in.Runs
		if runs < 1 || runs > protocol.MaxScheduleRuns {
			return failed(fmt.Sprintf("runs is a number from 1 to %d", protocol.MaxScheduleRuns))
		}
	}
	if in.Schedule == "" {
		list, err := client.Schedules(ctx)
		if err != nil {
			return failed(describe(err))
		}
		return jsonText(list)
	}
	detail, err := client.Schedule(ctx, in.Schedule, runs)
	if err != nil {
		return failed(describe(err))
	}
	return jsonText(detail)
}

// jsonText is a tool result of indented JSON.
func jsonText(v any) Result {
	text, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return failed(err.Error())
	}
	return Result{Text: string(text)}
}
