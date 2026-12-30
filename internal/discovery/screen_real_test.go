package discovery_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// screenReplayAgent is a fake provider in a real disposable tmux pane. Its input
// selects a test-owned captured screen; it never starts a real provider CLI.
func screenReplayAgent() {
	if path := os.Getenv("ATC_FAKE_CODEX_LOCK"); path != "" {
		lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			os.Exit(1)
		}
		defer lock.Close()
	}
	fmt.Print("screen replay ready\n")
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		data, err := os.ReadFile(scanner.Text())
		if err != nil {
			os.Exit(1)
		}
		fmt.Print("\x1b[2J\x1b[H" + string(data))
	}
}

func TestRealTmuxScreenStateFallback(t *testing.T) {
	for _, provider := range []string{protocol.ProviderClaude, protocol.ProviderCodex} {
		t.Run(provider, func(t *testing.T) {
			env := newTmuxEnv(t)
			home := t.TempDir()
			agent := filepath.Join(env.base, "bin", provider)
			copyExecutable(t, agent)
			id := "11111111-2222-4333-8444-555555555555"
			lock := filepath.Join(home, ".codex", "thread-writer-locks", id+".lock")
			mustMkdir(t, filepath.Dir(lock))
			env.tmux("labtest", "new-session", "-d", "-s", "example-worker", "-x", "200", "-y", "50", "env", "HOME="+home, fakeAgentEnv+"=screen-replay", "ATC_FAKE_CODEX_LOCK="+lock, agent, "--no-daemon")
			pid, err := strconv.Atoi(env.output("labtest", "list-panes", "-a", "-F", "#{pane_pid}"))
			if err != nil {
				t.Fatal(err)
			}
			waitScreen := func(fragment string) {
				t.Helper()
				deadline := time.NewTimer(15 * time.Second)
				defer deadline.Stop()
				tick := time.NewTicker(20 * time.Millisecond)
				defer tick.Stop()
				for {
					if strings.Contains(env.output("labtest", "capture-pane", "-p", "-t", "example-worker"), fragment) {
						return
					}
					select {
					case <-deadline.C:
						t.Fatalf("screen never showed %q", fragment)
					case <-tick.C:
					}
				}
			}
			waitScreen("screen replay ready")
			table, err := proc.System().Table(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			owner, ok := table.Get(pid)
			if !ok || owner.Comm != provider {
				t.Fatalf("owner=%+v", owner)
			}
			target := env.output("labtest", "list-panes", "-a", "-F", "#{session_name}:#{window_id}.#{pane_id}")
			var rollout string
			if provider == protocol.ProviderClaude {
				registryFor(t, home, owner, id, "/tmp/example", "busy", target)
			} else {
				rollout = filepath.Join(home, ".codex", "sessions", "2025", "11", "08", "rollout-2025-11-08T16-00-00-"+id+".jsonl")
				mustWrite(t, rollout, `{"timestamp":"2025-11-08T16:00:00Z","type":"session_meta","payload":{"id":"`+id+`","cwd":"/tmp/example","source":"cli"}}`+"\n"+`{"timestamp":"2025-11-08T16:01:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"example-turn"}}`+"\n")
			}
			now := time.Now()
			engine, err := discovery.New(discovery.Config{Home: home, TmuxTmpDir: env.base, UID: env.uid, Procs: scoped(pid), Clock: func() time.Time { return now }, CodexVersion: func(_ context.Context, _ proc.Proc) string { return "0.172.0" }})
			if err != nil {
				t.Fatal(err)
			}
			check := func(want string) {
				t.Helper()
				everyEventIsUploadable(t, engine.Step(t.Context()))
				rows := engine.Snapshot().Rows
				if len(rows) != 1 || rows[0].State != want {
					t.Fatalf("rows=%+v, want %s", rows, want)
				}
			}
			show := func(name, view, fragment string) {
				t.Helper()
				path := filepath.Join(env.base, name+".txt")
				mustWrite(t, path, view)
				env.tmux("labtest", "send-keys", "-t", "example-worker", "-l", path)
				env.tmux("labtest", "send-keys", "-t", "example-worker", "Enter")
				waitScreen(fragment)
				now = now.Add(6 * time.Second)
			}
			check(protocol.StateWorking)
			// Real captures of each provider: its idle composer, a permission dialog, and a busy screen whose
			// working status sits above an empty input.
			idle, dialog, dialogText := "claude-2.1.353-default-idle-empty.ansi", "claude-2.1.353-real-dialog-bash.ansi", "Do you want to proceed?"
			busy := promptCapture(t, "claude-2.1.353-real-busy-tip.ansi")
			fragment := "shift+tab to cycle"
			if provider == protocol.ProviderCodex {
				idle, dialog, dialogText = "codex-0.172.0-real-idle-placeholder.ansi", "codex-0.172.0-real-dialog-command.ansi", "Would you like to run"
				busy = withoutNotice(t, promptCapture(t, "codex-0.172.0-real-busy-empty.ansi"))
				fragment = "Ask Codex"
			}
			show("idle", promptCapture(t, idle), fragment)
			check(protocol.StateWorking)
			now = now.Add(30 * time.Second)
			check(protocol.StateIdle)
			show("dialog", promptCapture(t, dialog), dialogText)
			check(protocol.StateWaitingForInput)
			// An answer reaches the real pane and dismisses the fake dialog.
			show("busy", busy, "esc to interrupt")
			check(protocol.StateWorking)
			now = now.Add(time.Minute)
			check(protocol.StateWorking)
		})
	}
}

// A Claude Code process stopped at a first-run dialog has written no registry file yet: discovery reports it as
// starting, and the dialog on its pane as waiting_for_input with awaiting_dialog until the dialog goes.
func TestRealTmuxFirstRunDialogWaits(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", protocol.ProviderClaude)
	copyExecutable(t, agent)
	env.tmux("labtest", "new-session", "-d", "-s", "example-worker", "-x", "200", "-y", "50", "env", "HOME="+home, fakeAgentEnv+"=screen-replay", agent)
	pid, err := strconv.Atoi(env.output("labtest", "list-panes", "-a", "-F", "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	waitScreen := func(fragment string) {
		t.Helper()
		deadline := time.NewTimer(15 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for !strings.Contains(env.output("labtest", "capture-pane", "-p", "-t", "example-worker"), fragment) {
			select {
			case <-deadline.C:
				t.Fatalf("screen never showed %q", fragment)
			case <-tick.C:
			}
		}
	}
	waitScreen("screen replay ready")
	now := time.Now()
	engine, err := discovery.New(discovery.Config{Home: home, TmuxTmpDir: env.base, UID: env.uid, Procs: scoped(pid), Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	check := func(state, reason string) {
		t.Helper()
		everyEventIsUploadable(t, engine.Step(t.Context()))
		rows := engine.Snapshot().Rows
		if len(rows) != 1 || rows[0].State != state || rows[0].StateReason != reason {
			t.Fatalf("rows=%+v, want %s (%s)", rows, state, reason)
		}
	}
	show := func(name, view, fragment string) {
		t.Helper()
		path := filepath.Join(env.base, name+".txt")
		mustWrite(t, path, view)
		env.tmux("labtest", "send-keys", "-t", "example-worker", "-l", path)
		env.tmux("labtest", "send-keys", "-t", "example-worker", "Enter")
		waitScreen(fragment)
		now = now.Add(6 * time.Second)
	}
	check(protocol.StateStarting, "")
	for _, c := range []struct{ capture, fragment string }{
		{"trust-worktree", "Trust this repository?"},
		{"theme", "Choose the text style"},
		{"login", "Select login method:"},
		{"apikey", "Do you want to use this API key?"},
		{"adddir", "Adding a new directory:"},
		{"mcp", "New MCP server found in this project"},
	} {
		raw, err := os.ReadFile(filepath.Join("..", "tmux", "testdata", "first-run", "claude-2.1.353-"+c.capture+".ansi"))
		if err != nil {
			t.Fatal(err)
		}
		show(c.capture, string(raw), c.fragment)
		check(protocol.StateWaitingForInput, protocol.StateReasonAwaitingDialog)
	}
	// The dialog answered, the screen is Claude Code's prompt: the session is starting again until its registry.
	show("idle", promptCapture(t, "claude-2.1.353-default-idle-empty.ansi"), "shift+tab to cycle")
	check(protocol.StateStarting, "")
}
