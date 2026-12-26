package delivery_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// command makes the desired-state item of a coordinator's pending command for a lane.
func command(lane, text string, expires time.Time) protocol.CommandItem {
	return protocol.CommandItem{
		ID: protocol.NewULID(), LaneID: lane, Generation: 1, Command: strings.Fields(text)[0], Text: text, ExpiresAt: expires.UnixMilli(),
	}
}

func (e *env) applyAll(messages []protocol.MessageItem, commands ...protocol.CommandItem) {
	e.t.Helper()
	if err := e.d.Apply(context.Background(), protocol.DesiredState{Rev: 1, Messages: messages, Commands: commands}); err != nil {
		e.t.Fatal(err)
	}
}

// typedReports lists the session.command_typed events atcd journaled.
func (e *env) typedReports() []protocol.CommandTyped {
	e.t.Helper()
	events, err := e.journal.Pending(context.Background(), 0, 1000, 1<<24)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []protocol.CommandTyped
	for _, ev := range events {
		if ev.Type != protocol.EventSessionCommandTyped {
			continue
		}
		var c protocol.CommandTyped
		if err := json.Unmarshal(ev.Data, &c); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func inPane(r *protocol.SessionRow) {
	r.TmuxSocket, r.TmuxTarget = "/tmp/tmux-1000/default", "work:@1.%1"
}

// A pending command waits for the worker's prompt, holds back the worker's messages meanwhile, and is typed, then
// Enter, the moment the worker is at its prompt; the messages follow it. A permission prompt is not a prompt.
func TestACommandIsTypedAtThePromptBeforeTheMessagesOfItsLane(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	other := e.claude("other", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	e.start()
	cmd := command(s.lane, "/compact keep the plan", time.Now().Add(time.Hour))
	held, free := message(s.lane, "after the compact"), message(other.lane, "not held")
	e.applyAll([]protocol.MessageItem{held, free}, cmd)

	// The other lane's message goes by its socket while its session works; this lane's waits with the command.
	eventually(t, "the other lane's message", func() bool { return len(other.socket.lines()) == 1 })
	e.source.change(s.lane, func(r *protocol.SessionRow) {
		r.State, r.StateReason = protocol.StateWaitingForInput, protocol.StateReasonAwaitingPermission
	})
	time.Sleep(50 * time.Millisecond)
	if got := s.socket.lines(); len(got) != 0 {
		t.Fatalf("a message went before the command: %v", got)
	}
	if got := e.panes.all(); len(got) != 0 {
		t.Fatalf("typed at a permission prompt: %v", got)
	}

	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State, r.StateReason = protocol.StateIdle, "" })
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	if got, want := joinedCommandCalls(e.panes.all()), []string{"type work:@1.%1 /compact keep the plan", "keys work:@1.%1 Enter"}; !slices.Equal(got, want) {
		t.Fatalf("typed %v, want %v", got, want)
	}
	if got := e.typedReports()[0]; got.CommandID != cmd.ID || got.Command != protocol.CommandCompact || got.Generation != 1 {
		t.Fatalf("report = %+v", got)
	}
	eventually(t, "the held message", func() bool { return len(s.socket.lines()) == 1 })

	// The snapshot still lists the command until the console has the report: it is not typed again, even after a
	// restart.
	e.applyAll(nil, cmd)
	e.restart()
	e.applyAll(nil, cmd)
	time.Sleep(50 * time.Millisecond)
	if got := joinedCommandCalls(e.panes.all()); len(got) != 2 || len(e.typedReports()) != 1 {
		t.Fatalf("typed again: %v, reports %d", got, len(e.typedReports()))
	}
}

// A command whose time is up, or whose worker moved to another generation, is dropped untyped and lets the lane's
// messages go; one the snapshot no longer lists is let go as well.
func TestACommandThatCannotBeTypedLetsTheMessagesGo(t *testing.T) {
	e := newEnv(t)
	expired := e.claude("expired", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	moved := e.claude("moved", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle; r.Generation = 2 })
	withdrawn := e.claude("withdrawn", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	e.start()
	e.applyAll(
		[]protocol.MessageItem{message(expired.lane, "a"), message(withdrawn.lane, "c")},
		command(expired.lane, "/compact", time.Now().Add(-time.Second)),
		command(moved.lane, "/clear", time.Now().Add(time.Hour)),
		command(withdrawn.lane, "/compact", time.Now().Add(time.Hour)),
	)
	eventually(t, "the message of the expired command's lane", func() bool { return len(expired.socket.lines()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if got := withdrawn.socket.lines(); len(got) != 0 {
		t.Fatalf("a message went before a waiting command: %v", got)
	}
	e.applyAll([]protocol.MessageItem{message(withdrawn.lane, "c2")})
	eventually(t, "the message once the command is withdrawn", func() bool { return len(withdrawn.socket.lines()) == 1 })
	if got := e.panes.all(); len(got) != 0 || len(e.typedReports()) != 0 {
		t.Fatalf("typed %v, reports %d", got, len(e.typedReports()))
	}
}

// The command reaches a real tmux pane as typed text and Enter.
func TestACommandIsTypedIntoARealTmuxPane(t *testing.T) {
	tmuxBinary, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	e := newEnv(t)
	socket := filepath.Join(e.dir, "tmux.sock")
	tmuxtest.Own(t, socket)
	if out, err := exec.Command(tmuxBinary, "-S", socket, "-f", "/dev/null", "new-session", "-d", "-s", "work", "-x", "120", "-y", "20", "sh", "-c", "stty echoke -echoctl; printf '❯ '; while IFS= read -r line; do printf '\033[2J\033[H❯ '; done").CombinedOutput(); err != nil {
		t.Fatalf("start tmux: %v %s", err, out)
	}

	probe := newCommandProbe(t, socket)
	e.d = delivery.New(delivery.Config{
		Home: e.home, Logger: e.host.log, Timing: daemon.Timing{Scale: scale}, Queue: e.queue.run,
		Lookup: func(name string) (string, bool) { return tmuxBinary, name == "tmux" },
		Tmux:   func(string) (delivery.Typer, error) { return probe, nil },
	})
	s := e.claude("worker", func(r *protocol.SessionRow) {
		r.TmuxSocket, r.TmuxTarget, r.State = socket, "work:0.0", protocol.StateIdle
	})
	e.start()
	// A when-idle command must wait for both the idle state and an empty input.
	eventually(t, "the empty prompt", func() bool {
		view, err := probe.Observer.Screen(context.Background(), "work:0.0")
		return err == nil && tmux.EmptyCommandPrompt(view)
	})
	if out, err := exec.Command(tmuxBinary, "-S", socket, "send-keys", "-t", "work:0.0", "-l", "draft").CombinedOutput(); err != nil {
		t.Fatalf("draft: %v %s", err, out)
	}
	eventually(t, "the draft in the pane", func() bool {
		out, _ := exec.Command(tmuxBinary, "-S", socket, "capture-pane", "-p", "-t", "work:0.0").Output()
		return strings.Contains(string(out), "draft")
	})
	e.applyAll(nil, command(s.lane, "/compact keep the plan", time.Now().Add(time.Hour)))
	// Let discovery move from a working turn to idle while the draft remains.
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateWorking })
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	select {
	case <-probe.dirty:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery did not check the dirty input")
	}
	if len(e.typedReports()) != 0 {
		t.Fatal("typed into a draft")
	}
	if out, err := exec.Command(tmuxBinary, "-S", socket, "send-keys", "-t", "work:0.0", "C-u").CombinedOutput(); err != nil {
		t.Fatalf("clear draft: %v %s", err, out)
	}
	eventually(t, "the command's report", func() bool { return len(e.typedReports()) == 1 })
	eventually(t, "the empty prompt after submission", func() bool {
		out, err := exec.Command(tmuxBinary, "-S", socket, "capture-pane", "-p", "-t", "work:0.0").Output()
		// The fake agent clears the submitted line and redraws its prompt.
		return err == nil && tmux.EmptyCommandPrompt(string(out))
	})
}

func joinedCommandCalls(calls []string) []string {
	var joined []string
	for _, call := range calls {
		if strings.HasPrefix(call, "type ") && len(joined) > 0 && strings.HasPrefix(joined[len(joined)-1], "type ") {
			_, text, _ := strings.Cut(strings.TrimPrefix(call, "type "), " ")
			joined[len(joined)-1] += text
		} else {
			joined = append(joined, call)
		}
	}
	return joined
}

type commandProbe struct {
	*tmux.Observer
	dirty chan struct{}
}

func newCommandProbe(t *testing.T, socket string) *commandProbe {
	t.Helper()
	observer, err := tmux.NewObserver(socket, tmux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return &commandProbe{Observer: observer, dirty: make(chan struct{}, 1)}
}

func (p *commandProbe) Screen(ctx context.Context, target string) (string, error) {
	screen, err := p.Observer.Screen(ctx, target)
	if strings.Contains(screen, "draft") {
		select {
		case p.dirty <- struct{}{}:
		default:
		}
	}
	return screen, err
}

func TestUnconfirmedCommandReportsFailureWithoutSuccessOrRetyping(t *testing.T) {
	e := newEnv(t)
	e.panes.ignoreEnter = true
	s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	e.start()
	cmd := command(s.lane, "/compact keep the plan", time.Now().Add(time.Hour))
	e.applyAll(nil, cmd)
	eventually(t, "submission failure", func() bool {
		events, err := e.journal.Pending(t.Context(), 0, 1000, 1<<24)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Type == protocol.EventSessionCommandFailed {
				return true
			}
		}
		return false
	})
	if len(e.typedReports()) != 0 {
		t.Fatal("unconfirmed command reported success")
	}
	before := len(e.panes.all())
	e.restart()
	e.applyAll(nil, cmd)
	time.Sleep(50 * time.Millisecond)
	if len(e.panes.all()) != before {
		t.Fatal("failed command retyped after restart")
	}
}

func (e *env) commandFailures() int {
	e.t.Helper()
	events, err := e.journal.Pending(context.Background(), 0, 1000, 1<<24)
	if err != nil {
		e.t.Fatal(err)
	}
	n := 0
	for _, event := range events {
		if event.Type == protocol.EventSessionCommandFailed {
			n++
		}
	}
	return n
}

func TestCommandShutdownDuringObservationNeverRetypes(t *testing.T) {
	for _, loseOutcome := range []bool{false, true} {
		t.Run(fmt.Sprintf("journal_failure_%t", loseOutcome), func(t *testing.T) {
			e := newEnv(t)
			e.host.failOutcome.Store(loseOutcome)
			s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
			entered := make(chan struct{}, 1)
			e.panes.onEnter = func() { e.cancel(); entered <- struct{}{} }
			e.start()
			cmd := command(s.lane, "/compact keep the plan", time.Now().Add(time.Hour))
			e.applyAll(nil, cmd)
			select {
			case <-entered:
			case <-time.After(wait):
				t.Fatal("command never entered")
			}
			e.stop()
			// The real journal must retain intent even when the outcome write fails.
			raw, ok, err := e.journal.Applied(t.Context(), "command:"+cmd.ID)
			if err != nil || !ok || !strings.Contains(raw, `"intent":true`) {
				t.Fatalf("intent: %q %v %v", raw, ok, err)
			}
			if !loseOutcome && e.commandFailures() != 1 {
				t.Fatal("canceled delivery did not independently journal failure")
			}
			if len(e.typedReports()) != 0 {
				t.Fatal("canceled observation reported success")
			}
			before := len(e.panes.all())
			e.panes.mu.Lock()
			e.panes.onEnter = nil
			e.panes.mu.Unlock()
			e.host.failOutcome.Store(false)
			e.d = e.newDelivery()
			e.start()
			e.applyAll([]protocol.MessageItem{message(s.lane, "after restart")}, cmd)
			eventually(t, "restarted delivery processed its snapshot", func() bool { return len(s.socket.lines()) == 1 })
			eventually(t, "recovered failure report", func() bool { return e.commandFailures() == 1 })
			if len(e.panes.all()) != before || len(e.typedReports()) != 0 {
				t.Fatal("restart retyped an ambiguous command")
			}
		})
	}
}

func TestCommandIntentJournalFailurePreventsTypingAndRecovers(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("committed_%t", committed), func(t *testing.T) {
			e := newEnv(t)
			e.host.failIntent.Store(!committed)
			e.host.commitIntentError.Store(committed)
			s := e.claude("worker", inPane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
			e.start()
			cmd := command(s.lane, "/compact", time.Now().Add(time.Hour))
			e.applyAll(nil, cmd)
			eventually(t, "failed intent write", func() bool { return e.host.setFailures.Load() > 0 })
			if len(e.panes.all()) != 0 {
				t.Fatal("typed before intent write succeeded")
			}
			if committed {
				eventually(t, "ambiguous committed intent", func() bool { return e.commandFailures() == 1 })
				if len(e.panes.all()) != 0 {
					t.Fatal("retyped an intent after its write reply was lost")
				}
				return
			}
			e.host.failIntent.Store(false)
			eventually(t, "successful retry before any typing", func() bool { return len(e.typedReports()) == 1 })
			if got := joinedCommandCalls(e.panes.all()); len(got) != 2 {
				t.Fatalf("unexpected typing: %v", got)
			}
		})
	}
}
