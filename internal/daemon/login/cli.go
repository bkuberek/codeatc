package login

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// outputLimit bounds what a sign-in keeps of the CLI's output: the newest bytes.
const outputLimit = 64 << 10

// args are the sign-in commands of each provider and method (terminal.md, "Provider sign-in"). No other argument is
// ever passed.
func args(req protocol.LoginRequest) []string {
	switch {
	case req.Provider == protocol.ProviderClaude && req.Method == protocol.LoginMethodConsole:
		return []string{"auth", "login", "--console"}
	case req.Provider == protocol.ProviderClaude:
		return []string{"auth", "login", "--claudeai"}
	}
	return []string{"login", "--device-auth"}
}

// environment is the CLI's (terminal.md, "Provider sign-in"): the agents' environment (agentenv: the base
// variables, the PATH of a launched session and the env file, so the CLI writes the credential root the agents
// read), a terminal type, and a browser that opens nothing. Nothing else of atcd's own environment reaches it: no
// display, no console or atcd setting. A refused env file is an error and nothing runs.
func environment(ctx context.Context, policy agentenv.Policy) ([]string, error) {
	env, err := policy.Environment(ctx)
	if err != nil {
		return nil, err
	}
	env = agentenv.With(env, "TERM", "xterm-256color")
	return agentenv.With(env, "BROWSER", "true"), nil
}

// cli is one run of a provider CLI's sign-in in a private PTY. Its output is kept in memory only, never logged.
type cli struct {
	cmd  *exec.Cmd
	ptmx *os.File

	mu  sync.Mutex
	out []byte
	// trimmed counts the bytes dropped from the front of out, so an offset into the whole output stays an offset
	// after the buffer is trimmed.
	trimmed int
	notify  chan struct{}

	exited   chan struct{}
	exitCode int
	readDone chan struct{}

	killOnce sync.Once
}

// start runs path with the sign-in's arguments in a new PTY, as the leader of its own session and process group.
func start(path, home string, env []string, req protocol.LoginRequest) (*cli, error) {
	cmd := exec.Command(path, args(req)...)
	cmd.Dir = home
	cmd.Env = env
	// StartWithSize makes the child a session leader (Setsid) with the PTY as its controlling terminal, so it leads
	// its own process group, which kill ends whole.
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 1000, Rows: 50})
	if err != nil {
		return nil, err
	}
	c := &cli{cmd: cmd, ptmx: ptmx, notify: make(chan struct{}, 1), exited: make(chan struct{}), readDone: make(chan struct{})}
	go c.read()
	go func() {
		err := cmd.Wait()
		var exit *exec.ExitError
		switch {
		case err == nil:
			c.exitCode = 0
		case errors.As(err, &exit):
			c.exitCode = exit.ExitCode()
		default:
			c.exitCode = -1
		}
		close(c.exited)
	}()
	return c, nil
}

// read keeps the newest outputLimit bytes of the PTY until it closes.
func (c *cli) read() {
	defer close(c.readDone)
	buf := make([]byte, 4096)
	for {
		n, err := c.ptmx.Read(buf)
		if n > 0 {
			c.mu.Lock()
			c.out = append(c.out, buf[:n]...)
			if len(c.out) > outputLimit {
				c.trimmed += len(c.out) - outputLimit
				c.out = append([]byte(nil), c.out[len(c.out)-outputLimit:]...)
			}
			c.mu.Unlock()
			select {
			case c.notify <- struct{}{}:
			default:
			}
		}
		if err != nil {
			// EOF, EIO once the CLI's side closed, or the PTY closed by kill: nothing of it is logged.
			return
		}
	}
}

// output returns the plain text of what the CLI printed so far.
func (c *cli) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return clean(string(c.out))
}

// outputSince returns the plain text of what the CLI printed after its first n raw bytes, n an offset into its whole
// output (size). Bytes trimmed from the buffer since are gone; what is left after n is never text from before it.
func (c *cli) outputSince(n int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := n - c.trimmed
	switch {
	case i < 0:
		i = 0
	case i > len(c.out):
		i = len(c.out)
	}
	return clean(string(c.out[i:]))
}

// size returns how many raw bytes the CLI printed so far, trimmed ones included: an offset for outputSince.
func (c *cli) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.trimmed + len(c.out)
}

// typeCode types the code as text, waits so the CLI reads it as typing, then sends one carriage return. It never
// sends another.
func (c *cli) typeCode(ctx context.Context, code string, pause time.Duration) error {
	if _, err := io.WriteString(c.ptmx, code); err != nil {
		return err
	}
	select {
	case <-time.After(pause):
	case <-ctx.Done():
		return ctx.Err()
	case <-c.exited:
		return errors.New("the CLI ended")
	}
	_, err := io.WriteString(c.ptmx, "\r")
	return err
}

// kill ends the CLI's whole process group and closes the PTY, then waits for the process; it is safe to call
// more than once.
func (c *cli) kill() {
	c.killOnce.Do(func() {
		if c.cmd.Process != nil {
			_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
			_ = c.cmd.Process.Kill()
		}
		<-c.exited
		_ = c.ptmx.Close()
		select {
		case <-c.readDone:
		case <-time.After(2 * time.Second):
		}
	})
}

// settle waits for the output after an exit to be read, briefly, then closes the PTY.
func (c *cli) settle() {
	select {
	case <-c.readDone:
	case <-time.After(500 * time.Millisecond):
	}
	c.kill()
}
