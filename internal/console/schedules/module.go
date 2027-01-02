// Package schedules is the console's schedules (schedules.md): the owner's prompts, worker launches, coordinator
// starts and resumes that the console runs at set times, with no system cron. It is a console.Module and a
// console.SettingsHook: the owner's browser routes, which are the only way to change a schedule, the read-only
// machine routes `atc schedule` and atc_schedules reach, the timer that sleeps until the earliest next run, the
// firing, and the inbox notices.
//
// It performs actions through the terminal, messaging and coordinators modules, which cmd/atc-tower hands it as
// the small interfaces below, so it imports none of them: each action runs the code the owner's route runs, in the
// firing's transaction.
package schedules

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Messenger is the messaging module, as a schedule's send and its if_running sends use it.
type Messenger interface {
	// SendTarget resolves an address as the owner's send would and answers the project of the session it reaches.
	SendTarget(ctx context.Context, tx *store.Tx, owner, address string) (string, error)
	// SendScheduled sends the owner's message in tx with the schedule's ID, and answers the messages' IDs and what
	// to run after the commit.
	SendScheduled(ctx context.Context, tx *store.Tx, owner, scheduleID string, in protocol.SendBody) ([]string, func(context.Context), error)
}

// Launcher is the terminal module, as a schedule's launch and its resume of a worker use it.
type Launcher interface {
	CheckScheduledLaunch(ctx context.Context, action json.RawMessage) (machineID, projectID string, err error)
	LaunchScheduled(ctx context.Context, tx *store.Tx, action json.RawMessage, scheduleID string) (store.Session, error)
	ResumeScheduled(ctx context.Context, tx *store.Tx, laneID string, prompt *string, scheduleID string) (store.Session, error)
}

// Coordinators is the coordinators module, as a schedule's coordinator start, its resume of a coordinator lane and
// the project limits use it.
type Coordinators interface {
	CheckScheduledStart(action json.RawMessage) error
	StartScheduled(ctx context.Context, tx *store.Tx, p store.Project, action json.RawMessage, resume bool, scheduleID string) (store.Session, error)
	ProjectLimits(ctx context.Context, tx *store.Tx, p store.Project, machine store.Machine, provider, stream string) error
}

// The timer's bounds (schedules.md, "Timer").
const (
	// maxSleep is the longest the timer sleeps before it compares the wall clock with the next run again.
	maxSleep = 60 * time.Second
	// dueBatch is how many due schedules one waking reads.
	dueBatch = 50
	// noticeEvery is how often the owner hears of one schedule.
	noticeEvery = time.Hour
)

// timerStore is what the timer reads: the store, unless a test counts it.
type timerStore interface {
	EarliestScheduleRun(ctx context.Context) (int64, bool, error)
	DueSchedules(ctx context.Context, now int64, limit int) ([]store.Schedule, error)
}

// Module is the schedules feature of the console.
type Module struct {
	msgs  Messenger
	term  Launcher
	coord Coordinators

	st    *store.Store
	log   *slog.Logger
	hub   *console.Hub
	owner string
	now   func() time.Time

	// timer is what the timer reads, and fire what it runs for a due schedule; tests replace both.
	timer timerStore
	fire  func(ctx context.Context, s store.Schedule) error
	// after is the timer's sleep; tests replace it with a fake clock's.
	after    func(time.Duration) <-chan time.Time
	maxSleep time.Duration

	// beforeFireTx and beforePatchTx run just before a firing's or a PATCH's transaction begins; tests use them to
	// commit a change at the point where a read outside the transaction would go stale.
	beforeFireTx, beforePatchTx func()

	wake chan struct{}

	mu      sync.Mutex
	noticed map[string]time.Time
}

// Option adjusts a Module.
type Option func(*Module)

// WithTimer sets the timer the loop sleeps on, for tests with a fake clock.
func WithTimer(after func(time.Duration) <-chan time.Time) Option {
	return func(m *Module) { m.after = after }
}

