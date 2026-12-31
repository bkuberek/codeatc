package coordinators_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// screenOfPane is what the fake atcd shows on every pane it serves: a permission dialog, in colour, under blank rows.
const screenOfPane = "\x1b[1mworking\x1b[0m\n\nDo you want to proceed?\n\x1b[36m> 1. Yes\x1b[0m\n  2. No\n\n\n"

// panes is a machine's atcd for pane relays: it opens every pane relay its desired state asks for, sends the screen
// of the pane, keeps the input frames the console sends, and acknowledges each, as atcd does once tmux typed it.
type panes struct {
	closeCommand bool
	commandError string
	// commandCode is the code of commandError's frame (command_submit when empty), and refusals how many command
	// inputs get it before the others are acknowledged (all of them when 0).
	commandCode string
	refusals    int
	// screen is the screen sent when a relay opens (screenOfPane when empty), and afterEnter the one sent after
	// an Enter that is not part of a command, or after an acknowledged guarded Enter (command_enter); enterCode is the
	// code atcd refuses a guarded Enter with (acknowledged when empty), and screens more screens sent, one each 50
	// milliseconds, after the opening one.
	screen, afterEnter string
	enterCode          string
	screens            []string
	enters             []protocol.CommandEnter
	mu                 sync.Mutex
	inputs             []protocol.Input
}

func (m *machine) servePanes() *panes {
	f := &panes{}
	ctx, cancel := context.WithCancel(context.Background())
	m.r.t.Cleanup(cancel)
	go func() {
		opened := map[string]bool{}
		for ctx.Err() == nil {
			if d, err := m.client.Desired(ctx, m.epoch, 0); err == nil {
				for _, item := range d.Relays {
					if item.Kind != protocol.RelayPane || opened[item.RelayID] {
						continue
					}
					opened[item.RelayID] = true
					if conn, err := m.client.DialRelay(ctx, m.epoch, item.RelayID); err == nil {
						go f.serve(ctx, conn, item)
					}
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return f
}

func (f *panes) serve(ctx context.Context, conn *websocket.Conn, item protocol.RelayItem) {
	defer func() { _ = conn.CloseNow() }()
	f.mu.Lock()
	opening := f.screen
	f.mu.Unlock()
	if opening == "" {
		opening = screenOfPane
	}
	if screen, err := protocol.EncodeFrame(protocol.NewScreen(item.LaneID, item.Generation, opening)); err == nil {
		if err := conn.Write(ctx, websocket.MessageText, screen); err != nil {
			return
		}
	}
	f.mu.Lock()
	more := f.screens
	f.mu.Unlock()
	if len(more) > 0 {
		go func() {
			for _, next := range more {
				select {
				case <-ctx.Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
				screen, _ := protocol.EncodeFrame(protocol.NewScreen(item.LaneID, item.Generation, next))
				if conn.Write(ctx, websocket.MessageText, screen) != nil {
					return
				}
			}
		}()
	}
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		frame, err := protocol.DecodeConsoleFrame(data)
		if err != nil {
			continue
		}
		if enter, ok := frame.(protocol.CommandEnter); ok {
			if !f.enter(ctx, conn, item, enter) {
				return
			}
			continue
		}
		in, ok := frame.(protocol.Input)
		if !ok {
			continue
		}
		f.mu.Lock()
		f.inputs = append(f.inputs, in)
		commandError, commandCode, afterEnter := f.commandError, f.commandCode, f.afterEnter
		if in.Command && commandError != "" && f.refusals > 0 {
			if f.refusals--; f.refusals == 0 {
				f.commandError = ""
			}
		}
		closeCommand := f.closeCommand
		f.mu.Unlock()
		if commandCode == "" {
			commandCode = "command_submit"
		}
		if in.Command && closeCommand {
			return
		}
		var response protocol.Frame = protocol.NewAck(in.ReqID)
		if in.Command && commandError != "" {
			response = protocol.NewErrorFrame(in.ReqID, commandCode, commandError)
		}
		ack, _ := protocol.EncodeFrame(response)
		if err := conn.Write(ctx, websocket.MessageText, ack); err != nil {
			return
		}
		if !in.Command && afterEnter != "" && strings.Join(in.Keys, ",") == "Enter" {
			screen, _ := protocol.EncodeFrame(protocol.NewScreen(item.LaneID, item.Generation, afterEnter))
			if err := conn.Write(ctx, websocket.MessageText, screen); err != nil {
				return
			}
		}
	}
}

// enter answers a guarded Enter: refused with enterCode, or acknowledged and followed by afterEnter.
func (f *panes) enter(ctx context.Context, conn *websocket.Conn, item protocol.RelayItem, enter protocol.CommandEnter) bool {
	f.mu.Lock()
	f.enters = append(f.enters, enter)
	code, afterEnter := f.enterCode, f.afterEnter
	f.mu.Unlock()
	var response protocol.Frame = protocol.NewAck(enter.ReqID)
	if code != "" {
		response = protocol.NewErrorFrame(enter.ReqID, code, "refused")
	}
	answer, _ := protocol.EncodeFrame(response)
	if conn.Write(ctx, websocket.MessageText, answer) != nil {
		return false
	}
	if code == "" && afterEnter != "" {
		screen, _ := protocol.EncodeFrame(protocol.NewScreen(item.LaneID, item.Generation, afterEnter))
		return conn.Write(ctx, websocket.MessageText, screen) == nil
	}
	return true
}

// guardedEnters is the guarded Enters the console asked for.
func (f *panes) guardedEnters() []protocol.CommandEnter {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]protocol.CommandEnter(nil), f.enters...)
}

func (f *panes) typed() []protocol.Input {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]protocol.Input(nil), f.inputs...)
}

