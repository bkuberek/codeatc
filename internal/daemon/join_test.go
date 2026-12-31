package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

func joinOptions(t *testing.T, joinString string) daemon.JoinOptions {
	t.Helper()
	return daemon.JoinOptions{
		JoinString: joinString, Name: "beta", Version: "0.0.0-test", Timing: daemon.Timing{Scale: scale},
		Paths: daemon.PathsIn(filepath.Join(shortDir(t), "atcd")),
	}
}

func TestJoinWritesTheCredentialAndIdentityPrivately(t *testing.T) {
	console := fakeconsole.New(t)
	joinString := console.NewJoinString("beta")
	opts := joinOptions(t, joinString)

	result, err := daemon.Join(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "beta" || !protocol.ValidULID(result.MachineID) {
		t.Fatalf("result = %+v", result)
	}
	for path, want := range map[string]os.FileMode{opts.Paths.Dir: 0o700, opts.Paths.Credential: 0o600, opts.Paths.Identity: 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s is mode %04o, want %04o", path, info.Mode().Perm(), want)
		}
	}
	credential, err := os.ReadFile(opts.Paths.Credential)
	if err != nil {
		t.Fatal(err)
	}
	if !protocol.ValidSecret(strings.TrimSpace(string(credential))) || strings.Count(string(credential), "\n") > 1 {
		t.Fatalf("the credential file holds more than the credential: %q", credential)
	}
	var identity daemon.Identity
	raw, _ := os.ReadFile(opts.Paths.Identity)
	if err := json.Unmarshal(raw, &identity); err != nil {
		t.Fatal(err)
	}
	if identity.MachineID != result.MachineID || identity.Name != "beta" || identity.ConsoleURL != result.ConsoleURL {
		t.Fatalf("identity = %+v, result = %+v", identity, result)
	}
	if strings.Contains(string(raw), strings.TrimSpace(string(credential))) {
		t.Fatal("the identity file holds the credential")
	}
	if id, ok := console.Registered("beta"); !ok || id != result.MachineID {
		t.Fatalf("the console registered %q (%v), want %s", id, ok, result.MachineID)
	}
	if _, _, err := opts.Paths.LoadIdentity(); err != nil {
		t.Fatalf("what join wrote does not load: %v", err)
	}
}

