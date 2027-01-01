// Command fakecli stands in for the provider CLIs in the tests of atcd's terminal handler. The tests build it once
// and copy it to files named `claude` and `codex`; what it does depends on the name it was started under and on
// the variables of the launch. It starts no real agent and reads no credential.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	os.Exit(fakeCLI(filepath.Base(os.Args[0]), os.Args[1:]))
}

// The behavior of the fake CLI is set by variables that reach it through the env file of the launch.
const (
	// fakeRecordEnv names the file the fake writes what it was started with to.
	fakeRecordEnv = "ATC_FAKE_RECORD"
	// fakeModeEnv is "idle" (the default), "stubborn" (ignores SIGTERM), "exit" (exits at once with status 3),
	// "hookreview" (a fake Codex stops at "Hooks need review" until Escape is pressed, as Codex does with a hook it
	// does not trust), "trust" (a fake Claude Code stops at its trust dialog: Down and Up move the selection, Enter on
	// "Yes" goes on, Enter on "No, exit" or Escape exits with status 1), "theme" (a fake Claude Code stops at its theme
	// picker for good), "automode" (a fake Claude Code stops at "Make auto mode your default permission mode?",
	// selection on "Yes": Down and Up move it and wrap, Enter goes on, printing "auto mode set as the default" after "Yes",
	// and Escape declines; fakeTrustStuckEnv makes Enter on "No" and Escape leave it as it is), "trustauto" (the trust dialog, then the auto mode dialog),
	// "bypass" (the Bypass Permissions warning, selection on "No, exit": Down and Up move it, Enter on "Yes, I accept" goes
	// on, Enter on "No, exit" exits with status 1)
	// or "daemon-child" (starts a stubborn child in a new session, which writes its record to the
	// record file with ".child" appended).
	fakeModeEnv = "ATC_FAKE_MODE"
	// fakeCodexEnv is how a fake Codex shows its thread: "lock" (the writer lock and the rollout, the default),
	// "rollout" (the rollout alone), "two" (two rollouts for the directory, no lock) or "none".
	fakeCodexEnv = "ATC_FAKE_CODEX"
	// fakeReviewDelayEnv is how long a fake Codex in "hookreview" mode shows its composer before the dialog.
	fakeReviewDelayEnv = "ATC_FAKE_REVIEW_DELAY"
	// fakeTrustPathEnv is the folder a fake Claude Code in "trust" mode names, its working directory by default, and
	// fakeTrustRepoEnv the repository it names above it, as Claude Code does for a worktree ("Trust this repository?").
	fakeTrustPathEnv = "ATC_FAKE_TRUST_PATH"
	fakeTrustRepoEnv = "ATC_FAKE_TRUST_REPO"
	// fakeTrustBorderEnv, when set, adds a path row that holds only the box border, below the paths.
	fakeTrustBorderEnv = "ATC_FAKE_TRUST_BORDER"
	// fakeTrustStuckEnv, when set, makes Enter on "Yes" leave the trust dialog as it is, and fakeKeysEnv names a file
	// the fake appends each key it reads to, one name a line, in "trust" and "adddir" modes.
	fakeTrustStuckEnv = "ATC_FAKE_TRUST_STUCK"
	fakeKeysEnv       = "ATC_FAKE_KEYS"
	// fakeKeyDelayEnv, a duration, makes a fake Claude Code in "automode" or "trustauto" mode apply each key it reads on the
	// auto mode offer that long after reading it, as a TUI that stalls under load does, and fakeEscYesEnv makes Escape on
	// the offer take "Yes" (a Claude Code whose Escape did not decline).
	fakeKeyDelayEnv = "ATC_FAKE_KEY_DELAY"
	fakeEscYesEnv   = "ATC_FAKE_ESC_YES"
)

// fakeRecord is what a fake CLI writes of its start.
type fakeRecord struct {
	Name string            `json:"name"`
	Args []string          `json:"args"`
	CWD  string            `json:"cwd"`
	Env  map[string]string `json:"env"`
	PID  int               `json:"pid"`
}

