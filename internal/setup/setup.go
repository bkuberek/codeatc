// Package setup is what `atc-tower setup`, `atcd setup` and their teardowns share (docs/specs/deployment.md,
// "Setup and teardown"): the env files, the check that a file is setup's own, the service managers (systemd's user
// manager on Linux, launchd on macOS), the PATH and binary of a unit, and the removal of files one by one.
//
// It imports neither the console nor the daemon, so each binary links only its own half; the commands themselves are
// in cmd/atc-tower and cmd/atcd.
package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/bkuberek/codeatc/internal/compat"

	"github.com/bkuberek/codeatc/deploy"
)

// The exit statuses of setup and teardown (deployment.md, "Exit statuses of setup and teardown").
const (
	// ExitOK is done, or nothing to do.
	ExitOK = 0
	// ExitFailure is a tool, a binary or the service manager that failed, a file that is not setup's, a database
	// that could not be prepared, or a console that did not answer.
	ExitFailure = 1
	// ExitUsage is a wrong command line or value, or a time zone setup needs and has not got.
	ExitUsage = 2
)

// Error is a failure that ends setup with a status of its own. Its text is the message the owner reads, and never
// holds a secret.
type Error struct {
	Code int
	Err  error
	// notOurs marks a file that setup did not write.
	notOurs bool
}

func (e *Error) Error() string { return e.Err.Error() }

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

// Failf is an error that exits with status 1.
func Failf(format string, args ...any) *Error {
	return &Error{Code: ExitFailure, Err: fmt.Errorf(format, args...)}
}

// Usagef is an error that exits with status 2.
func Usagef(format string, args ...any) *Error {
	return &Error{Code: ExitUsage, Err: fmt.Errorf(format, args...)}
}

// Code is the status that err ends setup with: the status of an Error in its chain, else 1. It is 0 for nil.
func Code(err error) int {
	if err == nil {
		return ExitOK
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ExitFailure
}

// Host is the machine setup works on: where its files go and how it runs the service manager. Tests build one with
// a throwaway home and fake managers on PATH.
type Host struct {
	// GOOS picks the service manager: launchd on darwin, systemd's user manager on any other.
	GOOS string
	// Home is the home directory, an absolute path.
	Home string
	// UID is the user's ID, which names launchd's domain gui/<uid>.
	UID int
	// Getenv reads setup's environment.
	Getenv func(string) string
	// Run runs a service manager's command by name from PATH. The default starts a process.
	Run Runner
	// Sleep waits between attempts. The default waits for real.
	Sleep func(context.Context, time.Duration) error
}

// NewHost is this machine, as this process sees it.
func NewHost() (*Host, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, Failf("setup needs the home directory as an absolute path in HOME")
	}
	return &Host{GOOS: runtime.GOOS, Home: filepath.Clean(home), UID: os.Getuid(), Getenv: compat.Getenv, Run: ExecRunner, Sleep: sleep}, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (h *Host) getenv(name string) string {
	if h.Getenv == nil {
		return compat.Getenv(name)
	}
	return h.Getenv(name)
}

func (h *Host) wait(ctx context.Context, d time.Duration) error {
	if h.Sleep == nil {
		return sleep(ctx, d)
	}
	return h.Sleep(ctx, d)
}

// configDir is ~/.config, where the env files live whatever XDG_CONFIG_HOME says.
func (h *Host) configDir() string { return filepath.Join(h.Home, ".config") }

// ConsoleEnvFile is the console's env file, ~/.config/atc-tower/env.
func (h *Host) ConsoleEnvFile() string { return filepath.Join(h.configDir(), "atc-tower", "env") }

// LabdServiceEnv is atcd's service env file, ~/.config/atcd/service.env.
func (h *Host) LabdServiceEnv() string { return filepath.Join(h.configDir(), "atcd", "service.env") }

// LabdOwnerEnv is ~/.config/atcd/env, the owner's secrets for launched sessions, which setup never writes, reads or
// removes.
func (h *Host) LabdOwnerEnv() string { return filepath.Join(h.configDir(), "atcd", "env") }

// UnitDir is where the units go: ${XDG_CONFIG_HOME:-~/.config}/systemd/user on Linux, ~/Library/LaunchAgents on
// macOS.
func (h *Host) UnitDir() string {
	if h.GOOS == "darwin" {
		return filepath.Join(h.Home, "Library", "LaunchAgents")
	}
	if dir := h.getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "systemd", "user")
	}
	return filepath.Join(h.configDir(), "systemd", "user")
}

// UnitPath is the path of a service's unit.
func (h *Host) UnitPath(s deploy.Service) string {
	return filepath.Join(h.UnitDir(), s.FileName(h.GOOS))
}

// LogFile is where a LaunchAgent logs, ~/Library/Logs/<name>.log; systemd's journal needs no file, so it is "" on
// Linux.
func (h *Host) LogFile(s deploy.Service) string {
	if h.GOOS != "darwin" {
		return ""
	}
	return filepath.Join(h.Home, "Library", "Logs", s.LogName())
}

// LogHint says where a service's log is, for a message.
func (h *Host) LogHint(s deploy.Service) string {
	if h.GOOS == "darwin" {
		return h.LogFile(s)
	}
	return "journalctl --user -u " + s.Name
}

// Manager is the service manager of the host.
func (h *Host) Manager() Manager {
	run := h.Run
	if run == nil {
		run = ExecRunner
	}
	if h.GOOS == "darwin" {
		return &launchd{run: run, uid: h.UID, wait: h.wait, plist: h.UnitPath}
	}
	return &systemd{run: run}
}
