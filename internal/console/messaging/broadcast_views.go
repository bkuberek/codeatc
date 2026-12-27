package messaging

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// BroadcastCounts is what a broadcast's rows say of its delivery (console-api.md, "Broadcasts").
type BroadcastCounts struct {
	Recipients int `json:"recipients"`
	// Waiting counts the rows queued, at the worker or handed off, Delivered those admitted, Replied those replied
	// to, and Failed those refused or expired.
	Waiting   int `json:"waiting"`
	Delivered int `json:"delivered"`
	Replied   int `json:"replied"`
	Failed    int `json:"failed"`
	// Skipped is the sessions the broadcast did not message, from its event.
	Skipped int `json:"skipped"`
	// Purged counts the rows that message retention has deleted. Recipients counts the sessions the event says were
	// messaged, and the other counts read the rows that remain.
	Purged int `json:"purged,omitempty"`
}

// BroadcastSummary is a broadcast in a list.
type BroadcastSummary struct {
	ID        string                    `json:"id"`
	CreatedAt int64                     `json:"created_at"`
	Kind      string                    `json:"kind"`
	Select    *protocol.BroadcastSelect `json:"select,omitempty"`
	Body      string                    `json:"body"`
	Counts    BroadcastCounts           `json:"counts"`
	// Kept is false once retention has deleted the rows.
	Kept bool `json:"kept"`
}

// BroadcastRecipientView is one recipient of a broadcast: its row, and the messages it sent the owner in the row's
// thread.
type BroadcastRecipientView struct {
	Session Party         `json:"session"`
	Handle  string        `json:"handle,omitempty"`
	Message MessageView   `json:"message"`
	Replies []MessageView `json:"replies"`
}

// BroadcastView is a broadcast with its body whole, its files, its skipped sessions and its recipients.
type BroadcastView struct {
	BroadcastSummary
	Attachments []AttachmentView            `json:"attachments,omitempty"`
	Skipped     []protocol.BroadcastSkipped `json:"skipped,omitempty"`
	Recipients  []BroadcastRecipientView    `json:"recipients"`
}

func countsOf(byState map[string]int, skipped int) BroadcastCounts {
	c := BroadcastCounts{Skipped: skipped}
	for state, n := range byState {
		c.Recipients += n
		switch state {
		case store.MsgQueued, store.MsgAtWorker, store.MsgHandedOff:
			c.Waiting += n
		case store.MsgAdmitted:
			c.Delivered += n
		case store.MsgReplied:
			c.Replied += n
		case store.MsgRefused, store.MsgExpired:
			c.Failed += n
		}
	}
	return c
}

// messaged sets the recipients of counts that read the rows to the number of sessions the broadcast's event says it
// messaged, and the rows that retention has deleted are the ones missing from the count.
func (c BroadcastCounts) messaged(recipients int) BroadcastCounts {
	c.Purged, c.Recipients = max(recipients-c.Recipients, 0), recipients
	return c
}

// selectOf is the selection of an event as the owner reads it, nil when it names nothing.
func selectOf(r protocol.BroadcastSelectRecord) *protocol.BroadcastSelect {
	sel := r.Select()
	return &sel
}

// getBroadcasts is `GET /v1/broadcasts`: the owner's broadcasts newest first, from their events.
func (m *Module) getBroadcasts(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	limit, err := listLimit(r)
	if err != nil {
		return err
	}
	before, err := intParam(r, "cursor")
	if err != nil {
		return protocol.Invalid("cursor is the next of an earlier answer")
	}
	events, err := m.st.RecentEventsOfType(r.Context(), protocol.EventMessageBroadcastSent, before, limit)
	if err != nil {
		return err
	}
	ids := make([]string, len(events))
	sents := make([]protocol.BroadcastSent, len(events))
	for i, e := range events {
		ids[i] = e.SubjectID
		if sents[i], err = sentOf(e); err != nil {
			return err
		}
	}
	counts, err := m.st.BroadcastStateCounts(r.Context(), ids)
	if err != nil {
		return err
	}
	bodies, err := m.st.BroadcastBodies(r.Context(), ids)
	if err != nil {
		return err
	}
	out := make([]BroadcastSummary, 0, len(events))
	for i, e := range events {
		out = append(out, summaryOf(e, sents[i], counts[e.SubjectID], bodies[e.SubjectID]))
	}
	answer := map[string]any{"broadcasts": out}
	if n := len(events); n > 0 && n == limit {
		answer["next"] = strconv.FormatInt(events[n-1].Rev, 10)
	}
	protocol.WriteJSON(w, http.StatusOK, answer)
	return nil
}

