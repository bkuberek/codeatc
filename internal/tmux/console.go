// Copied from RopeShift internal/adapters/tmux/tmux.go at a830cb4 (Open, Pane, Signal, Close, Type, paste).

package tmux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Defaults of a managed session's size (terminal.md, "tmux sockets").
const (
	DefaultWidth  = 200
	DefaultHeight = 50
)

// statusWait bounds how long a read waits for tmux to learn how a dead pane's process ended, inside
// the second a driver gives one read, and statusPoll is how often it asks again.
const (
	statusWait = 500 * time.Millisecond
	statusPoll = 10 * time.Millisecond
)

// paneFormat is what a read asks tmux for: the process, whether it ended, and how. A dead
// pane leaves some of these empty, so the separator cannot be a space.
const paneFormat = "#{pane_pid}|#{pane_dead}|#{pane_dead_status}|#{pane_dead_signal}"

// Option is a user option of a session, set in the call that creates it.
type Option struct {
	// Key starts with @ and holds lower-case letters, digits and underscores.
	Key   string
	Value string
}

// PaneSpec is one session to open. Command runs directly, with no shell, and adds nothing a session can read
// but its own variables, so a command that needs an exact environment sets it itself (terminal.md, "Launch
// command").
type PaneSpec struct {
	// Name is the session's name, `atc-<handle>` for a managed session (a launch item's tmux_session).
	Name string
	// Window is the single window's name, the provider for a managed session. Empty means Name.
	Window string
	Dir    string
	// Command is the program and its arguments, at least two words, or tmux hands the command to a shell.
	Command []string
	// Width and Height default to DefaultWidth and DefaultHeight.
	Width, Height int
	// Options are set on the session in the same call that creates it, so a crash between the two cannot
	// leave a session that is not recognizable as managed.
	Options []Option
	// CloseOnExit overrides remain-on-exit for this window only. Agent panes inherit the server default.
	CloseOnExit bool
}

// Console is full control of the console's own tmux server, `tmux -L codeatc`. The server holds
// managed sessions and outlives atcd. Every method takes a session, by its name or by its ID (`$<n>`, which a
// rename does not change), and addresses its single pane, as RopeShift's terminal does.
type Console struct {
	*server
	socket string
}

// NewConsole returns the adapter for the console's server. It does not start the server: Open does,
// when it creates the first session.
func NewConsole(options Options) (*Console, error) {
	name := options.SocketName
	if name == "" {
		name = ConsoleSocket
	}
	if strings.ContainsAny(name, "/\x00") || strings.HasPrefix(name, "-") {
		return nil, errors.New("a tmux socket name is a file name, not a path")
	}
	s, err := newServer(options, []string{"-L", name}, false)
	if err != nil {
		return nil, err
	}
	return &Console{server: s, socket: name}, nil
}

// SocketName returns the name of the server's socket, the argument of `-L`.
func (c *Console) SocketName() string { return c.socket }

