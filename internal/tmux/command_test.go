package tmux_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// The helper enables bracketed paste, records bytes until a real carriage return arrives,
// and renders an input prompt. It runs only in the test's disposable tmux server.
func TestCommandCLIHelper(_ *testing.T) {
	if os.Getenv("ATC_COMMAND_HELPER") != "1" {
		return
	}
	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	if err := raw.Run(); err != nil {
		os.Exit(2)
	}
	var line []byte
	overlayMode := os.Getenv("ATC_COMMAND_OVERLAY") == "1"
	inlineMode := os.Getenv("ATC_COMMAND_INLINE") == "1"
	overlay := false
	scenario := os.Getenv("ATC_COMMAND_SCENARIO")
	shown, row := 0, []rune(nil)
	slowWaited := false
	dialog := false
	if overlayMode {
		fmt.Print("\x1b[?2004h────\r\n❯ \n────\n? for shortcuts\n")
	} else {
		fmt.Print("\x1b[?2004h────\r\n❯ \r\n────\r\n? for shortcuts\x1b[2;3H")
	}
	redraw := func() {
		if !utf8.Valid(line) {
			return
		}
		fmt.Print("\x1b[2J\x1b[H")
		if overlay {
			if inlineMode {
				// A history hit can look exactly like the attempted command.
				fmt.Printf("────\r\n❯ /compact test\r\n────\r\nsearch prompts: %s\r\n", line)
			} else {
				fmt.Printf("Search prompts\n⌕ %s\nesc to cancel\n", line)
			}
		} else {
			if overlayMode {
				fmt.Printf("────\r\n❯ %s\r\n────\r\n? for shortcuts\r\n", line)
			} else {
				fmt.Printf("────\r\n❯ %s\r\n────\r\n? for shortcuts\x1b[2;%dH", line, len(line)+3)
			}
		}
	}
	one := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(one); err != nil {
			os.Exit(3)
		}
		if overlayMode {
			switch {
			case one[0] == 27 && overlay:
				overlay = false
				line = nil
				if inlineMode {
					fmt.Print("\x1b[2J\x1b[Hredrawing")
					time.Sleep(120 * time.Millisecond) // Simulate a CLI redraw longer than the first capture delay.
				}
				redraw()
				continue
			case one[0] == '/' && !overlay:
				overlay = true
				line = nil
				redraw()
				continue
			case overlay:
				line = append(line, one[0])
				redraw()
				continue
			}
		}
		if one[0] == 27 && !overlay {
			sequence := make([]byte, 2)
			if _, err := io.ReadFull(os.Stdin, sequence); err != nil {
				os.Exit(5)
			}
			if string(sequence) == "[F" {
				continue
			}
			line = append(line, 27)
			line = append(line, sequence...)
			fmt.Printf("%s", append([]byte{27}, sequence...))
			continue
		}
		if one[0] == 21 {
			line = nil
			redraw()
			continue
		}
		if one[0] == '\r' {
			if scenario == "ignored" {
				continue
			}
			if dialog {
				_ = os.WriteFile(os.Getenv("ATC_COMMAND_OUTPUT")+".dialog", []byte("answered"), 0600)
				continue
			}
			data, _ := json.Marshal(string(line))
			if os.WriteFile(os.Getenv("ATC_COMMAND_OUTPUT"), data, 0600) != nil {
				os.Exit(4)
			}
			if scenario == "delayed-dialog" {
				// Accept Enter immediately, retain the stale composer while processing,
				// then open a dialog. Buffered extra Enters would answer this dialog.
				time.Sleep(800 * time.Millisecond)
				fmt.Print("\x1b[2J\x1b[HAllow command?\r\n1. Yes\r\n2. No\r\n")
				dialog = true
				continue
			}
			line = nil
			redraw()
		} else {
			if scenario == "slow" && one[0] == ' ' && !slowWaited {
				slowWaited = true
				time.Sleep(400 * time.Millisecond) // Simulate asynchronous instruction absorption.
			}
			line = append(line, one[0])
			if !overlayMode && len(line) >= 100 {
				// A long line is drawn as it arrives, word-wrapped like Claude Code's composer onto rows of the
				// 120-column pane that continue under a two-space indent, without redrawing the whole input.
				if len(line) == 100 {
					fmt.Print("\x1b[2J\x1b[H❯ ")
					shown, row = 0, nil
				}
				for utf8.FullRune(line[shown:]) {
					r, n := utf8.DecodeRune(line[shown:])
					shown += n
					row = wrapIncrementally(row, r, 118)
				}
			} else {
				redraw()
			}
		}
	}
}

