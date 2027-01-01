package coordinators

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// MaxRestartsPerHour is how many times the console restarts a coordinator that ended within an hour before it gives
// up and tells the owner (coordinators.md, "Coordinator sessions").
const MaxRestartsPerHour = 3

// loop looks after the coordinators every tick, and at once when a change kicks it, until ctx ends.
func (m *Module) loop(ctx context.Context) {
	ticker := time.NewTicker(m.tick)
	defer ticker.Stop()
	wake := m.hub.Wait()
	m.superviseAll(ctx)
	var queueTimer *time.Timer
	var queueFire <-chan time.Time
	defer func() {
		if queueTimer != nil {
			queueTimer.Stop()
		}
	}()
	for {
		select {
		case <-wake:
			wake = m.hub.Wait()
			if queueFire == nil {
				queueTimer = time.NewTimer(100 * time.Millisecond)
				queueFire = queueTimer.C
			}
		case <-queueFire:
			queueFire = nil
			m.stage(ctx, stageIdleWorkers, m.superviseIdleWorkers)
			m.stage(ctx, stageLaunchQueue, m.runLaunchQueue)
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.superviseAll(ctx)
		case <-m.wake:
			m.superviseAll(ctx)
		case <-m.commandFire:
			if m.stage(ctx, stageExpireCommands, m.expireCommands) {
				// The one-shot timer has fired and the stage died before it re-armed it: try again in a tick's time.
				m.retryCommandTimer()
			}
			continue
		}
	}
}

// The stages of one tick. A panic in one is logged and the tick goes on with the next (coordinators.md, "The tick").
const (
	stageIdleWorkers     = "idle workers"
	stageLaunchQueue     = "launch queue"
	stageCompactions     = "compactions"
	stageSelfCommands    = "self commands"
	stageLoadCommands    = "load commands"
	stageCommandWaits    = "command wait notices"
	stageExpireApprovals = "expire approvals"
	stageSettleNotices   = "settle notices"
	stageSupervise       = "supervise"
	stageGuardNotices    = "budget guard notices"
	stageExpireCommands  = "expire commands"
)

// stage runs one stage of the loop and turns its panic into a log line, so a bug in one stage, or in the rows it reads,
// neither crashes the console nor stops the stages after it. A panic repeated every tick is logged once, as a failing
// project is. It reports whether the stage panicked.
func (m *Module) stage(ctx context.Context, name string, f func(context.Context)) (panicked bool) {
	err := console.Guard(ctx, func(ctx context.Context) error {
		m.hookStage(ctx, name)
		f(ctx)
		return nil
	})
	key := "stage:" + name
	m.mu.Lock()
	last := m.warned[key]
	if err == nil {
		delete(m.warned, key)
	} else {
		m.warned[key] = err.Error()
	}
	m.mu.Unlock()
	if err != nil && err.Error() != last {
		var p *console.PanicError
		stack := ""
		if errors.As(err, &p) {
			stack = string(p.Stack)
		}
		m.log.Error("a supervisor stage panicked", "stage", name, "error", err, "stack", stack)
	}
	return err != nil
}

// hookStage tells the tests' hook (WithStageHook) a stage begins.
func (m *Module) hookStage(ctx context.Context, name string) {
	if m.stageHook != nil {
		m.stageHook(ctx, name)
	}
}

// superviseAll settles the approvals that expired, then brings each project's coordinator to what the project
// wants. A failure is logged and tried again on the next tick.
func (m *Module) superviseAll(ctx context.Context) {
	defer m.sweeps.Add(1)
	m.stage(ctx, stageIdleWorkers, m.superviseIdleWorkers)
	m.stage(ctx, stageLaunchQueue, m.runLaunchQueue)
	m.stage(ctx, stageCompactions, m.queueCompactions)
	m.stage(ctx, stageSelfCommands, m.typeSelfCommands)
	m.stage(ctx, stageLoadCommands, m.loadCommands)
	m.stage(ctx, stageCommandWaits, m.noticeWaitingCommands)
	m.stage(ctx, stageExpireApprovals, func(ctx context.Context) {
		if _, err := m.st.ExpireApprovals(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("pending approvals could not be expired", "error", err)
		}
	})
	m.stage(ctx, stageSettleNotices, m.settleNotices)
	handsOff, err := m.st.HandsOff(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the hands-off switch could not be read", "error", err)
		}
		return
	}
	projects, err := m.st.ListProjects(ctx, false)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the projects could not be read", "error", err)
		}
		return
	}
	// The standing roles of every project, in one read beside the projects (roles.md, "Database cost").
	roles, err := m.st.ListLiveRoles(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the roles could not be read", "error", err)
		}
		return
	}
	// The streams that name a coordinator, in one read beside them (coordinators.md, "Streams").
	streams, err := m.st.ListCoordinatedStreams(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("the streams could not be read", "error", err)
		}
		return
	}
	m.stage(ctx, stageGuardNotices, func(ctx context.Context) {
		if err := m.noticeGuardWindows(ctx, projects); err != nil && ctx.Err() == nil {
			m.log.Warn("the budget guard's notifications could not be sent", "error", err)
		}
	})
	for _, p := range projects {
		err := console.Guard(ctx, func(ctx context.Context) error {
			m.hookStage(ctx, stageSupervise)
			return m.supervise(ctx, p, handsOff, roles, streams)
		})
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		last := m.warned[p.ID]
		if err == nil {
			delete(m.warned, p.ID)
		} else {
			m.warned[p.ID] = err.Error()
		}
		m.mu.Unlock()
		if err != nil && err.Error() != last {
			if panicked := (*console.PanicError)(nil); errors.As(err, &panicked) {
				m.log.Error("a project's coordinator could not be looked after: the step panicked", "project", p.Slug, "error", err, "stack", string(panicked.Stack))
			} else {
				m.log.Warn("a project's coordinator could not be looked after", "project", p.Slug, "error", err)
			}
		}
	}
}

