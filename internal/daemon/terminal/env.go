package terminal

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bkuberek/codeatc/internal/compat"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// baseVariables are copied from atcd's own environment when set (terminal.md, "Environment", step 1). The policy is
// agentenv's, which provider sign-in and the sign-in checks share.
var baseVariables = agentenv.BaseVariables

// defaultLang is the LANG of a session when atcd's own environment has none.
const defaultLang = agentenv.DefaultLang

// pathList is the PATH of a launched session (terminal.md, "Environment", step 3).
func (h *Handler) pathList() string { return agentenv.PathList(h.cfg.Home, runtime.GOOS) }

// variables is an ordered set of variables where a later assignment overrides an earlier one.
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

// setSession sets one of a launch's own variables under its name and, until v1.0.0, under its name from before the
// rename to CodeATC, for a script that reads the old one (deployment.md, "Old environment names").
func (v *variables) setSession(name, value string) {
	for _, n := range compat.Names(name) {
		v.set(n, value)
	}
}

// list renders the variables as KEY=VALUE, in the order they were first set. It is the environment of atcd's own tmux
// clients; a pane's variables never go through it, because a pane's command line must not hold a value.
func (v *variables) list() []string {
	out := make([]string, 0, len(v.order))
	for _, name := range v.order {
		out = append(out, name+"="+v.values[name])
	}
	return out
}

// baseEnvironment is steps 1 to 3 of terminal.md, "Environment": what a session gets whatever it is, and what
// atcd's own tmux clients run with, so that the server it starts has this environment and not the service
// manager's. The agent socket is left out of the environment of tmux's own clients (agent false): each launch
// sets its own, read when it starts, and a server that lives for weeks would hold a stale one.
func (h *Handler) baseEnvironment(ctx context.Context, agent bool) *variables {
	own := map[string]string{}
	for _, entry := range h.cfg.Environ() {
		if name, value, ok := strings.Cut(entry, "="); ok {
			own[name] = value
		}
	}
	vars := newVariables()
	for _, name := range baseVariables {
		if value, ok := own[name]; ok && value != "" {
			vars.set(name, value)
		}
	}
	if _, ok := vars.values["HOME"]; !ok && h.cfg.Home != "" {
		vars.set("HOME", h.cfg.Home)
	}
	lang := own["LANG"]
	if lang == "" {
		lang = defaultLang
	}
	vars.set("LANG", lang)
	if agent {
		if sock := h.sshAuthSock(ctx, own); sock != "" {
			vars.set("SSH_AUTH_SOCK", sock)
		}
	}
	vars.set("PATH", h.pathList())
	return vars
}

// sshAuthSock is the agent socket of a launched session. On macOS it is read from launchd at each launch,
// because it changes after a graphical session restarts; elsewhere it is atcd's own.
func (h *Handler) sshAuthSock(ctx context.Context, own map[string]string) string {
	return agentenv.SSHAuthSock(ctx, own, runtime.GOOS, h.cfg.Run)
}

// readEnvFile reads ~/.config/atcd/env with agentenv.ReadFile: a file its group or others can read is refused
// (agentenv.ErrLooseFile), and no value is ever logged.
func (h *Handler) readEnvFile() ([][2]string, error) {
	pairs, err := agentenv.ReadFile(h.cfg.EnvFile)
	if err != nil {
		return nil, err
	}
	environ := h.cfg.Environ
	if environ == nil {
		environ = os.Environ
	}
	pass := agentenv.Lookup(environ(), agentenv.PassSSHAgent) == "1"
	filtered := pairs[:0]
	for _, pair := range pairs {
		if pair[0] == "SSH_AUTH_SOCK" && !pass {
			continue
		}
		filtered = append(filtered, pair)
	}
	return filtered, nil
}