// wrapIncrementally draws one rune of a word-wrapped input whose current row is row: a rune that does not fit the
// row starts the next one under the indent, taking the word it ends with it, and a space at the break is dropped.
func wrapIncrementally(row []rune, r rune, width int) []rune {
	cells := func(rs []rune) int {
		n := 0
		for _, r := range rs {
			n += wrapCells(r)
		}
		return n
	}
	switch {
	case cells(row)+wrapCells(r) <= width:
		fmt.Print(string(r))
		return append(row, r)
	case r == ' ':
		fmt.Print("\r\n  ")
		return nil
	}
	space := -1
	for i := len(row) - 1; i >= 0 && space < 0; i-- {
		if row[i] == ' ' {
			space = i
		}
	}
	if space < 0 {
		fmt.Print("\r\n  " + string(r))
		return []rune{r}
	}
	word := append([]rune(nil), row[space+1:]...)
	fmt.Print(strings.Repeat("\b", cells(word)) + "\x1b[K\r\n  " + string(word) + string(r))
	return append(word, r)
}

func TestSendCommandUsesTypedBytesAndARealEnter(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	for _, adapter := range []string{"console", "observer"} {
		t.Run(adapter, func(t *testing.T) {
			dir := t.TempDir()
			socketName := fmt.Sprintf("x3-%d-%d", os.Getpid(), time.Now().UnixNano())
			output := filepath.Join(dir, "line.json")
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) string {
				t.Helper()
				out, err := exec.Command("tmux", append([]string{"-L", socketName}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("tmux: %v %s", err, out)
				}
				return string(out)
			}
			tmuxtest.Own(t, tmuxtest.Socket("", socketName))
			run("-f", "/dev/null", "new-session", "-d", "-s", "alpha", "-x", "120", "-y", "200", "env", "ATC_COMMAND_HELPER=1", "ATC_COMMAND_OUTPUT="+output, binary, "-test.run=^TestCommandCLIHelper$")

			console, err := tmux.NewConsole(tmux.Options{SocketName: socketName})
			if err != nil {
				t.Fatal(err)
			}
			socket := strings.TrimSpace(run("display-message", "-p", "#{socket_path}"))
			observer, err := tmux.NewObserver(socket, tmux.Options{})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			screen := func(ctx context.Context) (string, error) { return observer.Screen(ctx, "alpha:0.0") }
			wait := func(condition func() bool) {
				t.Helper()
				for !condition() {
					select {
					case <-ctx.Done():
						t.Fatal("timed out waiting for fake CLI")
					case <-time.After(10 * time.Millisecond):
					}
				}
			}
			wait(func() bool { s, err := screen(ctx); return err == nil && tmux.EmptyCommandPrompt(s) })
			typing := func(ctx context.Context, text string) error { return console.Type(ctx, "alpha", text) }
			if adapter == "observer" {
				typing = func(ctx context.Context, text string) error { return observer.Type(ctx, "alpha:0.0", text) }
			}
			keys := func(ctx context.Context, keys ...string) error { return observer.Keys(ctx, "alpha:0.0", keys...) }
			// A pre-existing line must survive refusal with no Enter and no appended text.
			if err := typing(ctx, "unsent draft"); err != nil {
				t.Fatal(err)
			}
			wait(func() bool { s, _ := screen(ctx); return strings.Contains(s, "unsent draft") })
			if err := tmux.SendCommand(ctx, screen, typing, keys, "/compact", time.Millisecond); !errors.Is(err, tmux.ErrCommandInput) {
				t.Fatalf("dirty input: %v", err)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatal("dirty input was submitted")
			}
			if err := keys(ctx, "Enter"); err != nil {
				t.Fatal(err)
			}
			wait(func() bool { data, _ := os.ReadFile(output); return string(data) == `"unsent draft"` })
			wait(func() bool { s, _ := screen(ctx); return tmux.EmptyCommandPrompt(s) })
			if err := typing(ctx, "discard this"); err != nil {
				t.Fatal(err)
			}
			wait(func() bool { s, _ := screen(ctx); return strings.Contains(s, "discard this") })
			cleared, err := tmux.ClearInput(ctx, screen, keys)
			if err != nil || cleared != "discard this" {
				t.Fatalf("cleared=%q err=%v", cleared, err)
			}
			dataBefore, _ := os.ReadFile(output)
			if string(dataBefore) != `"unsent draft"` {
				t.Fatal("clear sent Enter")
			}
			// The owner types between the first capture and the final verification.
			captures := 0
			racedScreen := func(ctx context.Context) (string, error) {
				captures++
				if captures == 2 {
					if err := typing(ctx, "owner"); err != nil {
						return "", err
					}
					wait(func() bool { s, _ := screen(ctx); return strings.Contains(s, "owner") })
				}
				return screen(ctx)
			}
			if err := tmux.SendCommand(ctx, racedScreen, typing, keys, "/compact", 50*time.Millisecond); !errors.Is(err, tmux.ErrCommandInput) {
				t.Fatalf("changed input: %v", err)
			}
			wait(func() bool { s, _ := screen(ctx); return tmux.EmptyCommandPrompt(s) })
			data, _ := os.ReadFile(output)
			if string(data) != `"unsent draft"` {
				t.Fatal("verification failure sent Enter")
			}
			// Exceeds both the console paste threshold and the observer single-call limit,
			// and places multibyte runes at chunk boundaries.
			text := "/compact " + strings.Repeat("keep 界; ", 2000) + "done"
			if err := tmux.SendCommand(ctx, screen, typing, keys, text, 50*time.Millisecond); err != nil {
				s, _ := screen(ctx)
				t.Fatalf("%v screen=%q", err, s[:min(len(s), 1200)])
			}
			wait(func() bool {
				data, _ := os.ReadFile(output)
				var got string
				return json.Unmarshal(data, &got) == nil && got == text
			})
			// Prove the fake CLI detects a bracketed paste on the old console path.
			if adapter == "console" {
				wait(func() bool { s, _ := screen(ctx); return tmux.EmptyCommandPrompt(s) })
				if err := console.Type(ctx, "alpha", text); err != nil {
					t.Fatal(err)
				}
				if err := keys(ctx, "Enter"); err != nil {
					t.Fatal(err)
				}
				wait(func() bool {
					data, _ := os.ReadFile(output)
					var got string
					return json.Unmarshal(data, &got) == nil && strings.Contains(got, "\x1b[200~") && strings.Contains(got, "\x1b[201~")
				})
			}
			// A normal-mode fake CLI puts slash text in history search. Cleanup
			// dismisses that overlay through real tmux without submitting it.
			for _, mode := range []string{"overlay", "inline"} {
				session := "search-" + mode
				inlineFlag := "ATC_COMMAND_INLINE=0"
				if mode == "inline" {
					inlineFlag = "ATC_COMMAND_INLINE=1"
				}
				overlayOutput := filepath.Join(dir, mode+".json")
				run("new-session", "-d", "-s", session, "-x", "120", "-y", "24", "env", "ATC_COMMAND_HELPER=1", "ATC_COMMAND_OVERLAY=1", inlineFlag, "ATC_COMMAND_OUTPUT="+overlayOutput, binary, "-test.run=^TestCommandCLIHelper$")
				overlayScreen := func(ctx context.Context) (string, error) { return observer.Screen(ctx, session+":0.0") }
				wait(func() bool { view, _ := overlayScreen(ctx); return tmux.EmptyCommandPrompt(view) })
				overlayTyping := func(ctx context.Context, text string) error { return observer.Type(ctx, session+":0.0", text) }
				if adapter == "console" {
					overlayTyping = func(ctx context.Context, text string) error { return console.Type(ctx, session, text) }
				}
				var cleanupCalls []string
				overlayKeys := func(ctx context.Context, keys ...string) error {
					if len(keys) != 1 {
						t.Fatalf("bundled cleanup keys: %v", keys)
					}
					cleanupCalls = append(cleanupCalls, keys...)
					return observer.Keys(ctx, session+":0.0", keys...)
				}
				err = tmux.SendCommand(ctx, overlayScreen, overlayTyping, overlayKeys, "/compact test", 50*time.Millisecond)
				if !errors.Is(err, tmux.ErrCommandInput) || strings.Join(cleanupCalls, ",") != "Escape" {
					t.Fatalf("overlay cleanup: err=%v keys=%v", err, cleanupCalls)
				}
				wait(func() bool { view, _ := overlayScreen(ctx); return tmux.EmptyCommandPrompt(view) })
				if _, err := os.Stat(overlayOutput); !os.IsNotExist(err) {
					t.Fatal("history search was submitted")
				}
			}

		})
	}
}

