package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// refused is a report the console will not apply, as opposed to a console that failed. The text is what goes into
// the detail of the rejection, so it says what is wrong and never repeats what the daemon sent.
type refused struct{ detail string }

func (r *refused) Error() string { return r.detail }

func refuse(format string, args ...any) error { return &refused{detail: fmt.Sprintf(format, args...)} }

// refusalDetail says whether err is a refusal of a report, and the detail to answer it with. The store's answers
// that mean "this report does not fit what is stored" count; any other error is the console's own failure.
func refusalDetail(err error) (string, bool) {
	var r *refused
	switch {
	case errors.As(err, &r):
		return r.detail, true
	case errors.Is(err, store.ErrNotFound):
		return "the record it names does not exist", true
	case errors.Is(err, store.ErrConflict):
		return "it conflicts with a stored record", true
	case errors.Is(err, store.ErrInvalidTransition):
		return "it is not allowed from the stored state", true
	case errors.Is(err, store.ErrInvalid):
		return "it is not valid", true
	}
	return "", false
}

// applier applies what one machine reports, inside one transaction: session rows, facts and rollups. It collects
// what the caller must do after the transaction commits (the lane assignments for the lane book).
type applier struct {
	c       *Console
	machine store.Machine
	// capacity is the machine's capacity as the batch leaves it.
	capacity bool
	// snapshot is true while a heartbeat snapshot is applied. A snapshot has no place in the order of the
	// journal, so it fills what is missing and never moves a lane backwards.
	snapshot bool

	projects  map[string]bool
	assigned  []protocol.LaneAssignment
	confirmed []string
	// ended holds the lanes this batch ended without a row of their own (a duplicate that a launch took the
	// process from, a lane the snapshot left out): an assignment that waits for such a lane is withdrawn.
	ended     []string
	seenLanes map[string]bool
	// typed are the pending commands the batch deleted as typed, each [lane, command], told to the
	// CommandListeners once the batch commits.
	typed [][2]string
	// waiting are the reasons atcd gave, in the batch, why pending commands wait, each with its lane, told to the
	// CommandListeners once the batch commits.
	waiting []CommandWaitingReport
}

func (c *Console) newApplier(m store.Machine) *applier {
	return &applier{c: c, machine: m, capacity: m.CapacityAvailable, seenLanes: map[string]bool{}}
}

// rowResult is what one applied row says about its lane.
type rowResult struct {
	laneID    string
	assigned  *protocol.LaneAssignment
	confirmed string
	// ended is a lane the event ended besides its own: the observed duplicate a launch took the process from.
	ended string
}

// record keeps the outcome of a row that was applied.
func (a *applier) record(res rowResult) {
	if res.laneID != "" {
		a.seenLanes[res.laneID] = true
	}
	if res.assigned != nil {
		a.assigned = append(a.assigned, *res.assigned)
	}
	if res.confirmed != "" {
		a.confirmed = append(a.confirmed, res.confirmed)
	}
	if res.ended != "" {
		a.ended = append(a.ended, res.ended)
	}
}

// commitLanes hands the assignments of a committed transaction to the lane book, and withdraws those of the lanes
// it ended.
func (a *applier) commitLanes() { a.c.lanes.record(a.machine.ID, a.assigned, a.confirmed, a.ended) }

func (a *applier) actor() store.Actor { return store.MachineActor(a.machine.ID) }

// knownProject returns the project ID when the registry holds it and "" otherwise, so that a row naming a project
// the console has never heard of is applied without it.
func (a *applier) knownProject(ctx context.Context, tx *store.Tx, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	if a.projects == nil {
		projects, err := tx.ListProjects(ctx, true)
		if err != nil {
			return "", err
		}
		a.projects = make(map[string]bool, len(projects))
		for _, p := range projects {
			a.projects[p.ID] = true
		}
	}
	if a.projects[id] {
		return id, nil
	}
	return "", nil
}

