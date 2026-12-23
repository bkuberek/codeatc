// Copied from RopeShift internal/adapters/tmux/tmux.go at a830cb4 (Attach, detachGrace).
// Copied from RopeShift internal/ports/terminal.go at a830cb4 (Console, as Terminal).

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
)

// AttachTERM is the TERM of an attached client: xterm.js in the browser is an xterm (terminal.md, "Attach relay").
const AttachTERM = "xterm-256color"

// detachGrace is how long a client the context ended has to restore the person's terminal before it
// is killed, as RopeShift's detachGrace.
const detachGrace = 2 * time.Second

// Terminal is a person's terminal: the streams a client attaches with. A client reads the keyboard and
// draws on the screen itself, so these are a terminal's own descriptors and not a copy of it. RopeShift's
// terminal port takes the local console; atcd gives the slave side of a PTY that the relay holds.
type Terminal struct {
	// TTY is the slave of a PTY. When set, it is the client's standard input, output and error, and its
	// controlling terminal, in a session of its own. Stdin, Stdout and Stderr are then ignored.
	TTY *os.File
	// Stdin, Stdout and Stderr are plain streams, for a caller that has no PTY. tmux refuses a client whose
	// standard input is not a terminal.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// attachCommand builds the client command of an attach: `attach-session -t <session>`, read-only with -r. The
// command is not started. Its Cancel signals the client SIGTERM, and a client that has not ended
// detachGrace later is killed, so a closed browser tab leaves the person's terminal as it found it.
func (s *server) attachCommand(ctx context.Context, session string, readOnly bool) (*exec.Cmd, error) {
	if err := s.validSession(session); err != nil {
		return nil, err
	}
	args := append(s.clientArgs(), "attach-session")
	if readOnly {
		args = append(args, "-r")
	}
	args = append(args, "-t", target(session))
	cmd := exec.CommandContext(ctx, s.binary, args...)
	cmd.Env = setEnv(s.env, "TERM", AttachTERM)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = detachGrace
	return cmd, nil
}

func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	prefix := key + "="
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return append(out, prefix+value)
}

// attach runs a tmux client on a terminal and waits for it. It is the one call that is not bounded by
// commandLimit, because the client is the person's session: it reads their keyboard and draws on their
// screen until they detach. It leaves other clients of the session alone, so a session one person watches
// can be attached by another. When the context ends the client gets SIGTERM, and SIGKILL after detachGrace;
// the context's error is the result then, because the person asked for the end.
func (s *server) attach(ctx context.Context, session string, readOnly bool, term Terminal) error {
	cmd, err := s.attachCommand(ctx, session, readOnly)
	if err != nil {
		return err
	}
	var refused bytes.Buffer
	if term.TTY != nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = term.TTY, term.TTY, term.TTY
		// The client is the session leader of its own, whose controlling terminal is its standard input.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	} else {
		cmd.Stdin, cmd.Stdout = term.Stdin, term.Stdout
		cmd.Stderr = io.Writer(&refused)
		if term.Stderr != nil {
			cmd.Stderr = io.MultiWriter(term.Stderr, &refused)
		}
	}
	err = cmd.Run()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		// A client ended by a signal reports that signal, and the person asked for the end.
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// With a PTY the client's complaint went to the PTY, where it cannot be read, so ask the server instead.
		gone := isAbsent(refused.String()) || (term.TTY != nil && s.sessionGone(ctx, session))
		err = fmt.Errorf("tmux attach-session: %s", strings.TrimSpace(refused.String()))
		if gone {
			err = fmt.Errorf("%w: %w", ErrNotFound, err)
		}
	}
	return err
}

// sessionGone says whether the server answers and holds no session of this name or ID, or no server answers.
func (s *server) sessionGone(ctx context.Context, name string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupLimit)
	defer cancel()
	sessions, err := s.listSessions(ctx)
	if err != nil {
		return errors.Is(err, ErrNotFound)
	}
	for _, session := range sessions {
		if session.Name == name || session.ID == name {
			return false
		}
	}
	return true
}

// AttachCommand returns the client command that attaches to a session, not started, for a caller that
// starts it with a PTY of its own (github.com/creack/pty). It runs `tmux -u -f /dev/null -L codeatc
// attach-session [-r] -t =<name>:`, or `-t $<id>:` for a session given by its ID.
func (c *Console) AttachCommand(ctx context.Context, name string, readOnly bool) (*exec.Cmd, error) {
	return c.attachCommand(ctx, name, readOnly)
}

// Attach connects a terminal to a session and returns when that client ends, which a detach does and so does
// the end of the session. It leaves the session running, and it ends a client the context ends. ErrNotFound
// means the server holds no such session.
func (c *Console) Attach(ctx context.Context, name string, readOnly bool, term Terminal) error {
	return c.attach(ctx, name, readOnly, term)
}
