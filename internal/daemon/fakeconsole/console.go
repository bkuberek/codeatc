// Package fakeconsole is a console for the tests of atcd: an httptest server that answers the routes of the
// worker protocol with the types and helpers of internal/protocol, and keeps what it saw. It stores events as the real
// console does (in order, once, from the high-water mark on), and it can be made to fail in the ways that atcd must
// survive: a console that is away, an answer that is lost after the console acted, a refused credential, a stale
// epoch, a protocol it does not accept, a batch it finds too large.
//
// It imports testing, so nothing but tests imports it.
package fakeconsole

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Route names, for Fault and Calls.
const (
	RouteRegister  = "register"
	RouteSessions  = "sessions"
	RouteHeartbeat = "heartbeat"
	RouteDesired   = "desired"
	RouteWatch     = "watch"
	RouteEvents    = "events"
)

// Fault says how a route fails one call.
type Fault struct {
	// Error answers the call with this refusal, and does nothing else.
	Error *protocol.Error
	// Drop closes the connection without an answer, before the console does anything: a console that is away.
	Drop bool
	// DropReply lets the console handle the call as it always does, and then closes the connection without an
	// answer: an upload that was stored and whose answer was lost.
	DropReply bool
}

type grant struct {
	machineName string
	digest      string // of the token's secret
	usedBy      string // the machine ID that registered with it
	revoked     bool
	expired     bool
}

// Console is the fake. All its methods are safe for concurrent use.
type Console struct {
	t      testing.TB
	server *httptest.Server

	mu sync.Mutex
	// What the console is configured to say.
	serverProtocol int
	heartbeatMs    int64
	maxBatch       int
	maxEventBytes  int
	lanes          []protocol.LaneAssignment
	desired        protocol.DesiredState
	reportError    string
	wrongNonce     bool

	// What the console holds.
	grants      map[string]*grant
	machines    map[string]string // machine ID to name
	credentials map[string]string // credential digest to machine ID
	revoked     map[string]bool   // machine ID
	epoch       int64
	highWater   int64
	events      []protocol.Event
	byID        map[string]bool
	duplicates  int
	rejected    []protocol.UploadRejection

	// What it saw.
	sessions   []protocol.SessionRequest
	heartbeats []protocol.HeartbeatRequest
	uploads    [][]int64 // the seqs of each upload that reached the console
	calls      map[string]int
	callTimes  map[string][]time.Time
	faults     map[string]func(call int) *Fault
	watchers   map[*watcher]bool
	watchOpens int
	silent     bool
	down       bool

	// snapshotHold is how long a heartbeat that carries a snapshot is held before it is answered; while one is
	// held, an upload that arrives overtakes it, which is counted, and ends the hold.
	snapshotHold      time.Duration
	snapshotsInFlight int
	overtaken         int
	overtake          chan struct{}
}

type watcher struct{ hints chan int64 }

// New starts a fake console. The server closes when the test ends.
func New(t testing.TB) *Console {
	t.Helper()
	c := &Console{
		t: t, serverProtocol: protocol.Version, heartbeatMs: protocol.DefaultHeartbeatMs,
		grants: map[string]*grant{}, machines: map[string]string{}, credentials: map[string]string{}, revoked: map[string]bool{},
		byID: map[string]bool{}, calls: map[string]int{}, callTimes: map[string][]time.Time{}, faults: map[string]func(int) *Fault{}, watchers: map[*watcher]bool{},
		desired: protocol.DesiredState{Rev: 1, AcceptLaunches: true},
	}
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.PatternRegister, c.route(RouteRegister, c.register))
	mux.HandleFunc(protocol.PatternOpenSession, c.route(RouteSessions, c.openSession))
	mux.HandleFunc(protocol.PatternHeartbeat, c.route(RouteHeartbeat, c.heartbeat))
	mux.HandleFunc(protocol.PatternDesired, c.route(RouteDesired, c.readDesired))
	mux.HandleFunc(protocol.PatternWatch, c.watch)
	mux.HandleFunc(protocol.PatternUpload, c.route(RouteEvents, c.upload))
	c.server = httptest.NewServer(mux)
	t.Cleanup(c.Close)
	return c
}

