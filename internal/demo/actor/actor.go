// Package actor is the fake agent of the demo (demo.md, "Agent actors"). One executable plays four parts, picked by
// the name it was started under: atc-demo-claude and atc-demo-codex stand for the two provider CLIs, atc-demo-bd
// answers the read-only Beads queries of the Work view, and atc-demo-shell is the shell of a machine terminal.
//
// An actor starts no real agent, reads no credential and sends nothing anywhere but to its own machine's atcd and
// to the demo's director, both on Unix sockets under the demo's directory. What it prints is invented. The
// director tells it what to show and what to do, so that the demo's story is the director's alone; the actor only
// renders, calls atcd's local socket as the session it is, and hands back what is typed into it.
//
// The names never contain "claude" or "codex" as a whole word on purpose: session discovery recognizes a process by
// those names (session-discovery.md, "Process identification"), and a real atcd on the same host must not take an
// actor for an agent.
package actor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The executables of the demo, each a link to the binary that holds this package.
const (
	NameClaude = "atc-demo-claude"
	NameCodex  = "atc-demo-codex"
	NameBd     = "atc-demo-bd"
	NameShell  = "atc-demo-shell"
)

// Names are every name an actor answers to.
var Names = []string{NameClaude, NameCodex, NameBd, NameShell}

// The variables an actor reads. The demo writes them into each machine's atcd env file, so that a launched session
// has them (terminal.md, "Environment", step 4).
const (
	// EnvDirector is the director's socket.
	EnvDirector = "ATC_DEMO_DIRECTOR"
	// EnvSocket is the socket of the machine's atcd.
	EnvSocket = "ATC_DEMO_ATCD_SOCKET"
	// EnvMachine is the invented machine the actor runs on, for the shell's prompt.
	EnvMachine = "ATC_DEMO_MACHINE"
)

// Is reports whether a program started under name is an actor.
func Is(name string) bool {
	base := filepath.Base(name)
	for _, n := range Names {
		if base == n {
			return true
		}
	}
	return false
}

// Main runs the actor that name stands for and returns its exit status.
func Main(name string, args []string) int {
	switch filepath.Base(name) {
	case NameBd:
		return bdMain(args, os.Stdout, os.Stderr)
	case NameShell:
		return shellMain(os.Stdin, os.Stdout)
	case NameClaude:
		return agentMain("claude", args)
	case NameCodex:
		return agentMain("codex", args)
	}
	fmt.Fprintf(os.Stderr, "%s: not a demo actor\n", name)
	return 2
}

// Version is what an actor's `--version` prints for each provider: invented versions, which atcd's untested-version
// warning ignores because the demo's discovery is its own.
var Version = map[string]string{"claude": "2.4.18 (Claude Code)", "codex": "codex-cli 0.191.0"}

func agentMain(provider string, args []string) int {
	switch {
	case len(args) == 1 && args[0] == "--version":
		fmt.Println(Version[provider])
		return 0
	case len(args) == 2 && (args[0] == "auth" || args[0] == "login") && args[1] == "status":
		return 0
	case provider == "codex" && len(args) > 0 && args[0] == "queue":
		return queueMain(args[1:])
	}
	a, err := newAgent(provider, args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "demo actor: %v\n", err)
		return 1
	}
	return a.run()
}

// queueMain is `codex queue --thread <id> --message <text>`, which atcd runs to deliver a message to a Codex session
// (messaging.md, "Codex"). It hands the message to the director, which passes it to the actor of the thread.
func queueMain(args []string) int {
	var thread, message string
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--thread":
			thread = args[i+1]
		case "--message":
			message = args[i+1]
		}
	}
	if thread == "" || message == "" {
		fmt.Fprintln(os.Stderr, "usage: codex queue --thread <id> --message <text>")
		return 2
	}
	d := newDirectorClient(os.Getenv(EnvDirector))
	if err := d.post(context.Background(), "/actor/queue", Queued{Thread: thread, Message: message}, nil); err != nil {
		fmt.Fprintf(os.Stderr, "queue: %v\n", err)
		return 1
	}
	fmt.Println("queued")
	return 0
}