// launchEnvironment is the whole environment of one launch: the base, the env file, and the launch's own
// variables, each step overriding the one before (terminal.md, "Environment").
func (h *Handler) launchEnvironment(ctx context.Context, item protocol.LaunchItem, machine string) (*variables, error) {
	vars := h.baseEnvironment(ctx, true)
	pairs, err := h.readEnvFile()
	if err != nil {
		return nil, err
	}
	for _, pair := range pairs {
		vars.set(pair[0], pair[1])
	}
	vars.setSession("ATC_LANE_ID", item.LaneID)
	if item.Handle != "" {
		vars.setSession("ATC_HANDLE", item.Handle)
	}
	vars.setSession("ATC_GENERATION", fmt.Sprint(item.Generation))
	vars.setSession("ATC_LAUNCH_ID", item.LaunchID)
	vars.setSession("ATC_ROLE", item.Role)
	vars.setSession("ATC_PROJECT", item.Project.Slug)
	vars.setSession("ATC_MACHINE", machine)
	if issue := item.Issue(); issue != "" {
		vars.setSession("ATC_ISSUE", issue)
		vars.set("LAB_BEADS_ISSUE", issue)
	}
	if item.CoordinatorLaneID != "" {
		vars.setSession("ATC_COORDINATOR_LANE_ID", item.CoordinatorLaneID)
	}
	// A Beads claim names the session that made it (work.md, "Beads").
	if item.TrackerKind == protocol.TrackerBeads && item.Handle != "" {
		vars.set("BEADS_ACTOR", item.Handle)
	}
	return vars, nil
}

// permissionFlags maps a launch's permission mode to the provider's flags (terminal.md, "Launch command").
//
// Codex 0.177.3 has no --full-auto: its `codex --help` lists --sandbox and --ask-for-approval, and the
// mode that flag stood for, low-friction sandboxed automatic execution, is those two options set to
// workspace-write and never.
var permissionFlags = map[string]map[string][]string{
	protocol.ProviderClaude: {
		"default":           nil,
		"auto":              {"--permission-mode", "auto"},
		"manual":            {"--permission-mode", "manual"},
		"dontAsk":           {"--permission-mode", "dontAsk"},
		"acceptEdits":       {"--permission-mode", "acceptEdits"},
		"plan":              {"--permission-mode", "plan"},
		"bypassPermissions": {"--permission-mode", "bypassPermissions"},
	},
	protocol.ProviderCodex: {
		"approve_for_me": {"--approve-for-me"},
		"default":        nil,
		"full_auto":      {"--sandbox", "workspace-write", "--ask-for-approval", "never"},
		"bypass":         {"--dangerously-bypass-approvals-and-sandbox"},
	},
}

// readOnlyFlags are the Codex permission flags of a launch in a folder the session may not write (folders.md, "Who
// writes"): the sandbox reads everything and writes nothing. A mode that narrows (protocol.CodexNarrowsToReadOnly)
// takes --sandbox read-only in place of its sandbox and keeps its approval policy, and default gains it; any other
// keeps its flags, and the rule is the opening prompt's.
func readOnlyFlags(mode string, flags []string) []string {
	if !protocol.CodexNarrowsToReadOnly(mode) {
		return flags
	}
	if i := slices.Index(flags, "--sandbox"); i >= 0 && i+1 < len(flags) {
		narrowed := slices.Clone(flags)
		narrowed[i+1] = "read-only"
		return narrowed
	}
	return append([]string{"--sandbox", "read-only"}, flags...)
}

// claudeName is the name Claude Code shows for the session, and Remote Control uses: the name the launch gives, else
// the session's handle, else (a launch item stored before handles) `<project>-<role>-<issue>`, or the last six
// characters of the lane ID without an issue.
func claudeName(item protocol.LaunchItem) string {
	if item.Name != "" {
		return item.Name
	}
	if item.Handle != "" {
		return item.Handle
	}
	suffix := item.Issue()
	if suffix == "" {
		lane := strings.ToLower(item.LaneID)
		suffix = lane[max(0, len(lane)-6):]
	}
	return item.Project.Slug + "-" + item.Role + "-" + suffix
}

