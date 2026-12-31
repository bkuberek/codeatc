package setup

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bkuberek/codeatc/internal/compat"
)

// EnvFile is an env file of setup's: KEY='value' lines, which both systemd's EnvironmentFile= and a POSIX shell read
// (deployment.md, "Setup and teardown", Files). Setup owns the keys it sets and keeps every other line, a comment or
// a variable the owner added, as it is.
type EnvFile struct {
	path   string
	exists bool
	lines  []string
}

// assignment is a line that sets a variable, with optional spaces around it.
var assignment = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)=(.*?)\s*$`)

// ReadEnvFile reads the env file at path, or starts an empty one with its header when there is none. A file whose
// first line does not name marker is not setup's, and is refused.
func ReadEnvFile(path, marker, writer string) (*EnvFile, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &EnvFile{path: path, lines: []string{"# " + marker + ": setup owns the variables it writes here and keeps every other line."}}, nil
	}
	if err != nil {
		return nil, Failf("read %s: %v", path, err)
	}
	if err := CheckOwned(path, marker, writer); err != nil {
		return nil, err
	}
	text := strings.TrimSuffix(string(raw), "\n")
	f := &EnvFile{path: path, exists: true, lines: strings.Split(text, "\n")}
	f.renameOld(marker)
	return f, nil
}

// renameOld takes over a file from before the rename to CodeATC (deployment.md, "Old environment names"): the old
// setup's header becomes marker's, and a variable of an old prefix of the binaries (LAB_CONSOLE_, LABD_) takes its
// new name, or goes when the file sets the new name as well. Every other line stays.
func (f *EnvFile) renameOld(marker string) {
	if old := compat.OldMarker(marker); old != "" && len(f.lines) > 0 {
		f.lines[0] = strings.Replace(f.lines[0], old, marker, 1)
	}
	values := f.Values()
	kept := f.lines[:0]
	for _, line := range f.lines {
		key, value, ok := parseLine(line)
		name := compat.NewName(key)
		if !ok || name == "" || !strings.HasPrefix(key, "LAB_CONSOLE_") && !strings.HasPrefix(key, "LABD_") {
			kept = append(kept, line)
			continue
		}
		if _, set := values[name]; !set {
			kept = append(kept, strings.Replace(line, key, name, 1))
			values[name] = value
		}
	}
	f.lines = kept
}

// Path is where the file is.
func (f *EnvFile) Path() string { return f.path }

// Exists says whether the file was there when it was read.
func (f *EnvFile) Exists() bool { return f.exists }

// Values are the variables the file sets in a form setup reads: 'value', "value" without escapes, or a bare value.
// A later line wins, as in systemd and the shell.
func (f *EnvFile) Values() map[string]string {
	values := map[string]string{}
	for _, line := range f.lines {
		if key, value, ok := parseLine(line); ok {
			values[key] = value
		}
	}
	return values
}

// Get returns the value of key.
func (f *EnvFile) Get(key string) (string, bool) {
	value, ok := f.Values()[key]
	return value, ok
}

// parseLine reads one assignment.
func parseLine(line string) (key, value string, ok bool) {
	m := assignment.FindStringSubmatch(line)
	if m == nil {
		return "", "", false
	}
	key, value = m[1], m[2]
	switch {
	case len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' && !strings.Contains(value[1:len(value)-1], "'"):
		return key, value[1 : len(value)-1], true
	case len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' && !strings.ContainsAny(value[1:len(value)-1], "\"\\$`"):
		return key, value[1 : len(value)-1], true
	case !strings.ContainsAny(value, "'\"\\$` \t#;&|<>()"):
		return key, value, true
	}
	return "", "", false
}

// CheckValue refuses a value an env file line cannot hold in single quotes for both systemd and the shell: a single
// quote, a backslash, a newline or another control character. The error names the variable and never the value.
func CheckValue(key, value string) error {
	if strings.ContainsFunc(value, func(r rune) bool { return r == '\'' || r == '\\' || r < ' ' || r == 0x7f }) {
		return Usagef("%s holds a single quote, a backslash or a control character, which its env file cannot hold", key)
	}
	return nil
}

// Set sets key to value: the first line that sets key takes the new value and any later one goes, and a key the
// file did not set is added at the end.
func (f *EnvFile) Set(key, value string) error {
	if err := CheckValue(key, value); err != nil {
		return err
	}
	line := key + "='" + value + "'"
	found := false
	kept := f.lines[:0:0]
	for _, l := range f.lines {
		if m := assignment.FindStringSubmatch(l); m != nil && m[1] == key {
			if found {
				continue
			}
			found = true
			l = line
		}
		kept = append(kept, l)
	}
	if !found {
		kept = append(kept, line)
	}
	f.lines = kept
	return nil
}

// Unset removes every line that sets key.
func (f *EnvFile) Unset(key string) {
	kept := f.lines[:0:0]
	for _, l := range f.lines {
		if m := assignment.FindStringSubmatch(l); m != nil && m[1] == key {
			continue
		}
		kept = append(kept, l)
	}
	f.lines = kept
}

// Content is the file as it would be written.
func (f *EnvFile) Content() []byte { return []byte(strings.Join(f.lines, "\n") + "\n") }

// Save writes the file when its content changed, mode 0600 in a 0700 directory, and reports whether it wrote.
func (f *EnvFile) Save() (bool, error) { return f.SaveForService(f.path) }

// SaveForService saves a configuration file whose pending changes belong to serviceEnv.
// Secrets stored outside the service directory use this to participate in the same retry.
func (f *EnvFile) SaveForService(serviceEnv string) (bool, error) {
	if err := PrivateDir(filepath.Dir(f.path)); err != nil {
		return false, err
	}
	if err := markPendingChange(f.path, f.Content(), envPending(serviceEnv)); err != nil {
		return false, err
	}
	changed, err := WriteFile(f.path, f.Content(), 0o600, 0o700)
	if err == nil {
		f.exists = true
	}
	return changed, err
}

// envPending is shared by the service environment and secrets in its configuration directory.
func envPending(path string) string { return filepath.Join(filepath.Dir(path), ".pending-apply") }

// unitPendingMarker sits beside the env marker, never in the service manager's directory, which launchd and systemd scan.
func unitPendingMarker(envFile string) string {
	return filepath.Join(filepath.Dir(envFile), ".pending-apply-unit")
}

// markPendingChange records work before publication, so a failed write or apply remains retryable.
func markPendingChange(path string, content []byte, marker string) error {
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, content) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Failf("read %s: %v", path, err)
	}
	_, err = WriteFile(marker, []byte("pending\n"), 0o600, 0o700)
	return err
}

func pending(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, Failf("read %s: %v", path, err)
	}
	return true, nil
}

func clearPending(paths ...string) error {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Failf("remove %s: %v", path, err)
		}
	}
	return nil
}
