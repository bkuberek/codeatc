package terminal

import (
	"context"
	"encoding/json"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The forms of a launch and a relaunch a schedule runs (schedules.md, "Actions"). A schedule's launch action holds
// the fields of `POST /v1/launches` but launch_id, role, resume_provider_session_id, coordinator_lane_id and
// approval_id, and is always a worker's; these read it from its stored JSON, so the schedules module needs no type
// of this package.

// scheduledLaunch reads a schedule's launch action into the request the owner's route takes.
func scheduledLaunch(action json.RawMessage) (LaunchRequest, error) {
	var req LaunchRequest
	if err := json.Unmarshal(action, &req); err != nil {
		return LaunchRequest{}, protocol.Invalid("the launch cannot be read: %s", err)
	}
	req.LaunchID, req.Role, req.ResumeProviderSessionID, req.CoordinatorLaneID, req.ApprovalID = protocol.NewULID(), protocol.RoleWorker, "", "", ""
	req.BeadsIssue = ""
	return req, nil
}

// CheckScheduledLaunch is the check of a launch action when the owner stores it: everything the launch route checks
// that needs no machine report (not whether its atcd applies launch options), by working the launch out as Prepare does and storing nothing. It answers the
// machine's and the project's IDs, which the schedule stores whatever the owner typed.
func (m *Module) CheckScheduledLaunch(ctx context.Context, action json.RawMessage) (machineID, projectID string, err error) {
	req, err := scheduledLaunch(action)
	if err != nil {
		return "", "", err
	}
	req.storeOnly = true
	prepared, err := m.Prepare(ctx, req, store.SystemActor)
	if err != nil {
		return "", "", err
	}
	return prepared.MachineID, prepared.ProjectID, nil
}

// LaunchScheduled is a schedule's launch in its firing's transaction: Prepare, then the store's CreateLaunch on the
// transaction, with the actor system and the schedule in session.launch_requested. The caller pokes the hub after
// the commit (Poke).
func (m *Module) LaunchScheduled(ctx context.Context, tx *store.Tx, action json.RawMessage, scheduleID string) (store.Session, error) {
	req, err := scheduledLaunch(action)
	if err != nil {
		return store.Session{}, err
	}
	prepared, err := m.Prepare(ctx, req, store.SystemActor)
	if err != nil {
		return store.Session{}, err
	}
	prepared.ScheduleID = scheduleID
	s, _, err := tx.CreateLaunch(ctx, prepared)
	return s, err
}

// ResumeScheduled is a schedule's resume of an ended managed lane that is not its project's coordinator:
// RelaunchTx with resume, the action's prompt (none when absent) and the lane's launch options, as the owner's
// relaunch with resume, with the actor system and the schedule in session.launch_requested.
func (m *Module) ResumeScheduled(ctx context.Context, tx *store.Tx, laneID string, prompt *string, scheduleID string) (store.Session, error) {
	return m.RelaunchTx(ctx, tx, laneID, RelaunchRequest{Resume: true, Prompt: prompt, ScheduleID: scheduleID}, store.SystemActor)
}
