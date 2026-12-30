package coordinators_test

import (
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// Claude Code screens the fake atcd shows after an attempt: an empty prompt, a command unsent in the input, other
// text in it, and compaction running.
const (
	screenIdle      = "────\n❯ \n────\n  ? for shortcuts"
	screenTyped     = "────\n❯ /compact\n────\n  ? for shortcuts"
	screenOther     = "────\n❯ /compact and a message typed after it\n────\n  ? for shortcuts"
	screenCompactor = "✻ Compacting conversation…\n\n────\n❯ \n────\n  esc to interrupt"
)

// A coordinator's stored command, typed by a console that just started (X72): what atcd answers and what the
// coordinator's screen then shows decide whether it is tried again, taken as submitted, given one Enter, or
// reported. Only a truly unknown state tells the coordinator and the owner, and no key but one Enter on exactly the
// command is ever sent after an attempt.
func TestSelfCommandAfterRestartSettlesFromItsScreen(t *testing.T) {
	for screen, want := range map[string]struct{ submitted, empty, running, awaits bool }{
		screenIdle: {submitted: true, empty: true}, screenTyped: {awaits: true}, screenOther: {},
		screenCompactor: {submitted: true, running: true},
	} {
		if tmux.CommandScreenSubmitted(screen) != want.submitted || tmux.EmptyCommandPrompt(screen) != want.empty ||
			tmux.CommandAwaitsEnter(screen, "/compact") != want.awaits {
			t.Fatalf("fixture %q does not read as the test assumes", screen)
		}
	}
	for _, tc := range []struct {
		name               string
		code               string // atcd's answer to the first attempt
		screen, afterEnter string
		expired            bool
		// what follows
		attempts int    // command inputs typed over both ticks
		enters   int    // Enter keys sent after an attempt
		notice   string // the coordinator's notice, if any
		sent     bool   // session.command_sent written
	}{
		// atcd X72 refuses before the first keystroke while the prompt is not ready: the next tick types it.
		{name: "not typed yet", code: protocol.PaneCodeCommandNotTyped, screen: screenOther, attempts: 2, sent: true},
		// An older atcd says command_input: no Enter was sent, and an empty prompt means nothing is left.
		{name: "older atcd, prompt empty", code: "command_input", screen: screenIdle, attempts: 2, sent: true},
		// Enter may have been sent and compaction runs: it was submitted.
		{name: "unconfirmed, compaction running", code: "command_submit", screen: screenCompactor, attempts: 1, sent: true},
		{name: "unconfirmed, prompt empty", code: "command_submit", screen: screenIdle, attempts: 1, sent: true},
		// The command sits unsent in the input: one Enter submits it.
		{name: "unconfirmed, command in the input", code: "command_submit", screen: screenTyped, afterEnter: screenCompactor, attempts: 1, enters: 1, sent: true},
		// Negative cases: no Enter on other text, and an Enter that changes nothing is reported, never repeated.
		{name: "unconfirmed, other text in the input", code: "command_submit", screen: screenOther, attempts: 1, notice: "submission was not confirmed"},
		{name: "older atcd, other text in the input", code: "command_input", screen: screenOther, attempts: 1, notice: "submission was not confirmed"},
		{name: "unconfirmed, Enter changes nothing", code: "command_submit", screen: screenTyped, attempts: 1, enters: 1, notice: "submission was not confirmed"},
		// A command past its hour that its machine keeps refusing is dropped with a notice, not tried forever.
		{name: "not typed, past the hour", code: protocol.PaneCodeCommandNotTyped, screen: screenOther, expired: true, attempts: 1, notice: "never found your prompt empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour))
			eventually(t, "the initial module tick", func() bool { return coordinators.CommandReads(r.coord) > 0 })
			alpha := r.machine("alpha")
			pane := alpha.servePanes()
			pane.mu.Lock()
			pane.commandError, pane.commandCode, pane.refusals = "refused", tc.code, 1
			pane.screen, pane.afterEnter = tc.screen, tc.afterEnter
			pane.mu.Unlock()
			p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
			coord := r.coordinator(alpha, p.ID)
			r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateWorking, "")
			if reply, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact"}); err != nil || !reply.Queued {
				t.Fatalf("queue: %+v, %v", reply, err)
			}
			// The console restarts with the command stored; the coordinator's turn ends.
			coordinators.StopSupervisor(r.coord)
			fresh := coordinators.RestartSelfCommands(r.coord)
			if tc.expired {
				r.clock.Advance(coordinators.SelfCommandTTL + time.Millisecond)
			}
			r.state(coord.LaneID, store.StateIdle, "")
			before := len(alpha.desiredMessages())
			coordinators.TypeSelfCommands(t.Context(), fresh)
			coordinators.TypeSelfCommands(t.Context(), fresh)

			attempts, enters := 0, 0
			for _, in := range pane.typed() {
				switch {
				case in.Command && in.Text == "/compact" && strings.Join(in.Keys, ",") == "Enter":
					attempts++
				case !in.Command && in.Text == "" && strings.Join(in.Keys, ",") == "Enter":
					enters++
				default:
					t.Fatalf("unexpected input: %+v", in)
				}
			}
			if attempts != tc.attempts || enters != tc.enters {
				t.Fatalf("attempts=%d enters=%d, want %d and %d", attempts, enters, tc.attempts, tc.enters)
			}
			if rows, err := r.st.ListSelfCommands(t.Context()); err != nil || len(rows) != 0 {
				t.Fatalf("left stored: %+v, %v", rows, err)
			}
			var notices []string
			for _, message := range alpha.desiredMessages()[before:] {
				if message.LaneID == coord.LaneID {
					notices = append(notices, message.Body)
				}
			}
			switch {
			case tc.notice == "" && len(notices) != 0:
				t.Fatalf("unexpected notices: %q", notices)
			case tc.notice != "" && (len(notices) != 1 || !strings.Contains(notices[0], tc.notice)):
				t.Fatalf("notices = %q, want one with %q", notices, tc.notice)
			}
			if sent := commandSent(t, r, coord.LaneID); sent != tc.sent {
				t.Fatalf("command_sent = %v, want %v", sent, tc.sent)
			}
		})
	}
}

// commandSent says session.command_sent was written for the lane.
func commandSent(t *testing.T, r *rig, lane string) bool {
	t.Helper()
	events, err := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandSent, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.SubjectID == lane || strings.Contains(string(e.Data), lane) {
			return true
		}
	}
	return false
}
