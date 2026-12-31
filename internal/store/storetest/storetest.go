// Package storetest gives tests a real database of the run's backend
// (data-model.md, Tests). Every test gets a fresh one.
//
// The backend is SQLite, a file in the test's temporary directory, unless
// ATC_TEST_DATABASE_URL is set or ATC_TEST_BACKEND is postgres. Postgres uses
// the server named by ATC_TEST_DATABASE_URL when that is set (CI sets it to a
// service container); otherwise it starts a disposable cluster with initdb and
// pg_ctl on a free loopback port and removes it when the test binary exits.
//
// A test package should call Run from TestMain, so that one cluster serves all
// of its tests:
//
//	func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }
//
// Without Run, each test starts and stops its own cluster, which is slow but
// correct.
package storetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/compat"

	"github.com/jackc/pgx/v5"

	"github.com/bkuberek/codeatc/internal/store"
)

const (
	// EnvDatabaseURL names an existing server for tests to use.
	EnvDatabaseURL = "ATC_TEST_DATABASE_URL"
	// EnvRequireDatabase makes a missing Postgres fail the test instead of
	// skipping it. CI sets it.
	EnvRequireDatabase = "ATC_TEST_REQUIRE_DATABASE"
	// EnvBackend set to postgres runs on Postgres without a URL, on a
	// disposable cluster.
	EnvBackend = "ATC_TEST_BACKEND"

	homebrewBin  = "/opt/homebrew/opt/postgresql@18/bin"
	startTimeout = 60 * time.Second
	testMaxConns = 4
)

// server is a Postgres server that tests create databases on.
type server struct {
	adminURL    string // a database to run CREATE DATABASE on
	stop        func() // nil for an external server
	templatesMu sync.Mutex
	templates   map[int]*pgTemplate // by version; latest is the migrated one
}

var (
	mu       sync.Mutex
	shared   *server            // set while Run is active and a test has started it
	active   bool               // Run is on the stack
	external map[string]*server // external servers used while Run is active
)

// Run runs a package, removes its test templates, and stops any shared
// cluster it started. Use it as os.Exit(storetest.Run(m)) in TestMain.
func Run(m *testing.M) int {
	mu.Lock()
	active = true
	mu.Unlock()
	code := m.Run()
	mu.Lock()
	defer mu.Unlock()
	for _, srv := range external {
		if err := srv.dropTemplates(); err != nil {
			fmt.Fprintf(os.Stderr, "drop test templates: %v\n", err)
			code = 1
		}
	}
	if shared != nil {
		if err := shared.dropTemplates(); err != nil {
			fmt.Fprintf(os.Stderr, "drop test templates: %v\n", err)
			code = 1
		}
		if shared.stop != nil {
			shared.stop()
		}
	}
	shared, active, external = nil, false, nil
	return code
}

// New returns a Store on a fresh, migrated database. The store is closed and
// the database dropped when the test ends. Options such as store.WithClock
// apply to it. The pool is small, because every test holds one.
func New(t testing.TB, opts ...store.Option) *store.Store {
	t.Helper()
	return fromTemplate(t, latest, opts...)
}

// OpenAt returns a Store on a fresh database that holds the embedded migrations
// of the run's backend before version, for a test that writes data in an older
// schema and then migrates it. Like New, it copies a template, one per version
// and backend, built on first use and dropped by Run. version must be one of the
// backend's migrations.
func OpenAt(t testing.TB, version int, opts ...store.Option) *store.Store {
	t.Helper()
	if version == latest {
		t.Fatal("storetest.OpenAt: version 0 is no migration; use New for the migrated schema")
	}
	return fromTemplate(t, version, opts...)
}

func fromTemplate(t testing.TB, version int, opts ...store.Option) *store.Store {
	t.Helper()
	opts = append([]store.Option{store.WithMaxConns(testMaxConns)}, opts...)
	if Backend() == "sqlite" {
		return newSQLite(t, version, opts...)
	}
	mu.Lock()
	useTemplate := active
	mu.Unlock()
	if !useTemplate {
		s := OpenUnmigrated(t, opts...)
		if err := migrateTemplate(s, version); err != nil {
			t.Fatalf("migrate to %s: %v", templateLabel(version), err)
		}
		return s
	}
	srv := acquire(t)
	name, err := srv.template(version)
	if err != nil {
		t.Fatalf("prepare %s test template: %v", templateLabel(version), err)
	}
	return openFixture(t, databaseURL(t, srv, name), opts...)
}

