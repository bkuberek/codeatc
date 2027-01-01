// Command atcd is the CodeATC machine daemon.
//
//	atcd join [--name <machine>] <join-string>   enroll this machine in a console, once
//	atcd setup [--name <machine>] [<join-string>] join when needed, and install and start atcd's service
//	atcd teardown [--purge]                      stop and remove atcd's service; --purge also its state
//	atcd run                                     run the daemon: the link to the console, the local socket, the telemetry receiver
//	atcd version                                 print the version
//
// `atcd run` is what the service units start, with no flags. The state lives in ~/.local/state/atcd, or in the
// directory of ATCD_STATE_DIR, and the telemetry receiver listens on 127.0.0.1:7319, or on ATCD_OTLP_ADDR.
// Session discovery runs inside it, over ~/.claude, ~/.codex and the tmux sockets of ${TMUX_TMPDIR:-/tmp}.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bkuberek/codeatc/internal/localapi"

	"github.com/bkuberek/codeatc/internal/compat"
	"github.com/bkuberek/codeatc/internal/processguard"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/browse"
	"github.com/bkuberek/codeatc/internal/daemon/clone"
	"github.com/bkuberek/codeatc/internal/daemon/discover"
	"github.com/bkuberek/codeatc/internal/daemon/login"
	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	metrics "github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/pricing"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/setup"
	"github.com/bkuberek/codeatc/internal/version"
)

// Environment of atcd. ATCD_STATE_DIR is read by every part that finds the state directory.
const (
	envJoin     = "ATCD_JOIN"
	envOTLPAddr = "ATCD_OTLP_ADDR"
	envLogLevel = "ATCD_LOG_LEVEL"
)

const usage = `usage:
  atcd join [--name <machine>] <join-string>   enroll this machine (the join string may be in $ATCD_JOIN instead)
  atcd setup [--name <machine>] [<join-string>]
                                               join when this machine has not (the join string may be in
                                               $ATCD_JOIN instead), write ~/.config/atcd/service.env, and
                                               install and start atcd's user service
  atcd teardown [--purge]                      stop and remove atcd's service; --purge also removes
                                               service.env and atcd's state (never ~/.config/atcd/env)
  atcd run                                     run the daemon
  atcd backfill [--since YYYYMMDD] [--until YYYYMMDD] [--provider claude|codex] [--dry-run]
                                               post ccusage daily history to the console (metrics.md)
  atcd fixtures capture ...                    capture redacted discovery fixtures (see session-discovery.md)
  atcd fixtures versions                       list the latest Claude Code and Codex releases next to the
                                               tested versions (reads the network; installs nothing)
  atcd version                                 print the version
`

func main() {
	if err := processguard.Harden(); err != nil {
		fmt.Fprintf(os.Stderr, "atcd: %v\n", err)
		os.Exit(daemon.ExitFailure)
	}
	// The service manager stops atcd with SIGTERM, and a terminal with SIGINT. Either ends it cleanly, and
	// neither touches the tmux sessions it started.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, nil)
	stop()
	os.Exit(code)
}

// run is atcd's command line, and returns the exit status. The context ends `atcd run` and `atcd join`; adjust,
// when not nil, changes the daemon's configuration, which tests use to keep a daemon from running real tools.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, adjust func(*daemon.Config)) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return daemon.ExitJoinRefused
	}
	switch args[0] {
	case "run":
		return runDaemon(ctx, args[1:], stdout, stderr, adjust)
	case "join":
		return joinMachine(ctx, args[1:], stdout, stderr)
	case "setup":
		return setupMachine(ctx, args[1:], stdout, stderr)
	case "teardown":
		return teardownMachine(ctx, args[1:], stdout, stderr)
	case "backfill":
		return runBackfill(ctx, args[1:], stdout, stderr)
	case "fixtures":
		return runFixtures(args[1:], stdout, stderr)
	case "version", "-version", "--version":
		_, _ = fmt.Fprintln(stdout, version.String("atcd"))
		return daemon.ExitOK
	case "help", "-h", "-help", "--help":
		_, _ = io.WriteString(stdout, usage)
		return daemon.ExitOK
	}
	_, _ = fmt.Fprintf(stderr, "atcd: unknown command %q\n%s", args[0], usage)
	return daemon.ExitJoinRefused
}

