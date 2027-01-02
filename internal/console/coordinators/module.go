// Package coordinators is the coordinators feature of the console (coordinators.md): the project registry and its
// owner routes, the coordinator sessions the console launches and restarts at the owner's request or the owner
// adopts among the running sessions, the brief a coordinator starts from,
// the tools a coordinator acts through (atc_hosts, atc_launch, atc_stop, atc_command, atc_project), autonomy levels,
// launch approvals, launch limits and the owner's kill switches.
//
// It is a console.Module. It launches and stops through the terminal module's exported Launch, Prepare, Relaunch and
// Stop, types a worker's slash commands through its Type, and checks the autonomy level, the kill switches and the
// limits before it calls them. Messaging holds back the messages of a paused project's sessions (the store's desired
// messages read the switches); this package flips the switches, tells the sessions, and settles what a switch leaves
// pending.
package coordinators

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// DefaultTick is how often the module looks after the coordinators: it restarts one the console launched that
// ended, lets go of an adopted one that ended, stops or lets go of one a project at the manual level no longer has,
// and settles the approvals that expired. It never starts a coordinator a project does not have.
const DefaultTick = 5 * time.Second

// Module is the coordinators feature.
type Module struct {
	summaryCache projectSummaryCache
	loopCancel   context.CancelFunc
	loopDone     chan struct{}
	queueMu      sync.Mutex
	randomIntN   func(int) int
	term         *terminal.Module
	tick         time.Duration
	// clones gives the repository views the newest Clone here of each checkout (WithClones).
	clones CloneSource
	work   WorkSource
	// placed, when set, is told each machine an automatic placement chooses, before the launch is made (the tests).
	placed func(store.Machine)

	st    *store.Store
	log   *slog.Logger
	hub   *console.Hub
	owner string
	now   func() time.Time
	wake  chan struct{}

	mu sync.Mutex
	// gaveUp remembers, for each coordinator lane, the generation the module stopped restarting and told the owner
	// about (it ended too often, or its launch cannot succeed), so the owner hears of it once.
	gaveUp map[string]int
	// failures is the launch failure of the last generation of each coordinator lane the loop looked at, so it reads
	// the events once per generation.
	failures map[string]launchVerdict
	// failureReads counts the reads of launch failures, for the tests.
	failureReads atomic.Int64
	// commandDue is each lane's pending command and its expiry (commandtimer.go), read from the store once at start
	// (commandsLoaded); commandTimer fires at commandArmedAt, the earliest of them, through commandFire, and
	// commandReads counts the module's reads of pending_commands, for the tests.
	commandDue     map[string]pendingDue
	commandsLoaded bool
	commandTimer   *time.Timer
	commandArmedAt int64
	commandFire    chan struct{}
	commandReads   atomic.Int64
	sweeps         atomic.Int64 // finished passes of superviseAll, for the tests
	commandFires   atomic.Int64 // handled firings of the commands' timer, for the tests
	// waitNoticeMs is the command_wait_notice_minutes setting in milliseconds, read with the commands and kept since
	// (commandwait.go); 0 sends no wait notice.
	waitNoticeMs int64
	// warned is the last failure logged for each project, so a failure that repeats every tick is logged once.
	warned map[string]string
	// resumes is whether the console's restart of each coordinator lane resumes its last generation, worked out
	// once per ended generation (restartresume.go); resumeReads counts the reads that work it out, for the tests.
	resumes     map[string]resumeVerdict
	resumeReads atomic.Int64
	// stageHook, when set, is called as each stage of the loop begins (the tests).
	stageHook func(context.Context, string)
	// noticesRead lets tests hold concurrent settlement passes after their snapshots.
	noticesRead func()
	// noticeCommitted lets tests inspect a winning settlement before delivery is poked.
	noticeCommitted func()
	// selfAttempts counts, for each stored command of a coordinator for itself, the attempts that typed nothing
	// (selfcommand.go).
	selfAttempts map[string]selfAttempt
	// estimates caches the budget guard's measures of a launch's expected cost (guard.go).
	estimates guardEstimates
}