// URL returns the console's base URL.
func (c *Console) URL() string { return c.server.URL }

// Close stops the server.
func (c *Console) Close() {
	c.CloseWatchers()
	c.server.Close()
}

// route wraps a handler with the counting of calls, the faults, and the availability of the console.
func (c *Console) route(name string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.calls[name]++
		c.callTimes[name] = append(c.callTimes[name], time.Now())
		call := c.calls[name]
		down, fault := c.down, c.faults[name]
		c.mu.Unlock()
		if down {
			drop(w)
			return
		}
		var f *Fault
		if fault != nil {
			f = fault(call)
		}
		switch {
		case f != nil && f.Drop:
			drop(w)
		case f != nil && f.Error != nil:
			protocol.WriteError(w, f.Error)
		case f != nil && f.DropReply:
			h(&discard{header: http.Header{}}, r)
			drop(w)
		default:
			h(w, r)
		}
	}
}

// drop closes the connection with no answer.
func drop(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

// discard is a ResponseWriter that keeps nothing.
type discard struct{ header http.Header }

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) Write(p []byte) (int, error) { return len(p), nil }
func (d *discard) WriteHeader(int)             {}

// --- configuration ---

// SetProtocol sets the version the console speaks. It accepts that version and one behind.
func (c *Console) SetProtocol(version int) { c.update(func() { c.serverProtocol = version }) }

// SetHeartbeatMs sets the heartbeat interval the console asks for.
func (c *Console) SetHeartbeatMs(millis int64) { c.update(func() { c.heartbeatMs = millis }) }

// SetMaxBatch makes the console refuse a batch of more than n events with 413 too_large.
func (c *Console) SetMaxBatch(n int) { c.update(func() { c.maxBatch = n }) }

// SetMaxEventBytes makes the console refuse, with 413 too_large, a batch that holds an event whose data is longer than n
// bytes: an event that no batch size makes small enough.
func (c *Console) SetMaxEventBytes(n int) { c.update(func() { c.maxEventBytes = n }) }

// SetLanes sets the lane assignments that heartbeats and uploads answer with.
func (c *Console) SetLanes(lanes ...protocol.LaneAssignment) { c.update(func() { c.lanes = lanes }) }

// SetWrongNonce makes heartbeats answer with a nonce that atcd did not send.
func (c *Console) SetWrongNonce(wrong bool) { c.update(func() { c.wrongNonce = wrong }) }

// SetReportError makes heartbeats answer that the report was not kept.
func (c *Console) SetReportError(text string) { c.update(func() { c.reportError = text }) }

// SetHighWater sets the console's stored high-water mark, as a console restored from a backup has it.
func (c *Console) SetHighWater(n int64) { c.update(func() { c.highWater = n }) }

// SetDown makes every route drop its connections: the console is away.
func (c *Console) SetDown(down bool) {
	c.update(func() { c.down = down })
	if down {
		c.CloseWatchers()
	}
}

// HoldSnapshots makes the console hold each heartbeat that carries a session snapshot for d before it answers,
// as a console that is slow to apply one. An upload that arrives meanwhile has overtaken the snapshot: Overtaken
// counts those, and the first one ends the hold.
func (c *Console) HoldSnapshots(d time.Duration) {
	c.update(func() {
		c.snapshotHold = d
		if c.overtake == nil {
			c.overtake = make(chan struct{}, 1)
		}
	})
}

// Overtaken returns how many uploads arrived while a heartbeat that carries a snapshot was held.
func (c *Console) Overtaken() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.overtaken
}