// migrate moves the old directories once a command has read its command line and starts its work: never for a
// version, a help, or a command line that is refused (deployment.md, "Old directories"). A failure is said on stderr
// and returns atcd's exit status; 0 means go on.
func migrate(stderr io.Writer) int {
	if err := moveOldDirs(stderr); err != nil {
		return fail(stderr, &daemon.ExitError{Code: daemon.ExitFailure, Err: err})
	}
	return daemon.ExitOK
}

// moveOldDirs moves atcd's directories from before the rename to CodeATC to their new paths, leaving a link at
// each old one (deployment.md, "Old directories"): its configuration directory, and its state directory unless
// ATCD_STATE_DIR names another.
func moveOldDirs(stderr io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil // the command fails on its own when it needs the home directory
	}
	dirs := []compat.Dir{compat.DaemonConfigDir(home)}
	if compat.Getenv(localapi.EnvStateDir) == "" {
		dirs = append(dirs, compat.DaemonStateDir(home))
	}
	return compat.MoveAll(func(msg string) { _, _ = fmt.Fprintf(stderr, "atcd: %s\n", msg) }, dirs...)
}

// fail prints an error as atcd's last word and returns its status.
func fail(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "atcd: %v\n", err)
	return daemon.ExitCode(err)
}

// runDaemon is `atcd run`.
func runDaemon(ctx context.Context, args []string, stdout, stderr io.Writer, adjust func(*daemon.Config)) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "-help" || args[0] == "--help") {
		_, _ = io.WriteString(stdout, "usage: atcd run\n\nrun takes no flags: it reads ATCD_STATE_DIR, ATCD_OTLP_ADDR, ATCD_LOG_LEVEL and the metrics variables from the environment.\n")
		return daemon.ExitOK
	}
	if len(args) > 0 {
		_, _ = fmt.Fprintf(stderr, "atcd: run takes no arguments\n%s", usage)
		return daemon.ExitJoinRefused
	}
	if status := migrate(stderr); status != daemon.ExitOK {
		return status
	}
	level, err := logLevel(compat.Getenv(envLogLevel))
	if err != nil {
		return fail(stderr, err)
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	cfg := daemon.Config{Logger: logger, OTLPAddr: compat.Getenv(envOTLPAddr)}
	if paths, err := daemon.DefaultPaths(); err == nil {
		if cfg.Metrics, err = newMetrics(paths, compat.Getenv); err != nil {
			return fail(stderr, &daemon.ExitError{Code: daemon.ExitFailure, Err: err})
		}
	}
	if cfg.Delivery, err = newDelivery(logger); err != nil {
		return fail(stderr, &daemon.ExitError{Code: daemon.ExitFailure, Err: err})
	}
	if adjust != nil {
		adjust(&cfg)
	}
	// Session discovery is built before the terminal handler, which tells it of each managed launch. A source
	// that a caller supplied is not ours to tell, so its handler has no Discovery.
	var launches terminal.Discovery
	if cfg.Source == nil {
		source, err := discoverySource(&cfg)
		if err != nil {
			return fail(stderr, err)
		}
		cfg.Source = source
		launches = launchNotes{source}
	}
	if cfg.Handler == nil {
		home, _ := os.UserHomeDir()
		cfg.Handler = daemon.Handlers{terminalHandler(logger, launches), work.New(work.Config{Logger: logger, Home: home}), browse.New(browse.Config{Logger: logger, Home: home}),
			login.New(login.Config{Logger: logger, Home: home}), clone.New(clone.Config{Logger: logger, Home: home})}
	}
	if detector, ok := cfg.Metrics.(daemon.DesiredHandler); ok {
		cfg.Handler = daemon.Handlers{cfg.Handler, detector}
	}
	if err := daemon.Run(ctx, cfg); err != nil {
		return fail(stderr, err)
	}
	return daemon.ExitOK
}

