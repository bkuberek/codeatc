package schedules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Bounds of a firing (schedules.md, "Firing").
const (
	// lateLimit is how late a slot may be and still fire.
	lateLimit = time.Hour
	// maxMissedRows is how many missed slots one firing records one by one; one more row counts the rest.
	maxMissedRows = 1000
)

// outcome is what a run came to.
type outcome struct {
	outcome, reason, detail string
	laneID, launchID        string
	messageIDs              []string
	// after runs once the transaction committed: the notices a send's guard raised.
	after func(context.Context)
}

func done() outcome { return outcome{outcome: protocol.RunDone} }

func skipped(reason, detail string) outcome {
	return outcome{outcome: protocol.RunSkipped, reason: reason, detail: detail}
}

// failed is the run of an action its own code refused, with the error's code as the reason and its message as the
// detail.
func failed(err error) outcome {
	var pe *protocol.Error
	switch {
	case errors.As(err, &pe):
		return outcome{outcome: protocol.RunFailed, reason: pe.Code(), detail: pe.Detail.Message}
	case errors.Is(err, store.ErrNotFound):
		return outcome{outcome: protocol.RunFailed, reason: protocol.CodeNotFound, detail: err.Error()}
	case errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrInvalidTransition):
		return outcome{outcome: protocol.RunFailed, reason: protocol.CodeInvalid, detail: err.Error()}
	}
	return outcome{outcome: protocol.RunFailed, reason: protocol.CodeInternal, detail: err.Error()}
}

// fired is what a committed firing or manual run tells the module to do next.
type fired struct {
	run      store.ScheduleRun
	schedule store.Schedule
	result   outcome
	missed   int
	made     bool
}

// timingOf is the schedule's timing in the console's zone.
func timingOf(s store.Schedule, loc *time.Location) (Timing, error) {
	if s.Cron != nil {
		return ParseCron(*s.Cron, loc)
	}
	return onceTiming{at: time.UnixMilli(deref(s.RunAt))}, nil
}

// fireSchedule fires one due schedule in one transaction (schedules.md, "Firing"): lock the row and check that its
// next run is the one the timer read, read the time zone, work out the slots due, record the missed ones, check the gates and perform
// the action for the latest when it is less than an hour late, record its run, advance the schedule and write
// schedule.fired. ErrScheduleMoved and ErrSlotClaimed roll it back for the timer to read again.
func (m *Module) fireSchedule(ctx context.Context, due store.Schedule) error {
	if m.beforeFireTx != nil {
		m.beforeFireTx()
	}
	var f fired
	var paused bool
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		paused = false
		s, err := tx.LockSchedule(ctx, due.ID)
		if err != nil {
			return err
		}
		if s.NextRunAt == nil || due.NextRunAt == nil || *s.NextRunAt != *due.NextRunAt {
			return store.ErrScheduleMoved
		}
		if s.Paused {
			// A row the pre-X103 race left paused with a next run: clear it and fire nothing.
			paused = true
			return tx.ClearPausedScheduleNext(ctx, s.ID)
		}
		// The zone is read inside the transaction, which holds the events lock: a change of time_zone that
		// committed before it is seen, and none can commit until this firing does.
		zone, err := tx.TimeZoneNow(ctx)
		if err != nil {
			return err
		}
		timing, err := timingOf(s, store.LoadZone(zone))
		if err != nil {
			return err
		}
		now := tx.Now()
		f, err = m.fireIn(ctx, tx, s, timing, now)
		return err
	})
	if err != nil || paused {
		return err
	}
	m.afterRun(ctx, f, true)
	return nil
}

// slotsDue are next_run_at and every slot after it that is not after now, in order.
func slotsDue(first time.Time, timing Timing, now time.Time) []time.Time {
	slots := []time.Time{first}
	for {
		n := timing.Next(slots[len(slots)-1])
		if n.IsZero() || n.After(now) {
			return slots
		}
		slots = append(slots, n)
	}
}