// NewSQLite returns an isolated copy of the migrated SQLite template, whatever
// the backend of the run, for tests that compare the two backends.
func NewSQLite(t testing.TB, opts ...store.Option) *store.Store {
	t.Helper()
	return newSQLite(t, latest, opts...)
}

// OpenUnmigrated returns a Store on a fresh, empty database.
func OpenUnmigrated(t testing.TB, opts ...store.Option) *store.Store {
	t.Helper()
	opts = append([]store.Option{store.WithMaxConns(testMaxConns)}, opts...)
	s, err := store.Open(context.Background(), DatabaseURL(t), opts...)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// Backend is the backend of the run: "sqlite" or "postgres".
func Backend() string {
	if compat.Getenv(EnvDatabaseURL) != "" || compat.Getenv(EnvBackend) == "postgres" {
		return "postgres"
	}
	return "sqlite"
}

// RequirePostgres skips the test on SQLite: it checks a Postgres migration or
// Postgres itself, as why says.
func RequirePostgres(t testing.TB, why string) {
	t.Helper()
	if Backend() != "postgres" {
		t.Skipf("Postgres only: %s", why)
	}
}

// Exec runs a statement on the database at url, on a connection of its own, as the store runs its own: it is
// written for Postgres, and the store rewrites it for SQLite.
func Exec(t testing.TB, url, query string, args ...any) {
	t.Helper()
	if err := withStore(t, url, func(s *store.Store) error { return s.RawExec(context.Background(), query, args...) }); err != nil {
		t.Fatalf("%v\n%s", err, query)
	}
}

// Scan reads one row of a query on the database at url into dest, as Exec runs a statement. It returns
// sql.ErrNoRows when there is none, and fails the test on any other error.
func Scan(t testing.TB, url, query string, args []any, dest ...any) error {
	t.Helper()
	err := withStore(t, url, func(s *store.Store) error {
		return s.RawQueryRow(context.Background(), query, args...).Scan(dest...)
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("%v\n%s", err, query)
	}
	return err
}

func withStore(t testing.TB, url string, fn func(*store.Store) error) error {
	t.Helper()
	// The test's own store may hold the SQLite file's lock.
	s, err := store.Open(context.Background(), url, store.WithMaxConns(1), store.WithoutFileLock())
	if err != nil {
		t.Fatalf("open %s: %v", Backend(), err)
	}
	defer s.Close()
	return fn(s)
}

// DatabaseURL creates a fresh, empty database and returns its connection URL.
// The database is dropped when the test ends, after cleanups registered later
// (such as closing a store) have run. It skips the test when no Postgres is
// available, unless ATC_TEST_REQUIRE_DATABASE is set.
func DatabaseURL(t testing.TB) string {
	t.Helper()
	if Backend() == "sqlite" {
		return store.SQLiteURL(filepath.Join(t.TempDir(), "atc-tower.db"))
	}
	return databaseURL(t, acquire(t), "")
}

func databaseURL(t testing.TB, srv *server, template string) string {
	t.Helper()
	name := "lab_test_" + randomHex(t, 8)
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, srv.adminURL)
	if err != nil {
		t.Fatalf("connect to the test server: %v", err)
	}
	defer admin.Close(ctx)
	query := "CREATE DATABASE " + pgx.Identifier{name}.Sanitize()
	if template != "" {
		query += " TEMPLATE " + pgx.Identifier{template}.Sanitize()
	}
	if _, err := admin.Exec(ctx, query); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), srv.adminURL)
		if err != nil {
			t.Logf("drop %s: connect: %v", name, err)
			return
		}
		defer c.Close(context.Background())
		if _, err := c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("drop %s: %v", name, err)
		}
	})
	u, err := url.Parse(srv.adminURL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

// acquire finds the server a test should use.
func acquire(t testing.TB) *server {
	t.Helper()
	if raw := compat.Getenv(EnvDatabaseURL); raw != "" {
		mu.Lock()
		defer mu.Unlock()
		if !active {
			return &server{adminURL: raw}
		}
		if external == nil {
			external = make(map[string]*server)
		}
		if external[raw] == nil {
			external[raw] = &server{adminURL: raw}
		}
		return external[raw]
	}
	mu.Lock()
	defer mu.Unlock()
	if active {
		if shared == nil {
			shared = startCluster(t)
		}
		return shared
	}
	srv := startCluster(t)
	t.Cleanup(srv.stop)
	return srv
}

// unavailable skips the test, or fails it when a database is required.
func unavailable(t testing.TB, format string, args ...any) {
	t.Helper()
	msg := fmt.Sprintf(format, args...)
	if compat.Getenv(EnvRequireDatabase) != "" {
		t.Fatalf("no Postgres available: %s", msg)
	}
	t.Skipf("no Postgres available: %s; set %s or install PostgreSQL (initdb and pg_ctl)", msg, EnvDatabaseURL)
}

// findBinaries locates initdb and pg_ctl: on PATH first, then the Homebrew
// postgresql@18 directory, then the directory pg_config reports, then the
// Debian layout.
func findBinaries() (initdb, pgCtl string, err error) {
	dirs := []string{""}
	dirs = append(dirs, homebrewBin)
	if out, cerr := exec.Command("pg_config", "--bindir").Output(); cerr == nil {
		dirs = append(dirs, strings.TrimSpace(string(out)))
	}
	if matches, gerr := filepath.Glob("/usr/lib/postgresql/*/bin"); gerr == nil {
		dirs = append(dirs, matches...)
	}
	for _, dir := range dirs {
		i, ierr := lookup(dir, "initdb")
		c, cerr := lookup(dir, "pg_ctl")
		if ierr == nil && cerr == nil {
			return i, c, nil
		}
	}
	return "", "", fmt.Errorf("initdb and pg_ctl not found on PATH, in %s, via pg_config, or under /usr/lib/postgresql", homebrewBin)
}

func lookup(dir, name string) (string, error) {
	if dir == "" {
		return exec.LookPath(name)
	}
	p := filepath.Join(dir, name)
	if _, err := os.Stat(p); err != nil {
		return "", err
	}
	return p, nil
}

// startCluster initializes and starts a disposable cluster. The caller stops
// it with the returned function.
func startCluster(t testing.TB) *server {
	t.Helper()
	initdb, pgCtl, err := findBinaries()
	if err != nil {
		unavailable(t, "%v", err)
	}
	root, err := os.MkdirTemp("", "lab-pg-")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	data := filepath.Join(root, "data")
	run := func(name string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		cmd := exec.Command(name, args...)
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			_ = os.RemoveAll(root)
			t.Fatalf("%s %s: %v\n%s", filepath.Base(name), strings.Join(args, " "), err, out.String())
		}
	}
	run(initdb, "-D", data, "-U", "postgres", "-A", "trust", "-E", "UTF8", "--locale=C", "--no-sync")
	port, err := freePort()
	if err != nil {
		_ = os.RemoveAll(root)
		t.Fatalf("find a free port: %v", err)
	}
	opts := strings.Join([]string{
		"-p " + strconv.Itoa(port),
		"-c listen_addresses=127.0.0.1",
		"-c unix_socket_directories=",
		"-c fsync=off", "-c synchronous_commit=off", "-c full_page_writes=off",
		"-c max_connections=200",
	}, " ")
	run(pgCtl, "-D", data, "-o", opts, "-w", "-t", strconv.Itoa(int(startTimeout.Seconds())),
		"-l", filepath.Join(root, "postgres.log"), "start")
	return &server{
		adminURL: fmt.Sprintf("postgres://postgres@127.0.0.1:%d/postgres?sslmode=disable", port),
		stop: func() {
			cmd := exec.Command(pgCtl, "-D", data, "-m", "immediate", "-w", "stop")
			_ = cmd.Run()
			_ = os.RemoveAll(root)
		},
	}
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func randomHex(t testing.TB, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random: %v", err)
	}
	return hex.EncodeToString(b)
}

// Clock is a settable clock for tests.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock starts a clock at start.
func NewClock(start time.Time) *Clock { return &Clock{t: start} }

// Now is the store.WithClock function.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// Set moves the clock to t.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// TestTimeZone is the zone tests settle the console on.
const TestTimeZone = "Europe/Paris"

// SetTimeZone stores the time_zone setting, as the console settles one at start, without the event that writes,
// and reloads the store's memory copy of the settings in fleet mode.
func SetTimeZone(t testing.TB, st *store.Store, zone string) {
	t.Helper()
	if err := st.SetSetting(t.Context(), store.SettingTimeZone, zone, "test"); err != nil {
		t.Fatalf("set time zone %s: %v", zone, err)
	}
	if _, err := st.LoadSettings(t.Context(), false); err != nil {
		t.Fatalf("load settings: %v", err)
	}
}