// SocketPath asks the running server for the full path of its socket, the form that session rows carry in
// tmux_socket. It is ErrNotFound when no server runs.
func (c *Console) SocketPath(ctx context.Context) (string, error) {
	out, err := c.run(ctx, "display-message", "-p", "#{socket_path}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func validOptionKey(key string) bool {
	if len(key) < 2 || key[0] != '@' {
		return false
	}
	for _, r := range key[1:] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

// Open starts a session on the console's server. The server's options go in the same call as the session, so
// a process that exits at once still leaves a dead pane to read: remain-on-exit keeps the pane after its
// process ends, so its exit status and last screen stay readable, and screen-256color is the terminal because
// macOS 12 ships no tmux-256color entry. A name already held is an error, so a retry cannot start a
// second session.
func (c *Console) Open(ctx context.Context, spec PaneSpec) (Pane, error) {
	if len(spec.Command) < 2 {
		return Pane{}, errors.New("a pane's command needs a path and an argument, or tmux hands it to a shell")
	}
	if err := validName(spec.Name); err != nil {
		return Pane{}, err
	}
	for _, option := range spec.Options {
		if !validOptionKey(option.Key) {
			return Pane{}, fmt.Errorf("session option %q is not an @ name of lower-case letters, digits and underscores", option.Key)
		}
	}
	width, height := spec.Width, spec.Height
	if width == 0 {
		width = DefaultWidth
	}
	if height == 0 {
		height = DefaultHeight
	}
	window := spec.Window
	if window == "" {
		window = spec.Name
	}
	args := []string{
		"start-server", ";",
		"set-option", "-g", "status", "off", ";",
		"set-option", "-g", "history-limit", "50000", ";",
		"set-option", "-g", "mouse", "on", ";",
		"set-option", "-g", "default-terminal", "screen-256color", ";",
		"set-option", "-g", "window-size", "latest", ";",
		"set-option", "-wg", "remain-on-exit", "on", ";",
		// tmux 3.8 prints "Pane is dead" over a dead pane's screen, which scrolls the process's last output out
		// of view. An empty format leaves the last screen as it was, and -q lets older tmux, which has no such
		// option, ignore the line.
		"set-option", "-gq", "remain-on-exit-format", "", ";",
		"new-session", "-d", "-P", "-F", "#{pane_pid}", "-s", spec.Name, "-n", window,
		"-x", strconv.Itoa(width), "-y", strconv.Itoa(height),
	}
	if spec.Dir != "" {
		args = append(args, "-c", spec.Dir)
	}
	args = append(args, "--")
	// The command is followed by more commands, so an argument of it that ends in a semicolon is escaped.
	for _, word := range spec.Command {
		args = append(args, escapeSemicolon(word))
	}
	for _, option := range spec.Options {
		args = append(args, ";", "set-option", "-t", target(spec.Name), option.Key, escapeSemicolon(option.Value))
	}
	if spec.CloseOnExit {
		args = append(args, ";", "set-option", "-w", "-t", target(spec.Name), "remain-on-exit", "off")
	}
	out, err := c.invoke(ctx, true, nil, args...)
	if err != nil {
		return Pane{}, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(firstLine(out)))
	if err != nil {
		return Pane{}, fmt.Errorf("tmux named no process: %q", out)
	}
	return Pane{Name: spec.Name, PID: pid}, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// validName refuses a session name that tmux would change or that its target syntax cannot name: tmux turns
// a colon or a period into an underscore, an empty name is no name, and a name that reads as a session ID
// (`$3`) would be taken for that session.
func validName(name string) error {
	if name == "" || isSessionID(name) || strings.ContainsAny(name, ":.;") || strings.HasPrefix(name, "-") || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return fmt.Errorf("session name %q is not one tmux keeps as it is", name)
	}
	return nil
}

// validSession checks how a caller names a session: by a name, or on the console's own server by an ID. The
// restricted adapter takes names only.
func (s *server) validSession(ref string) error {
	if !s.restricted && isSessionID(ref) {
		return nil
	}
	return validName(ref)
}

// Rename gives a session another name, by the session's name or ID. Clients attached to it stay attached: tmux moves
// them with the session. ErrDuplicate means another session holds the name, and ErrNotFound that the session is gone.
func (c *Console) Rename(ctx context.Context, session, name string) error {
	if err := c.validSession(session); err != nil {
		return err
	}
	if err := validName(name); err != nil {
		return err
	}
	_, err := c.run(ctx, "rename-session", "-t", sessionTarget(session), name)
	return err
}

// Pane reads one pane. A dead pane has no process ID any more, which is no loss, because
// nothing may be signaled through one.
//
// tmux marks a pane dead when its terminal closes, and learns how the process ended only when it
// reaps the process on SIGCHLD, so a dead pane can name no code and no signal yet. A tmux built with
// libutempter, as Debian and Ubuntu build it, ignores SIGCHLD while it records a pane's start or end,
// and a process that ends then stays unreaped until another child of the server ends. A read that
// finds no status starts such a child, a job that does nothing, and asks again. A status it never
// learns is a read that did not finish, never a clean end.
func (c *Console) Pane(ctx context.Context, name string) (Pane, error) {
	deadline := time.Now().Add(statusWait)
	for {
		pane, known, err := c.readPane(ctx, name)
		if err != nil || known {
			return pane, err
		}
		if time.Now().After(deadline) {
			return Pane{}, fmt.Errorf("tmux has not learned how the process in pane %s ended", name)
		}
		if _, err := c.run(ctx, "run-shell", "-b", "true"); err != nil {
			return Pane{}, err
		}
		select {
		case <-ctx.Done():
			return Pane{}, ctx.Err()
		case <-time.After(statusPoll):
		}
	}
}

// readPane is one read. It is not known only when the pane is dead and names no code and no signal.
func (c *Console) readPane(ctx context.Context, name string) (Pane, bool, error) {
	out, err := c.run(ctx, "list-panes", "-t", target(name), "-F", paneFormat)
	if err != nil {
		return Pane{}, false, err
	}
	return parsePane(name, out)
}

// parsePane reads one line of the paneFormat listing.
func parsePane(name, out string) (Pane, bool, error) {
	fields := strings.Split(strings.TrimRight(out, "\n"), "|")
	if len(fields) != 4 {
		return Pane{}, false, fmt.Errorf("tmux answered %q", out)
	}
	pane := Pane{Name: name, Dead: fields[1] == "1"}
	if !pane.Dead {
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			return Pane{}, false, fmt.Errorf("tmux answered %q", out)
		}
		pane.PID = pid
		return pane, true, nil
	}
	status, signal := fields[2], fields[3]
	switch {
	case signal != "" && signal != "0":
		pane.Exit.Signal = signalNames[signal]
		if pane.Exit.Signal == "" {
			pane.Exit.Signal = Signal(signal)
		}
	case status != "":
		code, err := strconv.Atoi(status)
		if err != nil {
			return Pane{}, false, fmt.Errorf("tmux answered %q", out)
		}
		pane.Exit.Code = code
	default:
		return Pane{}, false, nil
	}
	return pane, true, nil
}

// Capture returns the visible screen of a session's pane as text.
func (c *Console) Capture(ctx context.Context, name string) (string, error) {
	return c.capture(ctx, target(name))
}

// Screen returns the visible screen with its colour and emphasis, for the pane view.
func (c *Console) Screen(ctx context.Context, name string) (string, error) {
	return c.screen(ctx, target(name))
}

// Tail returns the last lines of text of a session's pane: the screen with the scrollback above it, without
// its trailing blank lines. It is what a failed launch reports as `screen_tail`. A dead pane needs it, because
// tmux 3.8 prints "Pane is dead" over the pane when its process ends, which scrolls the process's last output
// into the history, where the visible screen no longer shows it. -J joins the lines tmux wrapped at the pane's
// width, so a token that wrapped is one string for redaction (security.md, "Secrets in data"); lines the program
// itself broke stay broken.
func (c *Console) Tail(ctx context.Context, name string, lines int) (string, error) {
	if lines < 1 {
		return "", fmt.Errorf("a tail asks for at least one line, not %d", lines)
	}
	out, err := c.run(ctx, "capture-pane", "-p", "-J", "-S", strconv.Itoa(-lines), "-t", target(name))
	if err != nil {
		return "", err
	}
	all := strings.Split(strings.TrimRight(out, " \n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n"), nil
}

// History reads the newest lines of a session's scrollback, and the size and limit of its history.
func (c *Console) History(ctx context.Context, name string, lines int) (Scrollback, error) {
	return c.history(ctx, target(name), lines)
}

// Keys sends named keys, such as Down or Enter, or key chords in tmux's own names (C-c, M-x).
func (c *Console) Keys(ctx context.Context, name string, keys ...string) error {
	return c.keys(ctx, target(name), keys...)
}

// Clients counts the clients attached to a session, which is how many viewers see it now.
func (c *Console) Clients(ctx context.Context, name string) (int, error) {
	return c.clients(ctx, target(name))
}

// ListPanes lists every pane of the server, with the session options that make a managed session
// recognizable. ErrNotFound means no server runs.
func (c *Console) ListPanes(ctx context.Context) ([]PaneInfo, error) { return c.listPanes(ctx) }

// WindowSize reads the size of the current window of a session, by the session's name or ID.
func (c *Console) WindowSize(ctx context.Context, name string) (cols, rows int, err error) {
	if err := c.validSession(name); err != nil {
		return 0, 0, err
	}
	return c.windowSize(ctx, target(name))
}

// ListSessions lists every session of the server. ErrNotFound means no server runs.
func (c *Console) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	return c.listSessions(ctx)
}

// SessionOption reads a user option of a session, such as @lab_launch. An option that is not set reads as "".
func (c *Console) SessionOption(ctx context.Context, name, key string) (string, error) {
	if !validOptionKey(key) {
		return "", fmt.Errorf("session option %q is not an @ name", key)
	}
	out, err := c.run(ctx, "show-options", "-q", "-v", "-t", target(name), key)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\n"), nil
}

// Type sends literal text. Text a session wrote can hold an escape or another control byte, which a program
// in the pane would read as keys, so only line feeds and tabs are sent: a CRLF becomes a line feed, and every
// other control character, a lone carriage return among them, is dropped. A short text is typed as keys, and
// a trailing semicolon is sent escaped, as Keys sends one. A long one goes through a tmux paste buffer, which
// is fed on standard input and so has no length limit, and is written to the pane in one piece, so nothing
// interleaves with it. The paste is bracketed when the program in the pane asked for that, and a newline in
// the text then stays part of the text instead of submitting it. Line feeds stay line feeds (paste-buffer
// -r); tmux would otherwise turn each into a carriage return.
func (c *Console) Type(ctx context.Context, name, text string) error {
	text = printable(text)
	if len(text) <= PasteThreshold {
		return c.typeKeys(ctx, target(name), text)
	}
	return c.paste(ctx, name, text)
}

// cleanupLimit bounds the removal of a buffer a failed paste may have left behind.
const cleanupLimit = 2 * time.Second

// paste loads the text into a buffer of its own and pastes it, deleting the buffer. A buffer a failed
// call may have left is deleted, so no named buffer outlives the call.
func (c *Console) paste(ctx context.Context, name, text string) error {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	buffer := "lab-" + hex.EncodeToString(random[:])
	if _, err := c.invoke(ctx, false, strings.NewReader(text), "load-buffer", "-b", buffer, "-"); err != nil {
		c.discard(ctx, buffer)
		return err
	}
	if _, err := c.run(ctx, "paste-buffer", "-p", "-r", "-d", "-b", buffer, "-t", target(name)); err != nil {
		c.discard(ctx, buffer)
		return err
	}
	return nil
}

// discard deletes a buffer, and ignores a buffer that is not there, which is the usual case.
func (c *Console) discard(ctx context.Context, buffer string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupLimit)
	defer cancel()
	_, _ = c.run(ctx, "delete-buffer", "-b", buffer)
}

