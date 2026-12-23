package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/deploy"
)

// Runner runs a command by name from PATH and returns what it printed, standard output and error together, and its
// exit status. An error is a command that could not run at all; a status is not an error.
type Runner func(ctx context.Context, name string, args ...string) (out []byte, status int, err error)

// ExecRunner starts a process. Setup runs systemctl and launchctl by name from PATH, which is how the tests replace
// them with fakes.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.Bytes(), exit.ExitCode(), nil
	}
	if err != nil {
		return out.Bytes(), -1, err
	}
	return out.Bytes(), 0, nil
}

// Outcome is what bringing a service up did.
type Outcome string

// The outcomes of Manager.Apply.
const (
	Started   Outcome = "started"
	Restarted Outcome = "restarted"
	Running   Outcome = "running"
)

// Manager is a service manager (deployment.md, "Service managers").
type Manager interface {
	// Apply enables and starts a service whose unit is installed. written says the unit file was just written, and
	// changed that the unit or the env file changed in this run, so a running service restarts.
	Apply(ctx context.Context, s deploy.Service, written, changed bool) (Outcome, error)
	// Running reports whether the service runs.
	Running(ctx context.Context, s deploy.Service) (bool, error)
	// Stop stops the service and leaves it installed.
	Stop(ctx context.Context, s deploy.Service) error
	// Remove stops the service and unloads it, while its unit file is still there.
	Remove(ctx context.Context, s deploy.Service) error
	// Removed tells the manager that unit files went away.
	Removed(ctx context.Context) error
}

// systemd is the user manager of systemd, through `systemctl --user`.
type systemd struct{ run Runner }

// noUserManager is what systemctl says when it cannot reach a user manager.
var noUserManager = regexp.MustCompile(`Failed to connect to|XDG_RUNTIME_DIR|DBUS_SESSION_BUS_ADDRESS`)

// ctl runs `systemctl --user args...` and returns its output and status. A missing systemctl and an unreachable user
// manager are errors.
func (m *systemd) ctl(ctx context.Context, args ...string) (string, int, error) {
	command := "systemctl --user " + strings.Join(args, " ")
	out, status, err := m.run(ctx, "systemctl", append([]string{"--user"}, args...)...)
	text := strings.TrimSpace(string(out))
	if err != nil {
		return "", 0, Failf("%s: %v: setup needs systemd's user manager", command, err)
	}
	if status != 0 && noUserManager.MatchString(text) {
		return "", 0, Failf("%s: %s: setup needs a systemd user session (log in, or run `loginctl enable-linger` and set XDG_RUNTIME_DIR)", command, text)
	}
	return text, status, nil
}

// must runs a systemctl command that has to succeed.
func (m *systemd) must(ctx context.Context, args ...string) error {
	out, status, err := m.ctl(ctx, args...)
	if err != nil {
		return err
	}
	if status != 0 {
		return Failf("systemctl --user %s failed with status %d: %s", strings.Join(args, " "), status, out)
	}
	return nil
}

func (m *systemd) Apply(ctx context.Context, s deploy.Service, written, changed bool) (Outcome, error) {
	unit := s.UnitName()
	if written {
		if err := m.must(ctx, "daemon-reload"); err != nil {
			return "", err
		}
	}
	if _, status, err := m.ctl(ctx, "is-enabled", unit); err != nil {
		return "", err
	} else if status != 0 {
		if err := m.must(ctx, "enable", unit); err != nil {
			return "", err
		}
	}
	state, status, err := m.ctl(ctx, "is-active", unit)
	switch {
	case err != nil:
		return "", err
	case status != 0:
		// A unit that hit its start limit refuses a start until its failure is reset.
		if state == "failed" {
			if err := m.must(ctx, "reset-failed", unit); err != nil {
				return "", err
			}
		}
		return Started, m.must(ctx, "start", unit)
	case changed:
		return Restarted, m.must(ctx, "restart", unit)
	}
	return Running, nil
}