// applyRow applies one row of the session discovery field list to the stored sessions (worker-protocol.md,
// "Event upload"). A row with no lane that names a process the console does not know starts an observed session
// and gets a lane. A row for a known lane updates it: a new provider session ID starts the next generation, a
// new state is a state change, and the other fields are patched. An end (session.ended, or a row in state
// ended) ends the lane. The managed lane of a launch that has not started is left to the launch_started fact.
func (a *applier) applyRow(ctx context.Context, tx *store.Tx, row protocol.SessionRow, end *protocol.SessionEndInfo) (rowResult, error) {
	var res rowResult
	ending := end != nil || row.State == protocol.StateEnded
	s, found, byLane, orphan, err := a.resolve(ctx, tx, row)
	if err != nil {
		return res, err
	}
	if !found {
		// A managed lane the console never stored (its database was restored from a backup older than the
		// launch) is adopted as an observed session, like any process no lane owns, and so is the process of a
		// managed lane the console ended while it still runs; one that ended stays ended.
		if ending || (row.Kind == protocol.KindManaged && orphan == nil) {
			return res, nil
		}
		if s, err = a.discover(ctx, tx, row, orphan); err != nil {
			return res, err
		}
		if orphan != nil && orphan.LaneID != "" {
			a.c.log.Warn("a managed lane's process outlived its lane; it is adopted as an observed session",
				"machine", a.machine.Name, "ended_lane", orphan.LaneID, "end_reason", deref(orphan.EndReason),
				"lane", s.LaneID, "pid", row.PID)
		}
	}
	res.laneID = s.LaneID
	if ending {
		res.confirmed = s.LaneID
		return res, a.end(ctx, tx, s, row, end)
	}
	if s.State == store.StatePending {
		res.confirmed = s.LaneID
		return res, nil
	}
	if s, err = a.advance(ctx, tx, s, row); err != nil {
		return res, err
	}
	if err = a.dialogSeen(ctx, tx, s); err != nil {
		return res, err
	}
	if byLane {
		res.confirmed = s.LaneID
	} else {
		res.assigned = &protocol.LaneAssignment{
			PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, LaneID: s.LaneID, Generation: s.Generation,
		}
		if orphan != nil {
			// The row names a managed lane the console does not know, or one it ended: the assignment takes the
			// process from it.
			res.assigned.Replaces = string(row.LaneID)
		}
	}
	return res, nil
}

// resolve finds the session a row is about. The lane the row carries wins when it is a live lane of this
// machine. A lane of another machine is refused, and so is a row of another provider than its live lane's: a lane
// runs one provider, so such a row is about another process (an agent that the lane's session started in its
// pane). A row whose lane is unknown or ended, and a row with no lane, is matched by its process key, and found is
// false when no live session owns that key. orphan is set when the row is of a managed lane that the console
// adopts as an observed session: one it does not know at all (an empty session), or one it ended while the lane's
// own process still runs (the ended session).
func (a *applier) resolve(ctx context.Context, tx *store.Tx, row protocol.SessionRow) (s store.Session, found, byLane bool, orphan *store.Session, err error) {
	if row.LaneID != "" {
		s, err := tx.GetSession(ctx, string(row.LaneID))
		switch {
		case err == nil && s.MachineID != a.machine.ID:
			return store.Session{}, false, false, nil, refuse("the lane belongs to another machine")
		case err == nil && s.Live() && row.Provider != "" && row.Provider != s.Provider:
			return store.Session{}, false, false, nil, refuse("the row is of a %s process, and the lane runs %s", row.Provider, s.Provider)
		case err == nil && s.Live():
			if s.PID != nil && s.ProcessStartedAt != nil && (*s.PID != row.PID || *s.ProcessStartedAt != row.ProcessStartedAt) {
				if !matchesHandoff(s, row) {
					return store.Session{}, false, false, nil, refuse("the row is of another process than the lane")
				}
				s, err = tx.UpdateSession(ctx, s.LaneID, store.SessionUpdate{PID: &row.PID, ProcessStartedAt: &row.ProcessStartedAt, Actor: a.actor()})
				if err != nil {
					return store.Session{}, false, false, nil, err
				}
			}
			return s, true, true, nil, nil
		case err == nil && s.Kind == store.KindManaged && outlived(s, row):
			orphan = &s
		case err == nil && s.Kind == store.KindManaged:
			// A managed lane that ended is the console's to relaunch, never the daemon's to revive.
			return store.Session{}, false, false, nil, nil
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return store.Session{}, false, false, nil, err
		case errors.Is(err, store.ErrNotFound) && row.Kind == protocol.KindManaged:
			orphan = &store.Session{}
		}
	}
	s, err = tx.FindLiveSessionByProcess(ctx, a.machine.ID, row.PID, row.ProcessStartedAt)
	switch {
	case err == nil:
		return s, true, false, orphan, nil
	case errors.Is(err, store.ErrNotFound):
		return store.Session{}, false, false, orphan, nil
	}
	return store.Session{}, false, false, orphan, err
}

