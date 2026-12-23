package discover

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fakeHost is the daemon as a source sees it: it journals what it is given, or fails as it is told, and it
// remembers what the source said of the machine.
type fakeHost struct {
	mu       sync.Mutex
	emitted  []daemon.EventSpec
	fail     func(attempt int, spec daemon.EventSpec) error
	attempts int
	warnings map[string]bool
	rejects  int
	projects []protocol.ProjectRef
	log      *slog.Logger
}

func newFakeHost() *fakeHost {
	return &fakeHost{warnings: map[string]bool{}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func (h *fakeHost) Emit(_ context.Context, spec daemon.EventSpec) (protocol.Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.attempts++
	if h.fail != nil {
		if err := h.fail(h.attempts, spec); err != nil {
			return protocol.Event{}, err
		}
	}
	h.emitted = append(h.emitted, spec)
	return protocol.Event{Seq: int64(len(h.emitted))}, nil
}

func (h *fakeHost) Projects() []protocol.ProjectRef { return h.projects }

func (h *fakeHost) SetWarning(code string, active bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.warnings[code] = active
}

func (h *fakeHost) SetParseRejects(count int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rejects = count
}

func (h *fakeHost) Logger() *slog.Logger { return h.log }

func (h *fakeHost) said() (map[string]bool, []daemon.EventSpec, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	warnings := map[string]bool{}
	for code, active := range h.warnings {
		warnings[code] = active
	}
	return warnings, append([]daemon.EventSpec(nil), h.emitted...), h.attempts
}

// emptyMachine is the sources of a machine with no session on it, in a home of the test's own.
func emptyMachine(t *testing.T) discovery.Config {
	t.Helper()
	return discovery.Config{
		Home: t.TempDir(), StateDir: t.TempDir(), UID: 1000, SelfPID: 999999, Scale: 0.01,
		Procs: &proc.Static{Procs: proc.NewTable(nil)}, Tmux: dtmux.StaticSource{},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func newSource(t *testing.T) *Source {
	t.Helper()
	s, err := New(emptyMachine(t))
	if err != nil {
		t.Fatal(err)
	}
	s.retryWait = time.Millisecond
	return s
}

func TestNewNeedsAHome(t *testing.T) {
	if _, err := New(discovery.Config{}); err == nil {
		t.Fatal("a source with no home was built")
	}
}

func rowEvent(t *testing.T, lane string, generation int, at time.Time) protocol.Event {
	t.Helper()
	row := protocol.SessionRow{
		LaneID: protocol.NullString(lane), Generation: max(generation, 1), Provider: protocol.ProviderClaude, Kind: protocol.KindObserved,
		PID: 207, ProcessStartedAt: 1762620333000, State: protocol.StateIdle, StateAt: at.UnixMilli(),
	}
	event, err := protocol.NewEvent(0, "", protocol.EventSessionUpdated, at.UnixMilli(), lane, generation, row)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestJournalGivesTheHostEachEventAsTheEngineMadeIt(t *testing.T) {
	s, host := newSource(t), newFakeHost()
	at := time.UnixMilli(1762620340123)
	lane := protocol.NewULID()
	for _, event := range []protocol.Event{rowEvent(t, "", 0, at), rowEvent(t, lane, 2, at.Add(time.Second))} {
		s.journal(context.Background(), host, event)
	}
	_, emitted, attempts := host.said()
	if attempts != 2 || len(emitted) != 2 {
		t.Fatalf("the host was offered %d events and took %d", attempts, len(emitted))
	}
	first, second := emitted[0], emitted[1]
	if first.Type != protocol.EventSessionUpdated || first.LaneID != "" || first.Generation != 0 || !first.At.Equal(at) {
		t.Errorf("first = %+v", first)
	}
	if second.LaneID != lane || second.Generation != 2 || !second.At.Equal(at.Add(time.Second)) {
		t.Errorf("second = %+v", second)
	}
	var row protocol.SessionRow
	raw, err := json.Marshal(second.Data)
	if err != nil || json.Unmarshal(raw, &row) != nil || row.LaneID != protocol.NullString(lane) || row.PID != 207 {
		t.Errorf("the payload is the engine's: %s %v", raw, err)
	}
}

func TestJournalDropsAnEventTheConsoleWouldRefuseAndOffersNoneTwice(t *testing.T) {
	s, host := newSource(t), newFakeHost()
	host.fail = func(int, daemon.EventSpec) error {
		return errors.Join(daemon.ErrInvalidEvent, errors.New("session.discovered is derived"))
	}
	s.journal(context.Background(), host, rowEvent(t, "", 0, time.Now()))
	if _, _, attempts := host.said(); attempts != 1 {
		t.Fatalf("an event that is invalid however often it is offered was offered %d times", attempts)
	}
}

func TestJournalOffersAnEventAgainWhenTheJournalFailsAndThenGivesUp(t *testing.T) {
	s, host := newSource(t), newFakeHost()
	host.fail = func(attempt int, _ daemon.EventSpec) error {
		if attempt <= 2 {
			return errors.New("database is locked")
		}
		return nil
	}
	s.journal(context.Background(), host, rowEvent(t, "", 0, time.Now()))
	if _, emitted, attempts := host.said(); attempts != 3 || len(emitted) != 1 {
		t.Errorf("a journal that failed twice: %d offers, %d taken", attempts, len(emitted))
	}

	always := newFakeHost()
	always.fail = func(int, daemon.EventSpec) error { return errors.New("disk full") }
	s.journal(context.Background(), always, rowEvent(t, "", 0, time.Now()))
	if _, emitted, attempts := always.said(); attempts != journalAttempts || len(emitted) != 0 {
		t.Errorf("a journal that never took it: %d offers, %d taken, want %d offers", attempts, len(emitted), journalAttempts)
	}
}

func TestJournalStopsOfferingWhenTheDaemonStops(t *testing.T) {
	s, host := newSource(t), newFakeHost()
	s.retryWait = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	host.fail = func(int, daemon.EventSpec) error { cancel(); return errors.New("database is locked") }
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.journal(ctx, host, rowEvent(t, "", 0, time.Now()))
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the source went on waiting to offer an event after the daemon stopped")
	}
}

func TestRunDiscoversTheMachineAndReportsItsHealthUntilItStops(t *testing.T) {
	s, host := newSource(t), newFakeHost()
	if rows, complete := s.Snapshot(); complete || len(rows) != 0 {
		t.Fatalf("before the first cycle: %d rows, complete %v", len(rows), complete)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, host) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		warnings, _, _ := host.said()
		_, complete := s.Snapshot()
		if _, said := warnings[protocol.WarnWatchDegraded]; said && complete {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 10 seconds: complete %v, warnings %v", complete, warnings)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if warnings, _, _ := host.said(); warnings[protocol.WarnWatchDegraded] || warnings[protocol.WarnUntestedVersion] {
		t.Errorf("a machine with no session raised %v", warnings)
	}
	if got := s.Summary(); len(got) != 0 {
		t.Errorf("summary = %v", got)
	}
	s.AssignLanes([]protocol.LaneAssignment{{PID: 1, ProcessStartedAt: 1, LaneID: protocol.NewULID(), Generation: 1}})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v after the daemon stopped", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return when its context ended")
	}

	// The daemon starts Run again when it fails; the engine, and what it knows, stay.
	ctx, cancel = context.WithCancel(context.Background())
	again := make(chan error, 1)
	go func() { again <- s.Run(ctx, host) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-again; err != nil {
		t.Errorf("the second Run returned %v", err)
	}
}