// agent is a running fake agent: a pane, a script from the director, and the files a provider writes that atcd reads
// to see a message admitted.
type agent struct {
	provider  string
	args      []string
	lane      string
	gen       string
	sessionID string
	cwd       string
	home      string

	out      *screen
	director *directorClient
	atcd     *atcdClient

	transcript string // a Claude transcript, or a Codex rollout
	lock       *os.File
}

func newAgent(provider string, args []string) (*agent, error) {
	cwd, _ := os.Getwd()
	home := os.Getenv("HOME")
	a := &agent{
		provider: provider, args: args, cwd: cwd, home: home,
		lane: os.Getenv("ATC_LANE_ID"), gen: os.Getenv("ATC_GENERATION"),
		director: newDirectorClient(os.Getenv(EnvDirector)),
		atcd:     newAtcdClient(os.Getenv(EnvSocket)),
	}
	a.out = newScreen(os.Stdout, provider)
	switch provider {
	case "claude":
		a.sessionID = flagValue(args, "--session-id")
		if a.sessionID == "" {
			a.sessionID = flagValue(args, "--resume")
		}
		if a.sessionID == "" {
			return nil, fmt.Errorf("a demo Claude session needs --session-id")
		}
		a.transcript = claudeTranscript(home, cwd, a.sessionID)
	case "codex":
		a.sessionID = ThreadOf(a.lane)
		codexHome := os.Getenv("CODEX_HOME")
		if codexHome == "" {
			codexHome = filepath.Join(home, ".codex")
		}
		var err error
		if a.transcript, a.lock, err = holdCodexThread(codexHome, cwd, a.sessionID, time.Now()); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// run shows the opening screen, then plays what the director sends until the director says to exit or the process
// is told to stop.
func (a *agent) run() int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-stop
		cancel()
	}()

	// The pane shows what the actor draws, not the terminal's echo of what is typed.
	noEcho := exec.Command("stty", "-echo")
	noEcho.Stdin = os.Stdin
	_ = noEcho.Run()
	a.out.banner(a.cwd, flagValue(a.args, "--model"), flagValue(a.args, "--name"))
	if prompt := lastArgument(a.args); prompt != "" {
		a.out.userPrompt(firstLine(prompt))
	}
	a.out.idle()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.readInput(ctx)
	}()
	code := a.play(ctx)
	cancel()
	if a.lock != nil {
		_ = a.lock.Close()
	}
	return code
}

// play long-polls the director for the actor's next steps and runs them.
func (a *agent) play(ctx context.Context) int {
	hello := Hello{Lane: a.lane, Generation: a.gen, Provider: a.provider, SessionID: a.sessionID, PID: os.Getpid(), CWD: a.cwd}
	for ctx.Err() == nil {
		var steps []Step
		if err := a.director.post(ctx, "/actor/next", hello, &steps); err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		for _, step := range steps {
			if code, done := a.do(ctx, step); done {
				return code
			}
		}
	}
	return 0
}

// do runs one step, and says whether the actor is to exit, with which status.
func (a *agent) do(ctx context.Context, s Step) (int, bool) {
	switch s.Op {
	case OpPrint:
		a.out.lines(s.Text)
	case OpUser:
		a.out.userPrompt(s.Text)
	case OpTool:
		a.out.tool(s.Title, s.Text)
	case OpSay:
		a.out.say(s.Text)
	case OpDiff:
		a.out.diff(s.Title, s.Text)
	case OpWork:
		a.out.spin(ctx, s.Text, time.Duration(s.Millis)*time.Millisecond)
	case OpIdle:
		a.out.idle()
	case OpClear:
		a.out.clear()
	case OpAdmit:
		a.admit(s.Text)
	case OpCall:
		result := a.call(ctx, s)
		_ = a.director.post(ctx, "/actor/result", result, nil)
	case OpExit:
		a.out.lines(s.Text)
		return s.Code, true
	}
	return 0, false
}