// command calls atc_command as a session of the machine.
func (m *machine) command(lane string, in protocol.LabCommand) (protocol.LabCommandReply, error) {
	return m.client.LabCommand(m.r.t.Context(), protocol.LabCommandRequest{
		Epoch: m.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 1}, LabCommand: in,
	})
}

// nextPID tells the processes of started launches apart.
var nextPID atomic.Int32

// started moves a launch to a live session in a tmux pane of the console's server, in the given state.
func (r *rig) started(launch protocol.LabLaunchReply, state, reason string) store.Session {
	r.t.Helper()
	if _, _, err := r.st.ApplyLaunchStarted(r.t.Context(), store.LaunchStarted{
		LaunchID: launch.LaunchID, PID: 4000 + int(nextPID.Add(1)), ProcessStartedAt: r.clock.Now().UnixMilli(),
		TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "lab-" + strings.ToLower(launch.LaneID) + ":@1.%1",
	}); err != nil {
		r.t.Fatal(err)
	}
	return r.state(launch.LaneID, state, reason)
}

// state moves a live session to a state, through working so that a new reason of the same state is written.
func (r *rig) state(lane, state, reason string) store.Session {
	r.t.Helper()
	for _, c := range []store.StateChange{{To: store.StateWorking, Source: store.StateSourceProcess}, {To: state, Reason: reason, Source: store.StateSourceProcess}} {
		if _, _, err := r.st.SetSessionState(r.t.Context(), lane, c); err != nil {
			r.t.Fatal(err)
		}
	}
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// A coordinator types /compact and /clear at its idle workers' prompts through the owner's pane input, and is refused
// for anything else: a command off the list, a session that is not its project's worker, a worker that is not at its
// prompt, and while a kill switch is on.
func TestCoordinatorCommandsItsWorkers(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	pane := alpha.servePanes()
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous", "max_workers": 6})
	other := r.project(map[string]any{"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}},
		"autonomy": "autonomous"})
	coord, otherCoord := r.coordinator(alpha, p.ID), r.coordinator(alpha, other.ID)

	launch := func(coordinator, provider string) protocol.LabLaunchReply {
		t.Helper()
		reply, err := alpha.launch(coordinator, protocol.LabLaunch{Machine: "alpha", Provider: provider, Prompt: "work"})
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	claude := r.started(launch(coord.LaneID, "claude"), store.StateIdle, "")
	codex := r.started(launch(coord.LaneID, "codex"), store.StateWaitingForInput, protocol.StateReasonAwaitingInput)
	pending := launch(coord.LaneID, "claude")
	otherWorker := r.started(launch(otherCoord.LaneID, "claude"), store.StateIdle, "")
	ownersLaunch, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{
		Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabLaunch: protocol.LabLaunch{Machine: "alpha", Provider: "claude", Project: "zeta", Prompt: "mine"},
	})
	if err != nil {
		t.Fatal(err)
	}
	owners := r.started(ownersLaunch, store.StateIdle, "")
	observed := beta.beat(r.observedRow(300, p.ID))[300]

	// The happy paths: the text, then Enter, as the owner's pane input types it.
	reply, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: claude.LaneID, Command: "/compact", Instructions: "  keep the test plan  "})
	if err != nil || reply.Command != protocol.CommandCompact || reply.LaneID != claude.LaneID || reply.Handle != claude.Handle || reply.Generation != 1 {
		t.Fatalf("/compact = %+v, %v", reply, err)
	}
	reply, err = alpha.command(coord.LaneID, protocol.LabCommand{LaneID: codex.LaneID, Command: "clear"})
	if err != nil || reply.Command != protocol.CommandNew {
		t.Fatalf("/clear to Codex = %+v, %v, want /new", reply, err)
	}
	typed := pane.typed()
	if len(typed) != 2 || !typed[0].Command || !typed[1].Command || typed[0].Text != "/compact keep the test plan" || strings.Join(typed[0].Keys, ",") != "Enter" ||
		typed[1].Text != "/new" || strings.Join(typed[1].Keys, ",") != "Enter" {
		t.Fatalf("atcd was asked to type %+v", typed)
	}
	events, err := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandSent, 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("command events = %+v, %v", events, err)
	}
	var sent protocol.CommandSent
	if err := json.Unmarshal(events[0].Data, &sent); err != nil || events[0].ActorKind != store.ActorSession || events[0].ActorID != coord.LaneID ||
		events[0].SubjectID != claude.LaneID || sent.Command != protocol.CommandCompact || sent.InstructionsBytes != len("keep the test plan") ||
		strings.Contains(string(events[0].Data), "test plan") {
		t.Errorf("event = %+v %s, %v", events[0], events[0].Data, err)
	}

	// A command off the list, or one the worker's provider lacks, is refused with what is allowed.
	for name, in := range map[string]protocol.LabCommand{
		"free text":                {LaneID: claude.LaneID, Command: "/model opus"},
		"/new to Claude Code":      {LaneID: claude.LaneID, Command: "/new"},
		"instructions to Codex":    {LaneID: codex.LaneID, Command: "/compact", Instructions: "keep it"},
		"instructions with /clear": {LaneID: claude.LaneID, Command: "/clear", Instructions: "x"},
		"two lines":                {LaneID: claude.LaneID, Command: "/compact", Instructions: "a\nb"},
		"too long":                 {LaneID: claude.LaneID, Command: "/compact", Instructions: strings.Repeat("é", protocol.MaxCommandInstructions+1)},
	} {
		if _, err := alpha.command(coord.LaneID, in); codeOf(err) != protocol.CodeInvalid {
			t.Errorf("%s = %v, want invalid", name, err)
		} else if name != "two lines" && name != "too long" && !strings.Contains(err.Error(), "/compact (with optional instructions), /clear and /rename") {
			t.Errorf("%s: the refusal does not list the commands: %v", name, err)
		}
	}

	// Only a coordinator, and only to the workers coordinators launched for its project.
	for name, call := range map[string]func() error{
		"a worker": func() error {
			_, err := alpha.command(claude.LaneID, protocol.LabCommand{LaneID: codex.LaneID, Command: "/compact"})
			return err
		},
		"/clear to itself": func() error {
			_, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/clear"})
			return err
		},
		"another project's": func() error {
			_, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: otherWorker.LaneID, Command: "/compact"})
			return err
		},
		"an observed session": func() error {
			_, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: observed, Command: "/compact"})
			return err
		},
		"the owner's launch": func() error {
			_, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: owners.LaneID, Command: "/compact"})
			return err
		},
		"the owner at the shell": func() error {
			_, err := alpha.client.LabCommand(t.Context(), protocol.LabCommandRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
				LabCommand: protocol.LabCommand{LaneID: claude.LaneID, Command: "/compact"}})
			return err
		},
	} {
		if err := call(); codeOf(err) != protocol.CodeForbidden {
			t.Errorf("%s = %v, want forbidden", name, err)
		}
	}

	// Only at the prompt: never while it works or waits on a permission prompt, and never with no pane.
	r.state(claude.LaneID, store.StateWorking, "")
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: claude.LaneID, Command: "/compact"}); codeOf(err) != protocol.CodeBusy {
		t.Errorf("to a working worker = %v, want busy", err)
	}
	r.state(claude.LaneID, store.StateWaitingForInput, protocol.StateReasonAwaitingPermission)
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: claude.LaneID, Command: "/clear"}); codeOf(err) != protocol.CodeBusy ||
		!strings.Contains(err.Error(), "permission prompt") {
		t.Errorf("to a permission prompt = %v, want busy", err)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: pending.LaneID, Command: "/compact"}); codeOf(err) != protocol.CodeNoPane {
		t.Errorf("to a worker in no pane = %v, want no_pane", err)
	}
	// /rename is typed even while the worker works, and the console takes the name at once; Codex has no /rename.
	r.state(claude.LaneID, store.StateWorking, "")
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: claude.LaneID, Command: "rename", Instructions: " screens-1 "}); err != nil {
		t.Fatalf("rename = %v", err)
	}
	if s, _ := r.st.GetSession(t.Context(), claude.LaneID); deref(s.Title) != "screens-1" {
		t.Errorf("title after rename = %v", s.Title)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: codex.LaneID, Command: "/rename", Instructions: "x"}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("rename a Codex worker = %v, want invalid", err)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: claude.LaneID, Command: "/rename"}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("rename with no name = %v, want invalid", err)
	}
	r.state(claude.LaneID, store.StateIdle, "")

	// Not while the project is paused or hands-off is on.
	for _, sw := range []struct {
		on, off string
		body    any
	}{
		{"/v1/projects/zeta/pause", "/v1/projects/zeta/resume", map[string]any{}},
		{"/v1/hands-off", "/v1/hands-off", nil},
	} {
		on, off := sw.body, sw.body
		if sw.body == nil {
			on, off = map[string]bool{"on": true}, map[string]bool{"on": false}
		}
		if got := r.do(http.MethodPost, sw.on, on); got.status != http.StatusOK {
			t.Fatalf("%s = %d %s", sw.on, got.status, got.body)
		}
		if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: claude.LaneID, Command: "/compact"}); codeOf(err) != protocol.CodePaused {
			t.Errorf("after %s = %v, want paused", sw.on, err)
		}
		if got := r.do(http.MethodPost, sw.off, off); got.status != http.StatusOK {
			t.Fatalf("%s = %d %s", sw.off, got.status, got.body)
		}
	}
	if len(pane.typed()) != 3 || pane.typed()[2].Text != "/rename screens-1" {
		t.Errorf("a refused command reached the pane: %+v", pane.typed())
	}

	// A coordinator compacts itself: the command waits while its turn runs, and is typed once it is idle.
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateWorking, "")
	self, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact", Instructions: "keep the plan"})
	if err != nil || !self.Queued || self.Command != protocol.CommandCompact {
		t.Fatalf("/compact to itself = %+v, %v", self, err)
	}
	r.sweeps(4)
	if len(pane.typed()) != 3 {
		t.Fatalf("the coordinator's /compact was typed during its turn: %+v", pane.typed())
	}
	r.state(coord.LaneID, store.StateIdle, "")
	eventually(t, "the coordinator's /compact to be typed once it is idle", func() bool {
		typed := pane.typed()
		return len(typed) == 4 && typed[3].Command && strings.Join(typed[3].Keys, ",") == "Enter" && typed[3].Text == "/compact keep the plan"
	})
}

