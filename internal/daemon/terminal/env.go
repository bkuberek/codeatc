package terminal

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
	"strconv"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/compat"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// baseVariables are copied from atcd's own environment when set (terminal.md, "Environment", step 1).
var baseVariables = []string{"HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "XDG_RUNTIME_DIR", "LC_ALL"}

// defaultLang is the LANG of a session when atcd's own environment has none.
const defaultLang = "en_US.UTF-8"

// envName is a variable name an env file may set.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// errLooseEnvFile says the env file is readable by its group or by others, so atcd does not trust it.
var errLooseEnvFile = errors.New("the env file can be read by its group or by others")

// pathList is the PATH of a launched session (terminal.md, "Environment", step 3).
func (h *Handler) pathList() string {
	dirs := []string{filepath.Join(h.cfg.Home, ".local", "share", "mise", "shims"), filepath.Join(h.cfg.Home, ".local", "bin")}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/opt/homebrew/sbin")
	}
	dirs = append(dirs, "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	return strings.Join(dirs, string(os.PathListSeparator))
}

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

// list renders the variables as KEY=VALUE, in the order they were first set.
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
	if runtime.GOOS != "darwin" {
		return own["SSH_AUTH_SOCK"]
	}
	out, err := h.cfg.Run(ctx, "launchctl", "getenv", "SSH_AUTH_SOCK")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// readEnvFile reads ~/.config/atcd/env: one KEY=VALUE per line, `#` comments and blank lines allowed, the value
// being everything after the first `=`. A file that is not there is no variables. One that its group or others
// can read is refused (errLooseEnvFile), because it holds secrets. The values are never logged.
func (h *Handler) readEnvFile() ([][2]string, error) {
	file, err := os.Open(h.cfg.EnvFile)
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
		return nil, fmt.Errorf("%w (mode %04o): make it mode 0600", errLooseEnvFile, info.Mode().Perm())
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

// envBinary is where `env` is on every machine atcd runs on.
const envBinary = "/usr/bin/env"

// maxPromptArgument is the longest prompt that goes as an argument: a tmux client command has to fit one message
// to the server, about 16 KiB (terminal.md, "Launch command").
const maxPromptArgument = 8 << 10

// permissionFlags maps a launch's permission mode to the provider's flags (terminal.md, "Launch command").
//
// Codex 0.177.3 has no --full-auto: its `codex --help` lists --sandbox and --ask-for-approval, and the
// mode that flag stood for, low-friction sandboxed automatic execution, is those two options set to
// workspace-write and on-request.
var permissionFlags = map[string]map[string][]string{
	protocol.ProviderClaude: {
		"default":           nil,
		"acceptEdits":       {"--permission-mode", "acceptEdits"},
		"plan":              {"--permission-mode", "plan"},
		"bypassPermissions": {"--permission-mode", "bypassPermissions"},
	},
	protocol.ProviderCodex: {
		"default":   nil,
		"full_auto": {"--sandbox", "workspace-write", "--ask-for-approval", "never"},
		"bypass":    {"--dangerously-bypass-approvals-and-sandbox"},
	},
}

// readOnlyFlags are the Codex permission flags of a launch in a folder the session may not write (folders.md, "Who
// writes"): the sandbox reads everything and writes nothing. full_auto keeps its approval policy; default gains the
// read-only sandbox; bypass has no sandbox to narrow, and the rule is the opening prompt's.
func readOnlyFlags(mode string, flags []string) []string {
	switch mode {
	case "full_auto":
		return []string{"--sandbox", "read-only", "--ask-for-approval", "never"}
	case "default":
		return []string{"--sandbox", "read-only"}
	}
	return flags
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

// paneCommand is the command of the tmux pane: /usr/bin/env, every variable, the CLI's absolute path and its
// arguments. env replaces itself with the CLI, so the pane's process is the CLI's.
func paneCommand(vars *variables, cli string, args []string) []string {
	command := []string{envBinary}
	command = append(command, vars.list()...)
	command = append(command, cli)
	return append(command, args...)
}

// promptFile writes a prompt that is too long for an argument to ~/.local/state/atcd/launch/<launch_id>/prompt.md
// (mode 0600), and returns the argument that points to it.
func (h *Handler) promptArgument(launchID, prompt string) (string, error) {
	if len(prompt) <= maxPromptArgument {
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