// codexTrust is the argument that trusts the launch's working directory for this one Codex process, so the CLI
// does not stop at "Trust this folder?". An inline projects table is the form Codex 0.179 honors; the dotted
// key `projects."<dir>".trust_level` is not, and nothing is written to config.toml. A directory that a TOML
// string cannot hold is left to the prompt.
func codexTrust(dir string) []string {
	if dir == "" || strings.ContainsFunc(dir, unicode.IsControl) {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(dir)
	return []string{"-c", `projects={"` + quoted + `"={trust_level="trusted"}}`}
}

// launchArguments are the arguments of the provider CLI for a launch (terminal.md, "Launch command"). sessionID is
// the UUID Claude is given with --session-id, empty for a resume, dir is the working directory the pane starts in,
// addDirs are the launch's extra directories as the preflight resolved them (their real paths), notice is the -c
// argument of Codex's message notice hook (codexNotice), and prompt is the last argument.
func launchArguments(item protocol.LaunchItem, sessionID, prompt, dir string, addDirs, notice []string) ([]string, error) {
	if err := protocol.ValidateEffort(item.Provider, item.Effort); err != nil {
		return nil, err
	}
	flags, ok := permissionFlags[item.Provider][item.PermissionMode]
	if item.Provider == protocol.ProviderCodex && strings.Contains(item.PermissionMode, ":") && protocol.ValidPermissionMode(item.Provider, item.PermissionMode) {
		sandbox, approval, _ := strings.Cut(item.PermissionMode, ":")
		flags, ok = []string{"--sandbox", sandbox, "--ask-for-approval", approval}, true
	}
	if !ok {
		return nil, fmt.Errorf("permission mode %q is not allowed for %s", item.PermissionMode, item.Provider)
	}
	if item.Provider == protocol.ProviderCodex && item.Folder != nil && !item.Folder.Write {
		flags = readOnlyFlags(item.PermissionMode, flags)
	}
	if len(item.CodexConfig) > 0 && item.Provider != protocol.ProviderCodex {
		return nil, fmt.Errorf("codex_config is for a Codex launch only")
	}
	var args []string
	switch item.Provider {
	case protocol.ProviderClaude:
		// --add-dir takes every value up to the next option, so it goes first and the list ends at an option: it never
		// swallows the prompt.
		if len(addDirs) > 0 {
			args = append(append(args, "--add-dir"), addDirs...)
		}
		// A resumed session keeps its own ID: Claude Code takes --session-id with --resume only together with
		// --fork-session, which would give the lane a new ID.
		if item.ResumeProviderSessionID != "" {
			args = append(args, "--resume", item.ResumeProviderSessionID)
		} else {
			args = append(args, "--session-id", sessionID)
		}
		name := claudeName(item)
		args = append(args, "--name", name, "--remote-control", name)
		// Suggestions are display-only text, but without terminal styling they
		// cannot be distinguished safely from an owner's unsent draft.
		args = append(args, "--settings", `{"promptSuggestionEnabled":false}`)
		if item.Model != "" {
			args = append(args, "--model", item.Model)
		}
		if item.Effort != "" {
			args = append(args, "--effort", item.Effort)
		}
		args = append(args, flags...)
	case protocol.ProviderCodex:
		args = append(args, "--no-daemon")
		for _, dir := range addDirs {
			args = append(args, "--add-dir", dir)
		}
		args = append(args, protocol.CodexConfigArguments(item.CodexConfig)...)
		if item.Model != "" {
			args = append(args, "-m", item.Model)
		}
		if item.Effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(item.Effort))
		}
		args = append(args, flags...)
		args = append(args, codexTrust(dir)...)
		args = append(args, notice...)
		if item.ResumeProviderSessionID != "" {
			args = append(args, "resume", item.ResumeProviderSessionID)
		}
	default:
		return nil, fmt.Errorf("provider %q is not claude or codex", item.Provider)
	}
	if prompt != "" {
		if strings.HasPrefix(prompt, "-") {
			args = append(args, "--")
		}
		args = append(args, prompt)
	}
	return args, nil
}

// paneShell runs paneScript. It is the pane's only shell, and no value reaches its text.
const paneShell = "/bin/sh"

// paneScript clears any SSH agent left in an older tmux server, opens the private file named by $1, removes it, exports
// the launch variables from the open descriptor, closes the descriptor, and replaces itself with the CLI and its
// arguments, so the pane's PID is the CLI's process. The file is removed before anything is sourced, so a shell that
// ends while sourcing it leaves nothing on disk. The file holds only NAME='value' lines that paneEnvFile writes, so
// sourcing it runs no command. rm is named by its path because the file may set PATH.
const paneScript = `unset SSH_AUTH_SOCK; exec 3<"$1" && /bin/rm -f -- "$1" && set -a && . /dev/fd/3; set +a; exec 3<&-; shift; exec "$@"`