// supervise looks after the standing sessions a project has: its coordinator, and each of its standing roles
// (roles.md, "Standing and on demand"), and each of its streams' coordinators (coordinators.md, "Streams"), through one
// loop body, superviseStanding.
func (m *Module) supervise(ctx context.Context, p store.Project, handsOff bool, roles []store.Role, streams []store.Stream) error {
	err := m.superviseStanding(ctx, p, coordinatorSpec{p: p}, handsOff)
	for _, r := range roles {
		if r.ProjectID == p.ID && r.Standing() {
			err = errors.Join(err, m.superviseStanding(ctx, p, roleSpec{p: p, r: r}, handsOff))
		}
	}
	for _, s := range streams {
		if s.ProjectID == p.ID {
			err = errors.Join(err, m.superviseStanding(ctx, p, streamSpec{p: p, s: s}, handsOff))
		}
	}
	return err
}

// superviseStanding looks after one standing session of a project. It never starts one a project does not have:
// only the owner does, by starting one or by adopting a session. A session the console launched that ended is
// restarted as the next generation of its lane, unless the owner stopped it, it ended too often, or its launch failed
// for a cause a restart cannot fix (PermanentLaunchFailure). A session the owner adopted is never restarted: when it
// ends, the project has none and the owner is told. At the manual level the spec says what happens (a coordinator is
// stopped or let go; a standing role's session is left alone). A paused project, or hands-off, restarts none and
// leaves a running one alone (its launches are refused and its messages held).
func (m *Module) superviseStanding(ctx context.Context, p store.Project, spec standing, handsOff bool) error {
	current, err := m.sessionOf(ctx, spec.lane())
	if err != nil || current == nil {
		return err
	}
	if spec.adopted() {
		switch {
		case !current.Live():
			return m.adoptedEnded(ctx, p, spec, *current)
		case p.Autonomy == store.AutonomyManual:
			return spec.atManual(ctx, m, *current)
		}
		return nil
	}
	if p.Autonomy == store.AutonomyManual {
		return spec.atManual(ctx, m, *current)
	}
	if p.Paused || handsOff || current.Live() || current.Kind != store.KindManaged || stoppedByOwner(*current) {
		return nil
	}
	failure, err := m.launchFailure(ctx, *current)
	if err != nil {
		return err
	}
	if failure != nil && PermanentLaunchFailure(failure.Code) {
		role, chosen := spec.(roleSpec)
		if !chosen || role.r.MachineChoice != "choose" {
			m.cannotStart(ctx, spec, *current, *failure)
			return nil
		}
		// A different machine may fix a machine-local permanent launch failure.
		// Never retry the failed machine merely because its discovery is stale.
		role.p.AllowedMachineIDs = slices.DeleteFunc(slices.Clone(role.p.AllowedMachineIDs), func(id string) bool { return id == current.MachineID })
		last := lastOptionsItem(*current)
		role.r.Model, role.r.Effort = last.Model, last.Effort
		if _, err := m.chooseRoleMachine(ctx, role.p, role.r, roleStart{Model: last.Model, Effort: last.Effort, AddDirs: last.AddDirs, CodexConfig: last.CodexConfig}, current.Provider, ""); err != nil {
			m.cannotStart(ctx, spec, *current, *failure)
			return nil
		}
		spec = role
	}
	restarts, err := m.st.RelaunchesSince(ctx, current.LaneID, m.nowMs()-time.Hour.Milliseconds())
	if role, ok := spec.(roleSpec); ok && role.r.MachineChoice == "choose" {
		restarts, err = m.st.RoleRestartsSince(ctx, p.ID, role.r.Slug, m.nowMs()-time.Hour.Milliseconds())
	}
	if err != nil {
		return err
	}
	if restarts >= MaxRestartsPerHour {
		m.giveUp(ctx, spec, *current, restarts, failure)
		return nil
	}
	return spec.restart(ctx, m, *current)
}

