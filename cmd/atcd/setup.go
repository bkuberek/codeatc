package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/bkuberek/codeatc/internal/compat"

	"github.com/bkuberek/codeatc/deploy"
	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/setup"
)

// serviceEnvKeys are the variables of atcd's environment that `atcd run` reads, which `atcd setup` copies from its
// own environment into ~/.config/atcd/service.env, so that a value the owner set at setup reaches the service
// (deployment.md, "Setup and teardown", Files). Never ATCD_JOIN.
var serviceEnvKeys = []string{
	localapi.EnvStateDir, envOTLPAddr, envLogLevel, "ATCD_CCUSAGE", "ATCD_OTLP_FORWARD_ENDPOINT",
	"ATCD_OTLP_FORWARD_PASS_HEADERS", "ATCD_OTLP_FORWARD_REQUIRE_HEADER", "ATCD_OTLP_FORWARD_LABELS",
	"ATCD_CODEX_RATE_LIMIT_PROBE", "ATCD_PASS_SSH_AGENT",
}

// selfPath is the path atcd was started as, which its unit runs. Tests replace it.
var selfPath = func() (string, error) { return setup.Executable(os.Args[0]) }

// newHost is the machine setup and teardown install on. Tests replace it to choose the service manager.
var newHost = setup.NewHost

// setupMachine is `atcd setup [--name NAME] [<join-string>]` (deployment.md, "atcd setup"): it joins the console when
// this machine has not, writes the service env file, and installs and starts atcd's service.
func setupMachine(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atcd setup", flag.ContinueOnError)
	name := flags.String("name", "", "the machine name, when it is not the short host name")
	if code, done := setup.ParseFlags(flags, "atcd setup [--name <machine>] [<join-string>]", args, stdout, stderr); done {
		return code
	}
	if flags.NArg() > 1 {
		_, _ = fmt.Fprintf(stderr, "atcd: setup takes at most one join string\n%s", usage)
		return setup.ExitUsage
	}
	joinString := flags.Arg(0)
	if fromEnv := compat.Getenv(envJoin); fromEnv != "" {
		if joinString != "" {
			_, _ = fmt.Fprintf(stderr, "atcd: setup: give the join string as an argument or in %s, not both\n", envJoin)
			return setup.ExitUsage
		}
		joinString = fromEnv
	}
	if *name != "" && !protocol.ValidMachineName(*name) {
		_, _ = fmt.Fprintf(stderr, "atcd: setup: --name %q is no machine name: a lowercase letter, then up to 31 letters, digits or hyphens\n", *name)
		return setup.ExitUsage
	}
	if protocol.ReservedMachineName(*name) {
		_, _ = fmt.Fprintf(stderr, "atcd: setup: --name %q: %s\n", *name, protocol.ReservedMachineNameMessage)
		return setup.ExitUsage
	}
	if joinString != "" {
		if _, err := protocol.ParseJoinString(joinString); err != nil {
			_, _ = fmt.Fprintf(stderr, "atcd: setup: %v\n", err)
			return setup.ExitUsage
		}
	}
	if status := migrate(stderr); status != daemon.ExitOK {
		return status
	}
	if err := installMachine(ctx, *name, joinString, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "atcd: setup: %v\n", err)
		var exit *daemon.ExitError
		if errors.As(err, &exit) {
			return exit.Code
		}
		return setup.Code(err)
	}
	return setup.ExitOK
}