func TestSecondJoinChangesNothingAndExitsWithTwo(t *testing.T) {
	console := fakeconsole.New(t)
	opts := joinOptions(t, console.NewJoinString("beta"))
	if _, err := daemon.Join(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	before := map[string][]byte{}
	for _, path := range []string{opts.Paths.Credential, opts.Paths.Identity} {
		before[path], _ = os.ReadFile(path)
	}
	calls := console.Calls(fakeconsole.RouteRegister)

	opts.JoinString = console.NewJoinString("beta")
	_, err := daemon.Join(context.Background(), opts)
	if daemon.ExitCode(err) != daemon.ExitJoinRefused {
		t.Fatalf("a second join gave %v (status %d), want status 2", err, daemon.ExitCode(err))
	}
	if console.Calls(fakeconsole.RouteRegister) != calls {
		t.Fatal("a second join called the console")
	}
	for path, content := range before {
		if now, _ := os.ReadFile(path); string(now) != string(content) {
			t.Errorf("%s changed", path)
		}
	}
}

func TestJoinWithOnlyOneFileIsStillJoined(t *testing.T) {
	console := fakeconsole.New(t)
	opts := joinOptions(t, console.NewJoinString("beta"))
	if err := opts.Paths.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.Paths.Credential, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := daemon.Join(context.Background(), opts); daemon.ExitCode(err) != daemon.ExitJoinRefused {
		t.Fatalf("got %v, want status 2", err)
	}
	if got, _ := os.ReadFile(opts.Paths.Credential); string(got) != "x" {
		t.Fatal("join overwrote a credential")
	}
}

func TestJoinExitStatuses(t *testing.T) {
	tests := []struct {
		name   string
		status int
		setup  func(c *fakeconsole.Console, opts *daemon.JoinOptions)
		want   string
	}{
		{"wrong name for the token", daemon.ExitJoinRefused, func(_ *fakeconsole.Console, o *daemon.JoinOptions) { o.Name = "other" }, "--name"},
		{"expired token", daemon.ExitJoinRefused, func(c *fakeconsole.Console, _ *daemon.JoinOptions) { c.ExpireJoinTokens() }, "expired"},
		{"revoked token", daemon.ExitJoinRefused, func(c *fakeconsole.Console, _ *daemon.JoinOptions) { c.RevokeJoinTokens() }, "revoked"},
		{"unknown token", daemon.ExitJoinRefused, func(c *fakeconsole.Console, o *daemon.JoinOptions) {
			unknown, err := protocol.JoinString{ConsoleURL: c.URL(), Token: protocol.JoinToken(protocol.NewULID(), protocol.NewSecret())}.Encode()
			if err != nil {
				t.Fatal(err)
			}
			o.JoinString = unknown
		}, "does not know"},
		{"protocol refused", daemon.ExitProtocol, func(c *fakeconsole.Console, _ *daemon.JoinOptions) {
			c.FailEvery(fakeconsole.RouteRegister, protocol.UnsupportedProtocol(1, 4, 5))
		}, "accepts 4 to 5"},
		{"console refuses the request", daemon.ExitJoinRefused, func(c *fakeconsole.Console, _ *daemon.JoinOptions) {
			c.FailEvery(fakeconsole.RouteRegister, protocol.Invalid("the name is not allowed"))
		}, "refused the registration"},
		{"console unreachable", daemon.ExitFailure, func(c *fakeconsole.Console, _ *daemon.JoinOptions) { c.SetDown(true) }, "attempts"},
		{"console asks to wait a long time", daemon.ExitFailure, func(c *fakeconsole.Console, _ *daemon.JoinOptions) {
			c.FailEvery(fakeconsole.RouteRegister, protocol.NewError(protocol.CodeTooManyAttempts, "too many").WaitFor(15*time.Minute))
		}, "try again in"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			console := fakeconsole.New(t)
			opts := joinOptions(t, console.NewJoinString("beta"))
			tt.setup(console, &opts)
			start := time.Now()
			_, err := daemon.Join(context.Background(), opts)
			if got := daemon.ExitCode(err); got != tt.status {
				t.Fatalf("status = %d (%v), want %d", got, err, tt.status)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("message %q does not say %q", err, tt.want)
			}
			if strings.Contains(err.Error(), opts.JoinString) {
				t.Fatal("the message repeats the join string")
			}
			if time.Since(start) > 5*time.Second {
				t.Fatalf("join took %v", time.Since(start))
			}
			for _, path := range []string{opts.Paths.Credential, opts.Paths.Identity} {
				if _, statErr := os.Stat(path); statErr == nil {
					t.Fatalf("a failed join left %s", path)
				}
			}
		})
	}
}