// A coordinator reads a worker's dialog with atc_screen and answers it with atc_answer, through the owner's pane
// input: a key, or text with Enter, only while the worker waits on input, and never for a session that is not its
// project's worker. Reading is allowed while the project is paused; typing is not.
func TestCoordinatorReadsAndAnswersItsWorkers(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	pane := alpha.servePanes()
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous", "max_workers": 6})
	other := r.project(map[string]any{"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}},
		"autonomy": "autonomous"})
	coord, otherCoord := r.coordinator(alpha, p.ID), r.coordinator(alpha, other.ID)
	launch := func(coordinator string) protocol.LabLaunchReply {
		t.Helper()
		reply, err := alpha.launch(coordinator, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	worker := r.started(launch(coord.LaneID), store.StateWaitingForInput, protocol.StateReasonAwaitingPermission)
	otherWorker := r.started(launch(otherCoord.LaneID), store.StateWaitingForInput, protocol.StateReasonAwaitingInput)
	screen := func(lane string, lines int) (protocol.LabScreenReply, error) {
		return alpha.client.LabScreen(t.Context(), protocol.LabScreenRequest{
			Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID, Generation: 1},
			LabScreen: protocol.LabScreen{LaneID: lane, Lines: lines},
		})
	}
	answer := func(from, lane string, in protocol.LabAnswer) (protocol.LabAnswerReply, error) {
		in.LaneID = lane
		return alpha.client.LabAnswer(t.Context(), protocol.LabAnswerRequest{
			Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: from, Generation: 1}, LabAnswer: in,
		})
	}

	// The screen is plain text, from the bottom, without the blank rows below it, and says why the worker waits.
	got, err := screen(worker.LaneID, 3)
	if err != nil || got.Lines != "Do you want to proceed?\n> 1. Yes\n  2. No" || got.State != store.StateWaitingForInput ||
		got.StateReason != protocol.StateReasonAwaitingPermission || got.Generation != 1 {
		t.Fatalf("screen = %+v, %v", got, err)
	}
	if all, err := screen(worker.Handle, 0); err != nil || strings.Contains(all.Lines, "\x1b") || !strings.HasPrefix(all.Lines, "working\n\nDo you want") {
		t.Errorf("the whole screen = %q, %v", all.Lines, err)
	}

	// A key reaches the pane, and the event keeps the key and the size of the text, never the text.
	reply, err := answer(coord.LaneID, worker.LaneID, protocol.LabAnswer{Key: "Down"})
	if err != nil || reply.LaneID != worker.LaneID || reply.Generation != 1 {
		t.Fatalf("answer = %+v, %v", reply, err)
	}
	if reply, err := answer(coord.LaneID, "handle:"+worker.Handle, protocol.LabAnswer{Text: "hunter2", Enter: true}); err != nil || reply.LaneID != worker.LaneID {
		t.Fatal(err)
	}
	typed := pane.typed()
	if len(typed) != 2 || strings.Join(typed[0].Keys, ",") != "Down" || typed[0].Text != "" || typed[1].Text != "hunter2" || strings.Join(typed[1].Keys, ",") != "Enter" {
		t.Fatalf("atcd was asked to type %+v", typed)
	}
	events, err := r.st.EventsOfType(t.Context(), protocol.EventSessionAnswerSent, 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("answer events = %+v, %v", events, err)
	}
	var sent protocol.AnswerSent
	if err := json.Unmarshal(events[1].Data, &sent); err != nil || events[1].ActorID != coord.LaneID || events[1].SubjectID != worker.LaneID ||
		sent.TextBytes != len("hunter2") || !sent.Enter || strings.Contains(string(events[1].Data), "hunter2") {
		t.Errorf("event = %+v %s, %v", events[1], events[1].Data, err)
	}

	// Never to the coordinator itself, another project's worker, or by the owner.
	for name, call := range map[string]func() error{
		"answer to itself": func() error {
			_, err := answer(coord.LaneID, coord.LaneID, protocol.LabAnswer{Key: "Down"})
			return err
		},
		"answer to another project's": func() error {
			_, err := answer(coord.LaneID, otherWorker.LaneID, protocol.LabAnswer{Key: "Down"})
			return err
		},
		"answer from a worker": func() error {
			_, err := answer(worker.LaneID, worker.LaneID, protocol.LabAnswer{Key: "Down"})
			return err
		},
		"answer by the owner": func() error {
			_, err := alpha.client.LabAnswer(t.Context(), protocol.LabAnswerRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
				LabAnswer: protocol.LabAnswer{LaneID: worker.LaneID, Key: "Down"}})
			return err
		},
		"screen of itself":            func() error { _, err := screen(coord.LaneID, 0); return err },
		"screen of another project's": func() error { _, err := screen(otherWorker.LaneID, 0); return err },
	} {
		if err := call(); codeOf(err) != protocol.CodeForbidden {
			t.Errorf("%s = %v, want forbidden", name, err)
		}
	}

	// An answer is the pane input's own: a bare digit is a key, and text and key together are refused.
	if _, err := answer(coord.LaneID, worker.LaneID, protocol.LabAnswer{Key: "1"}); err != nil {
		t.Errorf("the key 1 = %v", err)
	}
	for name, in := range map[string]protocol.LabAnswer{
		"text and key": {Text: "x", Key: "Enter"}, "nothing": {}, "control text": {Text: "a\x1bb", Enter: true}, "no such key": {Key: "Fire"},
	} {
		if _, err := answer(coord.LaneID, worker.LaneID, in); codeOf(err) != protocol.CodeInvalid {
			t.Errorf("%s = %v, want invalid", name, err)
		}
	}

	// Only a worker that waits on input takes an answer, whatever the reason; a worker at its prompt takes a message.
	r.state(worker.LaneID, store.StateIdle, "")
	if _, err := answer(coord.LaneID, worker.LaneID, protocol.LabAnswer{Key: "Down"}); codeOf(err) != protocol.CodeBusy ||
		!strings.Contains(err.Error(), "not waiting on input") {
		t.Errorf("answer to an idle worker = %v, want busy", err)
	}
	r.state(worker.LaneID, store.StateWorking, "")
	if _, err := answer(coord.LaneID, worker.LaneID, protocol.LabAnswer{Key: "Down"}); codeOf(err) != protocol.CodeBusy {
		t.Errorf("answer to a working worker = %v, want busy", err)
	}
	r.state(worker.LaneID, store.StateWaitingForInput, protocol.StateReasonAwaitingInput)
	if _, err := answer(coord.LaneID, worker.LaneID, protocol.LabAnswer{Key: "Enter"}); err != nil {
		t.Errorf("answer to a question = %v", err)
	}

	// Paused: no typing, but the screen still reads.
	if got := r.do(http.MethodPost, "/v1/projects/zeta/pause", map[string]any{}); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	if _, err := answer(coord.LaneID, worker.LaneID, protocol.LabAnswer{Key: "Enter"}); codeOf(err) != protocol.CodePaused {
		t.Errorf("answer while paused = %v, want paused", err)
	}
	if _, err := screen(worker.LaneID, 0); err != nil {
		t.Errorf("screen while paused = %v", err)
	}
	if n := len(pane.typed()); n != 4 {
		t.Errorf("%d inputs reached the pane, want 4", n)
	}
}

