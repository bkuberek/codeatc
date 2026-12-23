package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// stateDir returns a short state directory and points ATCD_STATE_DIR at it: a Unix socket path is at most 103 bytes.
func stateDir(t *testing.T) daemon.Paths {
	t.Helper()
	dir, err := os.MkdirTemp("", "ld")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	state := filepath.Join(dir, "atcd")
	t.Setenv(localapi.EnvStateDir, state)
	return daemon.PathsIn(state)
}

func atc(args ...string) (status int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	status = run(args, strings.NewReader(""), &out, &errOut, time.Now)
	return status, out.String(), errOut.String()
}

type fakeSampler struct{}

func (fakeSampler) Sample(context.Context) (daemon.Sample, error) {
	return daemon.Sample{
		Cores:   4,
		Load:    protocol.MachineLoad{MemoryTotalBytes: 16 << 30, MemoryAvailableBytes: 8 << 30, MemoryPressure: protocol.PressureNormal},
		Volumes: []protocol.Volume{{Path: "/home/user", Roles: []string{"home", "worktrees"}, FreeBytes: 100 << 30, TotalBytes: 200 << 30}},
	}, nil
}

func TestStatusWithNoDaemonSaysSoAndFails(t *testing.T) {
	paths := stateDir(t)
	status, stdout, stderr := atc("status")
	if status != exitFailure || stdout != "" {
		t.Fatalf("status %d, stdout %q", status, stdout)
	}
	if !strings.Contains(stderr, "atcd is not running") || !strings.Contains(stderr, paths.Socket) {
		t.Fatalf("stderr = %q", stderr)
	}
}

// TestStatusThroughTheSocketOfARunningDaemon runs atcd as a joined machine against a console, and asks it for its
// status with the command the owner types: the whole way over the local socket, with the peer credentials of this
// process on the way.
func TestStatusThroughTheSocketOfARunningDaemon(t *testing.T) {
	paths := stateDir(t)
	console := fakeconsole.New(t)
	console.SetHeartbeatMs(1000)
	if _, err := daemon.Join(context.Background(), daemon.JoinOptions{
		JoinString: console.NewJoinString("beta"), Name: "beta", Paths: paths, Timing: daemon.Timing{Scale: 0.01},
	}); err != nil {
		t.Fatal(err)
	}

	// A machine with tmux, so that it is available and journals nothing of its own.
	tools := t.TempDir()
	if err := os.WriteFile(filepath.Join(tools, "tmux"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	prober := &daemon.Prober{Dirs: []string{tools}, Run: func(context.Context, string, ...string) (daemon.RunResult, error) {
		return daemon.RunResult{Output: []byte("tmux 3.8")}, nil
	}}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{
			Paths: paths, OTLPAddr: "127.0.0.1:0", Version: "0.0.0-test", Timing: daemon.Timing{Scale: 0.01},
			Sampler: fakeSampler{}, Prober: prober, Logger: slog.New(slog.DiscardHandler),
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("atcd ended with %v", err)
		}
	})

	var stdout string
	fakeconsole.Eventually(t, 10*time.Second, "a connected daemon", func() bool {
		var status int
		status, stdout, _ = atc("status")
		return status == exitOK && strings.Contains(stdout, "connected")
	})
	for _, want := range []string{"atcd 0.0.0-test", "machine   beta", "console   " + console.URL(), "epoch 1", "events    last 0, confirmed 0, pending 0",
		"discovery not running", "otlp      listening on 127.0.0.1:", "caller    "} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the status lacks %q:\n%s", want, stdout)
		}
	}

	status, stdout, stderr := atc("status", "--json")
	if status != exitOK {
		t.Fatalf("status --json exited %d: %s", status, stderr)
	}
	var got localapi.Status
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("status --json is not JSON: %v\n%s", err, stdout)
	}
	if got.Machine.Name != "beta" || got.Console.State != localapi.LinkConnected || got.PID != os.Getpid() || got.Caller.PID != os.Getpid() {
		t.Fatalf("status = %+v", got)
	}
	credential, _ := os.ReadFile(paths.Credential)
	if strings.Contains(stdout, strings.TrimSpace(string(credential))) {
		t.Fatal("the status holds the credential")
	}
}

func TestStatusTextOfALinkThatIsDown(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	var status localapi.Status
	status.Version, status.PID, status.StartedAt = "0.1.0", 4242, now.Add(-90*time.Minute).UnixMilli()
	status.Machine.ID, status.Machine.Name = "01JF4MACH1NE00000000000000", "beta"
	status.Console = localapi.ConsoleStatus{
		URL: "https://console.example.ts.net:443", State: localapi.LinkUnreachable, Since: now.Add(-30 * time.Second).UnixMilli(),
		Error: "console unreachable: connection refused", Epoch: 7, Protocol: 1, LastHeartbeatAt: now.Add(-35 * time.Second).UnixMilli(), DesiredRev: 4182,
	}
	status.Events = localapi.EventsStatus{LastSeq: 9312, Confirmed: 9311, Pending: 1}
	status.Sessions, status.Discovery, status.DiscoveryComplete = 3, true, true
	status.Warnings = []string{"otlp_unavailable"}
	status.Caller = localapi.Caller{Kind: localapi.CallerSession, PID: 77, LaneID: "01JFLANE", Reason: ""}

	text := statusText(status, now)
	for _, want := range []string{
		"atcd 0.1.0, pid 4242, up 1h30m0s",
		"machine   beta (01JF4MACH1NE00000000000000)",
		"console   https://console.example.ts.net:443: unreachable since 11:59:30, epoch 7, protocol 1",
		"console unreachable: connection refused",
		"last heartbeat 35s ago",
		"events    last 9312, confirmed 9311, pending 1",
		"desired   revision 4182",
		"sessions  3 (discovery running)",
		"otlp      off",
		"warnings  otlp_unavailable",
		"caller    session (pid 77), lane 01JFLANE",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the status lacks %q:\n%s", want, text)
		}
	}

	status.Console.State = localapi.LinkCredentialRefused
	if text := statusText(status, now); !strings.Contains(text, "credential refused") {
		t.Errorf("a refused credential reads %s", text)
	}
}

func TestUsage(t *testing.T) {
	for name, tt := range map[string]struct {
		args   []string
		status int
		stderr string
	}{
		"no command":    {nil, exitUsage, "usage"},
		"unknown":       {[]string{"teleport"}, exitUsage, "unknown command"},
		"status extras": {[]string{"status", "now"}, exitUsage, "only --json"},
		"bad flag":      {[]string{"status", "--wide"}, exitUsage, "only --json"},
	} {
		t.Run(name, func(t *testing.T) {
			status, _, stderr := atc(tt.args...)
			if status != tt.status || !strings.Contains(stderr, tt.stderr) {
				t.Fatalf("status %d, stderr %q", status, stderr)
			}
		})
	}
	if status, stdout, _ := atc("version"); status != exitOK || !strings.HasPrefix(stdout, "atc ") {
		t.Fatalf("version: %d %q", status, stdout)
	}
	if status, stdout, _ := atc("help"); status != exitOK || !strings.Contains(stdout, "atc status") {
		t.Fatalf("help: %d %q", status, stdout)
	}
}
