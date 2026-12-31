package delivery

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/testwait"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// shortDir is a directory with a short path: a Unix socket path is at most 103 bytes.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// listener is a fake Claude Code session's messaging socket: a real Unix socket that keeps every line it is
// written, and whether the writer closed the connection afterwards.
type listener struct {
	path string
	ln   net.Listener
	got  chan string
	// closed receives one value for each connection the peer closed.
	closed chan bool
}

func listenOn(t *testing.T, dir, name string) *listener {
	t.Helper()
	path := filepath.Join(dir, name)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	l := &listener{path: path, ln: ln, got: make(chan string, 16), closed: make(chan bool, 16)}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				reader := bufio.NewReader(conn)
				line, err := reader.ReadString('\n')
				if err != nil {
					l.closed <- false
					return
				}
				l.got <- line
				// The writer closes the connection when it has written the line: the rest is the end of the stream.
				_, rest := reader.ReadByte()
				l.closed <- errors.Is(rest, io.EOF)
			}()
		}
	}()
	return l
}

func (l *listener) line(t *testing.T) string {
	t.Helper()
	select {
	case line := <-l.got:
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was written to the socket")
		return ""
	}
}

const sample = "[atc message 01JF4000000000000000000001 from coordinator:ropeshift (Codex on alpha) · kind instruction · thread 01JF4000000000000000000001]\n" +
	"Reply with: atc send --reply 01JF4000000000000000000001 \"<text>\"  (or the atc_send tool with reply_to)\n\n" +
	"Review <PR 12> & say \"ok\"\nline two\twith a tab"

// Route 1 connects, writes one line of the shape Claude Code reads, and closes.
func TestViaSocketWritesOneLineAndCloses(t *testing.T) {
	dir := shortDir(t)
	l := listenOn(t, dir, "207.sock")
	if err := viaSocket(t.Context(), dialUnix, l.path, sample); err != nil {
		t.Fatal(err)
	}
	line := l.line(t)
	if !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 {
		t.Fatalf("what was written is not one line: %q", line)
	}
	var got struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("the line is no JSON: %v\n%s", err, line)
	}
	if got.Type != "user" || got.Message.Role != "user" || got.Message.Content != sample {
		t.Fatalf("line = %+v", got)
	}
	select {
	case ended := <-l.closed:
		if !ended {
			t.Error("the connection was not closed after the line")
		}
	case <-time.After(5 * time.Second):
		t.Error("the connection stayed open")
	}
}