// commandsOf reads the commands of a machine's desired state.
func (m *machine) commandsOf() []protocol.CommandItem {
	m.r.t.Helper()
	d, err := m.client.Desired(m.r.t.Context(), m.epoch, 0)
	if err != nil {
		m.r.t.Fatal(err)
	}
	return d.Commands
}

// With when_idle, a coordinator's command to a worker that is not at its prompt is queued, not refused: the console
// answers 202 with the command's ID, keeps one per worker, offers it to the worker's machine in desired state, holds
// it while the project is paused, drops it when the machine reports it typed, and expires it after its timeout.
func TestCoordinatorQueuesACommandUntilItsWorkerIsAtItsPrompt(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWorking, "")
	pendingLaunch, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}

	// A command queued by the worker's handle names the lane from then on, and the answer adds the handle.
	first, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.Handle, Command: "/compact", Instructions: "keep the plan", WhenIdle: true})
	if err != nil || !first.Queued || first.CommandID == "" || first.Command != protocol.CommandCompact || first.ReplacedCommandID != "" ||
		first.LaneID != worker.LaneID || first.Handle != worker.Handle ||
		first.ExpiresAt != r.clock.Now().Add(protocol.DefaultCommandTimeout).UnixMilli() {
		t.Fatalf("queued /compact = %+v, %v", first, err)
	}
	second, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/clear", WhenIdle: true, TimeoutMs: time.Hour.Milliseconds()})
	if err != nil || second.ReplacedCommandID != first.CommandID || second.ReplacedCommand != protocol.CommandCompact ||
		second.ExpiresAt != r.clock.Now().Add(time.Hour).UnixMilli() {
		t.Fatalf("the replacing /clear = %+v, %v", second, err)
	}
	if got := alpha.commandsOf(); len(got) != 1 || got[0].ID != second.CommandID || got[0].Text != "/clear" ||
		got[0].LaneID != worker.LaneID || got[0].Generation != worker.Generation {
		t.Fatalf("desired commands = %+v", got)
	}

	// The checks of atc_command still apply, but for the prompt.
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: pendingLaunch.LaneID, Command: "/compact", WhenIdle: true}); codeOf(err) != protocol.CodeNoPane {
		t.Errorf("to a worker in no pane = %v, want no_pane", err)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/rename", Instructions: "x", WhenIdle: true}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("/rename when idle = %v, want invalid", err)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact", TimeoutMs: time.Hour.Milliseconds()}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("a timeout without when_idle = %v, want invalid", err)
	}

	// A pause holds the command and refuses a new one; resuming offers it again.
	if got := r.do(http.MethodPost, "/v1/projects/zeta/pause", map[string]any{}); got.status != http.StatusOK {
		t.Fatalf("pause = %d %s", got.status, got.body)
	}
	if got := alpha.commandsOf(); len(got) != 0 {
		t.Fatalf("desired commands while paused = %+v", got)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact", WhenIdle: true}); codeOf(err) != protocol.CodePaused {
		t.Errorf("queued while paused = %v, want paused", err)
	}
	if got := r.do(http.MethodPost, "/v1/projects/zeta/resume", map[string]any{}); got.status != http.StatusOK {
		t.Fatalf("resume = %d %s", got.status, got.body)
	}
	if got := alpha.commandsOf(); len(got) != 1 || got[0].ID != second.CommandID {
		t.Fatalf("desired commands after resume = %+v", got)
	}

	// The machine types it and says so: the command leaves desired state.
	typed, err := protocol.NewEvent(1, protocol.NewULID(), protocol.EventSessionCommandTyped, r.clock.Now().UnixMilli(), worker.LaneID, worker.Generation,
		protocol.CommandTyped{CommandID: second.CommandID, Command: protocol.CommandClear, Generation: worker.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := alpha.client.Upload(t.Context(), protocol.UploadRequest{Epoch: alpha.epoch, Events: []protocol.Event{typed}}); err != nil || len(reply.Rejected) != 0 {
		t.Fatalf("upload typed = %+v, %v", reply, err)
	}
	if got := alpha.commandsOf(); len(got) != 0 {
		t.Fatalf("desired commands after typed = %+v", got)
	}
	if held := coordinators.CommandsHeld(r.coord); held != 0 {
		t.Fatalf("the module still holds %d commands after the typed one", held)
	}

	// One that is never typed expires after its timeout. While it waits, the module reads nothing of it: it read
	// the table once at start, and reads it again only when the timer of the earliest expiry fires.
	third, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact", WhenIdle: true, TimeoutMs: time.Minute.Milliseconds()})
	if err != nil || third.ReplacedCommandID != "" {
		t.Fatalf("third = %+v, %v", third, err)
	}
	r.sweeps(6)
	if reads := coordinators.CommandReads(r.coord); reads != 1 {
		t.Fatalf("the module read pending_commands %d times while the commands waited, want once at start", reads)
	}
	fired := coordinators.CommandFires(r.coord)
	coordinators.FireCommandTimer(r.coord) // early: the clock has not reached the expiry, so nothing is read
	eventually(t, "the loop to handle the early timer", func() bool { return coordinators.CommandFires(r.coord) > fired })
	if reads := coordinators.CommandReads(r.coord); reads != 1 {
		t.Fatalf("an early timer read the table: %d reads", reads)
	}
	r.clock.Advance(time.Minute)
	coordinators.FireCommandTimer(r.coord)
	eventually(t, "the command expires", func() bool {
		evs, _ := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandExpired, 0, 10)
		return len(evs) == 1
	})
	if got := alpha.commandsOf(); len(got) != 0 {
		t.Fatalf("desired commands after expiry = %+v", got)
	}
	if reads, held := coordinators.CommandReads(r.coord), coordinators.CommandsHeld(r.coord); reads != 2 || held != 0 {
		t.Errorf("reads after the expiry = %d, held %d, want 2 and 0", reads, held)
	}
	types := map[string]int{}
	for _, typ := range []string{protocol.EventSessionCommandQueued, protocol.EventSessionCommandReplaced, protocol.EventSessionCommandTyped,
		protocol.EventSessionCommandExpired, protocol.EventSessionCommandSent} {
		evs, _ := r.st.EventsOfType(t.Context(), typ, 0, 10)
		types[typ] = len(evs)
	}
	if types[protocol.EventSessionCommandQueued] != 3 || types[protocol.EventSessionCommandReplaced] != 1 ||
		types[protocol.EventSessionCommandTyped] != 1 || types[protocol.EventSessionCommandExpired] != 1 || types[protocol.EventSessionCommandSent] != 0 {
		t.Errorf("events = %v", types)
	}
}

