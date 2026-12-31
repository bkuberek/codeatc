// Copied from RopeShift internal/adapters/tmux/tmux.go at a830cb4.
// Copied from RopeShift internal/ports/terminal.go at a830cb4.
// Copied from RopeShift internal/ports/process_runner.go at a830cb4 (Signal, ExitStatus).

// Package tmux is atcd's adapter to tmux: the Console, which has full control of the private server
// `tmux -L codeatc` that holds managed sessions and outlives atcd, and the Observer, a restricted
// adapter for every other server, on which atcd may only read, attach and send confirmed input
// (terminal.md, "tmux sockets"). Neither reads a user's tmux configuration or touches a server it was
// not given.
//
// Every call follows RopeShift's invoke: `tmux -u -f /dev/null -L <name> ...` for the console's
// server (`-u -S <path>` for any other), a 10-second limit, and "can't find", "no server running",
// "error connecting" for a socket file that is not there, "server exited" and "no current target" read as ErrNotFound.
package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/toolpath"
)

// Binary is the name the adapter looks for on PATH.
const Binary = "tmux"

// ConsoleSocket is the socket name of the console's own server, `tmux -L codeatc`.
const ConsoleSocket = "codeatc"

// LegacyConsoleSocket is the console server's socket before the rename to CodeATC, `tmux -L lab-console`. Until v1.0.0
// atcd treats a server on it as a second console server, for the sessions a labd launched there, and never starts one
// (deployment.md, "Old tmux socket").
const LegacyConsoleSocket = "lab-console"

// ConsoleSockets are the socket names of the console's servers: ConsoleSocket, then LegacyConsoleSocket.
var ConsoleSockets = []string{ConsoleSocket, LegacyConsoleSocket}

// commandLimit bounds one call, and a call past it is an incomplete read.
const commandLimit = 10 * time.Second

// killDelay is how long a call whose tmux client was ended waits for its output pipes before it closes them.
const killDelay = 2 * time.Second

var (
	// ErrNoTmux means neither the PATH of the adapter's environment nor the usual tool directories hold tmux.
	ErrNoTmux = errors.New("tmux is not on PATH or in the usual tool directories")
	// ErrNotFound means the server answered and holds no such session or pane, or that no server is left
	// to hold one. Any other error is an incomplete read.
	ErrNotFound = errors.New("not found")
	// ErrForbidden means a command that the adapter's server does not allow: the Observer runs only
	// the read and input commands of terminal.md.
	ErrForbidden = errors.New("tmux command not allowed on this server")
	// ErrDuplicate means the server already holds a session of the name a new or a renamed session asked for.
	ErrDuplicate = errors.New("a session of that name exists")
)

// absent is how tmux says a server or a pane is not there. Anything else is a read that
// did not finish, which is never the same answer. A server that is still running but holds no
// sessions says "no current target" for any target, since there is no session to resolve it against.
var absent = []string{"can't find", "no server running", "server exited", "no current target"}

// connectFailed is how a tmux client says its connect(2) failed: "error connecting to <socket> (<reason>)". Only a
// socket file that is not there means no server; any other reason (a busy or interrupted connect on a loaded machine)
// is a read that did not finish, and a session must never end on it (session-discovery.md, "tmux sockets").
const connectFailed = "error connecting"

// noSocket is the reason strerror gives for ENOENT.
const noSocket = "No such file or directory"