func TestJoinRetriesTheSameRegistrationAfterALostAnswer(t *testing.T) {
	console := fakeconsole.New(t)
	opts := joinOptions(t, console.NewJoinString("beta"))
	// The console registers the machine and its answer is lost; the second call goes through.
	console.Fault(fakeconsole.RouteRegister, func(call int) *fakeconsole.Fault {
		if call == 1 {
			return &fakeconsole.Fault{DropReply: true}
		}
		return nil
	})
	result, err := daemon.Join(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if console.Calls(fakeconsole.RouteRegister) != 2 {
		t.Fatalf("the console saw %d registrations, want 2", console.Calls(fakeconsole.RouteRegister))
	}
	identity, credential, err := opts.Paths.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if identity.MachineID != result.MachineID {
		t.Fatal("the retry registered another machine ID")
	}
	// The credential on disk is the one of the second answer: the first is dead, and this one opens a session.
	client, err := link.New(link.ServerLink{URL: console.URL()})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.WithIdentity(identity.MachineID, credential).OpenSession(context.Background(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.0.0-test",
		Manifest: protocol.Manifest{Hostname: "beta", OS: "linux", Arch: "amd64", Providers: []protocol.ProviderInfo{}},
	})
	if err != nil {
		t.Fatalf("the credential join wrote does not open a session: %v", err)
	}
}

func TestJoinRefusesWhatIsNoJoinString(t *testing.T) {
	for name, joinString := range map[string]string{
		"empty":       "",
		"wrong shape": "https://example.com",
		"damaged":     "lab-join-1.!!!",
	} {
		t.Run(name, func(t *testing.T) {
			opts := joinOptions(t, joinString)
			_, err := daemon.Join(context.Background(), opts)
			if daemon.ExitCode(err) != daemon.ExitJoinRefused {
				t.Fatalf("got %v, want status 2", err)
			}
			if joinString != "" && strings.Contains(err.Error(), joinString) {
				t.Fatal("the message repeats the string")
			}
		})
	}
}

// A name that is no machine name, or one a launch names instead of a machine (auto, any), is refused before the join.
func TestJoinRefusesAnInvalidMachineName(t *testing.T) {
	for _, name := range []string{"Not A Name", "auto", "any"} {
		t.Run(name, func(t *testing.T) {
			console := fakeconsole.New(t)
			opts := joinOptions(t, console.NewJoinString("beta"))
			opts.Name = name
			_, err := daemon.Join(context.Background(), opts)
			if daemon.ExitCode(err) != daemon.ExitJoinRefused || !strings.Contains(err.Error(), "--name") {
				t.Fatalf("got %v", err)
			}
			if console.Calls(fakeconsole.RouteRegister) != 0 {
				t.Fatal("an invalid name reached the console")
			}
		})
	}
}

func TestShortHostName(t *testing.T) {
	for host, want := range map[string]string{
		"beta":                  "beta",
		"Beta.local":            "beta",
		"Alices-MacBook-Pro":    "alices-macbook-pro",
		"alpha.example.ts.net":  "alpha",
		"under_score host":      "under-score-host",
		"  gamma  ":             "gamma",
		"-leading":              "leading",
		strings.Repeat("a", 40): strings.Repeat("a", 32),
		"a" + strings.Repeat("-", 3) + strings.Repeat("b", 40): "a---" + strings.Repeat("b", 28),
	} {
		if got := daemon.ShortName(host); got != want {
			t.Errorf("ShortName(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestLoadIdentity(t *testing.T) {
	console := fakeconsole.New(t)
	opts := joinOptions(t, console.NewJoinString("beta"))
	paths := opts.Paths
	if _, _, err := paths.LoadIdentity(); err == nil || !strings.Contains(err.Error(), "atcd join") {
		t.Fatalf("a machine that never joined gave %v, want the instruction to join", err)
	}
	if _, err := daemon.Join(context.Background(), opts); err != nil {
		t.Fatal(err)
	}

	t.Run("credential readable by others", func(t *testing.T) {
		if err := os.Chmod(paths.Credential, 0o644); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(paths.Credential, 0o600) }()
		if _, _, err := paths.LoadIdentity(); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("half a join", func(t *testing.T) {
		if err := os.Rename(paths.Identity, paths.Identity+".away"); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Rename(paths.Identity+".away", paths.Identity) }()
		if _, _, err := paths.LoadIdentity(); err == nil || !strings.Contains(err.Error(), "part of a join") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a credential file that holds no credential", func(t *testing.T) {
		keep, _ := os.ReadFile(paths.Credential)
		defer func() { _ = os.WriteFile(paths.Credential, keep, 0o600) }()
		if err := os.WriteFile(paths.Credential, []byte("not a credential\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := paths.LoadIdentity()
		if err == nil || strings.Contains(err.Error(), "not a credential") {
			t.Fatalf("got %v: it must say the file is wrong and never what it holds", err)
		}
	})
}