func (m *Module) fireIn(ctx context.Context, tx *store.Tx, s store.Schedule, timing Timing, now time.Time) (fired, error) {
	slots := slotsDue(time.UnixMilli(*s.NextRunAt), timing, now)
	latest := slots[len(slots)-1]
	fires := now.Sub(latest) < lateLimit
	missed := slots
	if fires {
		missed = slots[:len(slots)-1]
	}
	nowMs := now.UnixMilli()

	// The missed slots are claimed first, each a run of its own up to the cap, then one row for the rest.
	runs := make([]store.ScheduleRun, 0, min(len(missed), maxMissedRows+1))
	for i, slot := range missed {
		if i == maxMissedRows {
			rest := missed[i:]
			detail := fmt.Sprintf("%d more slots were missed, the last at %s", len(rest),
				rest[len(rest)-1].In(timingZone(timing)).Format(time.RFC3339))
			runs = append(runs, missedRun(tx, s.ID, slot.UnixMilli(), nowMs, &detail))
			break
		}
		runs = append(runs, missedRun(tx, s.ID, slot.UnixMilli(), nowMs, nil))
	}
	if err := tx.InsertScheduleRuns(ctx, runs); err != nil {
		return fired{}, err
	}

	f := fired{schedule: s, missed: len(missed)}
	if fires {
		f.result = m.perform(ctx, tx, s)
		// The claim of the slot that fires is its row, inserted with its outcome: the transaction holds the
		// schedule's row lock, and a run of the slot that exists rolls the whole transaction back, the action's
		// writes with it.
		f.run = runOf(tx, s.ID, protocol.TriggerSchedule, latest.UnixMilli(), nowMs, f.result)
		if err := tx.InsertScheduleRuns(ctx, []store.ScheduleRun{f.run}); err != nil {
			return fired{}, err
		}
		f.made = f.result.outcome == protocol.RunDone
	} else {
		f.result = skipped(protocol.SkipMissed, "")
		f.run = runs[len(runs)-1]
	}

	var next *int64
	if s.Cron != nil {
		next = instant(timing.Next(now))
	}
	if err := tx.AdvanceSchedule(ctx, s.ID, next, latest.UnixMilli(), f.result.outcome); err != nil {
		return fired{}, err
	}
	return f, tx.ScheduleFired(ctx, s.ID, firedData(s, f, nowMs), store.SystemActor)
}

// timingZone is where a timing's slots are shown in a detail: the cron's zone, or UTC for an instant.
func timingZone(t Timing) *time.Location {
	if c, ok := t.(cronTiming); ok {
		return c.loc
	}
	return time.UTC
}

func missedRun(tx *store.Tx, scheduleID string, slot, nowMs int64, detail *string) store.ScheduleRun {
	reason := protocol.SkipMissed
	return store.ScheduleRun{
		ID: tx.NewID(), ScheduleID: scheduleID, Trigger: protocol.TriggerSchedule, DueAt: slot, FiredAt: nowMs,
		Outcome: protocol.RunSkipped, Reason: &reason, Detail: detail,
	}
}