// matchesHandoff checks the daemon's attestation against this exact launch and pane. The daemon proves
// the former owner's absence (or launch-wrapper ancestry); pane membership alone cannot change the owner.
func matchesHandoff(s store.Session, row protocol.SessionRow) bool {
	previous := row.ReplacesProcess
	return previous != nil && s.Kind == store.KindManaged && row.Kind == protocol.KindManaged &&
		row.State != protocol.StateEnded &&
		(row.Generation == s.Generation || row.Generation == s.Generation+1 && row.ProviderSessionID != "" &&
			deref(s.ProviderSessionID) != "" && row.ProviderSessionID != deref(s.ProviderSessionID)) &&
		previous.PID == *s.PID && previous.ProcessStartedAt == *s.ProcessStartedAt &&
		row.LaunchID != "" && row.LaunchID == deref(s.LaunchID) && s.TmuxConsole && row.TmuxConsole &&
		row.TmuxSocket == deref(s.TmuxSocket) && samePane(row.TmuxTarget, deref(s.TmuxTarget))
}

func samePane(a, b string) bool {
	_, paneA, okA := strings.Cut(a, ":")
	_, paneB, okB := strings.Cut(b, ":")
	return okA && okB && paneA != "" && paneA == paneB
}

// outlived says a row reports the process of a managed lane that the console ended as gone (process_gone or
// exited) while the process still runs: the row is not an end, and it names the lane's own process, by its
// provider and process key. A lane that a stop (whatever its end reason), a failed launch or a revoked machine
// ended is not taken back, since a row of its process can be older than its end.
func outlived(s store.Session, row protocol.SessionRow) bool {
	reason := deref(s.EndReason)
	return row.State != protocol.StateEnded && s.StopRequestedAt == nil &&
		(reason == protocol.EndProcessGone || reason == protocol.EndExited) &&
		row.Provider == s.Provider && s.PID != nil && *s.PID == row.PID &&
		s.ProcessStartedAt != nil && *s.ProcessStartedAt == row.ProcessStartedAt
}

// launchedOwnership is what the process of an ended managed lane keeps of its launch when the console adopts it
// (worker-protocol.md, "Heartbeat"): the coordinator that launched it, and its role when that is a worker or an
// on-demand role a coordinator launched. A coordinator or a standing role becomes driven, with no coordinator: the
// owner restarts or adopts those, and a second session with their role would act as them.
func (a *applier) launchedOwnership(ctx context.Context, tx *store.Tx, ended store.Session) (role, coordinator string, err error) {
	coordinator = deref(ended.CoordinatorLaneID)
	switch {
	case ended.Role == store.RoleWorker:
		return store.RoleWorker, coordinator, nil
	case protocol.BuiltinRole(ended.Role) || coordinator == "" || ended.ProjectID == nil:
		return store.RoleDriven, "", nil
	}
	r, err := tx.FindRole(ctx, *ended.ProjectID, ended.Role)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return store.RoleDriven, "", nil
	case err != nil:
		return "", "", err
	case r.Standing():
		return store.RoleDriven, "", nil
	}
	return ended.Role, coordinator, nil
}

// heldLaunch is the launch whose ownership a process seen again keeps: an adopted worker whose observed lane the
// absence rule ended is discovered with the launch's role and coordinator, as the first adoption did, but only when
// its newest observed session since the launch still held them. One the owner gave another role or released stays
// the owner's, and is discovered driven (worker-protocol.md, "Heartbeat"). nil when the process has no such launch.
func (a *applier) heldLaunch(ctx context.Context, tx *store.Tx, row protocol.SessionRow) (*store.Session, error) {
	launch, err := tx.FindLaunchOfProcess(ctx, a.machine.ID, row.Provider, row.PID, row.ProcessStartedAt)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	previous, err := tx.FindPredecessorOfProcess(ctx, a.machine.ID, row.Provider, row.PID, row.ProcessStartedAt, launch.CreatedAt)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return &launch, nil
	case err != nil:
		return nil, err
	}
	role, coordinator, err := a.launchedOwnership(ctx, tx, launch)
	if err != nil {
		return nil, err
	}
	if previous.Role != role || deref(previous.CoordinatorLaneID) != coordinator {
		return nil, nil
	}
	return &launch, nil
}