func (m *systemd) Running(ctx context.Context, s deploy.Service) (bool, error) {
	_, status, err := m.ctl(ctx, "is-active", s.UnitName())
	return err == nil && status == 0, err
}

func (m *systemd) Stop(ctx context.Context, s deploy.Service) error {
	return m.must(ctx, "stop", s.UnitName())
}

func (m *systemd) Remove(ctx context.Context, s deploy.Service) error {
	return m.must(ctx, "disable", "--now", s.UnitName())
}

func (m *systemd) Removed(ctx context.Context) error { return m.must(ctx, "daemon-reload") }

// launchd is launchd, through launchctl in the domain gui/<uid>.
type launchd struct {
	run   Runner
	uid   int
	wait  func(context.Context, time.Duration) error
	plist func(deploy.Service) string
}

// launchdPID finds the PID in what `launchctl print` says of a running service.
var launchdPID = regexp.MustCompile(`(?m)^\s*pid = [0-9]+\s*$`)

// bootstrapAttempts bounds the bootstraps that follow a bootout: launchd may still be unloading the service.
const bootstrapAttempts = 5

func (m *launchd) domain() string { return fmt.Sprintf("gui/%d", m.uid) }

func (m *launchd) target(s deploy.Service) string { return m.domain() + "/" + s.Label() }

func (m *launchd) ctl(ctx context.Context, args ...string) (string, int, error) {
	out, status, err := m.run(ctx, "launchctl", args...)
	if err != nil {
		return "", 0, Failf("launchctl %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), status, nil
}

func (m *launchd) must(ctx context.Context, args ...string) error {
	out, status, err := m.ctl(ctx, args...)
	if err != nil {
		return err
	}
	if status != 0 {
		return Failf("launchctl %s failed with status %d: %s", strings.Join(args, " "), status, out)
	}
	return nil
}

// state says whether the service is loaded and whether it runs.
func (m *launchd) state(ctx context.Context, s deploy.Service) (loaded, running bool, err error) {
	out, status, err := m.ctl(ctx, "print", m.target(s))
	if err != nil {
		return false, false, err
	}
	return status == 0, status == 0 && launchdPID.MatchString(out), nil
}

// bootstrap loads the service, which RunAtLoad starts, trying again while launchd still unloads it.
func (m *launchd) bootstrap(ctx context.Context, s deploy.Service) error {
	var err error
	for attempt := 1; attempt <= bootstrapAttempts; attempt++ {
		if err = m.must(ctx, "bootstrap", m.domain(), m.plist(s)); err == nil {
			return nil
		}
		if attempt < bootstrapAttempts {
			if werr := m.wait(ctx, time.Second); werr != nil {
				return werr
			}
		}
	}
	return err
}

func (m *launchd) Apply(ctx context.Context, s deploy.Service, written, changed bool) (Outcome, error) {
	loaded, running, err := m.state(ctx, s)
	switch {
	case err != nil:
		return "", err
	case written && loaded:
		if err := m.must(ctx, "bootout", m.target(s)); err != nil {
			return "", err
		}
		return Restarted, m.bootstrap(ctx, s)
	case !loaded:
		return Started, m.bootstrap(ctx, s)
	case !running:
		return Started, m.must(ctx, "kickstart", "-k", m.target(s))
	case changed:
		return Restarted, m.must(ctx, "kickstart", "-k", m.target(s))
	}
	return Running, nil
}

func (m *launchd) Running(ctx context.Context, s deploy.Service) (bool, error) {
	_, running, err := m.state(ctx, s)
	return running, err
}

func (m *launchd) Stop(ctx context.Context, s deploy.Service) error { return m.Remove(ctx, s) }

func (m *launchd) Remove(ctx context.Context, s deploy.Service) error {
	loaded, _, err := m.state(ctx, s)
	if err != nil || !loaded {
		return err
	}
	return m.must(ctx, "bootout", m.target(s))
}

func (m *launchd) Removed(context.Context) error { return nil }
