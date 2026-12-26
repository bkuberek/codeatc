package coordinators

import (
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// postLabAnswer is the route atcd forwards atc_answer to (coordinators.md, "How the console applies this"). A
// coordinator answers a question or dialog of a worker of its own project that waits on input, through the owner's
// pane input: a key, or text with Enter. Only a worker that waits on input takes one, and the event records the
// size of the text, never the text.
func (m *Module) postLabAnswer(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabAnswerRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	ctx := r.Context()
	laneID, err := console.ResolveLane(ctx, m.st, req.LaneID)
	if err != nil {
		return err
	}
	req.LaneID = laneID
	c, p, target, err := m.typingTarget(ctx, machine, req.Epoch, req.From, req.LaneID, "atc answer", "answer nothing")
	if err != nil {
		return err
	}
	if err := waitingOnInput(target); err != nil {
		return err
	}
	// commandTarget let the caller type here: an adopted worker's launch stands for the owner's confirmation.
	if err := m.term.Type(ctx, target.LaneID, req.Input(), target.Kind == store.KindObserved); err != nil {
		return err
	}
	if err := m.st.RecordAnswerSent(ctx, target.LaneID, target.Generation, req.Key, len(req.Text), req.Enter, c.actor(m.owner)); err != nil {
		return err
	}
	m.hub.Poke()
	m.log.Info("coordinator answered a worker", "project", p.Slug, "coordinator", c.session.LaneID, "lane", target.LaneID,
		"key", req.Key, "text_bytes", len(req.Text), "enter", req.Enter)
	protocol.WriteJSON(w, http.StatusOK, protocol.LabAnswerReply{LaneID: target.LaneID, Generation: target.Generation})
	return nil
}

// postLabScreen is the route atcd forwards atc_screen to. A coordinator reads the bottom of the screen of a worker
// of its own project, where the question or dialog it waits on is. Reading changes nothing, so it is allowed at the
// manual level, while the project is paused and under hands-off.
func (m *Module) postLabScreen(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	var req protocol.LabScreenRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	ctx := r.Context()
	laneID, err := console.ResolveLane(ctx, m.st, req.LaneID)
	if err != nil {
		return err
	}
	req.LaneID = laneID
	c, p, err := m.coordinatorOf(ctx, machine, req.Epoch, req.From, "atc screen")
	if err != nil {
		return err
	}
	target, err := m.commandTarget(ctx, c.session, p, req.LaneID)
	if err != nil {
		return err
	}
	lines := req.Lines
	if lines == 0 {
		lines = protocol.DefaultScreenLines
	}
	screen, err := m.term.Screen(ctx, target.LaneID, lines)
	if err != nil {
		return err
	}
	m.log.Info("coordinator read a worker's screen", "project", p.Slug, "coordinator", c.session.LaneID, "lane", target.LaneID)
	protocol.WriteJSON(w, http.StatusOK, protocol.LabScreenReply{
		LaneID: target.LaneID, Generation: screen.Generation, State: target.State, StateReason: deref(target.StateReason), Lines: screen.Screen,
	})
	return nil
}

// waitingOnInput refuses a worker that cannot take an answer now: one that ended, one in no tmux pane, and one that
// does not wait on input (any reason: a question, or a permission prompt), which works, starts or sits at its
// prompt, where a slash command or a message goes instead. The state is the console's reading of discovery's.
func waitingOnInput(s store.Session) error {
	switch {
	case s.State == store.StateEnded:
		return protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", s.LaneID)
	case deref(s.TmuxTarget) == "" || deref(s.TmuxSocket) == "":
		return protocol.NewError(protocol.CodeNoPane, "lane:%s is in no tmux pane, so nothing can be typed into it", s.LaneID)
	case s.State == store.StateWaitingForInput:
		return nil
	case s.State == store.StateStarting:
		// A CLI that starts can show a dialog before it reports any state: Claude Code asks whether to trust a
		// folder it has not opened before.
		return nil
	}
	return protocol.NewError(protocol.CodeBusy,
		"lane:%s is %s, not waiting on input: atc_answer answers a question or dialog; send a message with atc_send, or a command with atc_command at its prompt",
		s.LaneID, s.State)
}