// Observed with Claude Code on Linux: a coordinator asked for its own /compact every few minutes for half an hour,
// while it never reached its prompt; each request replaced the last, nothing was typed, and nothing told it. A repeat
// of a waiting command says it replaced one and keeps the time of the first request, and a command dropped because
// the coordinator was not at its prompt within the hour is told to the coordinator.
func TestACoordinatorIsToldItsOwnCommandWasNotTyped(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	pane := alpha.servePanes()
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateWorking, "")

	first, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact"})
	if err != nil || !first.Queued || first.ReplacedCommand != "" {
		t.Fatalf("/compact to itself = %+v, %v", first, err)
	}
	r.clock.Advance(40 * time.Minute)
	again, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact"})
	if err != nil || !again.Queued || again.ReplacedCommand != protocol.CommandCompact {
		t.Fatalf("a repeat = %+v, %v, want it to name the /compact it replaced", again, err)
	}
	notices := func() int {
		n := 0
		for _, m := range alpha.desiredMessages() {
			if m.LaneID == coord.LaneID && strings.Contains(m.Body, "/compact was not typed") {
				n++
			}
		}
		return n
	}
	// An hour after the first request, not the repeat, the command is dropped and the coordinator is told once.
	r.clock.Advance(21 * time.Minute)
	eventually(t, "the coordinator to be told its /compact was not typed", func() bool { return notices() == 1 })
	r.sweeps(4)
	if notices() != 1 || len(pane.typed()) != 0 {
		t.Errorf("%d notices, typed %+v", notices(), pane.typed())
	}
	// Nothing waits any more: an idle coordinator gets nothing typed.
	r.state(coord.LaneID, store.StateIdle, "")
	r.sweeps(4)
	if len(pane.typed()) != 0 {
		t.Errorf("a dropped command was typed: %+v", pane.typed())
	}
}

