package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/compat"
	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	password   = "hunter2-not-for-the-log"
)

func environ(extra map[string]string) func(string) string {
	vars := map[string]string{
		console.EnvDatabaseURL:    "postgres://atc_tower:" + password + "@127.0.0.1:1/atc_tower?sslmode=disable",
		console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin:     "owner@example.com",
		console.EnvBaseURL:        "https://console.example.ts.net",
	}
	for name, value := range extra {
		if value == "" {
			delete(vars, name)
			continue
		}
		vars[name] = value
	}
	return func(name string) string { return vars[name] }
}

// invoke runs the command with an empty standard input and returns its exit status and what it wrote.
func invoke(t *testing.T, getenv func(string) string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return invokeWithStdin(t, getenv, "", args...)
}

// invokeWithStdin runs the command with stdin as its standard input.
func invokeWithStdin(t *testing.T, getenv func(string) string, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(t.Context(), args, getenv, strings.NewReader(stdin), &out, &errOut, console.WithStartupRetry(2, time.Millisecond))
	return code, out.String(), errOut.String()
}

func TestTheCommandLine(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"version", []string{"version"}, 0, "atc-tower dev", ""},
		{"-version, as before", []string{"-version"}, 0, "atc-tower dev", ""},
		{"--version", []string{"--version"}, 0, "atc-tower dev", ""},
		{"no command", nil, 2, "", "usage: atc-tower serve | version"},
		{"an unknown command", []string{"fly"}, 2, "", `unknown command "fly"`},
		{"serve takes no arguments", []string{"serve", "--port", "1"}, 2, "", "serve takes no arguments"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := invoke(t, environ(nil), tt.args...)
			if code != tt.code || !strings.Contains(stdout, tt.stdout) || !strings.Contains(stderr, tt.stderr) {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}
}

// A fatal error in the configuration exits 2 and names the variable, never its value.
func TestServeExitsTwoOnAWrongEnvironment(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no database and no data directory", map[string]string{console.EnvDatabaseURL: "", console.EnvDataDir: "", "HOME": ""}, console.EnvDatabaseURL},
		{"a relative SQLite path", map[string]string{console.EnvDatabaseURL: "sqlite://lab-console.db"}, console.EnvDatabaseURL},
		{"no token hash", map[string]string{console.EnvOwnerTokenHash: ""}, console.EnvOwnerTokenHash},
		{"a token hash that is not one", map[string]string{console.EnvOwnerTokenHash: "not-a-hash"}, console.EnvOwnerTokenHash},
		{"no owner login: serve refuses to start", map[string]string{console.EnvOwnerLogin: ""}, console.EnvOwnerLogin},
		{"a base URL that atcd cannot reach", map[string]string{console.EnvBaseURL: "http://alpha.example.ts.net"}, console.EnvBaseURL},
		{"an unknown access provider", map[string]string{console.EnvAccess: "vpn"}, console.EnvAccess},
		{"proxy-header access", map[string]string{console.EnvAccess: "proxy-header"}, "ATC_TOWER_PROXY_IDENTITY_HEADER"},
		{"local access off loopback", map[string]string{console.EnvAccess: "local"}, console.EnvBaseURL},
		{"an address off loopback", map[string]string{console.EnvListen: "0.0.0.0:8741"}, console.EnvListen},
		{"a connection string the driver cannot read", map[string]string{console.EnvDatabaseURL: "postgres://u:" + password + "@h:notaport/d"}, console.EnvDatabaseURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := invoke(t, environ(tt.env), "serve")
			if code != 2 || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			for _, secret := range []string{password, ownerToken, protocol.Digest(ownerToken)} {
				if strings.Contains(stderr, secret) {
					t.Errorf("stderr repeats a secret: %s", stderr)
				}
			}
		})
	}
}