// SilenceWatch stops the watch stream's keepalives, so that a stream goes quiet.
func (c *Console) SilenceWatch(silent bool) { c.update(func() { c.silent = silent }) }

// Fault installs a function that decides, for the nth call of a route, how the call fails. Nil removes it.
func (c *Console) Fault(route string, f func(call int) *Fault) {
	c.update(func() {
		if f == nil {
			delete(c.faults, route)
			return
		}
		c.faults[route] = f
	})
}

// FailEvery makes a route answer every call with a refusal, until Fault(route, nil).
func (c *Console) FailEvery(route string, err *protocol.Error) {
	c.Fault(route, func(int) *Fault { return &Fault{Error: err} })
}

func (c *Console) update(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
}

// SetDesired replaces desired state, gives it the next revision, and hints it to every watcher.
func (c *Console) SetDesired(d protocol.DesiredState) int64 {
	c.mu.Lock()
	d.Rev = c.desired.Rev + 1
	c.desired = d
	rev := d.Rev
	c.mu.Unlock()
	c.Hint(rev)
	return rev
}

// SetDesiredQuietly changes desired state and its revision without a hint, as a lost hint leaves it: only a
// heartbeat tells atcd.
func (c *Console) SetDesiredQuietly(d protocol.DesiredState) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	d.Rev = c.desired.Rev + 1
	c.desired = d
	return d.Rev
}

// Hint sends a revision hint to every watcher.
func (c *Console) Hint(rev int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for w := range c.watchers {
		select {
		case w.hints <- rev:
		default:
		}
	}
}

// CloseWatchers ends every open watch stream.
func (c *Console) CloseWatchers() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for w := range c.watchers {
		close(w.hints)
		delete(c.watchers, w)
	}
}

// BumpEpoch opens an epoch for the machine as another atcd process would: the one atcd holds is stale afterwards.
func (c *Console) BumpEpoch() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	return c.epoch
}

// RevokeMachine makes every call of the machine answer 401 bad_credential.
func (c *Console) RevokeMachine(machineID string) { c.update(func() { c.revoked[machineID] = true }) }

// --- what the console saw ---

// Epoch returns the current epoch.
func (c *Console) Epoch() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch
}

// HighWater returns the stored high-water mark.
func (c *Console) HighWater() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.highWater
}

// Events returns the events the console stored, in the order it stored them.
func (c *Console) Events() []protocol.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]protocol.Event(nil), c.events...)
}

// Duplicates counts the events that reached the console again after it had processed them.
func (c *Console) Duplicates() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.duplicates
}

// Rejected returns the rejections the console answered.
func (c *Console) Rejected() []protocol.UploadRejection {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]protocol.UploadRejection(nil), c.rejected...)
}

// Uploads returns the sequence numbers of each batch that reached the console.
func (c *Console) Uploads() [][]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]int64(nil), c.uploads...)
}

// Calls returns how many times a route was called.
func (c *Console) Calls(route string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[route]
}

// CallTimes returns when each call of a route arrived.
func (c *Console) CallTimes(route string) []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Time(nil), c.callTimes[route]...)
}

// Sessions returns the session requests the console received.
func (c *Console) Sessions() []protocol.SessionRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]protocol.SessionRequest(nil), c.sessions...)
}

// Heartbeats returns the heartbeats the console received.
func (c *Console) Heartbeats() []protocol.HeartbeatRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]protocol.HeartbeatRequest(nil), c.heartbeats...)
}

// WatchOpens returns how many times a watch stream was opened.
func (c *Console) WatchOpens() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.watchOpens
}

// machineOf returns the machine ID that a credential was issued to. The caller holds the lock.
func (c *Console) machineOf(credential string) (string, bool) {
	id, ok := c.credentials[protocol.Digest(credential)]
	return id, ok
}

// Eventually polls a condition until it holds or the timeout passes, and fails the test when it does not.
func Eventually(t testing.TB, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