// fakeCLI is the main of the fake CLI, and returns its exit status.
func fakeCLI(name string, args []string) int {
	// The directory it is installed in: the wrapper's (internal/fakeagent), else its own.
	dir := os.Getenv("FAKEAGENT_DIR")
	if dir == "" {
		exe, _ := os.Executable()
		dir = filepath.Dir(exe)
	}
	switch {
	case len(args) == 1 && args[0] == "--version":
		fmt.Printf("%s 9.9.9 (fake)\n", name)
		return 0
	case len(args) == 2 && (args[0] == "auth" || args[0] == "login") && args[1] == "status":
		if _, err := os.Stat(filepath.Join(dir, "signed-out")); err == nil {
			return 1
		}
		return 0
	}

	cwd, _ := os.Getwd()
	record := fakeRecord{Name: name, Args: args, CWD: cwd, Env: map[string]string{}, PID: os.Getpid()}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "ATC_") || strings.HasPrefix(key, "LAB_") || key == "CODEX_HOME" || key == "TMUX" || key == "PATH" || key == "HOME" {
			record.Env[key] = value
		}
	}
	if path := os.Getenv(fakeRecordEnv); path != "" {
		raw, _ := json.Marshal(record)
		_ = os.WriteFile(path, raw, 0o600)
	}

	mode := os.Getenv(fakeModeEnv)
	if mode == "daemon-child" {
		exe, err := os.Executable()
		if err != nil {
			return 1
		}
		cmd := exec.Command(exe)
		cmd.Env = append(os.Environ(), fakeModeEnv+"=stubborn", fakeRecordEnv+"="+os.Getenv(fakeRecordEnv)+".child")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return 1
		}
		go func() { _ = cmd.Wait() }()
	}
	if mode == "nested-codex" && name == "codex" {
		exe, err := os.Executable()
		if err != nil {
			return 1
		}
		cmd := exec.Command("bash", "-lc", "exec -a codex '"+strings.ReplaceAll(exe, "'", `'\''`)+"' --no-daemon")
		cmd.Env = append(os.Environ(), fakeModeEnv+"=idle", fakeRecordEnv+"="+os.Getenv(fakeRecordEnv)+".child", fakeCodexEnv+"=lock")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return 1
		}
		return 0
	}
	if mode == "exit" {
		fmt.Println("boom: the fake CLI cannot start")
		fmt.Println("second line of the failure")
		return 3
	}
	if name == "codex" {
		holdCodexThread(os.Getenv("CODEX_HOME"), cwd, os.Getenv(fakeCodexEnv))
	}

	terminate := make(chan os.Signal, 1)
	if mode == "stubborn" {
		signal.Ignore(syscall.SIGTERM)
	} else {
		signal.Notify(terminate, syscall.SIGTERM)
	}
	if mode == "hookreview" && name == "codex" {
		awaitHookReview(os.Getenv(fakeReviewDelayEnv))
	}
	if mode == "trust" && name == "claude" {
		path := os.Getenv(fakeTrustPathEnv)
		if path == "" {
			path = cwd
		}
		if !awaitTrust(path, os.Getenv(fakeTrustRepoEnv)) {
			return 1
		}
	}
	if mode == "bypass" && name == "claude" && !awaitBypass() {
		return 1
	}
	if mode == "trustauto" && name == "claude" && !awaitTrust(cwd, os.Getenv(fakeTrustRepoEnv)) {
		return 1
	}
	if (mode == "automode" || mode == "trustauto") && name == "claude" {
		// The prompt's footer shows the session's mode, as Claude Code 2.1.353 does.
		if awaitAutoMode() {
			fmt.Print("auto mode set as the default\r\n  ⏵⏵ auto mode on (shift+tab to cycle)\r\n")
		} else {
			fmt.Print("  ⏵⏵ bypass permissions on (shift+tab to cycle)\r\n")
		}
	}
	if mode == "adddir" && name == "claude" {
		// Claude Code 2.1.353's "Adding a new directory" dialog, which atcd does not read: it reads keys for good.
		fmt.Print("\033[2J\033[H" + strings.Repeat("─", 60) + "\r\n Adding a new directory:\r\n\r\n " + cwd +
			"\r\n\r\n This session hasn't worked here before. Is this a directory you created or one you trust?\r\n\r\n" +
			" ❯ No, start without it\r\n   Yes, add it\r\n\r\n enter to confirm · esc to exit\r\n")
		readKeys(func(string) bool { return true })
	}
	if mode == "theme" && name == "claude" {
		fmt.Print("\033[2J\033[H Choose the text style that looks best with your terminal\r\n\r\n ❯ Dark mode\r\n   Light mode\r\n\r\n ↑/↓ to navigate · enter to continue\r\n")
		time.Sleep(time.Hour)
	}
	fmt.Printf("fake %s ready\n", name)
	if name == "codex" {
		// The footer of Codex's composer, which tells atcd the session takes input.
		fmt.Println("? for shortcuts")
	}
	lines := make(chan string)
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	for {
		select {
		case <-terminate:
			fmt.Println("fake terminated")
			return 0
		case line, ok := <-lines:
			if !ok {
				time.Sleep(time.Hour)
			}
			if line == "quit" {
				fmt.Println("fake quit")
				return 0
			}
			fmt.Printf("echo: %s\n", line)
		}
	}
}

