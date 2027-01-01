// Package agentenv is the environment policy of the provider CLIs that atcd runs (terminal.md, "Environment"): the
// base variables copied from atcd's own environment, the explicitly opted-in SSH agent, the launch PATH, and ~/.config/atcd/env, which
// atcd refuses when its group or others can read it. Managed launches, provider sign-in, the sign-in checks and
// subscription detection all build the CLI's environment from it, so they read and write the same credential
// roots (CLAUDE_CONFIG_DIR, CODEX_HOME) as the agents do. Nothing else of atcd's own environment reaches a CLI.
package agentenv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// BaseVariables are copied from atcd's own environment when set (terminal.md, "Environment", step 1).
var BaseVariables = []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "XDG_RUNTIME_DIR", "LC_ALL"}

// DefaultLang is the LANG of a CLI when atcd's own environment has none.
const DefaultLang = "en_US.UTF-8"

// The variables that move a provider's credential root.
const (
	ClaudeConfigDir = "CLAUDE_CONFIG_DIR"
	CodexHome       = "CODEX_HOME"
)

// ErrLooseFile says the env file is readable by its group or by others, so atcd does not trust it.
var ErrLooseFile = errors.New("the env file can be read by its group or by others")

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Policy is the policy of one atcd: its home directory, its env file and its own environment.
type Policy struct {
	// Home is the user's home directory.
	Home string
	// File is the env file. The default is ~/.config/atcd/env.
	File string
	// Environ is atcd's own environment, the base is copied from. The default is os.Environ.
	Environ func() []string
	// GOOS decides the PATH. The default is runtime.GOOS.
	GOOS string
}

// New returns the policy of a home directory, with the default env file and atcd's own environment.
func New(home string) Policy { return Policy{Home: home} }

func (p Policy) file() string {
	if p.File != "" {
		return p.File
	}
	return filepath.Join(p.Home, ".config", "atcd", "env")
}

func (p Policy) environ() []string {
	if p.Environ != nil {
		return p.Environ()
	}
	return os.Environ()
}

// PathList is the PATH of a launched session (terminal.md, "Environment", step 3).
func PathList(home, goos string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	dirs := []string{filepath.Join(home, ".local", "share", "mise", "shims"), filepath.Join(home, ".local", "bin")}
	if goos == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/opt/homebrew/sbin")
	}
	dirs = append(dirs, "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	return strings.Join(dirs, string(os.PathListSeparator))
}

// Own reads atcd's own environment as a map.
func (p Policy) Own() map[string]string {
	own := map[string]string{}
	for _, entry := range p.environ() {
		if name, value, ok := strings.Cut(entry, "="); ok {
			own[name] = value
		}
	}
	return own
}

// ReadFile reads an env file: one KEY=VALUE per line, `#` comments and blank lines allowed, the value being
// everything after the first `=`. A file that is not there is no variables. One that its group or others can read
// is refused (ErrLooseFile), because it holds secrets. No value or refused line is ever put in an error.
func ReadFile(path string) ([][2]string, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the env file: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("check the env file: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%w (mode %04o): make it mode 0600", ErrLooseFile, info.Mode().Perm())
	}
	var pairs [][2]string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		name, value, ok := strings.Cut(text, "=")
		name = strings.TrimSpace(name)
		if !ok || !envName.MatchString(name) {
			// The line is not echoed: it may be a secret that lost its name.
			return nil, fmt.Errorf("the env file line %d is not KEY=VALUE", line)
		}
		pairs = append(pairs, [2]string{name, value})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read the env file: %w", err)
	}
	return pairs, nil
}

// Environment is steps 1 to 4 of terminal.md, "Environment": the base variables, LANG, the opted-in SSH agent, and the PATH of a launched
// session, then the env file, a later step overriding an earlier one. It is the whole environment of a CLI that
// atcd runs outside a launch (a sign-in, a sign-in check, subscription detection); a launch adds its own variables
// to the same steps. A refused env file is an error, and nothing runs with a partial environment.
func (p Policy) Environment(ctx context.Context) ([]string, error) {
	pairs, err := ReadFile(p.file())
	if err != nil {
		return nil, err
	}
	own := p.Own()
	vars := p.base(own)
	if sock := SSHAuthSock(ctx, own, p.GOOS, nil); sock != "" {
		vars.set("SSH_AUTH_SOCK", sock)
	}
	for _, pair := range pairs {
		if pair[0] == "SSH_AUTH_SOCK" && own[PassSSHAgent] != "1" {
			continue
		}
		vars.set(pair[0], pair[1])
	}
	return vars.list(), nil
}

// Base is steps 1 and 3 of terminal.md, "Environment": the base variables, LANG and the PATH of a launched session,
// with no SSH agent and no env file, which may hold secrets. It is the environment of a `<cli> --version`.
func (p Policy) Base() []string { return p.base(p.Own()).list() }

func (p Policy) base(own map[string]string) *variables {
	vars := newVariables()
	for _, name := range BaseVariables {
		if value := own[name]; value != "" {
			vars.set(name, value)
		}
	}
	if _, ok := vars.values["HOME"]; !ok && p.Home != "" {
		vars.set("HOME", p.Home)
	}
	lang := own["LANG"]
	if lang == "" {
		lang = DefaultLang
	}
	vars.set("LANG", lang)
	vars.set("PATH", PathList(p.Home, p.GOOS))
	return vars
}

// Lookup returns the value of a variable of an environment, "" when it has none.
func Lookup(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if n, v, ok := strings.Cut(env[i], "="); ok && n == name {
			return v
		}
	}
	return ""
}

// With returns env with name set to value, replacing any earlier value.
func With(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if n, _, _ := strings.Cut(kv, "="); n != name {
			out = append(out, kv)
		}
	}
	return append(out, name+"="+value)
}

// ClaudeRoot is the directory where Claude Code keeps its credentials in env: CLAUDE_CONFIG_DIR, else ~/.claude.
func ClaudeRoot(env []string, home string) string {
	if dir := Lookup(env, ClaudeConfigDir); dir != "" {
		return dir
	}
	return filepath.Join(home, ".claude")
}

// ClaudeConfigFile is Claude Code's account file in env: .claude.json inside CLAUDE_CONFIG_DIR when it is set,
// else ~/.claude.json.
func ClaudeConfigFile(env []string, home string) string {
	if dir := Lookup(env, ClaudeConfigDir); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	return filepath.Join(home, ".claude.json")
}

// variables is an ordered set where a later assignment overrides an earlier one.
type variables struct {
	order  []string
	values map[string]string
}

func newVariables() *variables { return &variables{values: map[string]string{}} }

func (v *variables) set(name, value string) {
	if _, ok := v.values[name]; !ok {
		v.order = append(v.order, name)
	}
	v.values[name] = value
}

func (v *variables) list() []string {
	out := make([]string, 0, len(v.order))
	for _, name := range v.order {
		out = append(out, name+"="+v.values[name])
	}
	return out
}
