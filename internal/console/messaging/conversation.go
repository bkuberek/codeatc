package messaging

import (
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// Conversation is a session's conversation with the owner as the radar's panel reads it (messaging.md,
// "Conversation with a session").
type Conversation struct {
	LaneID string `json:"lane_id"`
	Handle string `json:"handle,omitempty"`
	// CanReceive is the directory's judgement now, false for an ended session, and ReceiveReason its sentence when
	// false.
	CanReceive    bool          `json:"can_receive"`
	ReceiveReason string        `json:"receive_reason,omitempty"`
	Messages      []MessageView `json:"messages"`
	Next          string        `json:"next,omitempty"`
}

// getConversation is `GET /v1/sessions/{lane_id}/messages`: every message between the owner and the session,
// newest first, across its generations. Messages between the session and other sessions, and notices of the
// console, are not part of it. It marks nothing read. The console has already turned a handle in the path into the
// lane ID.
func (m *Module) getConversation(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	lane := r.PathValue("lane_id")
	limit, err := listLimit(r)
	if err != nil {
		return err
	}
	after, err := cursorParam(r)
	if err != nil {
		return err
	}
	session, err := m.st.GetSession(r.Context(), lane)
	if err != nil {
		return err
	}
	page, err := m.st.ConversationPage(r.Context(), lane, limit, after)
	if err != nil {
		return err
	}
	v, err := newViewer(r.Context(), m.st.Queries)
	if err != nil {
		return err
	}
	views, err := v.views(page)
	if err != nil {
		return err
	}
	out := Conversation{LaneID: session.LaneID, Handle: session.Handle, Messages: views}
	if got := receivingOf(session); got.OK {
		out.CanReceive = true
	} else {
		out.ReceiveReason = got.Why
	}
	if n := len(page); n > 0 && n == limit {
		out.Next = cursorOf(page[n-1].CreatedAt, page[n-1].ID)
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}
