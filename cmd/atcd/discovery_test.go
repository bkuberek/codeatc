package main

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/fakeconsole"
	metrics "github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestDiscoverySharesTheCollectorsProjectsPricesAndSessionCost(t *testing.T) {
	collector := metrics.New(metrics.Options{Machine: "beta", Home: t.TempDir(), StateDir: t.TempDir()})
	cfg := discoveryConfig(&daemon.Config{Metrics: collector}, t.TempDir())
	if cfg.Project == nil || cfg.SessionCost == nil || cfg.Prices == nil {
		t.Fatalf("discovery lacks a hook of the collector: project %t, session cost %t, prices %t",
			cfg.Project != nil, cfg.SessionCost != nil, cfg.Prices != nil)
	}
	// Before the daemon has read desired state the registry is empty: no project, and no cost reported.
	if got := cfg.Project("/home/user/development/lab-console"); got != "" {
		t.Errorf("project before desired state = %q", got)
	}
	if _, ok := cfg.SessionCost(protocol.ProviderClaude, "no-such-session"); ok {
		t.Error("a session the status line never reported has a cost")
	}

	// Without a collector the table still prices the counters, and a row names no project.
	bare := discoveryConfig(&daemon.Config{}, t.TempDir())
	if bare.Project != nil || bare.SessionCost != nil || bare.Prices == nil {
		t.Errorf("without metrics: project %t, session cost %t, prices %t", bare.Project != nil, bare.SessionCost != nil, bare.Prices != nil)
	}
}

func TestRunStartsSessionDiscoveryOverTheHomeByDefault(t *testing.T) {
	stateDir(t)
	// The home and the tmux directory are the test's own: discovery reads $HOME/.claude, $HOME/.codex and
	// $TMUX_TMPDIR/tmux-<uid>, never those of the person who runs the test.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	console := fakeconsole.New(t)
	console.SetHeartbeatMs(1000)
	if status, _, stderr := atcd(t, "join", "--name", "beta", console.NewJoinString("beta")); status != 0 {
		t.Fatalf("join exited %d: %s", status, stderr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var errOut syncWriter
	done := make(chan int, 1)
	withDiscovery := func(c *daemon.Config) {
		noTools(t)(c)
		c.Source = nil // what `atcd run` has when nothing replaces it
	}
	go func() { done <- run(ctx, []string{"run"}, &bytes.Buffer{}, &errOut, withDiscovery) }()

	// The home holds no registry and no lock, and the machine's own processes are not what this test asserts on.
	// What the default proves is that discovery completes a cycle, which is what lets the daemon send the session
	// snapshot at all: the default source of a daemon with no discovery never does.
	fakeconsole.Eventually(t, 15*time.Second, "a heartbeat with the session snapshot", func() bool {
		for _, beat := range console.Heartbeats() {
			if beat.Snapshot != nil {
				return true
			}
		}
		return false
	})
	cancel()
	select {
	case status := <-done:
		if status != 0 {
			t.Fatalf("atcd exited %d: %s", status, errOut.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("atcd did not stop")
	}
}
