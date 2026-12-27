package delivery_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// The child draws a synthetic Claude composer and records only submitted input.
// Its dim suggestion disappears on the first typed byte and returns after Enter.
func TestPromptSuggestionAgentHelper(t *testing.T) {
	output := os.Getenv("ATC_SUGGESTION_OUTPUT")
	if output == "" {
		return
	}
	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	if err := raw.Run(); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var input strings.Builder
	draw := func() {
		text := input.String()
		if text == "" {
			text = "\x1b[2msuggested next prompt\x1b[0m"
		}
		fmt.Printf("\x1b[2J\x1b[H────\r\n❯ %s\r\n────\r\n? for shortcuts\x1b[2;%dH", text, input.Len()+3)
	}
	draw()
	one := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(one); err != nil {
			return
		}
		if one[0] == '\r' {
			if err := json.NewEncoder(file).Encode(input.String()); err != nil {
				t.Fatal(err)
			}
			input.Reset()
		} else {
			input.WriteByte(one[0])
		}
		draw()
	}
}

func TestQueuedCommandAndMessageIgnorePromptSuggestionInRealTmux(t *testing.T) {
	tmuxBinary, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	e := newEnv(t)
	socket, output := filepath.Join(e.dir, "suggestion.sock"), filepath.Join(e.dir, "submitted.jsonl")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmuxtest.Own(t, socket)
	cmd := exec.Command(tmuxBinary, "-S", socket, "-f", "/dev/null", "new-session", "-d", "-s", "alpha", "-x", "120", "-y", "20",
		"env", "ATC_SUGGESTION_OUTPUT="+output, binary, "-test.run=^TestPromptSuggestionAgentHelper$")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("start tmux: %v %s", err, out)
	}
	observer, err := tmux.NewObserver(socket, tmux.Options{Binary: tmuxBinary})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the dim suggestion", func() bool {
		view, err := observer.Screen(t.Context(), "alpha:0.0")
		return err == nil && strings.Contains(view, "\x1b[2m") && strings.Contains(view, "suggested next prompt") && tmux.EmptyCommandPrompt(view)
	})
	// The plain capture cannot distinguish this suggestion from a draft. Using
	// Screen in the actual delivery paths is what preserves that distinction.
	plain, err := observer.Capture(t.Context(), "alpha:0.0")
	if err != nil || !tmux.InputHasText(plain) {
		t.Fatalf("plain capture: text=%v err=%v", tmux.InputHasText(plain), err)
	}
	e.d = delivery.New(delivery.Config{
		Home: e.home, Logger: e.host.log, Timing: daemon.Timing{Scale: scale},
		Lookup: func(name string) (string, bool) { return tmuxBinary, name == "tmux" },
	})
	session := e.claude("worker", func(row *protocol.SessionRow) {
		row.TmuxSocket, row.TmuxTarget, row.State = socket, "alpha:0.0", protocol.StateIdle
		row.Messaging = nil // Exercise the tmux message fallback, not the socket.
	})
	e.start()
	queued := command(session.lane, "/compact", time.Now().Add(time.Hour))
	msg := message(session.lane, "hello from beta")
	e.applyAll([]protocol.MessageItem{msg}, queued)
	eventually(t, "the command and message submissions", func() bool {
		data, err := os.ReadFile(output)
		if err != nil {
			return false
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) != 2 {
			return false
		}
		var first, second string
		return json.Unmarshal([]byte(lines[0]), &first) == nil && json.Unmarshal([]byte(lines[1]), &second) == nil &&
			first == "/compact" && strings.Contains(second, "hello from beta") && !strings.Contains(second, "suggested next prompt")
	})
	eventually(t, "the command report", func() bool { return len(e.typedReports()) == 1 })
	if got := e.typedReports()[0]; got.CommandID != queued.ID {
		t.Fatalf("command report = %+v", got)
	}
	eventually(t, "the message handoff", func() bool {
		_, ok := e.report(msg.ID, protocol.MessageHandedOff)
		return ok
	})
}
