package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/deploy"
	"github.com/bkuberek/codeatc/internal/toolpath"
)

// AgentTools are the tools that setup looks for, in the order their directories go in a unit's PATH: tmux, then the
// agent CLIs.
var AgentTools = []string{"tmux", "claude", "codex"}

// FindTools looks for each tool as atcd does (deployment.md, "Tools"): on setup's PATH, then in the usual tool
// directories. It returns the paths of the ones found.
func (h *Host) FindTools(names ...string) map[string]string {
	dirs := toolpath.Dirs(h.getenv("PATH"), h.Home)
	found := map[string]string{}
	for _, name := range names {
		if path, ok := toolpath.Look(dirs, name); ok {
			found[name] = path
		}
	}
	return found
}

// ServicePath is the PATH of a unit (deployment.md, Units): the directories of the files found, in order, then the
// directories of Tools, then /usr/sbin and /sbin, without repeats.
func ServicePath(home string, found ...string) string {
	var dirs []string
	seen := map[string]bool{}
	add := func(dir string) {
		if dir != "" && !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	for _, path := range found {
		if path != "" {
			add(filepath.Dir(path))
		}
	}
	for _, dir := range toolpath.Fallbacks(home) {
		add(dir)
	}
	add("/usr/sbin")
	add("/sbin")
	return strings.Join(dirs, string(os.PathListSeparator))
}

// Executable is the path this binary was started as, made absolute without resolving symbolic links: a mise shim or
// a Homebrew link stays what the unit runs, so an upgrade needs no new setup. A name without a slash is looked up on
// PATH, as the shell did.
func Executable(arg0 string) (string, error) {
	path := arg0
	if !strings.Contains(arg0, string(os.PathSeparator)) {
		found, err := exec.LookPath(arg0)
		if err != nil {
			return "", Failf("find %s on PATH: %v", arg0, err)
		}
		path = found
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", Failf("find %s: %v", arg0, err)
	}
	if !toolpath.Executable(abs) {
		return "", Failf("%s is not an executable file", abs)
	}
	return abs, nil
}

// Beside finds the binary name in the directory of self, else on PATH, and returns its absolute path, symbolic links
// left as they are.
func Beside(self, name string) (string, error) {
	if path := filepath.Join(filepath.Dir(self), name); toolpath.Executable(path) {
		return path, nil
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", Failf("%s was found neither beside %s nor on PATH: install it next to it", name, self)
	}
	return filepath.Abs(path)
}

// Unit is what a service's unit names.
type Unit struct {
	Service deploy.Service
	// Binary is the absolute path of the service's binary.
	Binary string
	// EnvFile is its env file.
	EnvFile string
	// Path is its PATH.
	Path string
}

// CheckUnit refuses to go on when the service's unit exists and is not setup's.
func (h *Host) CheckUnit(s deploy.Service) error {
	return CheckOwned(h.UnitPath(s), s.Marker(), s.Writer)
}

// Install renders the unit, writes it when it differs from the installed one, and enables and starts the service,
// restarting it when it runs and configuration changes remain unapplied (deployment.md, "atc-tower setup local",
// step 5).
func (h *Host) Install(ctx context.Context, u Unit, envChanged bool) (Outcome, error) {
	path := h.UnitPath(u.Service)
	if err := h.CheckUnit(u.Service); err != nil {
		return "", err
	}
	content, err := deploy.Render(h.GOOS, u.Service, deploy.Params{
		Binary: u.Binary, EnvFile: u.EnvFile, Path: u.Path, Home: h.Home, LogFile: h.LogFile(u.Service),
	})
	if err != nil {
		return "", Failf("render the unit of %s: %v", u.Service.Name, err)
	}
	if log := h.LogFile(u.Service); log != "" {
		if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
			return "", Failf("make %s: %v", filepath.Dir(log), err)
		}
	}
	unitMarker, envMarker := unitPendingMarker(u.EnvFile), envPending(u.EnvFile)
	// An earlier build kept the marker beside the unit, where the service manager scans; drop it, and keep its work.
	oldMarker := path + ".pending-apply"
	if old, err := pending(oldMarker); err != nil {
		return "", err
	} else if old {
		if _, err := WriteFile(unitMarker, []byte("pending\n"), 0o600, 0o700); err != nil {
			return "", err
		}
	}
	if err := clearPending(oldMarker); err != nil {
		return "", err
	}
	if err := markPendingChange(path, content, unitMarker); err != nil {
		return "", err
	}
	if envChanged {
		if _, err := WriteFile(envMarker, []byte("pending\n"), 0o600, 0o700); err != nil {
			return "", err
		}
	}
	unitPending, err := pending(unitMarker)
	if err != nil {
		return "", err
	}
	envPending, err := pending(envMarker)
	if err != nil {
		return "", err
	}
	written, err := WriteFile(path, content, 0o644, 0o755)
	if err != nil {
		return "", err
	}
	outcome, err := h.Manager().Apply(ctx, u.Service, written || unitPending, written || unitPending || envChanged || envPending)
	if err != nil {
		return "", err
	}
	if err := clearPending(unitMarker, envMarker); err != nil {
		return "", err
	}
	return outcome, nil
}