// discoverySource is the session source of `atcd run`: session discovery over this machine's real sources, the
// registries and transcripts under $HOME/.claude, the locks and rollouts under $HOME/.codex, and the tmux
// sockets of ${TMUX_TMPDIR:-/tmp}/tmux-<uid>. Its state, lanes.json and offsets.json, lives in the daemon's state
// directory, which it resolves into cfg so that both name one place.
func discoverySource(cfg *daemon.Config) (*discover.Source, error) {
	if cfg.Paths.Dir == "" {
		paths, err := daemon.DefaultPaths()
		if err != nil {
			return nil, &daemon.ExitError{Code: daemon.ExitFailure, Err: err}
		}
		cfg.Paths = paths
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, &daemon.ExitError{Code: daemon.ExitFailure, Err: fmt.Errorf("session discovery needs the home directory: %w", err)}
	}
	source, err := discover.New(discoveryConfig(cfg, home))
	if err != nil {
		return nil, &daemon.ExitError{Code: daemon.ExitFailure, Err: fmt.Errorf("session discovery: %w", err)}
	}
	return source, nil
}

// discoveryConfig is the configuration of session discovery in atcd. It shares with the usage collector what
// both need to agree on (metrics.md): the project resolver, so that a session's row and its rollups name the
// same project; the price table; and the cost that Claude's status line reported for a session. The collector
// is the daemon's Metrics; without it a row names no project and the cost is the table's estimate alone.
func discoveryConfig(cfg *daemon.Config, home string) discovery.Config {
	dc := discovery.Config{
		Home: home, StateDir: cfg.Paths.Dir, TmuxTmpDir: os.Getenv("TMUX_TMPDIR"), Logger: cfg.Logger,
		Prices: pricing.Default(),
	}
	if collector, ok := cfg.Metrics.(*metrics.Collector); ok && collector != nil {
		dc.Project = collector.Projects().ID
		dc.SessionCost = collector.SessionCost
		dc.SessionContext = collector.SessionContext
	}
	return dc
}

// logLevel reads ATCD_LOG_LEVEL: debug, info, warn or error. Unset is info.
func logLevel(text string) (slog.Level, error) {
	if text == "" {
		return slog.LevelInfo, nil
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToUpper(text))); err != nil {
		return 0, &daemon.ExitError{Code: daemon.ExitFailure, Err: fmt.Errorf("%s is debug, info, warn or error, not %q", envLogLevel, text)}
	}
	return level, nil
}

// joinMachine is `atcd join`.
func joinMachine(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atcd join", flag.ContinueOnError)
	name := flags.String("name", "", "the machine name, when it is not the short host name")
	if code, done := setup.ParseFlags(flags, "atcd join [--name <machine>] <join-string>", args, stdout, stderr); done {
		return code
	}
	joinString, err := joinStringOf(flags.Args(), compat.Getenv(envJoin))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atcd: %v\n%s", err, usage)
		return daemon.ExitJoinRefused
	}
	if _, err := protocol.ParseJoinString(joinString); err != nil {
		return fail(stderr, &daemon.ExitError{Code: daemon.ExitJoinRefused, Err: err})
	}
	if status := migrate(stderr); status != daemon.ExitOK {
		return status
	}
	paths, err := daemon.DefaultPaths()
	if err != nil {
		return fail(stderr, &daemon.ExitError{Code: daemon.ExitFailure, Err: err})
	}
	result, err := daemon.Join(ctx, daemon.JoinOptions{JoinString: joinString, Name: *name, Paths: paths})
	if err != nil {
		return fail(stderr, err)
	}
	_, _ = fmt.Fprintf(stdout, "joined %s as %s (machine %s)\nstart the daemon with `atcd run`, or let its service do it\n",
		result.ConsoleURL, result.Name, result.MachineID)
	return daemon.ExitOK
}

// joinStringOf returns the join string from the one argument or from ATCD_JOIN, and refuses both and neither.
// Its errors never repeat the string.
func joinStringOf(args []string, fromEnv string) (string, error) {
	switch {
	case len(args) > 1:
		return "", errors.New("join takes one join string")
	case len(args) == 1 && fromEnv != "":
		return "", fmt.Errorf("give the join string as an argument or in %s, not both", envJoin)
	case len(args) == 1:
		return args[0], nil
	case fromEnv != "":
		return fromEnv, nil
	}
	return "", fmt.Errorf("give the join string as an argument or in %s", envJoin)
}
