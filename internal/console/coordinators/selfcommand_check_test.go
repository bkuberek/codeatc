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
// text in it, compaction running above an empty input, and compaction running with the command still in the input.
const (
	screenIdle       = "────\n❯ \n────\n  ? for shortcuts"
	screenTyped      = "────\n❯ /compact\n────\n  ? for shortcuts"
	screenOther      = "────\n❯ /compact and a message typed after it\n────\n  ? for shortcuts"
	screenCompactor  = "✻ Compacting conversation…\n\n────\n❯ \n────\n  esc to interrupt"
	screenStillTyped = "✻ Compacting conversation…\n\n────\n❯ /compact\n────\n  esc to interrupt"
)

// A coordinator's stored command, typed by a console that just started (X72): how far atcd says the attempt got,
// and what the coordinator's screen then shows once it settled, decide whether it is tried again, taken as
// submitted, given one guarded Enter, or reported. Only a command that typed nothing is tried again, at most three
// times; an empty prompt means submitted only after atcd's own Enter; and no key is ever sent after an attempt but
// the guarded Enter, which atcd checks against a fresh screen.
func TestSelfCommandAfterRestartSettlesFromItsScreen(t *testing.T) {
	for screen, want := range map[string]struct{ empty, runningEmpty, awaits bool }{
		screenIdle: {empty: true}, screenTyped: {awaits: true}, screenOther: {},
		screenCompactor: {runningEmpty: true}, screenStillTyped: {},
	} {
		if tmux.EmptyCommandPrompt(screen) != want.empty || tmux.CommandRunningEmpty(screen) != want.runningEmpty ||
			tmux.CommandAwaitsEnter(screen, "/compact") != want.awaits {
			t.Fatalf("fixture %q does not read as the test assumes", screen)
		}
	}
	unsettled := make([]string, 0, 120)
	for range 60 {
		unsettled = append(unsettled, screenOther, screenTyped)
	}
	const (
		notConfirmed = "submission was not confirmed"
		notSubmitted = "typed at your prompt but not submitted"
		maybe        = "may or may not have been submitted"
	)
	for _, tc := range []struct {
		name               string
		code               string // atcd's answer to the attempts it refuses
		refusals           int    // how many attempts it refuses (1 when 0)
		closeCommand       bool   // the relay closes instead of answering
		screen, afterEnter string
		screens            []string // more screens after the first, 50 milliseconds apart
		enterCode          string   // atcd's refusal of a guarded Enter
		noGuardedEnter     bool     // the machine's atcd does not name command_enter
		expired            bool
		// what follows
		attempts int    // command inputs typed over the ticks
		enters   int    // guarded Enters asked for
		notice   string // the coordinator's notice, if any
		sent     bool   // session.command_sent written
	}{
		// Nothing was typed: a refusal before the first keystroke, or a full request queue, is tried again.
		{name: "not typed yet", code: protocol.PaneCodeCommandNotTyped, screen: screenOther, attempts: 2, sent: true},
		{name: "queue full", code: "busy", screen: screenIdle, attempts: 2, sent: true},
		// At most three attempts that type nothing, then a notice that says nothing was typed.
		{name: "not typed three times", code: protocol.PaneCodeCommandNotTyped, refusals: 3, screen: screenIdle, attempts: 3, notice: "refused it 3 times"},
		{name: "not typed, past the hour", code: protocol.PaneCodeCommandNotTyped, screen: screenOther, expired: true, attempts: 1, notice: "refused it once"},
		// Typed but no Enter: an empty prompt is a command not submitted, never one submitted or typed again.
		{name: "command_input, prompt empty", code: "command_input", screen: screenIdle, attempts: 1, notice: notSubmitted},
		{name: "failed, prompt empty", code: "failed", screen: screenIdle, attempts: 1, notice: notSubmitted},
		{name: "command_input, compaction running", code: "command_input", screen: screenCompactor, attempts: 1, notice: notSubmitted},
		// atcd's Enter went out: an empty prompt or a running turn above an empty input is a submitted command.
		{name: "unconfirmed, compaction running", code: "command_submit", screen: screenCompactor, attempts: 1, sent: true},
		{name: "unconfirmed, prompt empty", code: "command_submit", screen: screenIdle, attempts: 1, sent: true},
		// The command sits unsent in the input: one guarded Enter submits it.
		{name: "unconfirmed, command in the input", code: "command_submit", screen: screenTyped, afterEnter: screenCompactor, attempts: 1, enters: 1, sent: true},
		{name: "command_input, command in the input", code: "command_input", screen: screenTyped, afterEnter: screenCompactor, attempts: 1, enters: 1, sent: true},
		// Negative cases.
		{name: "unconfirmed, compaction running with the command in the input", code: "command_submit", screen: screenStillTyped, attempts: 1, notice: notConfirmed},
		{name: "unconfirmed, other text in the input", code: "command_submit", screen: screenOther, attempts: 1, notice: notConfirmed},
		{name: "command_input, other text in the input", code: "command_input", screen: screenOther, attempts: 1, notice: notConfirmed},
		{name: "guarded Enter refused", code: "command_submit", screen: screenTyped, enterCode: protocol.PaneCodeCommandNoEnter, attempts: 1, enters: 1, notice: notConfirmed},
		{name: "guarded Enter unconfirmed", code: "command_submit", screen: screenTyped, enterCode: "command_submit", attempts: 1, enters: 1, notice: notConfirmed},
		{name: "atcd without the guarded Enter", code: "command_submit", screen: screenTyped, noGuardedEnter: true, attempts: 1, notice: notConfirmed},
		{name: "a screen that never settles", code: "command_submit", screen: screenTyped, screens: unsettled, attempts: 1, notice: notConfirmed},
		{name: "lost answer, prompt empty", closeCommand: true, screen: screenIdle, attempts: 1, notice: maybe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour))
			eventually(t, "the initial module tick", func() bool { return coordinators.CommandReads(r.coord) > 0 })
			var alpha *machine
			if tc.noGuardedEnter {
				alpha = r.machine("alpha")
			} else {
				alpha = r.machine("alpha", protocol.FeatureCommandEnter)
			}
			pane := alpha.servePanes()
			refusals := max(tc.refusals, 1)
			pane.mu.Lock()
			pane.commandError, pane.commandCode, pane.refusals, pane.closeCommand = "refused", tc.code, refusals, tc.closeCommand
			pane.screen, pane.afterEnter, pane.screens, pane.enterCode = tc.screen, tc.afterEnter, tc.screens, tc.enterCode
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
			// A tick, then the ticks of the next attempts: one minute later, and five minutes after that. A tick
			// before an attempt is due types nothing.
			coordinators.TypeSelfCommands(t.Context(), fresh)
			coordinators.TypeSelfCommands(t.Context(), fresh)
			r.clock.Advance(time.Minute)
			coordinators.TypeSelfCommands(t.Context(), fresh)
			r.clock.Advance(5 * time.Minute)
			coordinators.TypeSelfCommands(t.Context(), fresh)

			attempts := 0
			for _, in := range pane.typed() {
				if !in.Command || in.Text != "/compact" || strings.Join(in.Keys, ",") != "Enter" {
					t.Fatalf("unexpected input: %+v", in)
				}
				attempts++
			}
			enters := pane.guardedEnters()
			if attempts != tc.attempts || len(enters) != tc.enters {
				t.Fatalf("attempts=%d guarded enters=%d, want %d and %d", attempts, len(enters), tc.attempts, tc.enters)
			}
			for _, enter := range enters {
				if enter.Text != "/compact" || enter.Generation != coord.Generation {
					t.Fatalf("guarded Enter %+v, want /compact in generation %d", enter, coord.Generation)
				}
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
			if strings.Contains(tc.notice, "refused it") && strings.Contains(notices[0], "may have been typed") {
				t.Fatalf("a command that typed nothing is told it may have been typed: %q", notices[0])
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
