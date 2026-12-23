// Package discover runs session discovery inside atcd. It adapts the engine of internal/discovery, which
// imports nothing of the daemon, to daemon.SessionSource, which the daemon runs (architecture.md, "Repository
// layout"; session-discovery.md, "Engine API").
//
// The adapter is thin on purpose. It turns each event the engine emits into a journaled event (the journal
// assigns seq and ID), answers Snapshot and Summary from the engine's last cycle, hands the lane assignments of
// the console to the engine, and carries the engine's health (machine warnings and the count of refused
// records) to the daemon's next report.
package discover

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	// journalAttempts is how often an event is offered to a journal that fails before it is given up, and
	// journalWait the first pause between two offers, which doubles. The engine has already counted the event
	// as reported, so a lost one costs a fact or a row until the next change; it is logged as an error.
	journalAttempts = 5
	journalWait     = 100 * time.Millisecond

	// healthEvery is how often the engine's warnings and refused records reach the daemon's report.
	healthEvery = 2 * time.Second
)

// healthWarnings are the machine warnings the engine raises. The adapter owns them: it clears each one the
// engine no longer raises.
var healthWarnings = []string{protocol.WarnWatchDegraded, protocol.WarnUntestedVersion}

// Source is session discovery as the daemon's SessionSource.
type Source struct {
	engine *discovery.Engine
	// healthEvery is how often the health goes to the daemon, and retryWait the first pause before an event the
	// journal did not take is offered again.
	healthEvery time.Duration
	retryWait   time.Duration
}

var _ daemon.SessionSource = (*Source)(nil)

// New builds the engine. cfg.Home is the one thing it must name; the rest is the engine's own default, which
// reads this machine, and tests replace it. The project of a working directory is cfg.Project, which atcd sets
// to the resolver of the usage collector (usage.ProjectResolver.ID), so that discovery and metrics place a
// session in the same project; with none, a row names no project.
func New(cfg discovery.Config) (*Source, error) {
	s := &Source{healthEvery: healthEvery, retryWait: journalWait}
	if cfg.Scale > 0 {
		s.healthEvery = max(10*time.Millisecond, time.Duration(float64(healthEvery)*cfg.Scale))
	}
	engine, err := discovery.New(cfg)
	if err != nil {
		return nil, err
	}
	s.engine = engine
	return s, nil
}

// Run runs the engine until ctx ends, journaling what it reports. The engine keeps its state across calls, so the
// daemon may start Run again after it fails.
func (s *Source) Run(ctx context.Context, host daemon.Host) error {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.reportHealth(ctx, host)
	}()
	err := s.engine.Run(ctx, func(event protocol.Event) { s.journal(ctx, host, event) })
	wg.Wait()
	return err
}

// Snapshot returns the rows of the last cycle, and whether discovery has seen the whole machine. The engine
// answers from memory, so the heartbeat never waits for a cycle.
func (s *Source) Snapshot() ([]protocol.SessionRow, bool) {
	snap := s.engine.Snapshot()
	return snap.Rows, snap.Complete
}

// Summary returns the live counters of the sessions that have a lane.
func (s *Source) Summary() []protocol.SummarySession { return s.engine.Snapshot().Summary }

// AssignLanes hands the console's assignments to the engine, which carries them from its next cycle on and keeps
// them in lanes.json.
func (s *Source) AssignLanes(assignments []protocol.LaneAssignment) {
	s.engine.AssignLanes(assignments)
}

// NoteLaunch tells the engine what a managed launch knows before the provider writes anything, so that a managed
// Claude session binds with method flag before its registry file appears.
func (s *Source) NoteLaunch(l discovery.Launch) { s.engine.NoteLaunch(l) }

// journal gives one event of the engine to the journal. Events arrive in the order the engine made them, and
// the journal numbers them in the order it takes them, so the row that tells the console a lane goes before the
// facts that name it.
func (s *Source) journal(ctx context.Context, host daemon.Host, event protocol.Event) {
	spec := daemon.EventSpec{
		Type: event.Type, At: time.UnixMilli(event.OccurredAt), LaneID: string(event.LaneID), Generation: event.Generation,
		Data: event.Data,
	}
	wait := s.retryWait
	for attempt := 1; ; attempt++ {
		_, err := host.Emit(ctx, spec)
		switch {
		case err == nil:
			return
		case ctx.Err() != nil:
			return
		case errors.Is(err, daemon.ErrInvalidEvent):
			// The same event is invalid however often it is offered: it is a bug of the engine, and it shows here.
			host.Logger().Error("session discovery made an event the console would refuse; it is dropped",
				"type", event.Type, "lane", event.LaneID, "error", err)
			return
		case attempt >= journalAttempts:
			host.Logger().Error("the journal did not take an event of session discovery; it is dropped",
				"type", event.Type, "lane", event.LaneID, "attempts", attempt, "error", err)
			return
		}
		host.Logger().Warn("the journal did not take an event of session discovery; offering it again",
			"type", event.Type, "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// reportHealth tells the daemon what the engine says of itself, until ctx ends: the machine warnings it raises
// and the records it refused in the last hour.
func (s *Source) reportHealth(ctx context.Context, host daemon.Host) {
	ticker := time.NewTicker(s.healthEvery)
	defer ticker.Stop()
	for {
		snap := s.engine.Snapshot()
		host.SetParseRejects(snap.ParseRejects1h)
		for _, code := range healthWarnings {
			host.SetWarning(code, contains(snap.Warnings, code))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