// discover starts the observed session of a row no lane owns. The process of a managed lane the console ended
// keeps that lane's project, which a managed row does not carry, and its name when the row has none; its handle
// derives from the lane's, which the ended lane keeps, so it takes the first free suffix. It keeps the launch's
// ownership too (launchedOwnership), and so does a process discovered again whose launch the lineage names.
func (a *applier) discover(ctx context.Context, tx *store.Tx, row protocol.SessionRow, ended *store.Session) (store.Session, error) {
	project, err := a.knownProject(ctx, tx, row.ProjectID)
	if err != nil {
		return store.Session{}, err
	}
	parent, err := a.nestedParent(ctx, tx, row, "")
	if err != nil {
		return store.Session{}, err
	}
	if parent != nil && parent.ProjectID != nil {
		project = *parent.ProjectID
	}

	if (ended == nil || ended.LaneID == "") && row.PID > 0 {
		launch, err := a.heldLaunch(ctx, tx, row)
		if err != nil {
			return store.Session{}, err
		}
		if launch != nil {
			ended = launch
		}
	}
	var handle, role, coordinator string
	if ended != nil && ended.LaneID != "" {
		if role, coordinator, err = a.launchedOwnership(ctx, tx, *ended); err != nil {
			return store.Session{}, err
		}
		if project == "" && ended.ProjectID != nil {
			if project, err = a.knownProject(ctx, tx, *ended.ProjectID); err != nil {
				return store.Session{}, err
			}
		}
		if row.Title == "" {
			row.Title = deref(ended.Title)
		}
		handle = ended.Handle
	}
	// A nested session works for its parent's stream, and the process of a launch the console ended keeps that
	// launch's, as it keeps its role, while the project is the one the stream belongs to. Discovery never makes a
	// coordinator (launchedOwnership answers a worker, driven or an on-demand role), so the rule that a nested
	// coordinator takes none is patch's, for a session the owner adopts as one.
	var stream string
	switch {
	case parent != nil && parent.ProjectID != nil:
		stream = deref(parent.StreamID)
	case ended != nil && ended.ProjectID != nil && *ended.ProjectID == project:
		stream = deref(ended.StreamID)
	}
	pid, started := row.PID, row.ProcessStartedAt
	d := store.Discovered{
		MachineID: a.machine.ID, ProjectID: project, Provider: row.Provider, State: row.State,
		StateReason: row.StateReason, StateSource: row.StateSource, StateAt: row.StateAt,
		ProviderSessionID: row.ProviderSessionID, TerminalKind: row.TerminalKind, TTY: row.TTY,
		TmuxSocket: row.TmuxSocket, TmuxConsole: row.TmuxConsole, TmuxTarget: row.TmuxTarget,
		PID: &pid, ProcessStartedAt: &started, CWD: row.CWD, Branch: row.Branch, Title: row.Title,
		Model: row.Model, Effort: row.Effort, CLIVersion: row.CLIVersion, Entrypoint: row.Entrypoint,
		Subagents: row.Subagents, Warnings: row.Warnings,
		ClientPID:      positive(row.ClientPID),
		LastActivityAt: positive(row.LastActivityAt),
		StartedAt:      positive(row.StartedAt),
		HandleName:     handle,
		Role:           role, CoordinatorLaneID: coordinator,
		StreamID: stream,
	}
	if parent != nil {
		d.ParentLaneID = parent.LaneID
	}
	if row.Messaging != nil {
		if d.Messaging, err = json.Marshal(row.Messaging); err != nil {
			return store.Session{}, err
		}
	}
	if len(row.SubagentList) > 0 {
		if d.SubagentList, err = json.Marshal(row.SubagentList); err != nil {
			return store.Session{}, err
		}
	}
	s, _, err := tx.DiscoverSession(ctx, d)
	return s, err
}