// readInput hands what is typed into the pane to the director, shows it, and writes the record that tells atcd the
// session took it: a user record in the Claude transcript, or the UserMessage item of a Codex rollout (messaging.md,
// "Admission"). Lines that arrive together, as a message typed by atcd does, are one input.
func (a *agent) readInput(ctx context.Context) {
	lines := make(chan string)
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		for scanner.Scan() {
			lines <- strings.TrimRight(scanner.Text(), "\r")
		}
		close(lines)
	}()
	for {
		var block []string
		select {
		case <-ctx.Done():
			return
		case line, ok := <-lines:
			if !ok {
				<-ctx.Done()
				return
			}
			block = append(block, line)
		}
		for more := true; more; {
			select {
			case line, ok := <-lines:
				if !ok {
					more = false
					break
				}
				block = append(block, line)
			case <-time.After(250 * time.Millisecond):
				more = false
			}
		}
		text := strings.TrimSpace(strings.Join(block, "\n"))
		if text == "" {
			continue
		}
		a.admit(text)
		_ = a.director.post(ctx, "/actor/input", Input{Lane: a.lane, Text: text}, nil)
	}
}

// admit shows a message the session received and records it as its provider would.
func (a *agent) admit(text string) {
	a.out.message(text)
	switch a.provider {
	case "claude":
		appendJSONL(a.transcript, map[string]any{
			"type": "user", "sessionId": a.sessionID, "cwd": a.cwd, "timestamp": time.Now().UTC().Format(time.RFC3339Nano),
			"message": map[string]any{"role": "user", "content": text},
		})
	case "codex":
		appendJSONL(a.transcript, map[string]any{
			"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "type": "event_msg",
			"payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "UserMessage", "content": []map[string]any{{"type": "text", "text": text}}}},
		})
	}
}

func flagValue(args []string, name string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

// lastArgument is the prompt of a launch: the last argument when it is no flag and no flag's value.
func lastArgument(args []string) string {
	if len(args) == 0 {
		return ""
	}
	last := args[len(args)-1]
	if strings.HasPrefix(last, "-") || (len(args) > 1 && strings.HasPrefix(args[len(args)-2], "--") && !isSwitch(args[len(args)-2])) {
		return ""
	}
	return last
}

// isSwitch is a flag of the launch command that takes no value.
func isSwitch(flag string) bool {
	switch flag {
	case "--dangerously-skip-permissions", "--no-daemon", "--full-auto":
		return true
	}
	return false
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if len(line) > 160 {
		line = line[:157] + "..."
	}
	return line
}

// appendJSONL appends one record to a JSON-lines file, making its directory.
func appendJSONL(path string, record any) {
	if path == "" {
		return
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.Write(append(raw, '\n'))
}

// claudeTranscript is where Claude Code keeps a session's transcript: the working directory, with every character
// that is not a letter or a digit made a hyphen, under ~/.claude/projects.
func claudeTranscript(home, cwd, sessionID string) string {
	var b strings.Builder
	for _, r := range cwd {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return filepath.Join(home, ".claude", "projects", b.String(), sessionID+".jsonl")
}

// holdCodexThread does what Codex does at the start of a thread, as the fake CLI of atcd's terminal tests does
// (internal/daemon/terminal/testdata/fakecli): it takes the thread-writer lock and writes the first line of the
// rollout, where atcd's launch looks for them to bind the thread. The lock stays open while the actor runs.
func holdCodexThread(codexHome, cwd, thread string, now time.Time) (rollout string, lock *os.File, err error) {
	now = now.UTC()
	dir := filepath.Join(codexHome, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	rollout = filepath.Join(dir, "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+thread+".jsonl")
	locks := filepath.Join(codexHome, "thread-writer-locks")
	if err := os.MkdirAll(locks, 0o700); err != nil {
		return "", nil, err
	}
	if lock, err = os.OpenFile(filepath.Join(locks, thread+".lock"), os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return "", nil, err
	}
	appendJSONL(rollout, map[string]any{
		"timestamp": now.Format(time.RFC3339Nano), "type": "session_meta",
		"payload": map[string]any{"id": thread, "cwd": cwd, "timestamp": now.Format(time.RFC3339Nano), "originator": "atc-demo", "cli_version": "0.191.0"},
	})
	return rollout, lock, nil
}
