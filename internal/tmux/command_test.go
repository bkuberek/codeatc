package tmux_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/tmux"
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
	fmt.Print("\x1b[?2004h❯ ")
	var line []byte
	one := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(one); err != nil {
			os.Exit(3)
		}
		if one[0] == 21 {
			line = nil
			fmt.Print("\r\x1b[2K❯ ")
			continue
		}
		if one[0] == '\r' {
			data, _ := json.Marshal(string(line))
			if os.WriteFile(os.Getenv("ATC_COMMAND_OUTPUT"), data, 0600) != nil {
				os.Exit(4)
			}
			line = nil
			fmt.Print("\r\n❯ ")
		} else {
			line = append(line, one[0])
			fmt.Printf("%s", one)
		}
	}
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
			run("-f", "/dev/null", "new-session", "-d", "-s", "alpha", "-x", "120", "-y", "200", "env", "ATC_COMMAND_HELPER=1", "ATC_COMMAND_OUTPUT="+output, binary, "-test.run=^TestCommandCLIHelper$")
			t.Cleanup(func() { _ = exec.Command("tmux", "-L", socketName, "kill-server").Run() })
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
				t.Fatal(err)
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