// end ends the lane of an ended row. The end reason defaults to exited: the process is gone and nothing else is
// known.
func (a *applier) end(ctx context.Context, tx *store.Tx, s store.Session, row protocol.SessionRow, info *protocol.SessionEndInfo) error {
	params := store.EndParams{Reason: protocol.EndExited, At: row.StateAt, Source: sourceOr(row.StateSource, store.StateSourceProcess), Actor: a.actor()}
	if info != nil {
		if info.EndReason != "" {
			params.Reason = info.EndReason
		}
		params.ExitCode, params.Signal = info.ExitCode, info.Signal
	}
	// The final row lists the subagents with none active (session-discovery.md, "Subagents").
	if s.Live() && !sameSubagents(s.SubagentList, row.SubagentList) {
		raw, err := json.Marshal(nonNilSubagents(row.SubagentList))
		if err != nil {
			return err
		}
		if _, err := tx.UpdateSession(ctx, s.LaneID, store.SessionUpdate{SubagentList: raw, Actor: a.actor()}); err != nil {
			return err
		}
	}
	_, _, err := tx.EndSession(ctx, s.LaneID, params)
	return err
}

// advance applies a row to a live session: the provider session ID, the state, then the other fields.
func (a *applier) advance(ctx context.Context, tx *store.Tx, s store.Session, row protocol.SessionRow) (store.Session, error) {
	var err error
	if row.ProviderSessionID != "" {
		switch current := deref(s.ProviderSessionID); {
		case current == "":
			if _, err = tx.BindProviderSession(ctx, s.LaneID, s.Generation, row.ProviderSessionID); err != nil {
				return s, err
			}
			bound := row.ProviderSessionID
			s.ProviderSessionID = &bound
		case current != row.ProviderSessionID && !a.snapshot:
			if s, err = tx.StartGeneration(ctx, s.LaneID, store.GenerationStart{
				Reason: store.StartClear, ProviderSessionID: row.ProviderSessionID, Actor: a.actor(),
			}); err != nil {
				return s, err
			}
		}
	}
	// The launch fact can arrive after discovery already observed this provider state. Its timestamp
	// describes reporting, not a newer provider transition, so it cannot pin the lane at starting.
	if s.State == store.StateStarting && deref(s.StateSource) == store.StateSourceProcess &&
		(row.State == protocol.StateWorking || row.State == protocol.StateIdle || row.State == protocol.StateWaitingForInput) &&
		(row.StateSource == protocol.SourceRegistry || row.StateSource == protocol.SourceTranscript || row.StateSource == protocol.SourceRollout) {
		row.StateAt = max(row.StateAt, s.StateAt+1)
	}
	newer := row.StateAt > s.StateAt
	// The end of a compaction applies whatever its date: after an atcd restart in the middle of one, discovery
	// dates the first-sight row at the start of the turn, older than the stored start of the compaction. The end
	// is dated after the start it ends. A start that is not newer still moves nothing.
	if !newer && store.CompactionMove(s, row.State, row.StateReason) && row.StateReason != protocol.StateReasonCompacting {
		row.StateAt, newer = s.StateAt+1, true
	}
	if (row.State != s.State || (deref(s.StateReason) == "no_transcript" && row.StateReason != "no_transcript") || store.CompactionMove(s, row.State, row.StateReason)) && newer {
		if s, _, err = tx.SetSessionState(ctx, s.LaneID, store.StateChange{
			To: row.State, Reason: row.StateReason, Source: sourceOr(row.StateSource, store.StateSourceProcess),
			At: row.StateAt, Actor: a.actor(),
		}); err != nil {
			return s, err
		}
	}
	update, changed, err := a.patch(ctx, tx, s, row)
	if err != nil || !changed {
		return s, err
	}
	return tx.UpdateSession(ctx, s.LaneID, update)
}