func runOf(tx *store.Tx, scheduleID, trigger string, slot, nowMs int64, o outcome) store.ScheduleRun {
	run := store.ScheduleRun{
		ID: tx.NewID(), ScheduleID: scheduleID, Trigger: trigger, DueAt: slot, FiredAt: nowMs, Outcome: o.outcome,
		Reason: optional(o.reason), Detail: optional(o.detail), LaneID: optional(o.laneID), LaunchID: optional(o.launchID),
	}
	if len(o.messageIDs) > 0 {
		ids, _ := json.Marshal(o.messageIDs)
		s := string(ids)
		run.MessageIDs = &s
	}
	return run
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// firedData is the data of schedule.fired.
func firedData(s store.Schedule, f fired, nowMs int64) protocol.ScheduleFired {
	kind := ""
	if a, err := decodeFields(s.Action); err == nil {
		kind = a.str("kind")
	}
	return protocol.ScheduleFired{
		RunID: f.run.ID, Trigger: f.run.Trigger, DueAt: f.run.DueAt, LateMs: max(nowMs-f.run.DueAt, 0), Action: kind,
		Outcome: f.result.outcome, Reason: f.result.reason, LaneID: f.result.laneID, LaunchID: f.result.launchID,
		MessageIDs: f.result.messageIDs, Missed: f.missed,
	}
}

// afterRun pokes the hub, runs what the action left for after the commit, and, for a scheduled firing, tells the
// owner of a failure, a limit or missed slots, at most once an hour per schedule.
func (m *Module) afterRun(ctx context.Context, f fired, notify bool) {
	if m.hub != nil {
		m.hub.Poke()
	}
	if f.result.after != nil {
		f.result.after(ctx)
	}
	if !notify {
		return
	}
	var text string
	switch {
	case f.result.outcome == protocol.RunFailed:
		text = fmt.Sprintf("Schedule %s failed: %s", f.schedule.Name, f.result.reason)
	case f.result.reason == protocol.SkipLimitReached:
		text = fmt.Sprintf("Schedule %s was skipped: a limit of its project was reached", f.schedule.Name)
	case f.missed > 0:
		text = fmt.Sprintf("Schedule %s missed %d runs while the console was not running", f.schedule.Name, f.missed)
	default:
		return
	}
	if f.result.detail != "" && f.result.reason != protocol.SkipMissed {
		text += " (" + f.result.detail + ")"
	}
	if f.missed > 0 && f.result.reason != protocol.SkipMissed {
		text += fmt.Sprintf("; %d earlier runs were missed", f.missed)
	}
	m.notifyOwner(ctx, f.schedule.ID, text)
}

// perform checks the gates in their order and, when none blocks, performs the action in a savepoint: its writes
// commit with the run, or roll back alone when its own code refuses it (schedules.md, "Gates").
func (m *Module) perform(ctx context.Context, tx *store.Tx, s store.Schedule) outcome {
	a, err := decodeFields(s.Action)
	if err != nil {
		return failed(err)
	}
	handsOff, err := tx.HandsOff(ctx)
	if err != nil {
		return failed(err)
	}
	if handsOff {
		return skipped(protocol.SkipHandsOff, "")
	}
	var out outcome
	err = tx.Try(ctx, func(tx *store.Tx) error {
		var err error
		out, err = m.act(ctx, tx, s, a)
		if err != nil {
			after := out.after
			out = failed(err)
			out.after = after
			return err
		}
		if out.outcome != protocol.RunDone {
			// A gate blocked it: nothing of the action stays.
			return errGated
		}
		return nil
	})
	if err != nil && !errors.Is(err, errGated) && out.outcome == "" {
		return failed(err)
	}
	return out
}

// errGated rolls back the savepoint of an action a gate blocked.
var errGated = errors.New("schedules: a gate blocked the run")

// act runs the gates after hands-off and the action of one kind.
func (m *Module) act(ctx context.Context, tx *store.Tx, s store.Schedule, a fields) (outcome, error) {
	switch a.str("kind") {
	case protocol.ScheduleSend:
		return m.actSend(ctx, tx, s, a)
	case protocol.ScheduleLaunch:
		return m.actLaunch(ctx, tx, s, a)
	case protocol.ScheduleCoordinator:
		return m.actCoordinator(ctx, tx, s, a)
	case protocol.ScheduleResume:
		return m.actResume(ctx, tx, s, a)
	}
	return outcome{}, protocol.Invalid("the schedule's action has no kind this console knows")
}

// pausedProject says whether the project is paused; a session of no project never is.
func pausedProject(ctx context.Context, tx *store.Tx, projectID string) (store.Project, bool, error) {
	if projectID == "" {
		return store.Project{}, false, nil
	}
	p, err := tx.GetProject(ctx, projectID)
	if errors.Is(err, store.ErrNotFound) {
		return p, false, protocol.NewError(protocol.CodeNotFound, "the schedule's project is gone")
	}
	if err != nil {
		return p, false, err
	}
	return p, p.Paused, nil
}

func (m *Module) actSend(ctx context.Context, tx *store.Tx, s store.Schedule, a fields) (outcome, error) {
	to := a.str("to")
	if id := a.str("project"); id != "" && strings.HasPrefix(to, protocol.AddressCoordinator) {
		// coordinator:<slug> is resolved through the project's ID, so a later change of its slug does not lose it.
		p, err := tx.GetProject(ctx, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && p.ArchivedAt != nil) {
			return outcome{}, protocol.NewError(protocol.CodeNotFound, "the project of %s is gone", to)
		}
		if err != nil {
			return outcome{}, err
		}
		to = protocol.AddressCoordinator + p.Slug
	}
	projectID, err := m.msgs.SendTarget(ctx, tx, m.owner, to)
	if err != nil {
		return outcome{}, err
	}
	if _, paused, err := pausedProject(ctx, tx, projectID); err != nil {
		return outcome{}, err
	} else if paused {
		return skipped(protocol.SkipPaused, ""), nil
	}
	expires, _, _ := a.int("expires_in_ms")
	ids, after, err := m.msgs.SendScheduled(ctx, tx, m.owner, s.ID, protocol.SendBody{
		To: to, Kind: a.str("message_kind"), Body: a.str("body"), ExpiresInMs: expires,
	})
	if err != nil {
		return outcome{after: after}, err
	}
	out := done()
	out.messageIDs, out.after = ids, after
	return out, nil
}

func (m *Module) actLaunch(ctx context.Context, tx *store.Tx, s store.Schedule, a fields) (outcome, error) {
	p, paused, err := pausedProject(ctx, tx, a.str("project"))
	if err != nil {
		return outcome{}, err
	}
	if paused {
		return skipped(protocol.SkipPaused, ""), nil
	}
	machine, err := tx.GetMachine(ctx, a.str("machine"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && machine.Revoked()) {
		return outcome{}, protocol.NewError(protocol.CodeNotFound, "the schedule's machine is gone")
	}
	if err != nil {
		return outcome{}, err
	}
	if blocked, ok, err := m.limits(ctx, tx, p, machine, a.str("provider"), ""); err != nil || ok {
		return blocked, err
	}
	session, err := m.term.LaunchScheduled(ctx, tx, s.Action, s.ID)
	if err != nil {
		return outcome{}, err
	}
	out := done()
	out.laneID, out.launchID = session.LaneID, deref(session.LaunchID)
	return out, nil
}

// limits is the gate of the project limits, with the cap of the stream (its ID, "" for none) of the lane it resumes: a
// skip with limit_reached and the limit in the detail, and true when one blocks.
func (m *Module) limits(ctx context.Context, tx *store.Tx, p store.Project, machine store.Machine, provider, stream string) (outcome, bool, error) {
	err := m.coord.ProjectLimits(ctx, tx, p, machine, provider, stream)
	var pe *protocol.Error
	switch {
	case err == nil:
		return outcome{}, false, nil
	case errors.As(err, &pe) && pe.Code() == protocol.CodeLimitReached:
		return skipped(protocol.SkipLimitReached, pe.Detail.Message), true, nil
	}
	return outcome{}, false, err
}

func (m *Module) actCoordinator(ctx context.Context, tx *store.Tx, s store.Schedule, a fields) (outcome, error) {
	p, paused, err := pausedProject(ctx, tx, a.str("project"))
	if err != nil {
		return outcome{}, err
	}
	if p.ArchivedAt != nil {
		return outcome{}, protocol.NewError(protocol.CodeNotFound, "the project %s is archived", p.Slug)
	}
	if paused {
		return skipped(protocol.SkipPaused, ""), nil
	}
	if lane := deref(p.CoordinatorLaneID); lane != "" {
		current, err := tx.GetSession(ctx, lane)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return outcome{}, err
		}
		if err == nil && current.Live() {
			if a.str("if_running") != ifRunningSend {
				return skipped(protocol.SkipCoordinatorRunning, ""), nil
			}
			return m.sendPrompt(ctx, tx, s, protocol.AddressCoordinator+p.Slug, a)
		}
	}
	session, err := m.coord.StartScheduled(ctx, tx, p, s.Action, false, s.ID)
	if err != nil {
		return outcome{}, err
	}
	out := done()
	out.laneID, out.launchID = session.LaneID, deref(session.LaunchID)
	return out, nil
}

func (m *Module) actResume(ctx context.Context, tx *store.Tx, s store.Schedule, a fields) (outcome, error) {
	laneID := a.str("lane_id")
	lane, err := tx.GetSession(ctx, laneID)
	missing := errors.Is(err, store.ErrNotFound)
	if err != nil && !missing {
		return outcome{}, err
	}
	var p store.Project
	if !missing {
		var paused bool
		if p, paused, err = pausedProject(ctx, tx, deref(lane.ProjectID)); err != nil {
			return outcome{}, err
		} else if paused {
			return skipped(protocol.SkipPaused, ""), nil
		}
	}
	if missing {
		return outcome{}, protocol.NewError(protocol.CodeNotFound, "lane:%s is no session: retention deleted it", laneID)
	}
	if lane.Live() {
		if a.str("if_running") != ifRunningSend {
			return skipped(protocol.SkipLaneRunning, ""), nil
		}
		return m.sendPrompt(ctx, tx, s, protocol.AddressLane+lane.LaneID, a)
	}
	if lane.Role == store.RoleWorker {
		machine, err := tx.GetMachine(ctx, lane.MachineID)
		if err != nil {
			return outcome{}, err
		}
		if blocked, ok, err := m.limits(ctx, tx, p, machine, lane.Provider, deref(lane.StreamID)); err != nil || ok {
			return blocked, err
		}
	}
	prompt, _ := a.optStr("prompt")
	var session store.Session
	if lane.Role == store.RoleCoordinator {
		if deref(p.CoordinatorLaneID) != lane.LaneID || p.CoordinatorAdopted {
			return outcome{}, protocol.Invalid("%s is no longer its project's coordinator as the console launched it", lane.Handle)
		}
		session, err = m.coord.StartScheduled(ctx, tx, p, s.Action, true, s.ID)
	} else {
		session, err = m.term.ResumeScheduled(ctx, tx, lane.LaneID, prompt, s.ID)
	}
	if err != nil {
		return outcome{}, err
	}
	out := done()
	out.laneID, out.launchID = session.LaneID, deref(session.LaunchID)
	return out, nil
}

// sendPrompt sends the action's prompt to a running session as the owner's messages, in numbered parts of at most
// 8 KiB when it is longer: the if_running send of a coordinator or a resume.
func (m *Module) sendPrompt(ctx context.Context, tx *store.Tx, s store.Schedule, to string, a fields) (outcome, error) {
	prompt := a.str("prompt")
	if prompt == "" {
		return outcome{}, protocol.Invalid("the schedule has no prompt to send to the running session")
	}
	out := done()
	var afters []func(context.Context)
	for _, part := range promptParts(prompt) {
		ids, after, err := m.msgs.SendScheduled(ctx, tx, m.owner, s.ID, protocol.SendBody{To: to, Kind: messageInstruction, Body: part})
		if after != nil {
			afters = append(afters, after)
		}
		if err != nil {
			return outcome{after: joinAfter(afters)}, err
		}
		out.messageIDs = append(out.messageIDs, ids...)
	}
	out.after = joinAfter(afters)
	return out, nil
}

func joinAfter(fs []func(context.Context)) func(context.Context) {
	if len(fs) == 0 {
		return nil
	}
	return func(ctx context.Context) {
		for _, f := range fs {
			f(ctx)
		}
	}
}

// runNow is Run now (schedules.md, "Run now"): one run with the trigger manual and the request's time as its slot,
// the gates and the action as a firing, schedule.fired by the owner; next_run_at and the last run are not touched. A
// second request in the same millisecond answers the first run.
func (m *Module) runNow(ctx context.Context, id string, by store.Actor) (store.ScheduleRun, error) {
	var f fired
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		s, err := tx.LockSchedule(ctx, id)
		if err != nil {
			return err
		}
		now := tx.Now().UnixMilli()
		if run, err := tx.GetScheduleRun(ctx, s.ID, protocol.TriggerManual, now); err == nil {
			f = fired{run: run, schedule: s}
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		f = fired{schedule: s, result: m.perform(ctx, tx, s)}
		f.run = runOf(tx, s.ID, protocol.TriggerManual, now, now, f.result)
		if err := tx.InsertScheduleRuns(ctx, []store.ScheduleRun{f.run}); err != nil {
			return err
		}
		return tx.ScheduleFired(ctx, s.ID, firedData(s, f, now), by)
	})
	if err != nil {
		if errors.Is(err, store.ErrSlotClaimed) {
			// Another request of this millisecond won the claim between the lookup and the insert.
			return m.st.GetScheduleRun(ctx, id, protocol.TriggerManual, m.now().UnixMilli())
		}
		return store.ScheduleRun{}, err
	}
	m.afterRun(ctx, f, false)
	return f.run, nil
}