// awaitHookReview shows Codex's composer, then after delay (a duration, 1s by default) its hook review dialog over
// it, as Codex 0.172.0 does, and waits for Escape, which skips it. The terminal reads keys one at a time while it
// does, as the TUI's does.
func awaitHookReview(delay string) {
	wait, err := time.ParseDuration(delay)
	if err != nil {
		wait = time.Second
	}
	stty := exec.Command("stty", "-icanon", "-echo", "min", "1")
	stty.Stdin = os.Stdin
	_ = stty.Run()
	fmt.Print("\033[2J\033[H? for shortcuts\r\n")
	time.Sleep(wait)
	fmt.Print("\033[2J\033[H  Hooks need review\r\n  1 hook is new or changed.\r\n  esc skip\r\n")
	key := make([]byte, 1)
	for {
		if n, err := os.Stdin.Read(key); err != nil || (n == 1 && key[0] == 0x1b) {
			break
		}
	}
	restore := exec.Command("stty", "icanon", "echo")
	restore.Stdin = os.Stdin
	_ = restore.Run()
	fmt.Print("\033[2J\033[H")
}

// holdCodexThread does what Codex does at the start of a thread: it takes the thread-writer lock and writes the
// first line of the rollout, in the places the CLI keeps them.
func holdCodexThread(home, cwd, mode string) {
	if home == "" || mode == "none" {
		return
	}
	now := time.Now().UTC()
	write := func(thread string) {
		dir := filepath.Join(home, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
		_ = os.MkdirAll(dir, 0o755)
		line, _ := json.Marshal(map[string]any{
			"timestamp": now.Format(time.RFC3339Nano), "type": "session_meta",
			"payload": map[string]any{"id": thread, "cwd": cwd, "timestamp": now.Format(time.RFC3339Nano), "originator": "fake", "cli_version": "9.9.9"},
		})
		_ = os.WriteFile(filepath.Join(dir, "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+thread+".jsonl"), append(line, '\n'), 0o600)
	}
	thread := FakeThread
	switch mode {
	case "two":
		write("11111111-1111-4111-8111-111111111111")
		write("22222222-2222-4222-8222-222222222222")
	case "rollout":
		write(thread)
	default:
		locks := filepath.Join(home, "thread-writer-locks")
		_ = os.MkdirAll(locks, 0o755)
		if lock, err := os.OpenFile(filepath.Join(locks, thread+".lock"), os.O_CREATE|os.O_RDWR, 0o600); err == nil {
			// The lock stays open as long as the process runs.
			heldLock = lock
		}
		write(thread)
	}
}

// heldLock keeps the writer lock open: a file that nothing refers to is closed when it is collected.
var heldLock *os.File

// FakeThread is the thread the fake Codex owns.
const FakeThread = "0198a2b4-7c3d-7e5f-9a1b-2c3d4e5f6a7b"

// awaitTrust draws Claude Code 2.1.353's trust dialog row for row (internal/tmux/testdata/first-run) and reads keys
// one at a time, as the TUI does: Down and Up move the selection, and Enter confirms it. It returns whether the
// answer was "Yes"; Escape and "No, exit" are no.
func awaitTrust(path, repo string) bool {
	what, paths := "folder", " "+path+"\r\n"
	if repo != "" {
		what, paths = "repository", " "+repo+"\r\n Opened from "+path+"\r\n"
	}
	if os.Getenv(fakeTrustBorderEnv) != "" {
		paths += " │\r\n"
	}
	yes, stuck := false, os.Getenv(fakeTrustStuckEnv) != ""
	draw := func() {
		no, ok := " ❯ No, exit", "   Yes, I trust this "+what
		if yes {
			no, ok = "   No, exit", " ❯ Yes, I trust this "+what
		}
		fmt.Print("\033[2J\033[H" + strings.Repeat("─", 60) + "\r\n Trust this " + what + "?\r\n\r\n" + paths +
			"\r\n Files here can run code without asking. Learn more: https://example.invalid/permissions\r\n\r\n" +
			no + "\r\n" + ok + "\r\n\r\n enter to confirm · esc to cancel\r\n")
	}
	draw()
	answer := false
	readKeys(func(in string) bool {
		switch in {
		case "Down":
			yes = true
		case "Up":
			yes = false
		case "Enter":
			if stuck && yes {
				break
			}
			fmt.Print("\033[2J\033[H")
			answer = yes
			return false
		case "Escape":
			return false
		}
		draw()
		return true
	})
	return answer
}

// readKeys reads keys one at a time, as Claude Code's TUI does, records each in the file fakeKeysEnv names, and hands
// it to next, until next returns false or the input ends.
func readKeys(next func(key string) bool) {
	stty := exec.Command("stty", "-icanon", "-echo", "min", "1")
	stty.Stdin = os.Stdin
	_ = stty.Run()
	defer func() {
		restore := exec.Command("stty", "icanon", "echo")
		restore.Stdin = os.Stdin
		_ = restore.Run()
	}()
	key := make([]byte, 8)
	for {
		n, err := os.Stdin.Read(key)
		if err != nil {
			return
		}
		name := map[string]string{"\x1b[B": "Down", "\x1bOB": "Down", "\x1b[A": "Up", "\x1bOA": "Up", "\r": "Enter", "\n": "Enter", "\x1b": "Escape"}[string(key[:n])]
		if name == "" {
			name = fmt.Sprintf("%q", key[:n])
		}
		if path := os.Getenv(fakeKeysEnv); path != "" {
			if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				_, _ = fmt.Fprintln(f, name)
				_ = f.Close()
			}
		}
		if !next(name) {
			return
		}
	}
}

// awaitAutoMode draws Claude Code 2.1.353's "Make auto mode your default permission mode?" (internal/tmux/testdata/
// first-run) with the selection on "Yes", as Claude Code does, and reads keys one at a time: Down and Up move the
// selection and wrap around its two choices, Enter confirms it, and Escape declines. It returns whether the answer was
// "Yes". fakeTrustStuckEnv makes Enter on "No" and Escape leave it as it is, fakeKeyDelayEnv applies each key late, and
// fakeEscYesEnv makes Escape take "Yes".
func awaitAutoMode() bool {
	yes, stuck, escYes := true, os.Getenv(fakeTrustStuckEnv) != "", os.Getenv(fakeEscYesEnv) != ""
	delay, _ := time.ParseDuration(os.Getenv(fakeKeyDelayEnv))
	draw := func() {
		ok, no := "  ❯ Yes, set auto mode as my default permission mode", "    No, keep bypass permissions"
		if !yes {
			ok, no = "    Yes, set auto mode as my default permission mode", "  ❯ No, keep bypass permissions"
		}
		fmt.Print("\033[2J\033[H" + strings.Repeat("─", 60) + "\r\n  Make auto mode your default permission mode?\r\n\r\n" +
			"  Auto mode lets Claude handle permission prompts automatically.\r\n\r\n" + ok + "\r\n" + no +
			"\r\n\r\n  enter to confirm · esc to decline\r\n")
	}
	draw()
	answer := false
	readKeys(func(in string) bool {
		time.Sleep(delay) // a stalled TUI: the key waits, and the keys after it queue in the terminal
		switch in {
		case "Down", "Up":
			yes = !yes
		case "Enter":
			if stuck && !yes {
				break
			}
			fmt.Print("\033[2J\033[H")
			answer = yes
			return false
		case "Escape":
			if stuck {
				break
			}
			fmt.Print("\033[2J\033[H")
			answer = escYes
			return false
		}
		draw()
		return true
	})
	return answer
}

// awaitBypass draws Claude Code 2.1.353's Bypass Permissions warning (internal/tmux/testdata/first-run) with the
// selection on "No, exit" and reads keys one at a time. It returns whether the answer was "Yes, I accept".
func awaitBypass() bool {
	yes := false
	draw := func() {
		no, ok := "  ❯ No, exit", "    Yes, I accept"
		if yes {
			no, ok = "    No, exit", "  ❯ Yes, I accept"
		}
		fmt.Print("\033[2J\033[H" + strings.Repeat("─", 60) + "\r\n  WARNING: Claude Code running in Bypass Permissions mode\r\n\r\n" +
			"  By proceeding, you accept all responsibility for actions taken while running in Bypass Permissions mode.\r\n\r\n" +
			no + "\r\n" + ok + "\r\n\r\n  enter to confirm · esc to cancel\r\n")
	}
	draw()
	answer := false
	readKeys(func(in string) bool {
		switch in {
		case "Down":
			yes = true
		case "Up":
			yes = false
		case "Enter":
			fmt.Print("\033[2J\033[H")
			answer = yes
			return false
		case "Escape":
			return false
		}
		draw()
		return true
	})
	return answer
}
