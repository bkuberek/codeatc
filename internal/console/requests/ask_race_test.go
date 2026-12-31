package requests_test

import (
	"log/slog"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// askSeam fires once, on the first clock read that postAsk makes itself: the expiresAt read, which comes after the
// early checks (the caller, the ID, the limit) have read the database and before the InTx that stores the request.
// It is a deterministic way to run another transaction in that window, which once also held the routing.
type askSeam struct {
	mu   sync.Mutex
	arm  func()
	done bool
}

func (s *askSeam) set(f func()) { s.mu.Lock(); s.arm = f; s.mu.Unlock() }

func (s *askSeam) fired() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.done }

func (s *askSeam) now(clock *storetest.Clock) func() time.Time {
	return func() time.Time {
		s.mu.Lock()
		fire := s.arm != nil && !s.done && calledByPostAsk()
		var f func()
		if fire {
			s.done, f = true, s.arm
		}
		s.mu.Unlock()
		if f != nil {
			f()
		}
		return clock.Now()
	}
}

// calledByPostAsk says the first caller outside the store (and outside this test) is requests.(*Module).postAsk.
func calledByPostAsk() bool {
	pcs := make([]uintptr, 64)
	n := runtime.Callers(3, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		switch {
		case strings.HasPrefix(f.Function, "github.com/bkuberek/codeatc/internal/store"):
		default:
			return f.Function == "github.com/bkuberek/codeatc/internal/console/requests.(*Module).postAsk"
		}
		if !more {
			return false
		}
	}
}

// newSeamRig is newRig with the seam's clock.
func newSeamRig(t *testing.T, seam *askSeam) *rig {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.New(t, store.WithClock(seam.now(clock)))
	dataDir := t.TempDir()
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL, console.EnvDataDir: dataDir,
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	msgs := messaging.New(messaging.WithAttachmentSweepEvery(0))
	never := make(chan time.Time)
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))),
		console.WithModules(msgs, requests.New(msgs, requests.WithTimer(func(time.Duration) <-chan time.Time { return never }))))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, clock: clock, con: con, srv: srv, dataDir: dataDir}
	r.owner = r.newBrowser().signIn()
	return r
}

// TestAskRoutedToACoordinatorThatEndsBeforeTheStoreIsEscalated: the coordinator ends after the ask's early checks and
// before the transaction that stores the request. The route is decided in that transaction, so it sees the end and
// the request goes to the owner (owner-requests.md, "Escalation": no request waits on a coordinator that can no
// longer answer).
func TestAskRoutedToACoordinatorThatEndsBeforeTheStoreIsEscalated(t *testing.T) {
	seam := &askSeam{}
	r := newSeamRig(t, seam)
	tm := newTeam(r)
	var hookErr error
	seam.set(func() {
		_, _, hookErr = r.st.EndSession(r.ctx(), tm.coordinator.LaneID, store.EndParams{Reason: store.EndExited})
	})
	got, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if hookErr != nil {
		t.Fatalf("end the coordinator: %v", hookErr)
	}
	if !seam.fired() {
		t.Fatal("the seam did not fire")
	}
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.st.GetSession(r.ctx(), tm.coordinator.LaneID)
	if err != nil || c.State != store.StateEnded {
		t.Fatalf("coordinator = %s, %v", c.State, err)
	}
	req := r.request(got.RequestID)
	if req.State != protocol.RequestStateAtOwner {
		t.Fatalf("the request waits on an ended coordinator: answer to=%q, state=%s, coordinator_lane_id=%v; want at_owner",
			got.To, req.State, deref(req.CoordinatorLaneID))
	}
}

// TestAskOfAnAskerThatEndsBeforeTheStoreIsRefused: the asker ends after the ask's early checks and before the
// transaction that stores the request. The caller is read again in that transaction, so the ask is refused
// (lane_ended) instead of storing an open request of an ended lane, which the end's cancel can no longer see.
func TestAskOfAnAskerThatEndsBeforeTheStoreIsRefused(t *testing.T) {
	seam := &askSeam{}
	r := newSeamRig(t, seam)
	tm := newTeam(r)
	var hookErr error
	seam.set(func() {
		_, _, hookErr = r.st.EndSession(r.ctx(), tm.worker.LaneID, store.EndParams{Reason: store.EndExited})
	})
	got, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if hookErr != nil {
		t.Fatalf("end the worker: %v", hookErr)
	}
	if !seam.fired() {
		t.Fatal("the seam did not fire")
	}
	if err != nil {
		// A lane_ended refusal would be right too.
		refusedWith(t, err, protocol.CodeLaneEnded)
		if counts, cerr := r.st.CountAskerRequests(r.ctx(), tm.worker.LaneID, 0); cerr != nil || counts.Open != 0 || counts.LastHour != 0 {
			t.Fatalf("a refused ask stored a request: %+v, %v", counts, cerr)
		}
		return
	}
	req := r.request(got.RequestID)
	if req.State == protocol.RequestStateAtCoordinator || req.State == protocol.RequestStateAtOwner {
		t.Fatalf("an ended asker's request is open: state=%s; want canceled (asker_ended) or a lane_ended refusal", req.State)
	}
}

