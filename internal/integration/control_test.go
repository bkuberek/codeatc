package integration

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A fake agent is a process of a session, and a session speaks to atcd through the programs it runs: `atc send`
// and `atc mcp` run as its children, and atcd finds the session by walking up from the process at the socket.
// The fake agent therefore runs what the test asks of it, as its own children, so that the test speaks as the
// session without being it.
//
// The test writes one command of JSON to the FIFO that fakeControlEnv names, and the agent runs it.

// command is one thing a fake agent runs.
type command struct {
	// Args is the program and its arguments; Env adds to the agent's environment.
	Args []string `json:"args"`
	Env  []string `json:"env,omitempty"`
	// Stdin is a file to read standard input from, for a program that talks to the test through a FIFO.
	Stdin string `json:"stdin,omitempty"`
	// Out is where standard output and standard error go. The agent writes Out+".exit" with the exit status when
	// the program ends.
	Out string `json:"out"`
}

// serveControl is what the fake agent does with the FIFO: read a command a line, run it in the background, and
// read again, also after the test closed its end.
func serveControl(path string) {
	for {
		fifo, err := os.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			return
		}
		scanner := bufio.NewScanner(fifo)
		scanner.Buffer(make([]byte, 0, 1<<16), 1<<20)
		for scanner.Scan() {
			var c command
			if json.Unmarshal(scanner.Bytes(), &c) == nil && len(c.Args) > 0 {
				go c.run()
			}
		}
		_ = fifo.Close()
	}
}

func (c command) run() {
	out, err := os.Create(c.Out)
	if err != nil {
		return
	}
	defer func() { _ = out.Close() }()
	cmd := exec.Command(c.Args[0], c.Args[1:]...)
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Stdout, cmd.Stderr = out, out
	if c.Stdin != "" {
		in, err := os.Open(c.Stdin)
		if err != nil {
			return
		}
		defer func() { _ = in.Close() }()
		cmd.Stdin = in
	}
	status := 0
	if err := cmd.Run(); err != nil {
		status = -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			status = exit.ExitCode()
		}
	}
	// The status is written to a file of its own and renamed, so that a test that finds it finds all of it.
	_ = os.WriteFile(c.Out+".tmp", []byte(strconv.Itoa(status)), 0o600)
	_ = os.Rename(c.Out+".tmp", c.Out+".exit")
}

// control is the test's end of a fake agent's FIFO.
type control struct {
	t    *testing.T
	path string
	dir  string
	w    *os.File
	seq  int
}

// newControl makes the FIFO a fake agent will read: its path goes in the agent's environment before the agent
// starts.
func newControl(t *testing.T, dir string) *control {
	t.Helper()
	path := filepath.Join(dir, "control")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	c := &control{t: t, path: path, dir: dir}
	t.Cleanup(func() {
		if c.w != nil {
			_ = c.w.Close()
		}
	})
	return c
}

// env is what puts the agent under this control.
func (c *control) env() string { return fakeControlEnv + "=" + c.path }

// start has the agent run a command, and returns where its output will be.
func (c *control) start(stdin string, env []string, args ...string) string {
	c.t.Helper()
	if c.w == nil {
		// Opening a FIFO for writing waits for the reader, which is the agent: it opens it when it starts.
		done := make(chan error, 1)
		go func() {
			w, err := os.OpenFile(c.path, os.O_WRONLY, 0)
			if err == nil {
				c.w = w
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				c.t.Fatal(err)
			}
		case <-time.After(wait):
			c.t.Fatal("the fake agent never opened its control FIFO")
		}
	}
	c.seq++
	out := filepath.Join(c.dir, "out-"+strconv.Itoa(c.seq))
	raw, err := json.Marshal(command{Args: args, Env: env, Stdin: stdin, Out: out})
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.w.Write(append(raw, '\n')); err != nil {
		c.t.Fatal(err)
	}
	return out
}

// result is what a program the agent ran printed and how it ended.
type result struct {
	status int
	output string
}

// run has the agent run a program and waits for it to end.
func (c *control) run(env []string, args ...string) result {
	c.t.Helper()
	out := c.start("", env, args...)
	var status int
	until(c.t, "the program the agent runs to end", func() string {
		raw, err := os.ReadFile(out + ".exit")
		if err != nil {
			return "no exit status yet"
		}
		status, _ = strconv.Atoi(string(bytes.TrimSpace(raw)))
		return ""
	})
	raw, _ := os.ReadFile(out)
	return result{status: status, output: string(raw)}
}

// readOutput returns what a running program has printed so far.
func readOutput(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

// lines splits a program's output.
func lines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}
