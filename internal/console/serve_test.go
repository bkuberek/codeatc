package console_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// freeAddr returns a loopback address nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// serveConfig is the configuration of a console on a database and an address.
func serveConfig(t *testing.T, databaseURL, listen string) console.Config {
	t.Helper()
	cfg, err := console.LoadConfig(env(map[string]string{console.EnvDatabaseURL: databaseURL, console.EnvListen: listen}))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// running is a console that Serve or Run started.
type running struct {
	cancel context.CancelFunc
	done   chan error
	addr   string
}

func (r *running) stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	select {
	case err := <-r.done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("the console did not stop")
	}
	return nil
}

// answers says whether something on the address answers an HTTP request.
func answers(addr string) bool {
	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

func waitHealthy(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the console never answered /healthz")
}

func TestServeMigratesListensAndStopsOnItsContext(t *testing.T) {
	dbURL := storetest.DatabaseURL(t)
	addr := "127.0.0.1:0"
	ctx, cancel := context.WithCancel(t.Context())
	logs := &logBuffer{}
	r := &running{cancel: cancel, done: make(chan error, 1), addr: addr}
	bound := make(chan string, 1)
	go func() {
		r.done <- console.Serve(ctx, serveConfig(t, dbURL, addr), console.WithLogger(testLogger(logs)), console.WithBoundListener(func(addr string) { bound <- addr }))
	}()
	select {
	case addr = <-bound:
		r.addr = addr
	case err := <-r.done:
		t.Fatalf("Serve stopped before binding: %v", err)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	waitHealthy(t, addr)

	// A second console on the same SQLite file stops at once: the first holds the file's lock.
	if storetest.Backend() == "sqlite" {
		err := console.Serve(t.Context(), serveConfig(t, dbURL, freeAddr(t)), console.WithLogger(testLogger(&logBuffer{})))
		if !errors.Is(err, store.ErrDatabaseInUse) || !strings.Contains(err.Error(), "atc-tower.db.lock") {
			t.Errorf("a second console = %v, want ErrDatabaseInUse naming the lock file", err)
		}
	}

	// The database was empty: the console applied its migrations before it listened.
	st, err := store.Open(t.Context(), dbURL, store.WithoutFileLock()) // the console of this process holds the lock
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if machines, err := st.ListMachines(t.Context(), true); err != nil || len(machines) != 0 {
		t.Errorf("machines = %v, %v", machines, err)
	}

	// An open stream does not hold up the shutdown.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/healthz", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if err := r.stop(t); err != nil {
		t.Errorf("Serve returned %v after a requested stop", err)
	}
	if answers(addr) {
		t.Error("the console still listens after it stopped")
	}
	for _, secret := range []string{ownerToken, dbURL} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
	if !strings.Contains(logs.String(), "atc-tower started") || !strings.Contains(logs.String(), "shutting down") {
		t.Errorf("log = %s", logs.String())
	}
}

func TestRunStopsTheStreamsAndReturnsNilOnShutdown(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := &running{cancel: cancel, done: make(chan error, 1), addr: ln.Addr().String()}
	go func() { r.done <- h.con.Run(ctx, ln) }()
	waitHealthy(t, r.addr)

	live, err := link.New(link.ServerLink{URL: "http://" + r.addr})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	hints, err := live.WithIdentity(d.machineID, d.credential).Watch(t.Context(), d.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	noHint(t, hints)
	if err := r.stop(t); err != nil {
		t.Errorf("Run = %v", err)
	}
	ended(t, hints)
}

// fakeTimer stands for time.After in the retention schedule: each wait the console asks for is handed to the test,
// which decides when it ends.
type fakeTimer struct{ requests chan timerRequest }

type timerRequest struct {
	wait time.Duration
	fire chan<- time.Time
}

func (f *fakeTimer) after(d time.Duration) <-chan time.Time {
	c := make(chan time.Time, 1)
	f.requests <- timerRequest{wait: d, fire: c}
	return c
}

func (f *fakeTimer) next(t *testing.T) timerRequest {
	t.Helper()
	select {
	case r := <-f.requests:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("the console asked for no timer")
	}
	return timerRequest{}
}

// Retention runs at 03:30 in the console's zone, every night, and deletes what the retention table lets go of.
func TestRetentionRunsEveryNightAt0330InTheConsoleZone(t *testing.T) {
	timer := &fakeTimer{requests: make(chan timerRequest, 8)}
	h := newHarness(t, console.WithTimer(timer.after))

	h.clock.Set(t0.AddDate(0, 0, -200))
	ancient := appendEvent(t, h, "console.ancient")
	h.clock.Set(t0)
	recent := appendEvent(t, h, "console.recent")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := &running{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- h.con.Run(ctx, ln) }()

	first := timer.next(t)
	nextRun, err := store.NextRetentionRun(t0, storetest.TestTimeZone)
	if err != nil {
		t.Fatal(err)
	}
	if first.wait != nextRun.Sub(t0) || first.wait != 11*time.Hour+30*time.Minute {
		t.Errorf("first wait = %s, want until %s (11h30m)", first.wait, nextRun)
	}
	if got := nextRun.In(mustZone(t)); got.Hour() != 3 || got.Minute() != 30 {
		t.Errorf("the run is at %s", got)
	}

	h.clock.Set(nextRun)
	first.fire <- nextRun
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := h.st.GetEvent(h.ctx(), ancient.Rev)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the retention run did not delete the old event: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := h.st.GetEvent(h.ctx(), recent.Rev); err != nil {
		t.Errorf("the recent event was deleted: %v", err)
	}
	if again := timer.next(t); again.wait != 24*time.Hour {
		t.Errorf("the wait after a run = %s, want 24h", again.wait)
	}
	if err := r.stop(t); err != nil {
		t.Error(err)
	}
}

func mustZone(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(storetest.TestTimeZone)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// Failures that starting again cannot cure, and the one that waiting can.
func TestServeFailsFastOnWhatCannotRunAndRetriesWhatMayPass(t *testing.T) {
	t.Run("a connection string the driver cannot read is a configuration error", func(t *testing.T) {
		err := console.Serve(t.Context(), serveConfig(t, "postgres://user:hunter2@host:notaport/db", freeAddr(t)), console.WithStartupRetry(3, time.Millisecond))
		if !errors.Is(err, console.ErrConfig) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("error = %v", err)
		}
	})

	t.Run("a database that is away is retried a few times and then fatal", func(t *testing.T) {
		logs := &logBuffer{}
		closed := freeAddr(t)
		start := time.Now()
		err := console.Serve(t.Context(), serveConfig(t, "postgres://u@"+closed+"/db?sslmode=disable&connect_timeout=2", freeAddr(t)),
			console.WithStartupRetry(3, time.Millisecond), console.WithLogger(testLogger(logs)))
		if err == nil || errors.Is(err, console.ErrConfig) || !strings.Contains(err.Error(), "not reachable") {
			t.Fatalf("error = %v", err)
		}
		if got := strings.Count(logs.String(), "trying again"); got != 2 {
			t.Errorf("retries = %d, want 2 (three attempts)", got)
		}
		if time.Since(start) > 10*time.Second {
			t.Errorf("the bounded retry took %s", time.Since(start))
		}
	})

	t.Run("a refusal of the database is final", func(t *testing.T) {
		logs := &logBuffer{}
		u, err := url.Parse(storetest.DatabaseURL(t))
		if err != nil {
			t.Fatal(err)
		}
		u.Path = "/a_database_nobody_made"
		err = console.Serve(t.Context(), serveConfig(t, u.String(), freeAddr(t)),
			console.WithStartupRetry(5, time.Millisecond), console.WithLogger(testLogger(logs)))
		if err == nil || errors.Is(err, console.ErrConfig) || strings.Contains(logs.String(), "trying again") {
			t.Errorf("error = %v, log = %s", err, logs.String())
		}
	})

	t.Run("a schema newer than the binary", func(t *testing.T) {
		dbURL := storetest.DatabaseURL(t)
		st, err := store.Open(t.Context(), dbURL)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		st.Close()
		storetest.Exec(t, dbURL, "INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES (9999, 'from_the_future', 'x', 0)")

		addr := freeAddr(t)
		err = console.Serve(t.Context(), serveConfig(t, dbURL, addr))
		if !errors.Is(err, store.ErrSchemaTooNew) || !strings.Contains(err.Error(), "newer") {
			t.Errorf("error = %v", err)
		}
		if answers(addr) {
			t.Error("a console that cannot use its schema listened")
		}
	})

	t.Run("an address that is taken", func(t *testing.T) {
		taken, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer taken.Close()
		err = console.Serve(t.Context(), serveConfig(t, storetest.DatabaseURL(t), taken.Addr().String()))
		if err == nil || !strings.Contains(err.Error(), "listen on") {
			t.Errorf("error = %v", err)
		}
	})
}

// The expiry sweep runs on its interval while the console serves.
func TestTheExpirySweepRunsWhileTheConsoleServes(t *testing.T) {
	h := newHarness(t, console.WithSweepEvery(10*time.Millisecond))
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	pending := h.launch(d, "codex")
	h.clock.Advance(time.Hour)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := &running{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- h.con.Run(ctx, ln) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		s, _ := h.st.GetSession(h.ctx(), pending.LaneID)
		if s.State == store.StateEnded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sweep did not end the expired launch")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := r.stop(t); err != nil {
		t.Error(err)
	}
}

// The nightly run copies a SQLite database to backups/ after retention; Postgres's backups are the owner's.
func TestRetentionCopiesASQLiteDatabase(t *testing.T) {
	h := newHarness(t)
	if _, err := h.con.RunRetention(h.ctx()); err != nil {
		t.Fatal(err)
	}
	copied := strings.Contains(h.log.String(), "the database was copied") && strings.Contains(h.log.String(), "backups/atc-tower-")
	if copied != (storetest.Backend() == "sqlite") {
		t.Errorf("copied = %v on %s: %s", copied, storetest.Backend(), h.log.String())
	}
}

// A foreign responder must never make a migrating Serve instance appear ready.
func TestServeReadinessRefusesForeignHTTPServer(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer foreign.Close()
	addr := strings.TrimPrefix(foreign.URL, "http://")
	if !answers(addr) {
		t.Fatal("old HTTP readiness check did not accept the foreign server")
	}
	bound := make(chan string, 1)
	err := console.Serve(t.Context(), serveConfig(t, storetest.DatabaseURL(t), addr), console.WithBoundListener(func(addr string) { bound <- addr }))
	if err == nil || !strings.Contains(err.Error(), "listen on") {
		t.Fatalf("Serve = %v, want bind failure", err)
	}
	select {
	case addr := <-bound:
		t.Fatalf("foreign listener reported as owned: %s", addr)
	default:
	}
}

// A failed retention run is tried again after the retry wait, again and again until one succeeds, and only then
// waits for the next 03:30 (data-model.md, "Retention"). Another SQLite writer makes the runs fail on the busy
// timeout, so the test runs on SQLite only; the schedule it checks is the same on both databases.
func TestFailedRetentionIsRetriedAfterTheRetryWait(t *testing.T) {
	if storetest.Backend() != "sqlite" {
		t.Skip("uses a second SQLite writer to make the runs fail")
	}
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "atc-tower.db")
	clock := storetest.NewClock(t0)
	st, err := store.Open(ctx, store.SQLiteURL(path), store.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	storetest.SetTimeZone(t, st, storetest.TestTimeZone)
	cfg, err := console.LoadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	timer := &fakeTimer{requests: make(chan timerRequest, 8)}
	logs := &logBuffer{}
	con, err := console.New(cfg, st, console.WithTimer(timer.after), console.WithLogger(testLogger(logs)),
		console.WithWatchPoll(20*time.Millisecond), console.WithKeepalive(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	h := &harness{t: t, st: st, clock: clock, con: con, srv: srv, log: logs}

	clock.Set(t0.AddDate(0, 0, -200))
	ancient := appendEvent(t, h, "console.ancient")
	clock.Set(t0)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	r := &running{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- con.Run(runCtx, ln) }()
	first := timer.next(t)
	nightly, err := store.NextRetentionRun(t0, storetest.TestTimeZone)
	if err != nil {
		t.Fatal(err)
	}

	// Another writer holds the database through the night's run and its first retry, which both fail on SQLite's
	// busy timeout.
	other, err := store.Open(ctx, store.SQLiteURL(path), store.WithoutFileLock())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	held, release, otherDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		otherDone <- other.InTx(ctx, func(context.Context, *store.Tx) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	failedRun := func(fire timerRequest, at time.Time) timerRequest {
		t.Helper()
		clock.Set(at)
		fire.fire <- at
		select {
		case retry := <-timer.requests: // after SQLite's 5-second busy timeout
			if retry.wait != time.Hour {
				t.Fatalf("wait after the failed run at %s = %s, want the 1h retry", at, retry.wait)
			}
			return retry
		case <-time.After(30 * time.Second):
			t.Fatalf("the failed run at %s asked for no timer", at)
		}
		return timerRequest{}
	}
	retry := failedRun(first, nightly)
	retry = failedRun(retry, nightly.Add(time.Hour))
	close(release)
	if err := <-otherDone; err != nil {
		t.Fatal(err)
	}

	ran := nightly.Add(2 * time.Hour)
	clock.Set(ran)
	retry.fire <- ran
	next := timer.next(t) // asked after the retry ran
	if _, err := st.GetEvent(ctx, ancient.Rev); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the retry two hours after the failed run did not run (ancient event: %v); the next wait is %s",
			err, next.wait)
	}
	following, err := store.NextRetentionRun(ran, storetest.TestTimeZone)
	if err != nil {
		t.Fatal(err)
	}
	if want := following.Sub(ran); next.wait != want {
		t.Errorf("the wait after the successful retry = %s, want %s, until the next 03:30", next.wait, want)
	}
	if err := r.stop(t); err != nil {
		t.Error(err)
	}
}