func isAbsent(text string) bool {
	for _, phrase := range absent {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return strings.Contains(text, connectFailed) && strings.Contains(text, noSocket)
}

// duplicate is how tmux refuses a session name another session holds, for new-session and for rename-session.
const duplicate = "duplicate session"

// Options configures an adapter.
type Options struct {
	// Env is the whole environment of every tmux client. Nil means this process's own. The TMUX and
	// TMUX_PANE variables are always dropped, because a client that carries them refuses to attach.
	Env []string
	// Binary is the absolute path of tmux. Empty means the first tmux on the PATH of Env or in the usual
	// tool directories, because a service manager's PATH differs from a login shell's.
	Binary string
	// SearchDirs replaces the directories searched for tmux (the PATH of Env, then toolpath.Fallbacks) when
	// Binary is empty. Tests use it to look nowhere but in a directory of their own.
	SearchDirs []string
	// SocketName is the console server's socket, passed as `-L`. Empty means ConsoleSocket. Tests give
	// a disposable one. It is read only by NewConsole.
	SocketName string
}

// server is one tmux server, addressed by `-L <name>` or `-S <path>`.
type server struct {
	binary     string
	env        []string
	selector   []string
	restricted bool
}

func newServer(options Options, selector []string, restricted bool) (*server, error) {
	env := options.Env
	if env == nil {
		env = os.Environ()
	}
	env = withoutTmuxVars(env)
	binary := options.Binary
	if binary == "" {
		var err error
		if binary, err = find(env, options.SearchDirs); err != nil {
			return nil, err
		}
	}
	return &server{binary: binary, env: env, selector: selector, restricted: restricted}, nil
}

func withoutTmuxVars(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "TMUX=") || strings.HasPrefix(entry, "TMUX_PANE=") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// find looks for tmux on the PATH of env, and then in the directories a service manager's bare PATH leaves out
// (toolpath.Fallbacks).
func find(env, searchDirs []string) (string, error) {
	var path string
	for _, entry := range env {
		if list, ok := strings.CutPrefix(entry, "PATH="); ok {
			path = list
		}
	}
	home, _ := os.UserHomeDir()
	dirs := toolpath.Dirs(path, home)
	if searchDirs != nil {
		dirs = searchDirs
	}
	if found, ok := toolpath.Look(dirs, Binary); ok {
		return found, nil
	}
	return "", ErrNoTmux
}

// clientArgs is what every client call starts with: `-u` keeps a screen's glyphs whatever the locale says,
// and `-f /dev/null` keeps a user's configuration out of the console's server.
func (s *server) clientArgs() []string {
	args := []string{"-u"}
	if !s.restricted {
		args = append(args, "-f", os.DevNull)
	}
	return append(args, s.selector...)
}

// observerCommands are the tmux commands atcd may run on a server that is not its own (terminal.md,
// "tmux sockets"). On any other server atcd never runs start-server, new-session, kill-*, set-option,
// load-buffer or paste-buffer.
var observerCommands = []string{"list-sessions", "list-panes", "list-clients", "display-message", "capture-pane", "attach-session", "send-keys"}

// check refuses, on a restricted server, any command outside observerCommands. A call may chain commands with
// a lone `;` argument, and every one of them is checked.
func (s *server) check(args []string) error {
	if !s.restricted {
		return nil
	}
	start, commands := true, 0
	for _, arg := range args {
		switch {
		case arg == ";":
			start = true
		case start:
			if !contains(observerCommands, arg) {
				return fmt.Errorf("%w: %q", ErrForbidden, arg)
			}
			start = false
			commands++
		}
	}
	if commands == 0 {
		return fmt.Errorf("%w: no command", ErrForbidden)
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// run is one client call.
func (s *server) run(ctx context.Context, args ...string) (string, error) {
	return s.invoke(ctx, false, nil, args...)
}

// invoke is one client call that may be fed on standard input, which is the way to give tmux more than
// one command line can carry. A call that can start the server (starts) runs in a session of its own, so
// the server it forks outlives atcd's service (terminal.md, "Keep the server alive across atcd restarts"), and in
// the root directory, which the server keeps as its working directory: a server started from inside a worktree would
// keep that worktree in use for as long as it runs (terminal.md, "Worktrees").
func (s *server) invoke(parent context.Context, starts bool, stdin io.Reader, args ...string) (string, error) {
	if err := s.check(args); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, commandLimit)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, s.binary, append(s.clientArgs(), args...)...)
	cmd.Env = s.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &stdout, &stderr
	cmd.WaitDelay = killDelay
	if starts {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Dir = "/"
	}
	err := cmd.Run()
	switch {
	case err == nil:
		return stdout.String(), nil
	case parent.Err() != nil:
		return "", parent.Err()
	case ctx.Err() != nil:
		return "", fmt.Errorf("tmux %s did not answer", args[0])
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = fmt.Errorf("tmux %s: %s", args[0], strings.TrimSpace(stderr.String()))
		switch {
		case isAbsent(stderr.String()):
			err = fmt.Errorf("%w: %w", ErrNotFound, err)
		case strings.Contains(stderr.String(), duplicate):
			err = fmt.Errorf("%w: %w", ErrDuplicate, err)
		}
	}
	return "", err
}

// target names a session by its exact name, so a prefix never matches another session, or by its ID (`$<n>`), which
// a rename does not change and no other session ever takes. validName refuses a name that reads as an ID, so the
// two forms never meet.
func target(ref string) string {
	if isSessionID(ref) {
		return ref + ":"
	}
	return "=" + ref + ":"
}

// sessionTarget is target for a command that takes a session and not a pane (kill-session, rename-session).
func sessionTarget(ref string) string {
	if isSessionID(ref) {
		return ref
	}
	return "=" + ref
}

// isSessionID says whether a string is tmux's ID of a session, `$` and the number the server counts up from.
func isSessionID(ref string) bool {
	digits, ok := strings.CutPrefix(ref, "$")
	if !ok || digits == "" {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// validTarget refuses a target that is empty, starts with a hyphen, or holds a semicolon or a control
// character. A target travels as one argument, so a space in a session's name is no hazard, but a
// semicolon would end the command. A pane ID such as %3 names a pane on its server whatever its session is called.
func validTarget(t string) error {
	if t == "" || strings.HasPrefix(t, "-") || strings.ContainsFunc(t, func(r rune) bool { return r < ' ' || r == ';' || r == 0x7f }) {
		return errors.New("a tmux target is a name with no semicolon or control character, and no leading hyphen")
	}
	return nil
}

// escapeSemicolon makes an argument that ends in a semicolon a literal one. tmux's command line reads an
// argument that ends in a semicolon as the end of a command, and one that ends in a backslash and a
// semicolon as an argument that ends in the semicolon
// (https://man.openbsd.org/tmux.1#COMMAND_PARSING_AND_EXECUTION).
func escapeSemicolon(arg string) string {
	if head, ok := strings.CutSuffix(arg, ";"); ok {
		return head + `\;`
	}
	return arg
}

// Signal names a signal, so no caller needs a system type.
type Signal string

// The signals atcd sends.
const (
	SignalInterrupt Signal = "SIGINT"
	SignalTerminate Signal = "SIGTERM"
	SignalKill      Signal = "SIGKILL"
)

var signalNumbers = map[Signal]syscall.Signal{
	SignalInterrupt: syscall.SIGINT, SignalTerminate: syscall.SIGTERM, SignalKill: syscall.SIGKILL,
}

// signalNames reads `pane_dead_signal`, which tmux prints as a lowercase short name where the C
// library names signals, as on macOS, and as a number where it does not, as on Linux.
var signalNames = map[string]Signal{
	"int": SignalInterrupt, "term": SignalTerminate, "kill": SignalKill,
	fmt.Sprint(int(syscall.SIGINT)): SignalInterrupt, fmt.Sprint(int(syscall.SIGTERM)): SignalTerminate,
	fmt.Sprint(int(syscall.SIGKILL)): SignalKill,
}

// ExitStatus says how a dead pane's process ended. Signal is empty for a normal exit.
type ExitStatus struct {
	Code   int
	Signal Signal
}

// Pane is what the adapter knows about one pane. A dead pane stays until it is closed, so its end can
// be read after whoever watched it is gone.
type Pane struct {
	Name string
	// PID is the process the pane runs, for a signal sent only to one recorded ID.
	PID  int
	Dead bool
	// Exit says how a dead pane's process ended.
	Exit ExitStatus
}

// Scrollback is a read of a pane's history, the lines that scrolled off the top of its visible screen:
// the newest of them a read asked for, oldest first, each ending in a newline, with the escape sequences
// that set their colours and emphasis, and how many lines the history holds now and keeps at most.
type Scrollback struct {
	Lines string
	Size  int
	Limit int
}