// summaryOf describes a broadcast from its event, its rows' states and the body of the rows that remain. Rows that
// retention has deleted in part leave the broadcast kept, with the counts of the rows that remain.
func summaryOf(e store.Event, sent protocol.BroadcastSent, byState map[string]int, body string) BroadcastSummary {
	s := BroadcastSummary{ID: e.SubjectID, CreatedAt: e.RecordedAt, Kind: sent.Kind, Select: selectOf(sent.Select)}
	s.Counts = countsOf(byState, len(sent.Skipped))
	s.Kept = s.Counts.Recipients > 0
	if s.Kept {
		s.Body = preview(body)
	}
	s.Counts = s.Counts.messaged(len(sent.Recipients))
	return s
}

// listLimit reads the limit of a list: 20 by default, at most 100.
func listLimit(r *http.Request) (int, error) {
	n, err := intParam(r, "limit")
	if err != nil {
		return 0, err
	}
	switch {
	case n == 0:
		return 20, nil
	case n > 100:
		return 100, nil
	}
	return int(n), nil
}

// getBroadcast is `GET /v1/broadcasts/{id}`: the broadcast of the owner's route, or any other broadcast_id of
// messages, with each recipient's row and replies.
func (m *Module) getBroadcast(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	id := r.PathValue("id")
	view, err := m.broadcastView(r.Context(), id)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"broadcast": view})
	return nil
}

func (m *Module) broadcastView(ctx context.Context, id string) (BroadcastView, error) {
	rows, err := m.st.MessagesByBroadcast(ctx, id)
	if err != nil {
		return BroadcastView{}, err
	}
	var sent *protocol.BroadcastSent
	var event store.Event
	switch e, err := m.st.EventOfSubject(ctx, protocol.EventMessageBroadcastSent, store.Subject{Kind: store.SubjectMessage, ID: id}); {
	case err == nil:
		event = e
		got, err := sentOf(e)
		if err != nil {
			return BroadcastView{}, err
		}
		sent = &got
	case !errors.Is(err, store.ErrNotFound):
		return BroadcastView{}, err
	}
	if len(rows) == 0 && sent == nil {
		return BroadcastView{}, store.ErrNotFound
	}
	if sent != nil {
		inEventOrder(rows, *sent)
	}

	threads := make([]string, len(rows))
	for i, row := range rows {
		threads[i] = row.ThreadID
	}
	replies, err := m.st.OwnerMessagesInThreads(ctx, threads)
	if err != nil {
		return BroadcastView{}, err
	}
	v, err := newViewer(ctx, m.st.Queries)
	if err != nil {
		return BroadcastView{}, err
	}
	// The rows and the replies are viewed together, so their files and inbox state are one read each.
	views, err := v.views(append(slices.Clone(rows), replies...))
	if err != nil {
		return BroadcastView{}, err
	}
	rowViews, replyViews := views[:len(rows)], views[len(rows):]
	byThread := map[string][]MessageView{}
	for _, reply := range replyViews {
		byThread[reply.ThreadID] = append(byThread[reply.ThreadID], reply)
	}

	out := BroadcastView{Recipients: make([]BroadcastRecipientView, 0, len(rows))}
	states := map[string]int{}
	for i, row := range rows {
		states[row.State]++
		party, err := v.party(store.FromSession, *row.ToLaneID)
		if err != nil {
			return BroadcastView{}, err
		}
		recipient := BroadcastRecipientView{Session: party, Message: rowViews[i], Replies: byThread[row.ThreadID]}
		if recipient.Replies == nil {
			recipient.Replies = []MessageView{}
		}
		if s, err := v.session(*row.ToLaneID); err != nil {
			return BroadcastView{}, err
		} else if s != nil {
			recipient.Handle = s.Handle
		}
		out.Recipients = append(out.Recipients, recipient)
	}
	out.ID = id
	switch {
	case sent != nil:
		out.CreatedAt, out.Kind, out.Select, out.Skipped = event.RecordedAt, sent.Kind, selectOf(sent.Select), sent.Skipped
		out.Counts = countsOf(states, len(sent.Skipped)).messaged(len(sent.Recipients))
	default:
		out.CreatedAt, out.Kind = rows[0].CreatedAt, rows[0].Kind
		out.Counts = countsOf(states, 0)
	}
	if out.Kept = len(rows) > 0; out.Kept {
		out.Body = rows[0].Body
		out.Attachments = rowViews[0].Attachments
	}
	return out, nil
}