// restartCoordinator is the console's own restart of a coordinator it launched that ended: resumed or fresh, by the
// project's coordinator_restart_resume (restartresume.go).
func (m *Module) restartEndedCoordinator(ctx context.Context, p store.Project, spec standing, current store.Session) error {
	resume, verdict, err := m.restartPlan(ctx, p, current)
	if err != nil {
		return err
	}
	body := StartRequest{Resume: resume, resumeAttempted: resume}
	if resume {
		notice := ResumeNotice(current.Generation+1, deref(current.EndReason))
		body.Prompt, body.notice = &notice, true
	}
	body.guard = func(ctx context.Context, q *store.Queries) error {
		return stillRestarts(ctx, q, spec, current.LaneID)
	}
	_, err = m.restart(ctx, nil, p, current, body, verdict, store.SystemActor)
	if errors.Is(err, errSuperseded) {
		return nil
	}
	return err
}

// errSuperseded says the supervisor's restart of a standing session no longer applies: the owner changed what it was
// decided on after the supervisor read it. The restart is skipped quietly; the next tick decides again.
var errSuperseded = errors.New("the restart was superseded")

// stillRestarts reads again, in the transaction that stores the console's own restart of a standing session, what
// superviseStanding decided on from the rows superviseAll read before it: that the project is live, not paused and
// not at manual, that hands-off is off, and that the standing session still names this lane, which the console
// launched. The transaction took the events lock first, like every write transaction (data-model.md), and the role's
// row and the project's are read FOR UPDATE besides, so an adoption, a release, a pause or a change of autonomy the owner commits meanwhile is
// seen here or waits for the restart. Any change returns errSuperseded.
func stillRestarts(ctx context.Context, q *store.Queries, spec standing, lane string) error {
	var (
		fresh     standing
		projectID string
	)
	switch s := spec.(type) {
	case coordinatorSpec:
		projectID = s.p.ID
	case roleSpec:
		r, err := q.LockRole(ctx, s.r.ID)
		if errors.Is(err, store.ErrNotFound) {
			return errSuperseded
		}
		if err != nil {
			return err
		}
		if !r.Standing() {
			return errSuperseded
		}
		s.r.LaneID, s.r.Adopted = r.LaneID, r.Adopted
		fresh, projectID = s, s.p.ID
	case streamSpec:
		stream, err := q.LockStream(ctx, s.s.ID)
		if errors.Is(err, store.ErrNotFound) {
			return errSuperseded
		}
		if err != nil {
			return err
		}
		if stream.Lead != protocol.StreamLeadStanding {
			return errSuperseded
		}
		s.s = stream
		fresh, projectID = s, s.p.ID
	}
	p, err := q.LockProject(ctx, projectID)
	if errors.Is(err, store.ErrNotFound) {
		return errSuperseded
	}
	if err != nil {
		return err
	}
	if c, ok := spec.(coordinatorSpec); ok {
		c.p = p
		fresh = c
	}
	if _, ok := spec.(streamSpec); ok && !p.StandingLeadsAllowed {
		return errSuperseded
	}
	handsOff, err := q.HandsOff(ctx)
	if err != nil {
		return err
	}
	if p.ArchivedAt != nil || p.Paused || p.Autonomy == store.AutonomyManual || handsOff ||
		deref(fresh.lane()) != lane || fresh.adopted() {
		return errSuperseded
	}
	return nil
}