// Uninstall stops the service and removes its unit, and reports whether there was one. A unit that is not setup's
// stays, with a NotOurs error.
func (h *Host) Uninstall(ctx context.Context, s deploy.Service) (bool, error) {
	path := h.UnitPath(s)
	exists, owned, err := Owned(path, s.Marker())
	switch {
	case err != nil:
		return false, err
	case !exists:
		return false, h.clearServicePending(s)
	case !owned:
		if err := h.clearServicePending(s); err != nil {
			return false, err
		}
		return false, NotOurs(path, s.Writer)
	}
	manager := h.Manager()
	if err := manager.Remove(ctx, s); err != nil {
		return false, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, Failf("remove %s: %v", path, err)
	}
	if err := manager.Removed(ctx); err != nil {
		return true, err
	}
	return true, h.clearServicePending(s)
}

// LinkLab makes lab, the CLI's name before the rename to CodeATC, a symbolic link to atc in the directory of self,
// when atc is there and lab is not, so that a hook or an MCP configuration that runs lab keeps working until v1.0.0
// (deployment.md, "Renamed from Lab Console"). It says what it did; a directory it cannot write is no error.
func LinkLab(self string) string {
	dir := filepath.Dir(self)
	atc, lab := filepath.Join(dir, "atc"), filepath.Join(dir, "lab")
	if _, err := os.Stat(atc); err != nil {
		return ""
	}
	if _, err := os.Lstat(lab); !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err := os.Symlink("atc", lab); err != nil {
		return ""
	}
	return "linked " + lab + " to atc, for what still runs lab"
}

// ReplaceOld stops and removes the unit that the setup of the service's old name wrote, before the rename to
// CodeATC (deployment.md, "Old service units"), and says what it did. A unit of the old name without the old
// setup's header, such as a hand-installed one, stays: what it says is then a warning.
func (h *Host) ReplaceOld(ctx context.Context, s deploy.Service) (said string, warning bool, err error) {
	old, ok := s.Old()
	if !ok {
		return "", false, nil
	}
	path := h.UnitPath(old)
	removed, err := h.Uninstall(ctx, old)
	var e *Error
	switch {
	case errors.As(err, &e) && e.notOurs:
		return fmt.Sprintf("%s was not written by %s, so it is left as it is: it may still run %s beside %s; remove it "+
			"when the move to CodeATC is done", path, old.Writer, old.Name, s.Name), true, nil
	case err != nil:
		return "", false, err
	case removed:
		return fmt.Sprintf("stopped %s and removed %s, which %s wrote", old.Name, path, old.Writer), false, nil
	}
	return "", false, nil
}

// Linger reports whether systemd keeps the user's services running after logout, from the file loginctl
// enable-linger makes. It is true on any system but Linux, where the question does not arise.
func (h *Host) Linger() bool {
	if h.GOOS != "linux" {
		return true
	}
	user := h.getenv("USER")
	if user == "" {
		return false
	}
	_, err := os.Stat(filepath.Join("/var/lib/systemd/linger", user))
	return err == nil
}

// clearServicePending forgets unapplied work after uninstall, including an interrupted install.
func (h *Host) clearServicePending(s deploy.Service) error {
	paths := []string{h.UnitPath(s) + ".pending-apply"}
	switch s.Name {
	case deploy.Atcd.Name:
		paths = append(paths, envPending(h.LabdServiceEnv()), unitPendingMarker(h.LabdServiceEnv()))
	case deploy.Console.Name:
		paths = append(paths, envPending(h.ConsoleEnvFile()), unitPendingMarker(h.ConsoleEnvFile()))
	}
	return clearPending(paths...)
}
