package coordinators

import (
	"context"
	"encoding/json"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The forms of a coordinator start a schedule runs (schedules.md, "Actions"). They read the action's stored JSON,
// so the schedules module needs no type of this package: prompt (absent sends what the owner's route sends without
// one, empty sends nothing), add_dirs and codex_config.

// scheduledStart reads a schedule's coordinator or resume action into the start route's body.
func scheduledStart(action json.RawMessage) (StartRequest, error) {
	var in struct {
		Prompt      *string               `json:"prompt"`
		AddDirs     *[]string             `json:"add_dirs"`
		CodexConfig *protocol.CodexConfig `json:"codex_config"`
	}
	if err := json.Unmarshal(action, &in); err != nil {
		return StartRequest{}, protocol.Invalid("the coordinator start cannot be read: %s", err)
	}
	return StartRequest{Prompt: in.Prompt, AddDirs: in.AddDirs, CodexConfig: in.CodexConfig}, nil
}

// CheckScheduledStart refuses, when the owner stores a schedule, what the start route refuses with no project state:
// the prompt and the launch options' shapes.
func (m *Module) CheckScheduledStart(action json.RawMessage) error {
	req, err := scheduledStart(action)
	if err != nil {
		return err
	}
	return req.check()
}

// StartScheduled is a schedule's start of a project's coordinator in its firing's transaction: StartTx, with the
// actor system and the schedule in session.launch_requested. The coordinator is one the console launched, which it
// restarts when it ends. With resume, it continues the ended coordinator lane's conversation, which a schedule's
// resume of the project's coordinator lane asks for, with the action's prompt and the lane's launch options.
func (m *Module) StartScheduled(ctx context.Context, tx *store.Tx, p store.Project, action json.RawMessage, resume bool, scheduleID string) (store.Session, error) {
	req, err := scheduledStart(action)
	if err != nil {
		return store.Session{}, err
	}
	if resume {
		// A resume keeps the lane's launch options, and sends no prompt when the action has none.
		req.AddDirs, req.CodexConfig = nil, nil
		if req.Prompt == nil {
			empty := ""
			req.Prompt = &empty
		}
	}
	req.Resume, req.ScheduleID = resume, scheduleID
	return m.StartTx(ctx, tx, p, req, store.SystemActor)
}