// installMachine runs the steps of `atcd setup`. Every check that can refuse comes before the join, which spends
// the join token.
func installMachine(ctx context.Context, name, joinString string, stdout io.Writer) error {
	host, err := newHost()
	if err != nil {
		return err
	}
	self, err := selfPath()
	if err != nil {
		return err
	}
	paths, err := daemon.DefaultPaths()
	if err != nil {
		return setup.Failf("%v", err)
	}
	if err := host.CheckUnit(deploy.Atcd); err != nil {
		return err
	}
	// labd's unit from before the rename goes first: a labd that runs would keep atcd from starting.
	if said, _, err := host.ReplaceOld(ctx, deploy.Atcd); err != nil {
		return err
	} else if said != "" {
		_, _ = fmt.Fprintf(stdout, "atcd: %s\n", said)
	}
	env, err := serviceEnv(host, paths)
	if err != nil {
		return err
	}
	joined, err := paths.Joined()
	if err != nil {
		return setup.Failf("%v", err)
	}

	// 1. Join.
	switch {
	case !joined && joinString == "":
		return setup.Usagef("this machine has not joined a console: give the join string from the console as the argument or in %s", envJoin)
	case !joined:
		result, err := daemon.Join(ctx, daemon.JoinOptions{JoinString: joinString, Name: name, Paths: paths})
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "joined %s as %s (machine %s)\n", result.ConsoleURL, result.Name, result.MachineID)
	case joinString != "":
		_, _ = fmt.Fprintln(stdout, "this machine has joined a console already: the join string was not used")
	}

	// 2. The service env file.
	envChanged, err := env.Save()
	if err != nil {
		return err
	}

	// 3. The service.
	tools := host.FindTools(setup.AgentTools...)
	outcome, err := host.Install(ctx, setup.Unit{
		Service: deploy.Atcd, Binary: self, EnvFile: env.Path(),
		Path: setup.ServicePath(host.Home, tools["tmux"], tools["claude"], tools["codex"], self),
	}, envChanged)
	if err != nil {
		return err
	}

	if said := setup.LinkLab(self); said != "" {
		_, _ = fmt.Fprintf(stdout, "atcd: %s\n", said)
	}

	// 4. Report.
	identity, _, err := paths.LoadIdentity()
	if err != nil {
		return setup.Failf("%v", err)
	}
	_, _ = fmt.Fprintf(stdout, "%s: the machine %s reports to %s\n", outcome.Says("atcd"), identity.Name, identity.ConsoleURL)
	return nil
}

// serviceEnv reads the service env file and sets in it the variables of serviceEnvKeys that setup's environment
// holds, and removes the others. ATCD_STATE_DIR is written as the absolute path atcd resolved.
func serviceEnv(host *setup.Host, paths daemon.Paths) (*setup.EnvFile, error) {
	env, err := setup.ReadEnvFile(host.LabdServiceEnv(), deploy.Atcd.Marker(), deploy.Atcd.Writer)
	if err != nil {
		return nil, err
	}
	if _, err := logLevel(compat.Getenv(envLogLevel)); err != nil {
		return nil, setup.Usagef("%v", err)
	}
	if err := validateMetrics(compat.Getenv); err != nil {
		return nil, setup.Usagef("%v", err)
	}
	if addr := compat.Getenv(envOTLPAddr); addr != "" && addr != "off" {
		host, port, err := net.SplitHostPort(addr)
		ip := net.ParseIP(host)
		number, portErr := strconv.Atoi(port)
		if err != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) || portErr != nil || number < 0 || number > 65535 {
			return nil, setup.Usagef("%s is a loopback address and numeric port, or off", envOTLPAddr)
		}
	}
	for _, key := range serviceEnvKeys {
		value := compat.Getenv(key)
		if key == localapi.EnvStateDir && value != "" {
			value = paths.Dir
		}
		if value == "" {
			env.Unset(key)
			continue
		}
		if err := env.Set(key, value); err != nil {
			return nil, err
		}
	}
	return env, nil
}

// teardownMachine is `atcd teardown [--purge]` (deployment.md, Teardown): it stops and removes atcd's service, and
// with --purge also its service env file and its state.
func teardownMachine(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atcd teardown", flag.ContinueOnError)
	purge := flags.Bool("purge", false, "also remove the service env file and atcd's state")
	if code, done := setup.ParseFlags(flags, "atcd teardown [--purge]", args, stdout, stderr); done {
		return code
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "atcd: teardown takes only --purge\n%s", usage)
		return setup.ExitUsage
	}
	if status := migrate(stderr); status != daemon.ExitOK {
		return status
	}
	host, err := newHost()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atcd: teardown: %v\n", err)
		return setup.Code(err)
	}
	report := setup.NewReport(stdout, stderr, "atcd: teardown")
	removeMachine(ctx, host, *purge, report)
	return report.Finish("atcd's service is not installed and nothing was purged: nothing to do")
}