// TestConcurrentAsksKeepTheOpenLimit: another ask of the lane completes after this ask passed the early limit check.
// The limit is counted again in the transaction that stores the request, so the lane never holds more than 3.
func TestConcurrentAsksKeepTheOpenLimit(t *testing.T) {
	seam := &askSeam{}
	r := newSeamRig(t, seam)
	tm := newTeam(r)
	for i := range 2 {
		if _, err := tm.m.ask(tm.m.from(tm.worker), ask("Open "+string(rune('a'+i))+"?")); err != nil {
			t.Fatal(err)
		}
	}
	var hookErr error
	seam.set(func() { _, hookErr = tm.m.ask(tm.m.from(tm.worker), ask("Third?")) })
	_, err4 := tm.m.ask(tm.m.from(tm.worker), ask("Fourth?"))
	if err4 == nil {
		t.Fatal("the fourth ask was stored")
	}
	refusedWith(t, err4, protocol.CodeLimitReached)
	if hookErr != nil {
		t.Fatalf("third ask: %v", hookErr)
	}
	counts, err := r.st.CountAskerRequests(r.ctx(), tm.worker.LaneID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Open > 3 {
		t.Fatalf("the lane has %d open requests; the limit is 3", counts.Open)
	}
	if n := strings.Count(string(r.owner.get(protocol.PathInbox).Body), "limit of owner requests"); n != 1 {
		t.Fatalf("owner notices = %d, want 1 for the refused fourth ask", n)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// TestAskRoutedToACoordinatorThatClearsBeforeTheStoreReachesItsNewGeneration: as above, with the coordinator's /clear
// (a new generation) in the window. The route is decided in the transaction that stores the request, so its message
// goes to the generation that runs, not to the one that ended, which desired state would never offer it to.
func TestAskRoutedToACoordinatorThatClearsBeforeTheStoreReachesItsNewGeneration(t *testing.T) {
	seam := &askSeam{}
	r := newSeamRig(t, seam)
	tm := newTeam(r)
	var hookErr error
	seam.set(func() {
		_, hookErr = r.st.StartGeneration(r.ctx(), tm.coordinator.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "p2"})
	})
	got, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if hookErr != nil {
		t.Fatalf("clear the coordinator: %v", hookErr)
	}
	if !seam.fired() {
		t.Fatal("the seam did not fire")
	}
	if err != nil {
		t.Fatal(err)
	}
	req := r.request(got.RequestID)
	msg := r.sent(got.RequestID, tm.coordinator.LaneID, "")
	c, _ := r.st.GetSession(r.ctx(), tm.coordinator.LaneID)
	if req.State != protocol.RequestStateAtCoordinator {
		t.Fatalf("a /clear escalated the request: state=%s; want at_coordinator", req.State)
	}
	if msg.ToGeneration == nil || *msg.ToGeneration != c.Generation {
		t.Fatalf("the request's message goes to generation %v, and the coordinator runs generation %d", msg.ToGeneration, c.Generation)
	}
}

// TestRetryOfAStoredAskInTheWindowIsADuplicateNotALimitRefusal: atc retries an ask's ID while the first call is in
// flight, with the lane at 2 open requests. The first stores the request (3 open); the retry reads it again in its
// own transaction and answers a duplicate, not 429 limit_reached with a notice for the owner.
func TestRetryOfAStoredAskInTheWindowIsADuplicateNotALimitRefusal(t *testing.T) {
	seam := &askSeam{}
	r := newSeamRig(t, seam)
	tm := newTeam(r)
	for i := range 2 {
		if _, err := tm.m.ask(tm.m.from(tm.worker), ask("Open "+string(rune('a'+i))+"?")); err != nil {
			t.Fatal(err)
		}
	}
	retried := ask("Same?")
	retried.ID = protocol.NewULID()
	var first protocol.AskReply
	var hookErr error
	seam.set(func() { first, hookErr = tm.m.ask(tm.m.from(tm.worker), retried) })
	got, err := tm.m.ask(tm.m.from(tm.worker), retried)
	if hookErr != nil {
		t.Fatalf("first ask: %v", hookErr)
	}
	if !seam.fired() {
		t.Fatal("the seam did not fire")
	}
	if err != nil {
		t.Fatalf("the retry of a stored ask: %v; want a duplicate answer", err)
	}
	if !got.Duplicate || got.RequestID != first.RequestID {
		t.Fatalf("retry = %+v, first = %+v; want a duplicate of the first", got, first)
	}
	if n := strings.Count(string(r.owner.get(protocol.PathInbox).Body), "limit of owner requests"); n != 0 {
		t.Fatalf("owner notices = %d, want 0", n)
	}
}
