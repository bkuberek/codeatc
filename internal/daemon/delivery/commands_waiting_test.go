package delivery_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// sauteedIdle is an idle Claude Code 2.1.353 screen after a turn whose finished line has an accented verb, as the
// worker of X165 showed: the line is a finished turn, not a spinner.
const sauteedIdle = "● Done.\n\n\x1b[38;5;248m✻\x1b[39m \x1b[38;5;248mSautéed for 40s · done 8:45 PM\x1b[39m\n\n" +
	"────────\n❯ \n────────\n  ? for shortcuts"

// busyScreen is a Claude Code screen while a turn runs.
const busyScreen = "\x1b[38;5;174m✻\x1b[39m \x1b[38;5;174mGarnishing…\x1b[39m (7s · ↓ 1 tokens)\n\n" +
	"────────\n❯ \n────────\n  esc to interrupt"

// waitingReports lists the session.command_waiting events atcd journaled.
func (e *env) waitingReports() []protocol.CommandWaiting {
	e.t.Helper()
	events, err := e.journal.Pending(context.Background(), 0, 1000, 1<<24)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []protocol.CommandWaiting
	for _, ev := range events {
		if ev.Type != protocol.EventSessionCommandWaiting {
			continue
		}
		var c protocol.CommandWaiting
		if err := json.Unmarshal(ev.Data, &c); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

// An idle worker whose last turn ended on an accented finished line takes its pending command on the first try:
// nothing waits and no reason is reported (X165).
func TestACommandIsTypedAtOnceUnderAnAccentedFinishedLine(t *testing.T) {
	e := newEnv(t)
	e.panes.view = sauteedIdle
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	e.start()
	cmd := command(s.lane, "/compact", time.Now().Add(time.Hour))
	e.applyAll(nil, cmd)
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	if got, want := joinedCommandCalls(e.panes.all()), []string{"type work:@1.%1 /compact", "keys work:@1.%1 Enter"}; !slices.Equal(got, want) {
		t.Fatalf("typed %v, want %v", got, want)
	}
	if got := e.waitingReports(); len(got) != 0 {
		t.Fatalf("the command waited: %+v", got)
	}
	if strings.Contains(e.logs.String(), "could not be typed yet") {
		t.Fatalf("the first try was refused:\n%s", e.logs.String())
	}
}

// atcd says why a pending command waits each time the reason changes, and only then: the worker's state while it
// is not at its prompt, then what its screen shows while discovery says it is, and nothing when the command is
// typed.
func TestACommandSaysWhyItWaitsWhenTheReasonChanges(t *testing.T) {
	e := newEnv(t)
	e.panes.view = busyScreen
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	e.start()
	cmd := command(s.lane, "/compact", time.Now().Add(time.Hour))
	e.applyAll(nil, cmd)
	eventually(t, "the not-at-prompt reason", func() bool { return len(e.waitingReports()) == 1 })
	e.passes(20)
	want := []protocol.CommandWaiting{{CommandID: cmd.ID, Reason: protocol.CommandWaitingNotAtPrompt, State: protocol.StateWorking}}
	if got := e.waitingReports(); !slices.Equal(got, want) {
		t.Fatalf("reports = %+v, want %+v", got, want)
	}

	// Discovery says idle while the screen still shows the turn: the screen's reason, once, over several tries.
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	eventually(t, "the screen's reason", func() bool { return len(e.waitingReports()) == 2 })
	e.passes(int64(3*time.Second/scaledRetry()) + 5)
	want = append(want, protocol.CommandWaiting{CommandID: cmd.ID, Reason: protocol.CommandWaitingTurnRunning})
	if got := e.waitingReports(); !slices.Equal(got, want) {
		t.Fatalf("reports = %+v, want %+v", got, want)
	}
	if got := e.panes.all(); len(got) != 0 {
		t.Fatalf("typed into a running turn: %v", got)
	}

	// The turn ends: the command is typed, and no other reason is reported.
	e.panes.mu.Lock()
	e.panes.view = sauteedIdle
	e.panes.mu.Unlock()
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	if got := e.waitingReports(); !slices.Equal(got, want) {
		t.Fatalf("reports = %+v, want %+v", got, want)
	}
}

// scaledRetry is how often the delivery tries a refused command again under the tests' timing scale.
func scaledRetry() time.Duration {
	return daemon.Timing{Scale: scale}.D(3 * time.Second)
}

// The child draws an idle Claude Code composer under a finished line with an accented verb, and records only
// submitted input.
func TestAccentedFinishedLineAgentHelper(t *testing.T) {
	output := os.Getenv("ATC_SAUTEED_OUTPUT")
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
		fmt.Printf("\x1b[2J\x1b[H● Done.\r\n\r\n\x1b[38;5;248m✻\x1b[39m \x1b[38;5;248mSautéed for 40s · done 8:45 PM\x1b[39m\r\n\r\n"+
			"────────\r\n❯ %s\r\n────────\r\n  ? for shortcuts\x1b[6;%dH", input.String(), input.Len()+3)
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

// A real tmux pane idle under "✻ Sautéed for 40s" takes a pending command on the first try (X165).
func TestAQueuedCommandIsTypedUnderAnAccentedFinishedLineInRealTmux(t *testing.T) {
	tmuxBinary, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	e := newEnv(t)
	socket, output := filepath.Join(e.dir, "sauteed.sock"), filepath.Join(e.dir, "submitted.jsonl")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmuxtest.Own(t, socket)
	cmd := exec.Command(tmuxBinary, "-S", socket, "-f", "/dev/null", "new-session", "-d", "-s", "alpha", "-x", "120", "-y", "20",
		"env", "ATC_SAUTEED_OUTPUT="+output, binary, "-test.run=^TestAccentedFinishedLineAgentHelper$")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("start tmux: %v %s", err, out)
	}
	observer, err := tmux.NewObserver(socket, tmux.Options{Binary: tmuxBinary})
	if err != nil {
		t.Fatal(err)
	}
	// The setup waits for the whole frame, drawn in one write, not for the pane check under test: on a base that reads
	// the finished line as a spinner, the test fails below, at the report that proves the cause.
	eventually(t, "the idle screen", func() bool {
		view, err := observer.Screen(t.Context(), "alpha:0.0")
		return err == nil && strings.Contains(view, "Sautéed for 40s") && strings.Contains(view, "? for shortcuts")
	})
	e.d = delivery.New(delivery.Config{
		Home: e.home, Logger: e.host.log, Timing: daemon.Timing{Scale: scale},
		Lookup: func(name string) (string, bool) { return tmuxBinary, name == "tmux" },
	})
	session := e.claude("worker", func(row *protocol.SessionRow) {
		row.TmuxSocket, row.TmuxTarget, row.State = socket, "alpha:0.0", protocol.StateIdle
	})
	e.start()
	queued := command(session.lane, "/compact", time.Now().Add(time.Hour))
	e.applyAll(nil, queued)
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 || len(e.waitingReports()) != 0 })
	if got := e.waitingReports(); len(got) != 0 {
		t.Fatalf("the command waited: %+v", got)
	}
	data, err := os.ReadFile(output)
	if err != nil || strings.TrimSpace(string(data)) != `"/compact"` {
		t.Fatalf("submitted %q, %v", data, err)
	}
	if strings.Contains(e.logs.String(), "could not be typed yet") {
		t.Fatalf("the first try was refused:\n%s", e.logs.String())
	}
}