var (
	_ console.Module          = (*Module)(nil)
	_ console.CommandListener = (*Module)(nil)
)

// Option adjusts a Module.
type Option func(*Module)

// WithTick sets how often the module looks after the coordinators. The default is DefaultTick.
func WithTick(d time.Duration) Option { return func(m *Module) { m.tick = d } }

// WithRoleRandomSource injects the uniform index source used for random role providers.
// The source must be safe for concurrent calls and return an index in [0, n).
func WithRoleRandomSource(source func(int) int) Option {
	return func(m *Module) { m.randomIntN = source }
}

// New returns the module. It launches and stops sessions through the terminal module, which the console must list
// too.
func New(term *terminal.Module, opts ...Option) *Module {
	m := &Module{term: term, tick: DefaultTick, wake: make(chan struct{}, 1), gaveUp: map[string]int{}, failures: map[string]launchVerdict{}, warned: map[string]string{},
		commandDue: map[string]pendingDue{}, commandFire: make(chan struct{}, 1), selfAttempts: map[string]selfAttempt{}}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Register adds the owner's routes of projects, approvals and switches, the routes atcd forwards the coordinator
// tools to, and starts the loop that looks after the coordinators until the console closes.
func (m *Module) Register(r *console.Routes) error {
	m.st, m.log, m.hub, m.owner, m.now = r.Store(), r.Logger(), r.Hub(), r.Config().OwnerLogin, r.Store().Now

	r.Owner("GET "+PathProjects, m.listProjects)
	r.Owner("GET "+PathEconomyPresets, m.economyPresets)
	r.Owner("POST "+PathProjects, m.createProject)
	r.Owner("GET "+PathProject, m.getProject)
	r.Owner("PATCH "+PathProject, m.updateProject)
	r.Owner("DELETE "+PathProject, m.removeProject)
	r.Owner("GET "+PathRepositories, m.listRepositories)
	r.Owner("POST "+PathRepositories, m.createRepository)
	r.Owner("GET "+PathRepository, m.getRepository)
	r.Owner("PATCH "+PathRepository, m.updateRepository)
	r.Owner("DELETE "+PathRepository, m.removeRepository)
	r.Owner("PUT "+PathCheckout, m.setCheckout)
	r.Owner("DELETE "+PathCheckout, m.deleteCheckout)
	r.Owner("GET "+PathFolders, m.listFolders)
	r.Owner("POST "+PathFolders, m.createFolder)
	r.Owner("GET "+PathFolder, m.getFolder)
	r.Owner("PATCH "+PathFolder, m.updateFolder)
	r.Owner("DELETE "+PathFolder, m.removeFolder)
	r.Owner("PUT "+PathFolderPath, m.setFolderPath)
	r.Owner("DELETE "+PathFolderPath, m.deleteFolderPath)
	r.Owner("GET "+PathRoles, m.listRoles)
	r.Owner("POST "+PathRoles, m.createRole)
	r.Owner("GET "+PathRole, m.getRole)
	r.Owner("PATCH "+PathRole, m.updateRole)
	r.Owner("DELETE "+PathRole, m.removeRole)
	r.Owner("POST "+PathRoleStart, m.startRole)
	r.Owner("PUT "+PathRoleSession, m.adoptRole)
	r.Owner("DELETE "+PathRoleSession, m.releaseRole)
	r.Owner("GET "+PathStreams, m.listStreams)
	r.Owner("POST "+PathStreams, m.createStream)
	r.Owner("GET "+PathStream, m.getStream)
	r.Owner("PATCH "+PathStream, m.updateStream)
	r.Owner("DELETE "+PathStream, m.removeStream)
	r.Owner("POST "+PathStreamSkip, m.skipTrackerProject)
	r.Owner("POST "+PathStreamStart, m.startStream)
	r.Owner("PUT "+PathStreamSession, m.adoptStream)
	r.Owner("DELETE "+PathStreamSession, m.releaseStream)
	r.Owner("GET "+PathStreamBrief, m.getStreamBrief)
	r.Owner("GET "+PathProject+"/brief", m.getBrief)
	r.Owner("POST "+PathProject+"/coordinator", m.restartCoordinator)
	r.Owner("PUT "+PathProject+"/coordinator", m.adoptCoordinator)
	r.Owner("DELETE "+PathProject+"/coordinator", m.releaseCoordinator)
	r.Owner("POST "+PathProject+"/pause", m.postSwitch(protocol.SwitchPause))
	r.Owner("POST "+PathProject+"/resume", m.postSwitch(protocol.SwitchResume))
	r.Owner("POST "+PathProject+"/stop-workers", m.postSwitch(protocol.SwitchStopWorkers))
	r.Owner("GET "+PathHandsOff, m.getHandsOff)
	r.Owner("POST "+PathHandsOff, m.postHandsOff)
	r.Owner("POST "+PathAllowWorkers, m.postAllowWorkers)
	r.Owner("GET "+PathApprovals, m.listApprovals)
	r.Owner("GET "+PathApproval, m.getApproval)
	r.Owner("POST "+PathApproval+"/approve", m.decide(true))
	r.Owner("POST "+PathApproval+"/deny", m.decide(false))
	r.Owner("POST "+PathRelaunch, m.postRelaunch)
	r.Owner("GET "+PathHosts, m.getOwnerHosts)

	r.Machine(protocol.PatternHosts, m.getHosts, console.EpochHeader())
	r.Machine(protocol.PatternLabLaunch, m.postLabLaunch)
	r.Machine(protocol.PatternLabRelaunch, m.postLabRelaunch)
	r.Machine(protocol.PatternLabStop, m.postLabStop)
	r.Machine(protocol.PatternLabCommand, m.postLabCommand)
	r.Machine(protocol.PatternLabScreen, m.postLabScreen)
	r.Machine(protocol.PatternLabAnswer, m.postLabAnswer)
	r.Machine(protocol.PatternLabProject, m.postLabProject)
	r.Machine(protocol.PatternLabSwitch, m.postLabSwitch)

	m.term.SetQueueLaunch(m.browserQueueLaunch)
	m.term.SetLaunchLimits(m.launchLimits)
	r.Owner("GET /v1/launch-queue", m.listQueue)
	r.Owner("GET /v1/budget-guard", m.getGuardAlerts)
	r.Owner("DELETE /v1/launch-queue/{queue_id}", m.deleteQueue)
	r.Machine(protocol.PatternLabQueue, m.postLabQueue)
	loopCtx, cancel := context.WithCancel(context.Background())
	m.loopCancel, m.loopDone = cancel, make(chan struct{})
	r.Go(func(ctx context.Context) {
		defer close(m.loopDone)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		m.loop(loopCtx)
	})
	return nil
}

// The owner's routes of this module (console-api.md, "Projects, approvals and switches"). {project} is a project's
// ID or slug.
const (
	PathProjects = "/v1/projects"
	// PathEconomyPresets is the presets of the Models and tiers panel (console-api.md, "Economy presets").
	PathEconomyPresets = "/v1/economy/presets"
	PathProject        = "/v1/projects/{project}"
	PathHandsOff       = "/v1/hands-off"
	PathAllowWorkers   = "/v1/machines/{id}/allow-workers"
	PathApprovals      = "/v1/approvals"
	PathApproval       = "/v1/approvals/{id}"
	PathRelaunch       = "/v1/sessions/{lane_id}/relaunch"
	PathHosts          = "/v1/hosts"
)

// kick wakes the loop, after a change that may need a coordinator stopped, let go or restarted.
func (m *Module) kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// nowMs is the console's clock in epoch milliseconds.
func (m *Module) nowMs() int64 { return m.now().UnixMilli() }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