// patch computes what a row changes in the stored fields of a session, and nothing else: an update that changes
// nothing writes nothing, so a snapshot of unchanged sessions costs reads only. The role is the console's alone:
// a row carries none, and nothing here writes it, so a session the owner made a project's coordinator stays one
// whatever its machine reports (coordinators.md, "How the console applies this"). A coordinator's project is the
// console's too, as is every managed lane's launch project: a discovered directory never moves either.
func (a *applier) patch(ctx context.Context, tx *store.Tx, s store.Session, row protocol.SessionRow) (store.SessionUpdate, bool, error) {
	u := store.SessionUpdate{Actor: a.actor()}
	changed := false
	set := func(dst **string, current *string, want string) {
		if want != "" && (current == nil || *current != want) {
			*dst = &want
			changed = true
		}
	}
	project, err := a.knownProject(ctx, tx, row.ProjectID)
	if err != nil {
		return u, false, err
	}
	if s.Kind == store.KindObserved {
		parentID := row.ParentLaneID
		if s.ParentLaneID != nil {
			parentID = *s.ParentLaneID
		}
		parentRow := row
		parentRow.ParentLaneID = parentID
		parent, err := a.nestedParent(ctx, tx, parentRow, s.LaneID)
		if err != nil {
			return u, false, err
		}
		if parent != nil {
			if parent.ProjectID != nil {
				project = *parent.ProjectID
				if s.Role != store.RoleCoordinator {
					set(&u.StreamID, s.StreamID, deref(parent.StreamID))
				}
			}
			set(&u.ParentLaneID, s.ParentLaneID, parent.LaneID)
		}
	}
	if s.Kind == store.KindObserved && s.Role != store.RoleCoordinator {
		set(&u.ProjectID, s.ProjectID, project)
	}
	set(&u.TerminalKind, s.TerminalKind, row.TerminalKind)
	set(&u.TTY, s.TTY, row.TTY)
	set(&u.TmuxSocket, s.TmuxSocket, row.TmuxSocket)
	set(&u.TmuxTarget, s.TmuxTarget, row.TmuxTarget)
	set(&u.CWD, s.CWD, row.CWD)
	set(&u.WorktreePath, s.WorktreePath, row.WorktreePath)
	set(&u.Branch, s.Branch, row.Branch)
	if !keepsItsName(s) {
		set(&u.Title, s.Title, row.Title)
	}
	set(&u.Model, s.Model, row.Model)
	set(&u.Effort, s.Effort, row.Effort)
	set(&u.CLIVersion, s.CLIVersion, row.CLIVersion)
	set(&u.Entrypoint, s.Entrypoint, row.Entrypoint)
	if u.WorktreePath != nil && s.WorktreeState == store.WorktreeNone {
		present := store.WorktreePresent
		u.WorktreeState = &present
	}
	if row.TmuxSocket != "" && row.TmuxConsole != s.TmuxConsole {
		u.TmuxConsole, changed = &row.TmuxConsole, true
	}
	if row.ClientPID > 0 && (s.ClientPID == nil || *s.ClientPID != row.ClientPID) {
		u.ClientPID, changed = &row.ClientPID, true
	}
	if row.Subagents != s.Subagents {
		u.Subagents, changed = &row.Subagents, true
	}
	if last := row.LastActivityAt; last > 0 && (s.LastActivityAt == nil || last > *s.LastActivityAt) {
		u.LastActivityAt, changed = &last, true
	}
	if !slices.Equal(nonNilStrings(row.Warnings), nonNilStrings(s.Warnings)) {
		warnings := nonNilStrings(row.Warnings)
		u.Warnings, changed = &warnings, true
	}
	if row.Messaging != nil && !sameMessaging(s.Messaging, row.Messaging) {
		raw, err := json.Marshal(row.Messaging)
		if err != nil {
			return u, false, err
		}
		u.Messaging, changed = raw, true
	}
	if !sameSubagents(s.SubagentList, row.SubagentList) {
		raw, err := json.Marshal(nonNilSubagents(row.SubagentList))
		if err != nil {
			return u, false, err
		}
		u.SubagentList, changed = raw, true
	}
	return u, changed, nil
}

// keepsItsName says a row's title does not replace the session's: a Codex session the console launched has the name
// its launch gave (or the owner renamed it to), while the title discovery reports for it is the thread name Codex
// makes up. Claude Code's name is the launch's name already, and a /rename shows in the row, so Claude's rows keep
// naming the session (terminal.md, "Session names").
func keepsItsName(s store.Session) bool {
	return s.Provider == protocol.ProviderCodex && s.Kind == store.KindManaged && strings.TrimSpace(deref(s.Title)) != ""
}