func TestEmptyCommandPrompt(t *testing.T) {
	for _, tc := range []struct {
		screen string
		empty  bool
	}{
		{"conversation\n❯ \n────\nstatus", true}, {"› ", true}, {"› \x1b[2mImplement a feature\x1b[22m", true}, {"\x1b[32m❯\x1b[0m ", true},
		{"❯ \n  multiline draft", false}, {"❯ \n\n  multiline draft", false}, {"›\n\n\x1b[2m? for shortcuts\x1b[0m", true}, {"❯ draft", false}, {"❯ \nold output\n❯ draft", false}, {"› /compact", false}, {"unknown layout", false},
	} {
		if got := tmux.EmptyCommandPrompt(tc.screen); got != tc.empty {
			t.Errorf("%q: %v", tc.screen, got)
		}
	}
}

func TestSendCommandConfirmsSubmissionInRealTmux(t *testing.T) {
	for _, mode := range []string{"ignored", "delayed-dialog", "slow"} {
		t.Run(mode, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "tmux.sock")
			tmuxtest.Own(t, socket)
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(t.TempDir(), "submitted.json")
			out, err := exec.Command("tmux", "-S", socket, "-f", "/dev/null", "new-session", "-d", "-s", "alpha", "-x", "120", "-y", "24", "env", "ATC_COMMAND_HELPER=1", "ATC_COMMAND_SCENARIO="+mode, "ATC_COMMAND_OUTPUT="+output, binary, "-test.run=^TestCommandCLIHelper$").CombinedOutput()
			if err != nil {
				t.Fatalf("tmux: %v %s", err, out)
			}
			observer, err := tmux.NewObserver(socket, tmux.Options{})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			screen := func(ctx context.Context) (string, error) { return observer.Screen(ctx, "alpha:0.0") }
			for {
				view, err := screen(ctx)
				if err == nil && tmux.EmptyCommandPrompt(view) {
					break
				}
				if err := ctx.Err(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(10 * time.Millisecond)
			}
			enters, settledCaptures := 0, 0
			text := "/compact keep the plan"
			capture := screen
			screen = func(ctx context.Context) (string, error) {
				view, err := capture(ctx)
				if enters == 0 && strings.Contains(view, text) {
					settledCaptures++
				}
				return view, err
			}
			var instructionsAt time.Time
			dialogSeen := false
			keys := func(ctx context.Context, keys ...string) error {
				if len(keys) != 1 || keys[0] != "Enter" {
					t.Fatalf("unexpected keys %v", keys)
				}
				if enters > 0 {
					t.Fatal("sent another Enter after submission")
				}
				if settledCaptures < 2 {
					t.Fatal("Enter before two settled captures")
				}
				if mode == "slow" && time.Since(instructionsAt) < 400*time.Millisecond {
					t.Fatal("Enter before slow instruction absorption")
				}
				enters++
				return observer.Keys(ctx, "alpha:0.0", keys...)
			}
			observe := screen
			screen = func(ctx context.Context) (string, error) {
				view, err := observe(ctx)
				dialogSeen = dialogSeen || strings.Contains(view, "Allow command?")
				return view, err
			}
			err = tmux.SendCommand(ctx, screen, func(ctx context.Context, text string) error {
				if strings.HasPrefix(text, " ") {
					instructionsAt = time.Now()
				}
				return observer.Type(ctx, "alpha:0.0", text)
			}, keys, text, 50*time.Millisecond)
			if enters != 1 {
				t.Fatalf("enters=%d", enters)
			}
			if mode != "slow" && !errors.Is(err, tmux.ErrCommandSubmit) {
				t.Fatalf("unconfirmed err=%v", err)
			}
			if mode == "ignored" {
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatal("unsubmitted command recorded")
				}
				return
			}
			if mode == "delayed-dialog" {
				if !dialogSeen {
					t.Fatal("delayed dialog never appeared")
				}
				if _, err := os.Stat(output + ".dialog"); !os.IsNotExist(err) {
					t.Fatal("permission dialog received Enter")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(output)
			var got string
			if err != nil || json.Unmarshal(data, &got) != nil || got != text {
				t.Fatalf("submitted command mismatch: %v", err)
			}
		})
	}
}
