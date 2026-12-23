package protocol

import "encoding/json"

// The routes of schedules (schedules.md, "Owner routes" and "Reading from a shell or an agent"). The owner's routes
// are the browser's; the machine routes only read, act as no one, and carry the epoch in Lab-Epoch.
const (
	// PathSchedules lists the schedules for the browser (GET) and creates one (POST); PathSchedules + "/{schedule}"
	// reads, changes and deletes one, by ID or name.
	PathSchedules = "/v1/schedules"
	// PatternMachineSchedules and PatternMachineSchedule are the read-only routes atcd forwards `atc schedule` and
	// atc_schedules to. Their answers leave out the actions' bodies and prompts.
	PatternMachineSchedules = "GET /v1/machines/{id}/schedules"
	PatternMachineSchedule  = "GET /v1/machines/{id}/schedules/{schedule}"
)

// The kinds of a schedule's action.
const (
	ScheduleSend        = "send"
	ScheduleLaunch      = "launch"
	ScheduleCoordinator = "coordinator"
	ScheduleResume      = "resume"
)

// The triggers of a run: a slot of the schedule's timing, or the owner's Run now.
const (
	TriggerSchedule = "schedule"
	TriggerManual   = "manual"
)

// The outcomes of a run.
const (
	RunDone    = "done"
	RunSkipped = "skipped"
	RunFailed  = "failed"
)

// The reasons of a skipped run (schedules.md, "Gates" and "Firing"). A failed run's reason is its action's error code.
const (
	SkipMissed             = "missed"
	SkipPaused             = "paused"
	SkipHandsOff           = "hands_off"
	SkipLimitReached       = "limit_reached"
	SkipCoordinatorRunning = "coordinator_running"
	SkipLaneRunning        = "lane_running"
)

// The reasons the console pauses a schedule for the owner.
const (
	SchedulePausedProjectArchived = "project_archived"
	SchedulePausedMachineRevoked  = "machine_revoked"
	SchedulePausedLaneDeleted     = "lane_deleted"
)

// Limits of a schedule's runs as the readers ask for them.
const (
	// DefaultScheduleRuns and MaxScheduleRuns bound `runs` of the machine route and atc_schedules.
	DefaultScheduleRuns = 20
	MaxScheduleRuns     = 100
)

// Schedule is a schedule as the routes answer it. Action is the action's JSON object: the owner's routes give it
// whole, with machine_name and project_slug beside the IDs; the machine routes leave out body and prompt and give
// body_bytes and prompt_bytes in their place.
type Schedule struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Cron        *string        `json:"cron"`
	At          *int64         `json:"at"`
	TimeZone    string         `json:"time_zone"`
	TimingText  string         `json:"timing_text"`
	Action      map[string]any `json:"action"`
	Paused      bool           `json:"paused"`
	NextRunAt   *int64         `json:"next_run_at"`
	LastRunAt   *int64         `json:"last_run_at"`
	LastOutcome *string        `json:"last_outcome"`
	// LastReason is the reason of the latest slot's run, for the lists' "last outcome with its reason".
	LastReason *string `json:"last_reason"`
	CreatedAt  int64   `json:"created_at"`
	UpdatedAt  int64   `json:"updated_at"`
}

// ScheduleRun is one run of a schedule: its row, with message_ids as an array.
type ScheduleRun struct {
	ID         string   `json:"id"`
	ScheduleID string   `json:"schedule_id"`
	Trigger    string   `json:"trigger"`
	DueAt      int64    `json:"due_at"`
	FiredAt    int64    `json:"fired_at"`
	Outcome    string   `json:"outcome"`
	Reason     *string  `json:"reason"`
	Detail     *string  `json:"detail"`
	LaneID     *string  `json:"lane_id"`
	LaunchID   *string  `json:"launch_id"`
	MessageIDs []string `json:"message_ids"`
}

// ScheduleList is the answer of GET PathSchedules and of PatternMachineSchedules.
type ScheduleList struct {
	Schedules []Schedule `json:"schedules"`
	TimeZone  string     `json:"time_zone"`
}

// ScheduleDetail is the answer of GET PathSchedules + "/{schedule}" and of PatternMachineSchedule.
type ScheduleDetail struct {
	Schedule Schedule      `json:"schedule"`
	Runs     []ScheduleRun `json:"runs"`
}

// ScheduleRuns is the answer of GET PathSchedules + "/{schedule}/runs": a page of runs, newest first, and the cursor
// of the next page, empty after the last.
type ScheduleRuns struct {
	Runs []ScheduleRun `json:"runs"`
	Next string        `json:"next"`
}

// RedactAction is an action as the machine routes give it: body and prompt left out, their sizes in their place.
func RedactAction(action map[string]any) map[string]any {
	out := make(map[string]any, len(action)+1)
	for k, v := range action {
		switch k {
		case "body", "prompt":
			if s, ok := v.(string); ok {
				out[k+"_bytes"] = len(s)
			}
		default:
			out[k] = v
		}
	}
	return out
}

// DecodeAction reads a stored action into the map the views carry.
func DecodeAction(raw []byte) (map[string]any, error) {
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