// New returns the module, which performs its actions through the three modules given.
func New(msgs Messenger, term Launcher, coord Coordinators, opts ...Option) *Module {
	m := &Module{
		msgs: msgs, term: term, coord: coord, after: time.After, maxSleep: maxSleep,
		wake: make(chan struct{}, 1), noticed: map[string]time.Time{},
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

var (
	_ console.Module            = (*Module)(nil)
	_ console.SettingsHook      = (*Module)(nil)
	_ console.SettingsCommitter = (*Module)(nil)
)

// Register adds the module's routes and starts the timer, which stops when the console closes.
func (m *Module) Register(r *console.Routes) error {
	m.st, m.log, m.hub, m.owner, m.now = r.Store(), r.Logger(), r.Hub(), r.Config().OwnerLogin, r.Store().Now
	if m.timer == nil {
		m.timer = m.st
	}
	if m.fire == nil {
		m.fire = m.fireSchedule
	}

	r.Owner("GET "+protocol.PathSchedules, m.getSchedules)
	r.Owner("POST "+protocol.PathSchedules, m.postSchedule)
	r.Owner("POST "+protocol.PathSchedules+"/preview", m.postPreview)
	r.Owner("GET "+protocol.PathSchedules+"/{schedule}", m.getSchedule)
	r.Owner("GET "+protocol.PathSchedules+"/{schedule}/runs", m.getRuns)
	r.Owner("PATCH "+protocol.PathSchedules+"/{schedule}", m.patchSchedule)
	r.Owner("POST "+protocol.PathSchedules+"/{schedule}/pause", m.postPause)
	r.Owner("POST "+protocol.PathSchedules+"/{schedule}/resume", m.postResume)
	r.Owner("POST "+protocol.PathSchedules+"/{schedule}/run", m.postRun)
	r.Owner("DELETE "+protocol.PathSchedules+"/{schedule}", m.deleteSchedule)

	r.Machine(protocol.PatternMachineSchedules, m.getMachineSchedules, console.EpochHeader())
	r.Machine(protocol.PatternMachineSchedule, m.getMachineSchedule, console.EpochHeader())

	r.Go(m.timerLoop)
	return nil
}

// SettingsChanged is the settings hook: a change of time_zone sets next_run_at of every cron schedule that is not
// paused to its next slot after now in the new zone, inside the settings transaction. Once-schedules keep their
// instant. The timer is poked after the commit (data-model.md, "Settings").
func (m *Module) SettingsChanged(ctx context.Context, tx *store.Tx, change console.SettingsChange) error {
	if !change.Has(store.SettingTimeZone) {
		return nil
	}
	loc := change.New.Location()
	running, err := tx.CronSchedulesRunning(ctx)
	if err != nil {
		return err
	}
	now := tx.Now()
	for _, s := range running {
		t, err := ParseCron(*s.Cron, loc)
		if err != nil {
			return fmt.Errorf("schedule %s: %w", s.Name, err)
		}
		if err := tx.SetScheduleNext(ctx, s.ID, instant(t.Next(now))); err != nil {
			return err
		}
	}
	return nil
}

// SettingsCommitted wakes the timer after a change of the time zone committed, so it reads the new earliest run.
func (m *Module) SettingsCommitted(change console.SettingsChange) {
	if change.Has(store.SettingTimeZone) {
		m.Poke()
	}
}

// Poke wakes the timer, which reads the earliest next run again.
func (m *Module) Poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// zone is the console's time zone, from the settings in memory: no read of the database.
func (m *Module) zone(ctx context.Context) (*time.Location, string, error) {
	s, err := m.st.GetSettings(ctx)
	if err != nil {
		return nil, "", err
	}
	return s.Location(), s.TimeZone, nil
}

// instant is a slot as next_run_at stores it: nil for none.
func instant(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	millis := t.UnixMilli()
	return &millis
}

// noticeDue says whether the owner may hear of a schedule now, and counts the notice as raised. It is counted in
// memory, so a restart may send one more.
func (m *Module) noticeDue(scheduleID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for k, at := range m.noticed {
		if now.Sub(at) >= noticeEvery {
			delete(m.noticed, k)
		}
	}
	if _, ok := m.noticed[scheduleID]; ok {
		return false
	}
	m.noticed[scheduleID] = now
	return true
}

// notifyOwner puts a notice of the console in the owner's inbox. A notice that cannot be written is logged.
func (m *Module) notifyOwner(ctx context.Context, scheduleID, text string) {
	if !m.noticeDue(scheduleID) {
		return
	}
	err := m.st.InTx(context.WithoutCancel(ctx), func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		_, _, err = tx.CreateMessage(ctx, store.NewMessage{
			Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: store.SystemActor.ID, SenderSeq: seq,
			Kind: store.MsgNotice, Body: text,
		})
		return err
	})
	if err != nil {
		m.log.Warn("an owner notice could not be written", "schedule", scheduleID, "error", err)
	}
}