func (m *machine) desiredMessages() []protocol.MessageItem {
	m.r.t.Helper()
	d, err := m.client.Desired(m.r.t.Context(), m.epoch, 0)
	if err != nil {
		m.r.t.Fatal(err)
	}
	return d.Messages
}

func TestCoordinatorClearsOnlyItsIdleWorkers(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	pane := alpha.servePanes()
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateIdle, "")
	reply, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Clear: true})
	if err != nil || !reply.Clear || reply.Generation != worker.Generation {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	inputs := pane.typed()
	if len(inputs) != 1 || !inputs[0].Clear || inputs[0].Text != "" || len(inputs[0].Keys) != 0 {
		t.Fatalf("inputs=%+v", inputs)
	}
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Clear: true}); err == nil {
		t.Fatal("allowed self clear")
	}
}

func TestQueuedCommandSubmissionFailureNotifiesRequester(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}}, "autonomy": "autonomous", "max_workers": 6})
	coord := r.coordinator(alpha, p.ID)
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateWorking, "")
	queued, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact", WhenIdle: true})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := protocol.NewEvent(1, protocol.NewULID(), protocol.EventSessionCommandFailed, r.clock.Now().UnixMilli(), worker.LaneID, worker.Generation,
		protocol.CommandFailed{CommandTyped: protocol.CommandTyped{CommandID: queued.CommandID, Command: protocol.CommandCompact, Generation: worker.Generation}})
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := alpha.client.Upload(t.Context(), protocol.UploadRequest{Epoch: alpha.epoch, Events: []protocol.Event{failed}}); err != nil || len(reply.Rejected) != 0 {
		t.Fatalf("upload failed: %+v %v", reply, err)
	}
	if got := alpha.commandsOf(); len(got) != 0 {
		t.Fatalf("failed command still pending: %+v", got)
	}
	messages, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range messages {
		found = found || strings.Contains(message.Body, "submission was not confirmed")
	}
	if !found {
		t.Fatal("requester received no failure notice")
	}
	ref := worker.Handle
	if ref == "" {
		ref = "lane:" + worker.LaneID
	}
	for _, want := range []string{"atc screen " + ref, "atc answer " + ref + " -key Enter", "atc command " + ref + " --clear"} {
		found = false
		for _, message := range messages {
			found = found || strings.Contains(message.Body, want)
		}
		if !found {
			t.Fatalf("the requester's notice does not say %q", want)
		}
	}
	if r.noticesWith("submission was not confirmed") != 1 || r.noticesWith("may still be in the input of "+ref) != 1 {
		t.Fatal("the owner received no failure notice")
	}
	if about := r.noticeAbout("may still be in the input of " + ref); about != worker.LaneID {
		t.Errorf("the owner's failure notice is about %q, want the worker %s", about, worker.LaneID)
	}
	for _, typ := range []string{protocol.EventSessionCommandTyped, protocol.EventSessionCommandSent} {
		events, err := r.st.EventsOfType(t.Context(), typ, 0, 10)
		if err != nil || len(events) != 0 {
			t.Fatalf("false success %s: %v %v", typ, events, err)
		}
	}
}