// The line of messaging.md, byte for byte: the keys in that order, no auth line, no sender fields, and the text
// as it is (a < is not escaped).
func TestSocketLineIsTheLineOfTheSpec(t *testing.T) {
	line, err := SocketLine("a <b> & c\nd")
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"type":"user","message":{"role":"user","content":"a <b> & c\nd"}}` + "\n"
	if string(line) != want {
		t.Fatalf("line = %q, want %q", line, want)
	}
}

func TestSocketLineIsOneLineWhateverTheText(t *testing.T) {
	for _, text := range []string{"plain", "two\nlines", "tab\tand \"quotes\" and \\ and   and ·", strings.Repeat("é", 4096)} {
		line, err := SocketLine(text)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(line), "\n") != 1 || !strings.HasSuffix(string(line), "}}\n") {
			t.Errorf("the line of %q is not one line: %q", text, line)
		}
		var got struct {
			Message struct{ Content string } `json:"message"`
		}
		if err := json.Unmarshal(line, &got); err != nil || got.Message.Content != text {
			t.Errorf("the line of %q reads back as %q (%v)", text, got.Message.Content, err)
		}
	}
}

// A path that is no socket of this user's is never written to.
func TestViaSocketRefusesWhatIsNoSocket(t *testing.T) {
	dir := shortDir(t)
	file := filepath.Join(dir, "plain")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dead := listenOn(t, dir, "dead.sock")
	_ = dead.ln.Close() // the file stays, as a socket of a process that died does
	for name, path := range map[string]string{"a regular file": file, "no file": filepath.Join(dir, "none"), "a dead socket": dead.path} {
		if err := viaSocket(t.Context(), dialUnix, path, sample); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// What it says of a failure never repeats the message.
	err := viaSocket(t.Context(), dialUnix, file, sample)
	if err == nil || strings.Contains(err.Error(), "Review") {
		t.Errorf("error = %v", err)
	}
}

// Route 3 types the text with send-keys, then presses Enter, into a pane of real tmux, and only when the session is
// idle. The server is on a socket of the test's own, and nothing else of the machine is touched.
func TestViaTmuxTypesIntoAnIdlePaneOnly(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed: this test runs against real tmux")
	}
	dir := shortDir(t)
	socket, out, script := filepath.Join(dir, "tmux.sock"), filepath.Join(dir, "typed"), filepath.Join(dir, "idle.sh")
	// The fake idle program reads lines from its terminal, as a session waiting for input does, and writes each to
	// a file.
	const program = "#!/bin/sh\nwhile IFS= read -r line; do printf '%s\\n' \"$line\" >> \"$1\"; done\n"
	if err := os.WriteFile(script, []byte(program), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-S", socket}, args...)...)
		cmd.Env = append(os.Environ(), "TMUX=", "TMUX_PANE=")
		got, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %s: %v\n%s", strings.Join(args, " "), err, got)
		}
		return strings.TrimSpace(string(got))
	}
	tmuxtest.Own(t, socket)
	run("new-session", "-d", "-s", "idle", "-x", "200", "-y", "50", "sh "+script+" "+out)

	target := run("list-panes", "-t", "idle:", "-F", "#{session_name}:#{window_id}.#{pane_id}")

	typer, err := observerFor("")(socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := viaTmux(t.Context(), typer, target, sample, false); !errors.Is(err, errBusy) {
		t.Fatalf("a session that is not idle: %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("text was typed into a session that is not idle")
	}

	// The text has a line of 150 characters and a tab: the terminal of a fake program that reads lines takes it all.
	// The program reads exactly this text: had the refused call typed anything, it would stand before it on the line.
	text := strings.ReplaceAll(sample, "\t", " ")
	if err := viaTmux(t.Context(), typer, target, text, true); err != nil {
		t.Fatal(err)
	}
	want := text + "\n"
	var got []byte
	if !testwait.Until(10*time.Second, 20*time.Millisecond, func() bool { got, _ = os.ReadFile(out); return string(got) == want }) {
		t.Fatalf("the program read\n%q\nwant\n%q", got, want)
	}
}

// Route 3 refuses a pane that cannot be typed into, and says so without the text.
func TestViaTmuxReportsAServerThatIsNotThere(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	typer, err := observerFor("")(filepath.Join(shortDir(t), "none.sock"))
	if err != nil {
		t.Fatal(err)
	}
	err = viaTmux(t.Context(), typer, "x:@1.%1", sample, true)
	if err == nil || strings.Contains(err.Error(), "Review") {
		t.Fatalf("error = %v", err)
	}
}

// fakeCodex writes an executable that records its arguments, one NUL-terminated each, beside itself.
func fakeCodex(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "codex")
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$(dirname \"$0\")/args\"\n" + body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func recordedArgs(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
}

// `codex queue --thread <id> --message <text>`: the text is one argument, and no shell reads it.
func TestQueueCodexPassesTheTextAsOneArgument(t *testing.T) {
	dir := shortDir(t)
	codex := fakeCodex(t, dir, "")
	const thread = "a8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0"
	text := sample + "\n$(touch " + filepath.Join(dir, "pwned") + ") `touch " + filepath.Join(dir, "pwned2") + "` ; rm -rf /"
	if err := queueCodex(t.Context(), codex, thread, text); err != nil {
		t.Fatal(err)
	}
	args := recordedArgs(t, dir)
	if len(args) != 5 || args[0] != "queue" || args[1] != "--thread" || args[2] != thread || args[3] != "--message" || args[4] != text {
		t.Fatalf("arguments = %q", args)
	}
	for _, marker := range []string{"pwned", "pwned2"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			t.Errorf("a shell ran the text: %s exists", marker)
		}
	}
}

// A failed command says why, and never says the message.
func TestQueueCodexFailureNamesTheStatusAndNotTheText(t *testing.T) {
	dir := shortDir(t)
	codex := fakeCodex(t, dir, "echo 'thread not found' >&2\nexit 3\n")
	err := queueCodex(t.Context(), codex, "a8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0", sample)
	if err == nil || !strings.Contains(err.Error(), "status 3") || !strings.Contains(err.Error(), "thread not found") || strings.Contains(err.Error(), "Review") {
		t.Fatalf("error = %v", err)
	}
	if err := queueCodex(t.Context(), filepath.Join(dir, "missing"), "a8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0", sample); err == nil {
		t.Fatal("a codex that is not there queued a message")
	}
	// What the command prints is read up to a limit.
	loud := fakeCodex(t, shortDir(t), "head -c 100000 /dev/zero | tr '\\0' x >&2\nexit 1\n")
	err = queueCodex(t.Context(), loud, "a8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0", sample)
	if err == nil || len(err.Error()) > queueOutputLimit+200 {
		t.Fatalf("a loud failure's error is %d bytes", len(err.Error()))
	}
}

// busy is what a route says of a session that is not idle.
func TestViaTmuxWithAFakeTyper(t *testing.T) {
	typer := &recordingTyper{}
	if err := viaTmux(context.Background(), typer, "w:@1.%1", "hello", true); err != nil {
		t.Fatal(err)
	}
	if len(typer.calls) != 2 || typer.calls[0] != "type w:@1.%1 hello" || typer.calls[1] != "keys w:@1.%1 Enter" {
		t.Fatalf("calls = %q: the text is typed, and Enter is a key of its own", typer.calls)
	}
	typer = &recordingTyper{failType: true}
	if err := viaTmux(context.Background(), typer, "w:@1.%1", "hello", true); err == nil || len(typer.calls) != 1 {
		t.Fatalf("a failed typing: %v %q", err, typer.calls)
	}
}

type recordingTyper struct {
	calls    []string
	failType bool
}

func (r *recordingTyper) Type(_ context.Context, target, text string) error {
	r.calls = append(r.calls, "type "+target+" "+text)
	if r.failType {
		return errors.New("no pane")
	}
	return nil
}

func (r *recordingTyper) Keys(_ context.Context, target string, keys ...string) error {
	r.calls = append(r.calls, "keys "+target+" "+strings.Join(keys, " "))
	return nil
}

func (r *recordingTyper) Screen(context.Context, string) (string, error) { return "❯ ", nil }

func (r *recordingTyper) ListPanes(context.Context) ([]tmux.PaneInfo, error) { return nil, nil }

// Route 3 against real tmux: unsent text in a recognized input is never joined by a message. The fake program
// reads lines after a ❯ prompt, so typed text sits in its terminal's line until Enter; a message typed after a
// draft would be read as one line with it.
func TestViaTmuxWaitsForUnsentInputInRealTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed: this test runs against real tmux")
	}
	dir := shortDir(t)
	socket, out, script := filepath.Join(dir, "tmux.sock"), filepath.Join(dir, "typed"), filepath.Join(dir, "prompt.sh")
	const program = "#!/bin/sh\nprintf '❯ '\nwhile IFS= read -r line; do printf '%s\\n' \"$line\" >> \"$1\"; printf '❯ '; done\n"
	if err := os.WriteFile(script, []byte(program), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-S", socket}, args...)...)
		cmd.Env = append(os.Environ(), "TMUX=", "TMUX_PANE=")
		got, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %s: %v\n%s", strings.Join(args, " "), err, got)
		}
		return strings.TrimSpace(string(got))
	}
	tmuxtest.Own(t, socket)
	run("new-session", "-d", "-s", "idle", "-x", "120", "-y", "20", "sh "+script+" "+out)
	target := run("list-panes", "-t", "idle:", "-F", "#{session_name}:#{window_id}.#{pane_id}")
	typer, err := observerFor("")(socket)
	if err != nil {
		t.Fatal(err)
	}
	screenHas := func(want string) func() bool {
		return func() bool {
			screen, err := typer.Screen(t.Context(), target)
			return err == nil && strings.Contains(screen, want)
		}
	}
	waitFor := func(what string, condition func() bool) {
		t.Helper()
		if !testwait.Until(10*time.Second, 20*time.Millisecond, condition) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	waitFor("the prompt", screenHas("❯"))
	if err := typer.Type(t.Context(), target, "owner draft"); err != nil {
		t.Fatal(err)
	}
	waitFor("the draft", screenHas("❯ owner draft"))
	if err := viaTmux(t.Context(), typer, target, "hello from alpha", true); !errors.Is(err, errInputNotEmpty) || !errors.Is(err, errBusy) {
		t.Fatalf("a draft in the input: %v", err)
	}
	if screen, _ := typer.Screen(t.Context(), target); strings.Contains(screen, "hello") {
		t.Fatalf("the message was typed after the draft:\n%s", screen)
	}
	// The owner sends the draft; the message then goes in on its own line.
	if err := typer.Keys(t.Context(), target, "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor("the draft to be read", func() bool { got, _ := os.ReadFile(out); return string(got) == "owner draft\n" })
	waitFor("an empty prompt", func() bool {
		screen, err := typer.Screen(t.Context(), target)
		return err == nil && tmux.EmptyCommandPrompt(screen)
	})
	if err := viaTmux(t.Context(), typer, target, "hello from alpha", true); err != nil {
		t.Fatal(err)
	}
	waitFor("the message", func() bool { got, _ := os.ReadFile(out); return string(got) == "owner draft\nhello from alpha\n" })
}

// screenTyper is a recordingTyper whose pane shows a given screen.
type screenTyper struct {
	recordingTyper
	screen string
}

func (s *screenTyper) Screen(context.Context, string) (string, error) { return s.screen, nil }

// A composer scrolled past its frame (Claude Code's "↑ N more") holds text the route cannot read whole: the message
// waits, as for any unsent input, and nothing is typed after that text.
func TestViaTmuxWaitsForAScrolledComposer(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "tmux", "testdata", "command-prompts", "claude-2.1.353-real-scrolled-command.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	typer := &screenTyper{screen: string(raw)}
	if err := viaTmux(t.Context(), typer, "w:@1.%1", "hello", true); !errors.Is(err, errInputNotEmpty) || len(typer.calls) != 0 {
		t.Fatalf("a scrolled draft: %v %q", err, typer.calls)
	}
}