// sessionOf is the session a lane names, or nil when it names none or the session is gone.
func (m *Module) sessionOf(ctx context.Context, lane *string) (*store.Session, error) {
	if lane == nil {
		return nil, nil
	}
	s, err := m.st.GetSession(ctx, *lane)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// currentCoordinator is the session the project names as its coordinator, or nil.
func (m *Module) currentCoordinator(ctx context.Context, p store.Project) (*store.Session, error) {
	return m.sessionOf(ctx, p.CoordinatorLaneID)
}

// errNoCoordinatorMachine refuses a start when nothing names a live machine for the coordinator.
const errNoCoordinatorMachine = "no coordinator machine: choose one in the project's settings, or a default coordinator machine in Settings"

// coordinatorMachine is where the project's coordinator runs: the first of these that names a live machine, the
// project's coordinator_machine_id, the default_coordinator_machine setting, or the only live machine when exactly
// one is enrolled; else 400 invalid (coordinators.md, "How the console applies this").
func coordinatorMachine(ctx context.Context, q *store.Queries, p store.Project) (store.Machine, error) {
	if p.CoordinatorMachineID != nil {
		machine, err := q.GetMachine(ctx, *p.CoordinatorMachineID)
		if err == nil && !machine.Revoked() {
			return machine, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return store.Machine{}, err
		}
	}
	machine, err := q.DefaultCoordinatorMachine(ctx)
	if errors.Is(err, store.ErrNotFound) {
		home, homeErr := q.HomeRepository(ctx, p)
		if homeErr != nil && !errors.Is(homeErr, store.ErrNotFound) {
			return store.Machine{}, homeErr
		}
		if homeErr == nil {
			checkouts, err := q.ListRepositoryCheckouts(ctx, home.ID)
			if err != nil {
				return store.Machine{}, err
			}
			for _, checkout := range checkouts {
				candidate, err := q.GetMachine(ctx, checkout.MachineID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return store.Machine{}, err
				}
				if err == nil && !candidate.Revoked() {
					return candidate, nil
				}
			}
		}
		return store.Machine{}, protocol.Invalid(errNoCoordinatorMachine)
	}
	return machine, err
}

// stoppedByOwner says the owner asked the session to stop, which is final: the console restarts no coordinator the
// owner stopped.
func stoppedByOwner(s store.Session) bool {
	return strings.HasPrefix(deref(s.StopRequestedBy), store.ActorOwner+":")
}

// launchCoordinator starts a new coordinator lane in the checkout of the project's home repository, and records it
// as the project's coordinator in the same transaction: tx's, or one of its own when tx is nil. Its opening prompt is
// the owner's: the text given, which may be empty to send nothing, or the coordinator brief when none is given. Its
// launch options are the ones the request names, none otherwise.
func (m *Module) launchCoordinator(ctx context.Context, tx *store.Tx, p store.Project, machine store.Machine, body StartRequest, expected string, by store.Actor) (store.Session, error) {
	var brief string
	if body.Prompt != nil {
		brief = *body.Prompt
	} else {
		var err error
		if brief, err = m.openingPrompt(ctx, p, 1); err != nil {
			return store.Session{}, err
		}
	}
	opts := body.options(protocol.LaunchOptions{})
	model, effort := coordinatorTier(p, *p.CoordinatorProvider)
	var dropped bool
	if deref(p.CoordinatorEffort) == "" && body.Effort == nil {
		// The coordinator tier's effort is a default: an atcd that cannot apply one runs the CLI's, and the launch
		// records that it was dropped.
		effort, dropped = terminal.TierEffort(machine, effort, "")
	}
	if body.Model != nil {
		model = *body.Model
	}
	if body.Effort != nil {
		effort = *body.Effort
	}
	prepared, err := m.term.Prepare(ctx, terminal.LaunchRequest{
		LaunchID: protocol.NewULID(), Machine: machine.ID, Project: p.ID, Provider: *p.CoordinatorProvider,
		Role: protocol.RoleCoordinator, Mode: cmpOr(directoryMode(body.Directory), protocol.ModeCheckout), Directory: body.Directory, Name: body.Name, Prompt: brief, Model: model, Effort: effort,
		AddDirs: opts.AddDirs, CodexConfig: opts.CodexConfig, Safety: body.safety,
	}, by)
	if err != nil {
		return store.Session{}, err
	}
	// The coordinator runs at the coordinator tier, recorded as such (coordinators.md, "The coordinator's tier").
	prepared.Tier = protocol.TierCoordinator
	prepared.TierEffortDropped = dropped
	prepared.ScheduleID = body.ScheduleID
	var s store.Session
	save := func(ctx context.Context, tx *store.Tx) error {
		if err := stillCoordinator(ctx, tx.Queries, p, expected); err != nil {
			return err
		}
		var err error
		if s, _, err = tx.CreateLaunch(ctx, prepared); err != nil {
			return err
		}
		return tx.SetProjectCoordinator(ctx, p.ID, s.LaneID, false, by)
	}
	if tx != nil {
		err = save(ctx, tx)
	} else {
		err = m.st.InTx(ctx, save)
	}
	if err != nil {
		return s, err
	}
	if tx == nil {
		m.hub.Poke()
	}
	m.log.Info("coordinator launched", "project", p.Slug, "machine", machine.Name, "lane", s.LaneID)
	return s, nil
}

// restart starts the next generation of an ended coordinator in the project's home repository as it is now, in tx
// when it is not nil. Its opening prompt is the one given, which may be empty to send nothing; when none is given, a
// resume sends nothing, and a fresh start the project's coordinator prompt when the owner saved one, or else the
// opening prompt of the last generation: what the owner chose when the coordinator was started is what each restart
// sends again. A resume continues the last generation's conversation, on the lane's machine and with its provider.
// verdict says why a restart that was to resume starts fresh, for the launch event.
func (m *Module) restart(ctx context.Context, tx *store.Tx, p store.Project, current store.Session, body StartRequest, verdict resumeVerdict, by store.Actor) (store.Session, error) {
	prompt := body.Prompt
	var directory *string
	if body.Directory != "" {
		directory = &body.Directory
	}
	if own := strings.TrimSpace(p.CoordinatorPrompt); prompt == nil && own != "" && !body.Resume {
		prompt = &own
	}
	home, err := m.st.HomeRepository(ctx, p)
	if errors.Is(err, store.ErrNotFound) {
		return current, protocol.Invalid("the project %s has no repository for its coordinator to run in", p.Slug)
	}
	if err != nil {
		return current, err
	}
	req := terminal.RelaunchRequest{
		Resume: body.Resume, Prompt: prompt, Model: body.Model, Effort: body.Effort, Repository: home.ID, Directory: directory, Name: body.Name,
		ResumeAttempted: body.resumeAttempted,
		ResumeSkipped:   verdict.skipped, ContextPct: verdict.contextPct, ScheduleID: body.ScheduleID, PromptIsNotice: body.notice,
		Safety: body.safety, Guard: body.guard,
	}
	if body.AddDirs != nil || body.CodexConfig != nil {
		opts := body.options(lastOptions(current))
		req.Options = &opts
	}
	var s store.Session
	if tx != nil {
		s, err = m.term.RelaunchTx(ctx, tx, current.LaneID, req, by)
	} else {
		s, err = m.term.Relaunch(ctx, current.LaneID, req, by)
	}
	if err != nil {
		return s, err
	}
	m.log.Info("coordinator restarted", "project", p.Slug, "lane", s.LaneID, "generation", s.Generation, "resume", body.Resume, "resume_skipped", verdict.skipped)
	return s, nil
}

// giveUp tells the owner, once per generation, that a standing session ended too often to be restarted again, with
// the cause of its last launch failure when its last generation failed to launch.
func (m *Module) giveUp(ctx context.Context, spec standing, current store.Session, restarts int, failure *store.LaunchFailure) {
	if !m.firstTold(current) {
		return
	}
	m.log.Warn("standing session not restarted: it ended too often", "role", spec.slug(), "lane", current.LaneID, "restarts", restarts)
	last := deref(current.EndReason)
	if failure != nil {
		last += ", " + describeFailure(*failure)
	}
	m.notifyOwnerOperational(ctx, current, fmt.Sprintf("%s (lane:%s) ended again after %d restarts in the last hour (last end: %s), "+
		"so the console stopped restarting it. Restart it from the project page once the cause is fixed.",
		spec.title(), current.LaneID, restarts, last))
}

// cannotStart tells the owner, once per generation, that a standing session failed to launch for a cause a restart
// cannot fix, so the console does not restart it.
func (m *Module) cannotStart(ctx context.Context, spec standing, current store.Session, failure store.LaunchFailure) {
	if !m.firstTold(current) {
		return
	}
	m.log.Warn("standing session not restarted: its launch cannot succeed", "role", spec.slug(), "lane", current.LaneID, "code", failure.Code)
	m.notifyOwner(ctx, current.LaneID, fmt.Sprintf("%s (lane:%s) failed to launch (%s), and a restart would fail the same way, "+
		"so the console did not restart it. Fix the cause, then restart it from the project page.",
		spec.title(), current.LaneID, describeFailure(failure)))
}

// firstTold records that the owner is told the console stopped restarting this generation of a coordinator, and
// says whether this is the first time.
func (m *Module) firstTold(current store.Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	told := m.gaveUp[current.LaneID] == current.Generation
	m.gaveUp[current.LaneID] = current.Generation
	return !told
}

// describeFailure is a launch failure as a notice names it: its code, and its detail when it has one.
func describeFailure(f store.LaunchFailure) string {
	if f.Detail == "" {
		return "launch failure " + f.Code
	}
	return fmt.Sprintf("launch failure %s: %s", f.Code, f.Detail)
}

// PermanentLaunchFailure says a launch failed for a cause that a restart cannot fix: the checkout, the CLI, its
// sign-in, tmux, the spawn or the worktree. The console restarts a coordinator after any other failure
// (launch_expired, lane_busy, exited_at_start), within MaxRestartsPerHour.
func PermanentLaunchFailure(code string) bool {
	switch code {
	case protocol.LaunchCheckoutMissing, protocol.LaunchCLIMissing, protocol.LaunchNotLoggedIn,
		protocol.LaunchTmuxMissing, protocol.LaunchSpawnFailed, protocol.LaunchWorktreeFailed:
		return true
	}
	return false
}

// launchFailure is why the current generation of an ended coordinator failed to launch, or nil when it did not end
// with launch_failed or launch_expired, or no cause is recorded. The answer is kept for the lane's generation, so the
// loop reads the events once per generation and not every tick.
func (m *Module) launchFailure(ctx context.Context, current store.Session) (*store.LaunchFailure, error) {
	reason := deref(current.EndReason)
	if reason != store.EndLaunchFailed && reason != store.EndLaunchExpired {
		return nil, nil
	}
	m.mu.Lock()
	known, ok := m.failures[current.LaneID]
	m.mu.Unlock()
	if ok && known.generation == current.Generation {
		return known.failure, nil
	}
	m.failureReads.Add(1)
	f, found, err := m.st.LastLaunchFailure(ctx, current.LaneID)
	if err != nil {
		return nil, err
	}
	var failure *store.LaunchFailure
	if found {
		failure = &f
	}
	m.mu.Lock()
	m.failures[current.LaneID] = launchVerdict{generation: current.Generation, failure: failure}
	m.mu.Unlock()
	return failure, nil
}

// launchVerdict is the launch failure of one generation of a coordinator lane, nil when it has none.
type launchVerdict struct {
	generation int
	failure    *store.LaunchFailure
}

// stopCoordinator stops a project's live coordinator.
func (m *Module) stopCoordinator(ctx context.Context, p store.Project, by store.Actor) error {
	current, err := m.currentCoordinator(ctx, p)
	if err != nil || current == nil || !current.Live() {
		return err
	}
	_, _, err = m.term.Stop(ctx, current.LaneID, terminal.StopRequest{Mode: protocol.StopGraceful}, by)
	return err
}

// restartCoordinator is `POST /v1/projects/{project}/coordinator`: the owner starts a new coordinator with the
// project's settings for one (provider, model, machine), or restarts an ended one the console launched at once,
// whatever the restart limit says, resuming its conversation when the body asks. A coordinator that runs is left
// alone. This route and a schedule's coordinator action (StartTx) are the only ways the console starts a coordinator.
func (m *Module) restartCoordinator(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	var body StartRequest
	if r.ContentLength != 0 {
		if err := protocol.DecodeBody(w, r, &body); err != nil {
			return err
		}
	}
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	// The owner's start from the console checks the machine's safeties first, and goes over them with override
	// (terminal.md, "Owner override").
	body.safety = terminal.OwnerSafety(body.Override)
	s, err := m.Start(ctx, p, body, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusCreated, laneAnswer(s))
	return nil
}

// Start is the owner's start of a project's coordinator (coordinators.md, "Coordinator sessions", Start).
func (m *Module) Start(ctx context.Context, p store.Project, body StartRequest, by store.Actor) (store.Session, error) {
	return m.start(ctx, nil, p, body, by)
}

// StartTx is Start in the caller's transaction, for a schedule's coordinator action (schedules.md, "Actions"). The
// caller wakes the machines once the transaction committed (terminal.Module.Poke). A schedule is not the owner at
// the console: it checks no machine safety and never launches over one.
func (m *Module) StartTx(ctx context.Context, tx *store.Tx, p store.Project, body StartRequest, by store.Actor) (store.Session, error) {
	body.Override, body.safety = false, terminal.SafetyUnchecked
	return m.start(ctx, tx, p, body, by)
}

func (m *Module) start(ctx context.Context, tx *store.Tx, p store.Project, body StartRequest, by store.Actor) (store.Session, error) {
	if err := body.check(); err != nil {
		return store.Session{}, err
	}
	if p.Autonomy == store.AutonomyManual {
		return store.Session{}, protocol.Invalid("%s is at the manual level, which has no coordinator", p.Slug)
	}
	current, err := m.currentCoordinator(ctx, p)
	if err != nil {
		return store.Session{}, err
	}
	var s store.Session
	if body.Provider != nil {
		if !protocol.ValidProvider(*body.Provider) {
			return s, protocol.Invalid("provider is claude or codex")
		}
		if body.Resume && current != nil && *body.Provider != current.Provider {
			return s, protocol.Invalid("a resumed coordinator keeps provider %s", current.Provider)
		}
		p.CoordinatorProvider = body.Provider
	}
	if body.Resume {
		// The ended lane resumes on its machine and with its provider, whatever the settings name now, with no
		// context check: the owner chose. Without a prompt it gets the resume notice.
		if err := m.resumable(ctx, p, current); err != nil {
			return store.Session{}, err
		}
		if body.Prompt == nil {
			notice := ResumeNotice(current.Generation+1, deref(current.EndReason))
			body.Prompt, body.notice = &notice, true
		}
		body.guard = func(ctx context.Context, q *store.Queries) error { return stillCoordinator(ctx, q, p, current.LaneID) }
		s, err = m.restart(ctx, tx, p, *current, body, resumeVerdict{}, by)
	} else {
		s, err = m.startFresh(ctx, tx, p, current, body, by)
	}
	if err != nil {
		return s, err
	}
	m.mu.Lock()
	delete(m.gaveUp, s.LaneID)
	m.mu.Unlock()
	return s, nil
}

// startFresh starts a new coordinator, or the next generation of the ended one the console launched when the
// settings still name its provider and machine.
func (m *Module) startFresh(ctx context.Context, tx *store.Tx, p store.Project, current *store.Session, body StartRequest, by store.Actor) (store.Session, error) {
	if p.CoordinatorProvider == nil {
		return store.Session{}, protocol.Invalid("%s names no provider for a new coordinator: set its coordinator_provider first", p.Slug)
	}
	if current != nil && current.Live() {
		return store.Session{}, protocol.Invalid("the coordinator of %s is running (lane:%s): release or stop it first", p.Slug, current.LaneID)
	}
	q := m.st.Queries
	if tx != nil {
		q = tx.Queries
	}
	machine, err := coordinatorMachine(ctx, q, p)
	if err != nil {
		return store.Session{}, err
	}
	// expected is the lane the project named when the start read it, whether or not its session still exists
	// (retention deletes old ended sessions; projects.coordinator_lane_id has no foreign key).
	expected := deref(p.CoordinatorLaneID)
	if current != nil && p.CoordinatorAdopted {
		// An adopted coordinator that ended is the console's to let go, never to restart.
		if tx != nil {
			if err := tx.SetProjectCoordinator(ctx, p.ID, "", false, by); err != nil {
				return store.Session{}, err
			}
			if err := m.restoreRole(ctx, tx, p, current.LaneID, by); err != nil {
				return store.Session{}, err
			}
		} else if p, err = m.release(ctx, p, by, ""); err != nil {
			return store.Session{}, err
		}
		current, expected = nil, "" // the project names no coordinator now; the tx path does not reload p
	}
	if current == nil || current.Kind != store.KindManaged || current.Provider != *p.CoordinatorProvider || current.MachineID != machine.ID {
		return m.launchCoordinator(ctx, tx, p, machine, body, expected, by)
	}
	body.guard = func(ctx context.Context, q *store.Queries) error { return stillCoordinator(ctx, q, p, current.LaneID) }
	return m.restart(ctx, tx, p, *current, body, resumeVerdict{}, by)
}

// stillCoordinator refuses a start of the project's coordinator when, in the transaction that stores it, the project
// names another coordinator than the one the start read (expected, empty for none), or the one it names runs: of two
// starts that overlap, the second is refused, and never launches a second coordinator beside the first
// (coordinators.md, "How the console applies this"). The transaction took the events lock first, like every write
// transaction (data-model.md), and the project's row is read FOR UPDATE besides.
func stillCoordinator(ctx context.Context, q *store.Queries, p store.Project, expected string) error {
	now, err := q.LockProject(ctx, p.ID)
	if err != nil {
		return err
	}
	lane := deref(now.CoordinatorLaneID)
	if lane != "" {
		s, err := q.GetSession(ctx, lane)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil && s.Live() {
			return protocol.Invalid("the coordinator of %s is running (lane:%s): release or stop it first", p.Slug, lane)
		}
	}
	if lane != expected {
		return protocol.Invalid("the coordinator of %s changed while it was being started: try again", p.Slug)
	}
	return nil
}

// postRelaunch is `POST /v1/sessions/{lane_id}/relaunch`: the owner starts generation n + 1 of an ended managed
// lane. The body is {"resume": bool, "prompt": "...", "expires_in_ms": n, "add_dirs": [...], "codex_config": {...},
// "override": bool}, each optional; options named replace the last launch's (empty clears them). A resume without a
// prompt sends none. The machine's safeties are checked first, and override goes over them (terminal.md, "Owner
// override").
func (m *Module) postRelaunch(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		Resume      bool                  `json:"resume"`
		Model       *string               `json:"model"`
		Effort      *string               `json:"effort"`
		Prompt      *string               `json:"prompt"`
		ExpiresInMs int64                 `json:"expires_in_ms"`
		AddDirs     *[]string             `json:"add_dirs"`
		CodexConfig *protocol.CodexConfig `json:"codex_config"`
		// Override relaunches over the machine's safeties that a first request was refused for.
		Override bool `json:"override"`
	}
	if r.ContentLength != 0 {
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			return err
		}
	}
	if in.Prompt != nil {
		if err := checkStartPrompt(*in.Prompt); err != nil {
			return err
		}
	}
	req := terminal.RelaunchRequest{Resume: in.Resume, Model: in.Model, Effort: in.Effort, Prompt: in.Prompt, ExpiresInMs: in.ExpiresInMs, Safety: terminal.OwnerSafety(in.Override)}
	if in.AddDirs != nil || in.CodexConfig != nil {
		s, err := m.st.GetSession(r.Context(), r.PathValue("lane_id"))
		if err != nil {
			return err
		}
		opts := StartRequest{AddDirs: in.AddDirs, CodexConfig: in.CodexConfig}.options(lastOptions(s))
		req.Options = &opts
	}
	s, err := m.term.Relaunch(r.Context(), r.PathValue("lane_id"), req, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusCreated, laneAnswer(s))
	return nil
}