// readonlyShellNames are the variables that bash, running as /bin/sh, refuses to assign in a sourced file, which ends
// the shell.
var readonlyShellNames = map[string]bool{"UID": true, "EUID": true, "PPID": true, "SHELLOPTS": true, "BASHOPTS": true, "BASH_VERSINFO": true}

// paneEnvStale is how old a file in the pane environment directory must be before Bind removes it: long enough for
// the pane of an earlier atcd to have read it.
const paneEnvStale = time.Minute

// paneEnvDir is the directory, under atcd's state directory, of the files that carry a pane's variables.
const paneEnvDir = "pane-env"

// shellName is a variable name the pane's shell can assign.
var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// paneCommand keeps every variable's value off command lines (terminal.md, "Launch command"): the values go to a
// mode-0600 file in a mode-0700 directory, and the command is paneShell running paneScript with the file's path, then
// the CLI's path and arguments. remove deletes the file, for a pane that did not start; the pane's shell deletes it
// once it has read it.
func paneCommand(stateDir string, vars *variables, cli string, args []string) (command []string, remove func(), err error) {
	path, err := paneEnvFile(stateDir, vars)
	if err != nil {
		return nil, nil, err
	}
	command = append([]string{paneShell, "-c", paneScript, "sh", path, cli}, args...)
	return command, func() { _ = os.Remove(path) }, nil
}

// paneEnvFile writes the variables as NAME='value' lines, each value single-quoted with every quote in it closed,
// escaped and reopened, to a new private file in the pane environment directory of atcd's state directory, and
// returns its path.
func paneEnvFile(stateDir string, vars *variables) (string, error) {
	var b strings.Builder
	for _, name := range vars.order {
		value := vars.values[name]
		if !shellName.MatchString(name) || readonlyShellNames[name] || strings.ContainsRune(value, 0) {
			return "", fmt.Errorf("variable %q cannot be passed to a pane", name)
		}
		b.WriteString(name + "='" + strings.ReplaceAll(value, "'", `'\''`) + "'\n")
	}
	dir := filepath.Join(stateDir, paneEnvDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("make the pane environment directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("keep the pane environment directory private: %w", err)
	}
	file, err := os.CreateTemp(dir, "env-")
	if err != nil {
		return "", fmt.Errorf("make the pane environment file: %w", err)
	}
	_, err = file.WriteString(b.String())
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("write the pane environment file: %w", err)
	}
	return file.Name(), nil
}

// promptArgument keeps every nonempty brief in a private file, off process command lines.
func (h *Handler) promptArgument(launchID, prompt string) (string, error) {
	if prompt == "" {
		return prompt, nil
	}
	dir := filepath.Join(h.host.Paths().Dir, "launch", launchID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("make the prompt directory: %w", err)
	}
	path := filepath.Join(dir, "prompt.md")
	if err := os.WriteFile(path, []byte(prompt), 0o600); err != nil {
		return "", fmt.Errorf("write the prompt: %w", err)
	}
	return "Read your assignment in " + path + " and follow it.", nil
}

// uuid4 returns a random UUID for --session-id.
func uuid4(random func([]byte) (int, error)) (string, error) {
	var b [16]byte
	if _, err := random(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// sweepPaneEnv removes the regular files that atcd made in the pane environment directory (names that begin with
// env-) and that are older than paneEnvStale: a crash, or a close before the pane read its file, leaves one behind.
// A symbolic link, a directory and any other name are left alone.
func (h *Handler) sweepPaneEnv() {
	dir := filepath.Join(h.host.Paths().Dir, paneEnvDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			h.cfg.Logger.Warn("the pane environment directory cannot be read", "error", err)
		}
		return
	}
	cutoff := h.cfg.Now().Add(-paneEnvStale)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "env-") || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			h.cfg.Logger.Warn("a stale pane environment file cannot be removed", "error", err)
		}
	}
}