// sameMessaging compares the stored messaging object with a row's, as the typed values, because Postgres does not
// keep the order of the keys it was given.
func sameMessaging(stored json.RawMessage, row *protocol.Messaging) bool {
	var have protocol.Messaging
	if len(stored) > 0 && json.Unmarshal(stored, &have) != nil {
		return false
	}
	a, errA := json.Marshal(have)
	b, errB := json.Marshal(row)
	return errA == nil && errB == nil && string(a) == string(b)
}

// sameSubagents compares the stored subagent_list with a row's, as typed values, as sameMessaging does.
func sameSubagents(stored json.RawMessage, row []protocol.Subagent) bool {
	var have []protocol.Subagent
	if len(stored) > 0 && json.Unmarshal(stored, &have) != nil {
		return false
	}
	return slices.Equal(have, row) || (len(have) == 0 && len(row) == 0)
}

func nonNilSubagents(list []protocol.Subagent) []protocol.Subagent {
	if list == nil {
		return []protocol.Subagent{}
	}
	return list
}

// endAbsent ends every live lane of the machine that the snapshot does not list, with end_reason exited
// (worker-protocol.md, "Heartbeat"). A managed launch that has no process yet is not live in this sense. A lane
// that changed within the grace period is spared, because the snapshot may be older than that change: the next
// snapshot decides.
func (a *applier) endAbsent(ctx context.Context, tx *store.Tx, rows []protocol.SessionRow) error {
	keys := make(map[protocol.ProcessKey]bool, len(rows))
	for _, row := range rows {
		keys[row.ProcessKey()] = true
	}
	live, err := tx.ListSessions(ctx, store.SessionFilter{MachineID: a.machine.ID, Live: true, Limit: 1000})
	if err != nil {
		return err
	}
	spare := a.c.nowMs() - a.c.opts.snapshotGrace.Milliseconds()
	for _, s := range live {
		if s.State == store.StatePending || s.PID == nil || s.ProcessStartedAt == nil {
			continue
		}
		if a.seenLanes[s.LaneID] || keys[protocol.ProcessKey{PID: *s.PID, ProcessStartedAt: *s.ProcessStartedAt}] || s.UpdatedAt > spare {
			continue
		}
		err := tx.Try(ctx, func(tx *store.Tx) error {
			_, _, err := tx.EndSession(ctx, s.LaneID, store.EndParams{
				Reason: protocol.EndExited, Source: store.StateSourceProcess, Actor: a.actor(),
			})
			return err
		})
		if err != nil {
			return err
		}
		a.ended = append(a.ended, s.LaneID)
		a.c.log.Info("lane ended: absent from the snapshot", "machine", a.machine.Name, "lane", s.LaneID)
	}
	return nil
}

func positive[T int | int64](n T) *T {
	if n <= 0 {
		return nil
	}
	return &n
}

func sourceOr(source, fallback string) string {
	if source == "" {
		return fallback
	}
	return source
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// nestedParent accepts only a different lane on this machine, without parent cycles.
func (a *applier) nestedParent(ctx context.Context, tx *store.Tx, row protocol.SessionRow, own string) (*store.Session, error) {
	if row.Kind == protocol.KindManaged || !protocol.ValidULID(row.ParentLaneID) || row.ParentLaneID == own || row.ParentLaneID == string(row.LaneID) {
		return nil, nil
	}
	parent, err := tx.GetSession(ctx, row.ParentLaneID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if parent.MachineID != a.machine.ID || (parent.PID != nil && parent.ProcessStartedAt != nil && *parent.PID == row.PID && *parent.ProcessStartedAt == row.ProcessStartedAt) {
		return nil, nil
	}
	seen := map[string]bool{own: true}
	current := parent
	for depth := 0; ; depth++ {
		if seen[current.LaneID] || depth >= 64 {
			return nil, nil
		}
		seen[current.LaneID] = true
		if current.ParentLaneID == nil {
			break
		}
		current, err = tx.GetSession(ctx, *current.ParentLaneID)
		if err != nil {
			return nil, err
		}
	}
	return &parent, nil
}