func TestCommandSubmissionFailureReachesImmediateAndOwnLaneRequesters(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	pane := alpha.servePanes()
	pane.mu.Lock()
	pane.commandError = tmux.ErrCommandSubmit.Error()
	pane.mu.Unlock()
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	launch, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launch, store.StateIdle, "")
	if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact"}); codeOf(err) != protocol.CodeCommandUnconfirmed || !strings.Contains(err.Error(), tmux.ErrCommandSubmit.Error()) {
		t.Fatalf("immediate error: %v", err)
	}
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateWorking, "")
	if reply, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact"}); err != nil || !reply.Queued {
		t.Fatalf("queue: %+v %v", reply, err)
	}
	r.state(coord.LaneID, store.StateIdle, "")
	eventually(t, "own-lane failure notice", func() bool {
		for _, message := range alpha.desiredMessages() {
			if message.LaneID == coord.LaneID && strings.Contains(message.Body, "submission was not confirmed") {
				return true
			}
		}
		return false
	})
	eventually(t, "own-lane failure notice to the owner", func() bool {
		return r.noticesWith("asked for itself may have been typed") == 1 && r.noticesWith("use Clear input") == 1
	})
	if about := r.noticeAbout("asked for itself may have been typed"); about != coord.LaneID {
		t.Errorf("the owner's notice of the coordinator's own command is about %q, want the coordinator %s", about, coord.LaneID)
	}
	for _, typ := range []string{protocol.EventSessionCommandTyped, protocol.EventSessionCommandSent} {
		events, err := r.st.EventsOfType(t.Context(), typ, 0, 10)
		if err != nil || len(events) != 0 {
			t.Fatalf("false success %s: %v %v", typ, events, err)
		}
	}
}

func TestOwnLaneCommandWithLostReplyIsNeverDispatchedAgain(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	pane := alpha.servePanes()
	pane.mu.Lock()
	pane.closeCommand = true
	pane.mu.Unlock()
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateWorking, "")
	if reply, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact"}); err != nil || !reply.Queued {
		t.Fatalf("queue: %+v %v", reply, err)
	}
	r.state(coord.LaneID, store.StateIdle, "")
	eventually(t, "lost reply notice", func() bool {
		for _, message := range alpha.desiredMessages() {
			if message.LaneID == coord.LaneID && strings.Contains(message.Body, "may have been typed at your prompt") {
				return true
			}
		}
		return false
	})
	pane.mu.Lock()
	pane.closeCommand = false
	pane.mu.Unlock()
	// A separate, deliberate request reconnects and succeeds. Only it may add a frame.
	if reply, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/rename", Instructions: "alpha"}); err != nil || !reply.Queued {
		t.Fatalf("reconnect request: %+v %v", reply, err)
	}
	eventually(t, "new command on reopened relay", func() bool { return len(pane.typed()) >= 2 })
	var compacts int
	for _, input := range pane.typed() {
		if input.Command && input.Text == "/compact" {
			compacts++
		}
	}
	if compacts != 1 {
		t.Fatalf("one request produced %d compact frames", compacts)
	}
	for _, typ := range []string{protocol.EventSessionCommandSent} {
		events, err := r.st.EventsOfType(t.Context(), typ, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if strings.Contains(string(event.Data), "/compact") {
				t.Fatal("lost reply reported as success")
			}
		}
	}
}