// Buffers lists the server's paste buffers, which is how a test checks that a paste left none behind.
func (c *Console) Buffers(ctx context.Context) ([]string, error) {
	out, err := c.run(ctx, "list-buffers", "-F", "#{buffer_name}")
	if err != nil {
		return nil, err
	}
	var buffers []string
	for line := range strings.SplitSeq(out, "\n") {
		if line != "" {
			buffers = append(buffers, line)
		}
	}
	return buffers, nil
}

// Signal sends a signal to the exact process a session's pane runs now. A pane whose process ended
// holds nothing to signal, because its ID may already name another process.
func (c *Console) Signal(ctx context.Context, name string, signal Signal) error {
	number, ok := signalNumbers[signal]
	if !ok {
		return fmt.Errorf("no such signal: %s", signal)
	}
	pane, err := c.Pane(ctx, name)
	if err != nil {
		return err
	}
	if pane.Dead {
		return nil
	}
	if err := syscall.Kill(pane.PID, number); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// HasSession says whether the server holds a session of this name or ID. No server running holds none.
func (c *Console) HasSession(ctx context.Context, name string) (bool, error) {
	if err := c.validSession(name); err != nil {
		return false, err
	}
	_, err := c.run(ctx, "has-session", "-t", sessionTarget(name))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrNotFound):
		return false, nil
	}
	return false, err
}

// Close removes a session and ends its process. A session that is not there is not an error, because a
// stop is safe to repeat. A last session's end takes the server with it.
func (c *Console) Close(ctx context.Context, name string) error {
	_, err := c.run(ctx, "kill-session", "-t", sessionTarget(name))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// KillServer ends the server and every session on it. atcd never calls it in service, because a restart of atcd or of
// the console must kill no agent session; it is for tests and for tearing a disposable server down. A
// server that is not there is not an error.
func (c *Console) KillServer(ctx context.Context) error {
	_, err := c.run(ctx, "kill-server")
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
