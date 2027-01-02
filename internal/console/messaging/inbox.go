package messaging

import (
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// postInboxMark closes messages of the inbox without a reply (messaging.md, "Owner inbox"): answered elsewhere, or
// dismissed. It answers what became of each; only a message that awaits the owner is written.
func (m *Module) postInboxMark(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in protocol.InboxMark
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if err := in.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	results, err := m.st.MarkInbox(r.Context(), in.IDs, in.As, m.owner)
	if err != nil {
		return err
	}
	out := protocol.InboxMarkReply{Results: make([]protocol.InboxMarkResult, 0, len(results))}
	for _, res := range results {
		out.Results = append(out.Results, protocol.InboxMarkResult{ID: res.ID, Result: res.Result})
		if res.Result == store.MarkMarked {
			out.Marked++
		}
	}
	if out.Marked > 0 {
		m.hub.Poke()
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}

// postInboxReply sends the owner's one answer to several messages of the inbox that one session sent: a reply to the
// newest of them, in its thread, whose body starts with a line that names every one, oldest first. It goes the way of
// any send of the owner (the same checks, delivery and files), and the send and the move of every message it answers
// to replied commit together.
func (m *Module) postInboxReply(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in protocol.InboxReply
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if err := in.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	answered, err := m.answerable(r, in.IDs)
	if err != nil {
		return err
	}
	ids := make([]string, len(answered))
	for i, msg := range answered {
		ids[i] = msg.ID
	}
	out := protocol.SendBody{
		ID: in.ID, ReplyTo: ids[len(ids)-1], Kind: protocol.MessageAnswer, Body: protocol.AnswersLine(ids) + "\n\n" + in.Body,
		Attachments: in.Attachments, IncludeNotes: in.IncludeNotes,
	}
	if len(out.Body) > protocol.MaxMessageBody {
		return tooLong(len(out.Body))
	}
	if refusal := out.Refusal(); refusal != nil {
		return refusal
	}
	reply, err := m.send(r.Context(), sender{kind: protocol.FromOwner, id: m.owner}, out, ids[:len(ids)-1]...)
	if err != nil {
		return err
	}
	status := http.StatusCreated
	if reply.Duplicate {
		status = http.StatusOK
	} else {
		m.hub.Poke()
	}
	protocol.WriteJSON(w, status, protocol.InboxReplyReply{SendReply: reply, Answers: ids})
	return nil
}

// answerable reads the messages one answer of the owner answers, oldest first, and checks that one answer can answer
// them: each is a message of the inbox (not_found otherwise) that a session sent and that is not the request of a
// pending approval, which only its decision answers, and one session sent them all, because one answer goes to one
// sender, nor the message of an open owner request. A message replied already may be among them; the answer leaves it
// as it is.
func (m *Module) answerable(r *http.Request, ids []string) ([]store.Message, error) {
	ids = distinct(ids)
	found, err := m.st.InboxMessages(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	if len(found) != len(ids) {
		have := make(map[string]bool, len(found))
		for _, msg := range found {
			have[msg.ID] = true
		}
		for _, id := range ids {
			if !have[id] {
				return nil, protocol.NewError(protocol.CodeNotFound, "no message of the inbox has the ID %s", id)
			}
		}
	}
	for _, msg := range found {
		if msg.FromKind != store.FromSession {
			return nil, protocol.Invalid("%s is a notice of the console, which takes its own Reply, not an answer together", msg.ID)
		}
		if msg.FromID != found[0].FromID {
			return nil, protocol.Invalid("the messages come from more than one session, and one answer goes to one session")
		}
	}
	pending, err := m.st.PendingApprovals(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	for _, msg := range found {
		if pending[msg.ID] {
			return nil, protocol.Invalid("%s asks for a launch approval: approve or deny it instead", msg.ID)
		}
	}
	// A reply never answers an owner request: only one of its options, on the Approvals page, does.
	requests, err := m.st.OpenRequestMessages(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	for _, msg := range found {
		if request, ok := requests[msg.ID]; ok {
			return nil, protocol.Invalid("%s carries request %s: answer it with one of its options on the Approvals page", msg.ID, request)
		}
	}
	return found, nil
}

// tooLong refuses an answer whose body, with the line that names the messages it answers, is over the limit.
func tooLong(n int) *protocol.Error {
	return protocol.NewError(protocol.CodeTooLarge,
		"with the line that names the messages it answers, the body is %d bytes, and at most %d fit", n, protocol.MaxMessageBody)
}

// distinct drops repeated IDs, keeping the first of each in order.
func distinct(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
