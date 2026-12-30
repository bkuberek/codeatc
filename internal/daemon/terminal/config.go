// Package terminal is the part of atcd that acts on desired state for terminals: it launches Claude Code and
// Codex in tmux on the console's own server, binds each launch to the provider's session ID, relays attach and
// pane views to the console over WebSockets that atcd opens on demand, stops sessions, renames their tmux sessions
// to follow their handles, and removes the worktrees of sessions that ended (terminal.md; worker-protocol.md,
// "Desired state" and "On-demand relay WebSocket"). A managed lane's tmux session is always found by its @lab_lane
// option (lane.go), never by a name computed from the lane.
//
// Handler is a daemon.DesiredHandler and a daemon.Binder: the daemon hands it its host before the link opens,
// and every item of a desired-state snapshot is applied idempotently, keyed as the worker protocol says and
// recorded in the journal. Slow work (a launch, a stop, a relay) runs in goroutines of its own, because the
// daemon applies a snapshot on the loop that reads the next one.
//
// The managed tmux socket is a setting (Config.SocketName), so that tests run on a disposable server and never
// touch the real `codeatc` one.
package terminal

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// Scopes manages dedicated pane scopes. Tests inject an implementation that
// cannot operate on the host's systemd units.
type Scopes interface {
	Pane(int) string
	Alive(string) bool
	// Members lists the PIDs in a scope's cgroup.procs, so a stop can see a tmux server or shared daemon there.
	Members(string) ([]int, error)
	Stop(context.Context, string) error
}

// Launch is what a managed launch tells session discovery before the provider writes anything: the lane, the
// process, and for Claude the session ID that was passed with --session-id. Its fields are those of
// discovery.Launch, so an adapter is a conversion.
type Launch struct {
	LaunchID          string
	LaneID            string
	Generation        int
	Provider          string
	ProviderSessionID string
	PID               int
	ProcessStartedAt  int64
}

// Discovery is the one thing a launch asks of session discovery. discovery.Engine implements it through a small
// adapter (Engine.NoteLaunch takes discovery.Launch), and this package imports none of discovery's internals.
type Discovery interface {
	NoteLaunch(Launch)
}

// Timing holds every wait of the terminal part. The zero value is the production timing of terminal.md, and tests
// shorten the fields they exercise.
type Timing struct {
	// StartWatch are the times, from the launch, at which the pane is read for a process that died at once
	// (terminal.md, "Launch flow", step 8). The default is 2, 5, 15 and 30 seconds.
	StartWatch []time.Duration
	// StopGrace is how long a graceful stop waits after SIGTERM before SIGKILL, and KillWait how long it waits
	// after SIGKILL. The defaults are 10 and 2 seconds.
	StopGrace, KillWait time.Duration
	// CodexPoll is how often a Codex launch looks for its thread, and CodexBind how long it looks. The defaults
	// are 1 and 120 seconds.
	CodexPoll, CodexBind time.Duration
	// CodexHookWait is how long, from its start, a Codex launch with the message notice hook watches its screen for
	// "Hooks need review", and CodexHookQuiet how long the composer must show with no dialog before the launch is
	// reported (the watch goes on in the background until CodexHookWait). Codex 0.172 draws the composer about a
	// second before the dialog. The defaults are 20 and 5 seconds.
	CodexHookWait, CodexHookQuiet time.Duration
	// ClaudeDialogWait is how long, from its start, a Claude Code launch watches its screen for a first-run dialog
	// (terminal.md, "First-run dialogs"), and ClaudeDialogQuiet how long its prompt must show with no dialog before the
	// watch ends early. The defaults are 60 and 5 seconds.
	ClaudeDialogWait, ClaudeDialogQuiet time.Duration
	// DeadPaneKept is how long a dead pane stays readable before atcd closes its session. The default is 10 minutes.
	DeadPaneKept time.Duration
	// ReapEvery is how often atcd looks at the panes of the sessions it launched. The default is 15 seconds.
	ReapEvery time.Duration
	// EnterDelay is how long typed text waits for the keys after it (protocol.PaneEnterDelay, 700 ms).
	EnterDelay time.Duration
	// PaneInterval is how often a pane relay reads the screen (200 ms).
	PaneInterval time.Duration
	// WindowPoll is how often a read-only attach reads the size of the session's window (1 second).
	WindowPoll time.Duration
	// OutputGather is how long attach output is gathered into one frame (10 ms).
	OutputGather time.Duration
	// CloneLimit, FetchLimit and GitLimit bound the git commands of a launch: 10 minutes, 60 seconds and 30 seconds.
	CloneLimit, FetchLimit, GitLimit time.Duration
	// SweepHour is the local hour of the daily worktree cleanup. The default is 4, and a negative value turns it off.
	SweepHour int
	// RecoverWait is how long atcd waits for tmux to recreate its socket after SIGUSR1. The default is 3 seconds.
	RecoverWait time.Duration
	// FilesRetry is the first wait between the tries of fetching a file delivery's files, doubling after each
	// (terminal.md, "Files from the browser"). The default is 3 seconds.
	FilesRetry time.Duration
}