// laneAnswer is the identity of a launch or relaunch, as the terminal's launch route answers it.
func laneAnswer(s store.Session) map[string]any {
	return map[string]any{
		"lane_id": s.LaneID, "launch_id": deref(s.LaunchID), "machine_id": s.MachineID, "state": s.State,
		"generation": s.Generation, "expires_at": deref(s.LaunchExpiresAt),
	}
}

// StartRequest is the optional body of `POST /v1/projects/{project}/coordinator`, and what a schedule's coordinator
// action starts with. Prompt is the opening prompt the owner chose: the text to send, or empty to send nothing.
// Without it a new coordinator gets the project's coordinator prompt, or the coordinator brief when the owner saved
// none, a resumed one the resume notice, and a restarted one what restart says.
type StartRequest struct {
	Provider *string `json:"provider"`
	Model    *string `json:"model"`
	Effort   *string `json:"effort"`
	Prompt   *string `json:"prompt"`
	// Directory is the coordinator's working directory on its machine, run as it is; empty or absent is the
	// checkout of the home repository, or, for a restart, the directory of the last generation.
	Directory string `json:"directory"`
	// Name is the coordinator's session name; empty is its handle (<project>-coordinator-<n>), or for a restart the last
	// name.
	Name string `json:"name"`
	// AddDirs and CodexConfig are the coordinator's launch options: absent, a restart keeps the last generation's and
	// a new coordinator has none; present, each replaces its own (empty clears it).
	AddDirs     *[]string             `json:"add_dirs"`
	CodexConfig *protocol.CodexConfig `json:"codex_config"`
	// Resume restarts the ended coordinator lane the console launched by resuming its conversation. The project's
	// coordinator_restart_resume does not decide it.
	Resume bool `json:"resume"`
	// ScheduleID names the schedule whose run starts the coordinator (release A3); no body sets it.
	ScheduleID string `json:"-"`
	// Override starts or restarts it over the machine's safeties that a first request was refused for: the owner's
	// route only, never a schedule's start.
	Override bool `json:"override"`
	// resumeAttempted lets the console's restart resume the conversation a resumed generation that bound no provider
	// session ID tried to resume (terminal.RelaunchRequest.ResumeAttempted).
	resumeAttempted bool
	// notice says Prompt is the console's resume notice, which the lane does not keep as its task.
	notice bool
	// safety is the route's: checked, or over the safeties. The console's own restarts and a schedule's start check
	// nothing.
	safety terminal.Safety
	// guard reads again, in the transaction that stores a restart, what the restart was decided on (terminal.RelaunchRequest
	// Guard).
	guard func(context.Context, *store.Queries) error
}