// serve reads a variable by its old name with a warning that names the new one, until v1.0.0 (deployment.md, "Old
// environment names"): here the old LAB_CONSOLE_ACCESS refuses the start as ATC_TOWER_ACCESS would.
func TestServeReadsTheOldNamesWithAWarning(t *testing.T) {
	code, _, stderr := invoke(t, environ(map[string]string{"LAB_CONSOLE_ACCESS": "vpn"}), "serve")
	if code != 2 || !strings.Contains(stderr, "atc-tower: LAB_CONSOLE_ACCESS is deprecated: set ATC_TOWER_ACCESS\n") ||
		!strings.Contains(stderr, console.EnvAccess) {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	code, _, stderr = invoke(t, environ(map[string]string{"LAB_CONSOLE_ACCESS": "vpn", console.EnvAccess: "proxy-header"}), "serve")
	if code != 2 || strings.Contains(stderr, "deprecated") || !strings.Contains(stderr, "ATC_TOWER_PROXY_IDENTITY_HEADER") {
		t.Errorf("the new name does not win: exit %d, stderr %q", code, stderr)
	}
}

// serve moves the console's directories from before the rename to CodeATC on its first start, and links the old
// paths to them (deployment.md, "Old directories").
func TestServeMovesTheOldDirectories(t *testing.T) {
	home := t.TempDir()
	config, data := compat.ConsoleConfigDir(home), compat.ConsoleDataDir(home)
	for _, file := range []string{filepath.Join(config.Old, "env"), filepath.Join(data.Old, "lab-console.db")} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The database is unreachable, so serve stops after the move, which comes once the environment is read.
	_, _, stderr := invoke(t, environ(map[string]string{"HOME": home}), "serve")
	for _, d := range []compat.Dir{config, data} {
		if target, err := os.Readlink(d.Old); err != nil || target != d.New || !strings.Contains(stderr, "moved "+d.Old) {
			t.Errorf("%s is %q (%v), stderr %q", d.Old, target, err, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(data.New, "lab-console.db")); err != nil {
		t.Errorf("the database did not move: %v", err)
	}
}

// A version, a help, and a command line atc-tower refuses move nothing: the old directories move only when a
// command starts its work (deployment.md, "Old directories").
func TestNothingMovesBeforeACommandStartsItsWork(t *testing.T) {
	setupSandbox(t)
	home := t.TempDir()
	config, data := compat.ConsoleConfigDir(home), compat.ConsoleDataDir(home)
	for _, d := range []compat.Dir{config, data} {
		if err := os.MkdirAll(d.Old, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	getenv := environ(map[string]string{"HOME": home})
	for _, args := range [][]string{
		{"version"}, {"--version"}, {"help"}, {"-h"}, {"--help"},
		{"serve", "-h"}, {"serve", "--help"}, {"serve", "--bogus"},
		{"setup", "-h"}, {"setup", "local", "-h"}, {"setup", "local", "--help"}, {"setup", "console", "-h"},
		{"setup", "local", "--bogus"}, {"setup", "local", "--time-zone", "Mars/Base"},
		{"teardown", "-h"}, {"teardown", "--bogus"}, {"teardown", "now"},
		{"db", "-h"}, {"db", "copy", "-h"}, {"db", "copy", "--bogus"}, {"db", "copy", "--from", "sqlite:///x.db"},
		{"db", "copy", "--from", "env:ATC_TEST_UNSET", "--to", "sqlite:///x.db"}, {"db", "copy", "--from", "-", "--to", "-"},
		{"db", "copy", "--from", "postgres://u:" + password + "@127.0.0.1:1/x", "--to", "sqlite:///x.db"},
		{"db", "copy", "--from", "secret", "--to", "sqlite:///x.db"}, {"db", "copy", "--from", "secrets", "--to", "secrets"},
	} {
		code, _, stderr := invoke(t, getenv, args...)
		if strings.Contains(stderr, "moved ") {
			t.Errorf("%q (exit %d) moved a directory: %q", args, code, stderr)
		}
		for _, d := range []compat.Dir{config, data} {
			if info, err := os.Lstat(d.Old); err != nil || !info.IsDir() {
				t.Fatalf("%q: %s is no longer a directory (%v)", args, d.Old, err)
			}
			if _, err := os.Lstat(d.New); !os.IsNotExist(err) {
				t.Fatalf("%q: %s exists (%v)", args, d.New, err)
			}
		}
	}
	// A wrong environment is refused before anything moves, too.
	if code, _, _ := invoke(t, environ(map[string]string{"HOME": home, console.EnvOwnerTokenHash: ""}), "serve"); code != 2 {
		t.Errorf("serve with no owner token hash exited %d", code)
	}
	if _, err := os.Lstat(data.New); !os.IsNotExist(err) {
		t.Errorf("serve with a wrong environment moved %s", data.Old)
	}
}

// The usage names every bootstrap variable of this phase and no tailnet name: the base URL has no default in fleet
// mode, where each request gives it.
func TestTheUsageNamesTheVariables(t *testing.T) {
	_, _, stderr := invoke(t, environ(nil))
	for _, name := range []string{console.EnvMode, console.EnvAccess, console.EnvBaseURL, console.EnvOwnerLogin, console.EnvListen, console.EnvTimeZone, "Host and X-Forwarded-Proto", "http://codeatc.localhost:"} {
		if !strings.Contains(stderr, name) {
			t.Errorf("the usage does not name %q:\n%s", name, stderr)
		}
	}
	if strings.Contains(stderr, ".ts.net") {
		t.Errorf("the usage names a tailnet:\n%s", stderr)
	}
}

// A database that is not there at start, after the short retry, is fatal and exits 1.
func TestServeExitsOneWhenTheDatabaseIsNotReachable(t *testing.T) {
	code, _, stderr := invoke(t, environ(nil), "serve")
	if code != 1 || !strings.Contains(stderr, "not reachable") || strings.Contains(stderr, password) {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestServeExitsOneOnASchemaNewerThanTheBinary(t *testing.T) {
	dbURL := storetest.DatabaseURL(t)
	st, err := store.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	st.Close()
	storetest.Exec(t, dbURL, "INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES (9999, 'later', 'x', 0)")

	code, _, stderr := invoke(t, environ(map[string]string{console.EnvDatabaseURL: dbURL, console.EnvListen: "127.0.0.1:0"}), "serve")
	if code != 1 || !strings.Contains(stderr, "newer than this binary") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

// The whole of the happy path: the environment alone starts a console that applies its migrations, listens, and
// stops with status 0 when it is asked to.
func TestServeRunsAndStopsCleanly(t *testing.T) { runAndStop(t, storetest.DatabaseURL(t)) }

// awaitServing polls addr's /healthz until it answers 200, and returns an error as soon as the run ends first (its exit
// code comes back) or ctx ends. How long the start takes is not its business: applying the migrations alone is seconds
// under -race on a loaded machine, so no fixed bound can tell a slow start from a stuck one.
func awaitServing(ctx context.Context, addr string, done <-chan int) (int, error) {
	for {
		select {
		case code := <-done:
			return code, errors.New("the console exited before it answered")
		case <-ctx.Done():
			return 0, fmt.Errorf("the console never answered: %w", context.Cause(ctx))
		default:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
		if err != nil {
			return 0, err
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return 0, nil
			}
		}
		select {
		case code := <-done:
			return code, errors.New("the console exited before it answered")
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// runAndStop starts a console on dbURL from the environment alone, waits until it answers, and stops it.
func runAndStop(t *testing.T, dbURL string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	ctx, cancel := context.WithCancel(t.Context())
	var stderr bytes.Buffer
	done := make(chan int, 1)
	dataDir := t.TempDir()
	go func() {
		done <- run(ctx, []string{"serve"}, environ(map[string]string{console.EnvDatabaseURL: dbURL, console.EnvListen: addr, console.EnvDataDir: dataDir}), strings.NewReader(""), &bytes.Buffer{}, &stderr)
	}()
	if code, err := awaitServing(t.Context(), addr, done); err != nil {
		t.Fatalf("%v (exit %d); stderr: %s", err, code, stderr.String())
	}
	cancel()
	// The stop is awaited on the exit itself: a hang is the test binary's timeout, never a guess at how long it takes.
	if code := <-done; code != 0 {
		t.Errorf("exit %d after a requested stop; stderr: %s", code, stderr.String())
	}
	if strings.Contains(stderr.String(), password) || strings.Contains(stderr.String(), ownerToken) {
		t.Errorf("the log holds a secret: %s", stderr.String())
	}
}

// db copy moves a console's database, its URL read from a variable, to a SQLite file that a console then starts on,
// with the same rows; a second copy to it, its URL read from standard input, is refused and copies nothing
// (deployment.md, "The other commands").
func TestDBCopyToSQLiteStartsAConsole(t *testing.T) {
	srcURL := storetest.DatabaseURL(t)
	src, err := store.Open(t.Context(), srcURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := src.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateProject(t.Context(), store.NewProject{Slug: "moved", Name: "Moved",
		Repositories: []store.NewRepository{{Slug: "moved", RepoURL: "git@github.com:example/moved.git"}}}, "owner@example.com"); err != nil {
		t.Fatal(err)
	}
	src.Close() // the console is stopped: db copy takes the SQLite file's lock
	dstURL := store.SQLiteURL(filepath.Join(t.TempDir(), "copy", "atc-tower.db"))
	getenv := environ(map[string]string{"ATC_TEST_COPY_FROM": srcURL})
	code, stdout, stderr := invoke(t, getenv, "db", "copy", "--from", "env:ATC_TEST_COPY_FROM", "--to", dstURL)
	if code != 0 || !strings.Contains(stdout, "projects") || !strings.Contains(stdout, "to sqlite") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if strings.Contains(stdout+stderr, password) || strings.Contains(stderr, "warning") {
		t.Errorf("db copy printed a secret or a warning: %q", stderr)
	}
	if code, _, stderr := invokeWithStdin(t, getenv, srcURL+"\n", "db", "copy", "--from", "-", "--to", dstURL); code != 1 ||
		!strings.Contains(stderr, "not empty") {
		t.Errorf("a second copy: exit %d, stderr %q", code, stderr)
	}
	if code, _, _ := invoke(t, getenv, "db", "copy", "--from", "env:ATC_TEST_COPY_FROM"); code != 2 {
		t.Errorf("db copy without --to exits %d, want 2", code)
	}
	runAndStop(t, dstURL)
	dst, err := store.Open(t.Context(), dstURL)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if p, err := dst.GetProjectBySlug(t.Context(), "moved"); err != nil || p.Name != "Moved" {
		t.Fatalf("the copy's project = %+v, %v", p, err)
	}
}

// A console that is slow to answer is waited for, however many polls that takes: it is the run's exit, not a clock,
// that ends the wait (X139: applying the migrations took the old 10 s guard's time under -race on a loaded machine).
func TestAwaitServingWaitsForASlowStart(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if polls.Add(1) < 50 {
			http.Error(w, "starting", http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	if _, err := awaitServing(t.Context(), strings.TrimPrefix(srv.URL, "http://"), make(chan int)); err != nil {
		t.Fatalf("awaitServing: %v", err)
	}
	if got := polls.Load(); got != 50 {
		t.Errorf("answered after %d polls, want 50", got)
	}
}

// A run that ends before it answers fails the wait at once, with its exit code.
func TestAwaitServingFailsWhenTheRunEnds(t *testing.T) {
	done := make(chan int, 1)
	done <- 3
	code, err := awaitServing(t.Context(), "127.0.0.1:1", done)
	if err == nil || code != 3 {
		t.Errorf("awaitServing = %d, %v; want exit 3 and an error", code, err)
	}
}

// A cancelled context ends the wait with its cause.
func TestAwaitServingStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errors.New("enough"))
	if _, err := awaitServing(ctx, "127.0.0.1:1", make(chan int)); err == nil || !strings.Contains(err.Error(), "enough") {
		t.Errorf("awaitServing = %v, want the context's cause", err)
	}
}