func (t Timing) withDefaults() Timing {
	if len(t.StartWatch) == 0 {
		t.StartWatch = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}
	}
	set := func(d *time.Duration, def time.Duration) {
		if *d == 0 {
			*d = def
		}
	}
	set(&t.StopGrace, 10*time.Second)
	set(&t.KillWait, 2*time.Second)
	set(&t.CodexPoll, time.Second)
	set(&t.CodexBind, 120*time.Second)
	set(&t.CodexHookWait, 20*time.Second)
	set(&t.CodexHookQuiet, 5*time.Second)
	set(&t.ClaudeDialogWait, 60*time.Second)
	set(&t.ClaudeDialogQuiet, 5*time.Second)
	set(&t.DeadPaneKept, 10*time.Minute)
	set(&t.ReapEvery, 15*time.Second)
	set(&t.EnterDelay, protocol.PaneEnterDelay)
	set(&t.PaneInterval, time.Duration(protocol.DefaultPaneIntervalMs)*time.Millisecond)
	set(&t.OutputGather, 10*time.Millisecond)
	set(&t.WindowPoll, time.Second)
	set(&t.CloneLimit, 10*time.Minute)
	set(&t.FetchLimit, 60*time.Second)
	set(&t.GitLimit, 30*time.Second)
	set(&t.RecoverWait, 3*time.Second)
	set(&t.FilesRetry, 3*time.Second)
	if t.SweepHour == 0 {
		t.SweepHour = 4
	}
	return t
}

// Config is everything the handler needs. The zero value is the production configuration of this machine.
type Config struct {
	Scopes Scopes
	// Logger is where the handler logs. The default is slog's default logger.
	Logger *slog.Logger
	// SocketName is the managed tmux server's socket (`tmux -L <name>`). The default is tmux.ConsoleSocket,
	// `codeatc`; tests give a disposable name.
	SocketName string
	// LegacySocketName is the console's server from before the rename to CodeATC, whose sessions atcd manages but
	// never starts (deployment.md, "Old tmux socket"). The default is tmux.LegacyConsoleSocket when SocketName is
	// the default too, and none otherwise, so that a test with a disposable socket never reads the real one.
	LegacySocketName string
	// TmuxTmpDir, when set, is the TMUX_TMPDIR of the managed server, so that its socket is
	// <TmuxTmpDir>/tmux-<uid>/<SocketName> rather than under /tmp. Only the demo sets it (demo.md, "Isolation"):
	// atcd itself runs with TMUX_TMPDIR unset.
	TmuxTmpDir string
	// Discovery is told of each managed launch. It may be nil.
	Discovery Discovery
	// Prober finds tmux and the provider CLIs and asks whether they are signed in. The default looks where
	// terminal.md says a launched session looks.
	Prober *daemon.Prober
	// Home is the home directory. The default is the user's.
	Home string
	// CodexHome is where Codex keeps its thread-writer locks and rollouts. The default is ~/.codex.
	CodexHome string
	// EnvFile is the file of secrets for managed sessions. The default is ~/.config/atcd/env.
	EnvFile string
	// Environ returns the environment the launch base is copied from. The default is os.Environ.
	Environ func() []string
	// Procs reads the process table. The default is the one session discovery reads, so that a launch and the row
	// discovery reports for it agree on the process key.
	Procs proc.Source
	// Run starts a helper process (ps, lsof, launchctl) and returns its standard output. The default starts one.
	Run RunFunc
	// Timing holds the waits.
	Timing Timing
	// Now is the clock. The default is time.Now.
	Now func() time.Time
}

func (c Config) withDefaults() Config {
	if c.Scopes == nil {
		c.Scopes = systemScopes{}
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.SocketName == "" {
		c.SocketName = tmux.ConsoleSocket
		if c.LegacySocketName == "" {
			c.LegacySocketName = tmux.LegacyConsoleSocket
		}
	}
	if c.Home == "" {
		c.Home, _ = os.UserHomeDir()
	}
	if c.Prober == nil {
		c.Prober = daemon.NewProber(c.Home)
	}
	if c.CodexHome == "" {
		c.CodexHome = filepath.Join(c.Home, ".codex")
	}
	if c.EnvFile == "" {
		c.EnvFile = filepath.Join(c.Home, ".config", "atcd", "env")
	}
	if c.Environ == nil {
		c.Environ = os.Environ
	}
	if c.Procs == nil {
		c.Procs = proc.System()
	}
	if c.Run == nil {
		c.Run = execRun
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	c.Timing = c.Timing.withDefaults()
	return c
}