// options are the launch options the request names over the ones it keeps.
func (b StartRequest) options(kept protocol.LaunchOptions) protocol.LaunchOptions {
	if b.AddDirs != nil {
		kept.AddDirs = *b.AddDirs
	}
	if b.CodexConfig != nil {
		kept.CodexConfig = *b.CodexConfig
	}
	return kept
}

// check refuses what no project state is needed for: the prompt, the directory, the name and the options' shapes.
func (b *StartRequest) check() error {
	if b.Prompt != nil {
		if err := checkStartPrompt(*b.Prompt); err != nil {
			return err
		}
	}
	if b.Directory != "" {
		if err := protocol.ValidDirectory(b.Directory); err != nil {
			return protocol.Invalid("%s", err)
		}
	}
	if b.Name = strings.TrimSpace(b.Name); b.Name != "" {
		if err := protocol.ValidSessionName(b.Name); err != nil {
			return protocol.Invalid("%s", err)
		}
	}
	if err := protocol.ValidateLaunchOptions(b.options(protocol.LaunchOptions{}), ""); err != nil {
		return protocol.Invalid("%s", err)
	}
	return nil
}

// checkStartPrompt refuses an opening prompt a launch would refuse.
func checkStartPrompt(prompt string) error {
	switch {
	case len(prompt) > terminal.MaxPromptBytes:
		return protocol.Invalid("the prompt is longer than %d bytes", terminal.MaxPromptBytes)
	case strings.ContainsRune(prompt, 0):
		return protocol.Invalid("the prompt holds a null character")
	}
	return nil
}

// directoryMode is the launch mode a coordinator's directory asks for: directory when one is named, else none.
func directoryMode(dir string) string {
	if dir == "" {
		return ""
	}
	return protocol.ModeDirectory
}

func cmpOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// superviseIdleWorkers is shared by startup, periodic ticks, and debounced changes.
func (m *Module) superviseIdleWorkers(ctx context.Context) {
	if changed, err := m.st.SuperviseIdleWorkers(ctx); err != nil {
		if ctx.Err() == nil {
			m.log.Warn("idle workers could not be checked", "error", err)
		}
	} else if changed {
		m.hub.Poke()
	}
}