func TestImmediateCommandLostReplyPreservesWarningOverHTTP(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	pane := alpha.servePanes()
	pane.mu.Lock()
	pane.closeCommand = true
	pane.mu.Unlock()
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	launch, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launch, store.StateIdle, "")
	_, err = alpha.command(coord.LaneID, protocol.LabCommand{LaneID: worker.LaneID, Command: "/compact"})
	var refused *protocol.Error
	if !errors.As(err, &refused) || refused.Status != http.StatusConflict || refused.Code() != protocol.CodeCommandUnconfirmed {
		t.Fatalf("HTTP error lost ambiguity: %v", err)
	}
	for _, text := range []string{"may already have been submitted", "atc screen", "atc answer -key Enter", "only if the command text is still there"} {
		if !strings.Contains(refused.Detail.Message, text) {
			t.Fatalf("HTTP message lost %q: %v", text, err)
		}
	}
	if refused.RetryAfter != 0 || refused.Detail.RetryAfterMs != 0 {
		t.Fatalf("ambiguous command advertised a retry: %+v", refused)
	}
	inputs := pane.typed()
	if len(inputs) != 1 || !inputs[0].Command || inputs[0].Text != "/compact" {
		t.Fatalf("command frames: %+v", inputs)
	}
	events, err := r.st.EventsOfType(t.Context(), protocol.EventSessionCommandSent, 0, 10)
	if err != nil || len(events) != 0 {
		t.Fatalf("lost reply recorded success: %+v %v", events, err)
	}
}

// A message its machine cannot type because the session's input holds unsent text is not lost silently: the
// owner, and the session that sent it, are told why it waits, once per report and without its text.
func TestWaitingMessageNotifiesTheOwnerAndTheSender(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}}, "autonomy": "autonomous"})
	coord := r.coordinator(alpha, p.ID)
	launched, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.started(launched, store.StateIdle, "")
	send := func(body string) store.Message {
		var msg store.Message
		err := r.st.InTx(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			seq, err := tx.NextSenderSeq(ctx, store.FromSession, coord.LaneID)
			if err != nil {
				return err
			}
			generation := worker.Generation
			msg, _, err = tx.CreateMessage(ctx, store.NewMessage{
				Address: protocol.AddressLane + worker.LaneID, ToLaneID: worker.LaneID, ToGeneration: &generation,
				FromKind: store.FromSession, FromID: coord.LaneID, SenderSeq: seq, Kind: store.MsgInstruction, Body: body,
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	seq := int64(0)
	waits := func(msg store.Message, newDraft bool) {
		seq++
		waiting, err := protocol.NewEvent(seq, protocol.NewULID(), protocol.EventMessageWaiting, r.clock.Now().UnixMilli(), worker.LaneID, worker.Generation,
			protocol.MessageWaiting{MessageID: msg.ID, Reason: protocol.WaitingInputNotEmpty, NewDraft: newDraft})
		if err != nil {
			t.Fatal(err)
		}
		if reply, err := alpha.client.Upload(t.Context(), protocol.UploadRequest{Epoch: alpha.epoch, Events: []protocol.Event{waiting}}); err != nil || len(reply.Rejected) != 0 {
			t.Fatalf("upload failed: %+v %v", reply, err)
		}
	}
	senderTold := func(msg store.Message) int {
		open, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		told := 0
		for _, m := range open {
			if strings.Contains(m.Body, "Your message "+msg.ID) && strings.Contains(m.Body, "unsent text") && !strings.Contains(m.Body, "secret plan") {
				told++
			}
		}
		return told
	}
	first := send("secret plan")
	waits(first, true)
	if r.noticesWith("A message ("+first.ID+")") != 1 || r.noticesWith("input holds unsent text") != 1 || r.noticesWith("secret plan") != 0 {
		t.Fatal("the owner was not told why the message waits")
	}
	if about := r.noticeAbout("A message (" + first.ID + ")"); about != worker.LaneID {
		t.Errorf("the owner's notice of the waiting message is about %q, want the session whose input waits %s", about, worker.LaneID)
	}
	notices, err := r.st.ListInbox(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, notice := range notices {
		if strings.Contains(notice.Body, "A message ("+first.ID+")") && notice.NoticeKind != store.NoticeInputWaiting {
			t.Fatalf("waiting notice kind = %q", notice.NoticeKind)
		}
	}
	if told := senderTold(first); told != 1 {
		t.Fatalf("the sender was told %d times", told)
	}
	if got, err := r.st.GetMessage(t.Context(), first.ID); err != nil || got.State != first.State {
		t.Fatalf("the waiting message moved: %+v %v", got, err)
	}
	// A second message waiting for the same unsent input tells its sender, and not the owner again.
	second := send("secret plan, part two")
	waits(second, false)
	if r.noticesWith("input holds unsent text") != 1 || senderTold(second) != 1 {
		t.Fatalf("owner notices %d, sender notices %d", r.noticesWith("input holds unsent text"), senderTold(second))
	}
}