// removeMachine does the work of `atcd teardown`.
func removeMachine(ctx context.Context, host *setup.Host, purge bool, report *setup.Report) {
	// The state directory, found before the service env file goes: ATCD_STATE_DIR when it is set, else the one setup
	// wrote into the service env file, else the default.
	dir, err := localapi.StateDir()
	if !report.Check(err) {
		return
	}
	if compat.Getenv(localapi.EnvStateDir) == "" {
		if exists, owned, _ := setup.Owned(host.LabdServiceEnv(), deploy.Atcd.Marker()); exists && owned {
			if env, err := setup.ReadEnvFile(host.LabdServiceEnv(), deploy.Atcd.Marker(), deploy.Atcd.Writer); err == nil {
				if stateDir, ok := env.Get(localapi.EnvStateDir); ok && filepath.IsAbs(stateDir) {
					dir = stateDir
				}
			}
		}
	}

	removed, err := host.Uninstall(ctx, deploy.Atcd)
	if !report.CheckUninstall(err) {
		return
	}
	if removed {
		report.Did("stopped atcd and removed %s", host.UnitPath(deploy.Atcd))
	}
	if said, warning, err := host.ReplaceOld(ctx, deploy.Atcd); report.Check(err) && said != "" && !warning {
		report.Did("%s", said)
	}
	if !purge {
		return
	}
	report.RemoveOwned(host.LabdServiceEnv(), deploy.Atcd)
	if report.Foreign() {
		report.Did("kept atcd's state in %s: the service of the unit left in place may use it", dir)
	} else {
		purgeState(dir, report)
	}
	if log := host.LogFile(deploy.Atcd); log != "" {
		report.Remove(log)
	}
	if _, err := os.Stat(host.LabdOwnerEnv()); err == nil {
		report.Did("kept %s, the owner's secrets for launched sessions, which setup never touches", host.LabdOwnerEnv())
	}
	report.RemoveDir(filepath.Dir(host.LabdServiceEnv()))
	for _, d := range []compat.Dir{compat.DaemonStateDir(host.Home), compat.DaemonConfigDir(host.Home)} {
		report.Check(d.RemoveLink())
	}
}

// purgeState removes atcd's files from its state directory, one by one, and then the directory when it is empty
// (deployment.md, Teardown).
func purgeState(dir string, report *setup.Report) {
	paths := daemon.PathsIn(dir)
	for _, path := range []string{
		paths.Credential, paths.Identity, paths.Journal, paths.Journal + "-wal", paths.Journal + "-shm", paths.Journal + "-journal",
		filepath.Join(dir, "lanes.json"), filepath.Join(dir, "offsets.json"), filepath.Join(dir, "launches.json"),
		filepath.Join(dir, "terminals.json"), filepath.Join(dir, "backfill.json"), filepath.Join(dir, "claude-session-logins.json"),
		paths.Lock, paths.Socket,
		// labd's lock and the link to the socket, from before the rename to CodeATC.
		filepath.Join(dir, daemon.OldLockFile), filepath.Join(dir, daemon.OldSocketFile),
	} {
		report.Remove(path)
	}
	report.RemoveGlob(paths.Journal + ".replaced-*")
	report.RemoveGlob(filepath.Join(dir, ".claude-session-logins.json-*"))
	report.RemoveTree(filepath.Join(dir, "launch"), 2)
	report.RemoveTree(paths.Attachments(), 2)
	report.RemoveTree(paths.Uploads(), 2)
	report.RemoveTree(filepath.Join(dir, "claude-limits"), 1)
	report.RemoveTree(filepath.Join(dir, "pane-env"), 1)
	report.RemoveDir(dir)
}
