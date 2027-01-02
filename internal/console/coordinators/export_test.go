package coordinators

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// LaunchFailureReads is how many times the module read a coordinator's launch failure from the store.
func LaunchFailureReads(m *Module) int64 { return m.failureReads.Load() }

// CommandReads is how many times the module read pending_commands: once at start, then each time a due timer fired.
func CommandReads(m *Module) int64 { return m.commandReads.Load() }

// FireCommandTimer fires the pending commands' timer at once, as it fires when the real clock reaches the earliest
// expiry; the tests move a fake clock instead.
func FireCommandTimer(m *Module) { m.fireCommandTimer() }

// CommandsHeld is how many pending commands the module holds in memory.
func CommandsHeld(m *Module) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.commandDue)
}

// RunLaunchQueue runs the queue with the store's injected clock.
func RunLaunchQueue(ctx context.Context, m *Module) { m.runLaunchQueue(ctx) }

// QueueableBlock exposes the allowlist for classification tests.
func QueueableBlock(code string) bool { return queueableBlock(code) }

// PokeHub exercises a notification from daemon ingestion without a module wake.
func PokeHub(m *Module) { m.hub.Poke() }

// RestartSelfCommands creates a fresh module over the same dependencies, without
// starting its loop, so tests can drive each tick across a module restart.
func RestartSelfCommands(m *Module) *Module {
	next := New(m.term)
	next.st, next.log, next.hub, next.owner, next.now = m.st, m.log, m.hub, m.owner, m.now
	return next
}

// TypeSelfCommands runs one tick of the durable self-command queue.
func TypeSelfCommands(ctx context.Context, m *Module) { m.typeSelfCommands(ctx) }

// SubmitQueueWithoutApproval exercises the transactional recheck independently
// from the earlier autonomy read at the public route.
func SubmitQueueWithoutApproval(ctx context.Context, m *Module, launch terminal.LaunchRequest, by store.Actor) (protocol.LabLaunchReply, error) {
	raw, err := json.Marshal(launch)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	m.queueMu.Lock()
	defer m.queueMu.Unlock()
	return m.submitQueue(ctx, queueRequest{Launch: launch, Input: raw, TTL: "1m"}, by, nil, ownerDecision{})
}

// StopSupervisor cancels and joins the original loop before a simulated restart.
func StopSupervisor(m *Module) { m.loopCancel(); <-m.loopDone }

// DispatchSelfCommands tests dispatch outcomes with an observed queue snapshot.
func DispatchSelfCommands(ctx context.Context, m *Module, rows []store.SelfCommand, typeCommand func(context.Context, string, protocol.PaneInput, bool) error) {
	m.dispatchSelfCommands(ctx, rows, typeCommand, unknownScreen{})
}

// unknownScreen reads every screen as one that says nothing certain, and refuses every Enter.
type unknownScreen struct{}

func (unknownScreen) ReadCommandScreen(context.Context, string, int, string) (terminal.CommandScreen, error) {
	return terminal.CommandScreenUnknown, nil
}

func (unknownScreen) EnterCommand(context.Context, string, int, string) error {
	return terminal.ErrCommandNotEntered
}

// Sweeps is how many passes the supervisor loop has finished over every project's coordinator.
func Sweeps(m *Module) int64 { return m.sweeps.Load() }

// CommandFires is how many times the loop has handled a firing of the pending commands' timer.
func CommandFires(m *Module) int64 { return m.commandFires.Load() }

// WithPlaced tells f each machine an automatic placement chooses, after placing and before the launch is made.
func WithPlaced(f func(store.Machine)) Option { return func(m *Module) { m.placed = f } }

// WithStageHook sets a function called as each stage of the loop begins, inside the stage's guard, so a test can
// make a stage panic.
func WithStageHook(f func(ctx context.Context, stage string)) Option {
	return func(m *Module) { m.stageHook = f }
}

// SuperviseAll runs one tick.
func SuperviseAll(ctx context.Context, m *Module) { m.superviseAll(ctx) }

// SuperviseRead runs the supervisor's step for one project with the project, its roles and hands-off as superviseAll
// read them before the step: superviseAll lists them first, then looks after each project in turn, so a change the
// owner commits in between reaches the step only through what the step reads again itself.
func SuperviseRead(ctx context.Context, m *Module, p store.Project, roles []store.Role, handsOff bool) error {
	return m.supervise(ctx, p, handsOff, roles, nil)
}

// SuperviseProject runs the supervisor's step for one project with the project and hands-off given, as superviseAll
// read them. A panic is returned as an error, so a test reports it instead of crashing.
func SuperviseProject(ctx context.Context, m *Module, p store.Project, handsOff bool) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("the supervisor panicked: %v", v)
		}
	}()
	return m.supervise(ctx, p, handsOff, nil, nil)
}

// NoticeGuardWindows runs the budget guard's notification pass once.
func NoticeGuardWindows(ctx context.Context, m *Module, projects []store.Project) error {
	return m.noticeGuardWindows(ctx, projects)
}

// ForgetGuardNotices forgets the budget guard's notifications the module remembers, as a restart does.
func ForgetGuardNotices(m *Module) {
	m.estimates.mu.Lock()
	defer m.estimates.mu.Unlock()
	m.estimates.notified, m.estimates.noticedAt = nil, 0
}

// ExpectedPoints is the budget guard's expected cost of a launch of the project on the window.
func ExpectedPoints(ctx context.Context, m *Module, p store.Project, w store.ProviderWindow) (float64, error) {
	return m.expectedPoints(ctx, m.st.Queries, p, w, m.nowMs())
}

// QueueCompactions runs one tick of the compaction of coordinators between tasks.
func QueueCompactions(ctx context.Context, m *Module) { m.queueCompactions(ctx) }

// ArmCommandTimer arms the pending commands' timer for the earliest expiry held, as a queued, replaced or typed
// command does, so a test that moved the clock lets the timer itself fire instead of firing it by hand.
func ArmCommandTimer(m *Module) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.armCommandTimerLocked()
}

// WithNoticesRead holds a settlement pass after it reads its approval snapshot.
func WithNoticesRead(f func()) Option { return func(m *Module) { m.noticesRead = f } }

func WithNoticeCommitted(f func()) Option { return func(m *Module) { m.noticeCommitted = f } }
