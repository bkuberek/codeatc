package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The states of an owner request (owner-requests.md, "States").
const (
	RequestAtCoordinator = protocol.RequestStateAtCoordinator
	RequestAtOwner       = protocol.RequestStateAtOwner
	RequestAnswered      = protocol.RequestStateAnswered
	RequestExpired       = protocol.RequestStateExpired
	RequestCanceled      = protocol.RequestStateCanceled
)

// RequestAnsweredByOwner is answered_by of a request the owner answered.
const RequestAnsweredByOwner = "owner"

// Sentinels of the moves of a request: the request is no longer open, or no longer waits on its coordinator. The
// move that returns one also returns the request as it is.
var (
	ErrRequestClosed    = errors.New("request is closed")
	ErrRequestEscalated = errors.New("request waits on the owner")
)

// Request is one row of owner_requests.
type Request struct {
	ID                string   `db:"id"`
	AskerLaneID       string   `db:"asker_lane_id"`
	AskerGeneration   int      `db:"asker_generation"`
	ProjectID         *string  `db:"project_id"`
	CoordinatorLaneID *string  `db:"coordinator_lane_id"`
	Kind              string   `db:"kind"`
	Question          string   `db:"question"`
	Options           []string `db:"options"`
	Detail            *string  `db:"detail"`
	State             string   `db:"state"`
	EscalatedBy       *string  `db:"escalated_by"`
	EscalationReason  *string  `db:"escalation_reason"`
	EscalationNote    *string  `db:"escalation_note"`
	EscalatedAt       *int64   `db:"escalated_at"`
	AnswerIndex       *int     `db:"answer_index"`
	AnswerComment     *string  `db:"answer_comment"`
	AnsweredBy        *string  `db:"answered_by"`
	CancelReason      *string  `db:"cancel_reason"`
	OwnerMessageID    *string  `db:"owner_message_id"`
	AttachmentCount   int      `db:"attachment_count"`
	// Item is the tracker item the request is about (work.md, "Owner requests on an item"); nil for none.
	Item      *string `db:"item"`
	CreatedAt int64   `db:"created_at"`
	ExpiresAt int64   `db:"expires_at"`
	ClosedAt  *int64  `db:"closed_at"`
	UpdatedAt int64   `db:"updated_at"`
}

const requestCols = `id, asker_lane_id, asker_generation, project_id, coordinator_lane_id, kind, question, options, detail,
  state, escalated_by, escalation_reason, escalation_note, escalated_at, answer_index, answer_comment, answered_by,
  cancel_reason, owner_message_id, attachment_count, item, created_at, expires_at, closed_at, updated_at`

// Open says whether the request waits for an answer.
func (r Request) Open() bool { return protocol.RequestOpen(r.State) }

// Answer is the label of the answer, "" while there is none.
func (r Request) Answer() string {
	if r.AnswerIndex == nil || *r.AnswerIndex < 0 || *r.AnswerIndex >= len(r.Options) {
		return ""
	}
	return r.Options[*r.AnswerIndex]
}

// Outcome says how a closed request ended, for a refusal's message and a settled message's reply.
func (r Request) Outcome() string {
	switch r.State {
	case RequestAnswered:
		return fmt.Sprintf("answered %q", r.Answer())
	case RequestExpired:
		return "expired"
	case RequestCanceled:
		if r.CancelReason != nil && *r.CancelReason == protocol.CanceledAskerEnded {
			return "canceled: the asker's session ended"
		}
		return "canceled by the asker"
	}
	return r.State
}

// NewRequest is a request to store, checked and routed by the console.
type NewRequest struct {
	ID              string
	AskerLaneID     string
	AskerGeneration int
	ProjectID       string // empty for none
	// CoordinatorLaneID is the coordinator the request goes to, empty for the owner. CoordinatorGeneration is the
	// generation its message is addressed to, and CoordinatorAddress how the request names it (coordinator:<slug>).
	CoordinatorLaneID     string
	CoordinatorGeneration int
	CoordinatorAddress    string
	Kind                  string
	// Item is the tracker item the request is about, empty for none.
	Item      string
	Question  string
	Options   []string
	Detail    string
	ExpiresAt int64
	// Attachments are the uploads of the asker the request claims, in order.
	Attachments []string
	Redacted    bool
}

// CreatedRequest is what CreateRequest stored.
type CreatedRequest struct {
	Request Request
	// Created is false for a request the asker had already made with this ID.
	Created bool
	// Files are the request's own attachments, and Copies the rows of the coordinator's message: the caller gives
	// each copy its bytes, as a broadcast does.
	Files, Copies []Attachment
}

// CreateRequest stores a request, claims its files, writes the message that carries it to its coordinator or to the
// owner's inbox (the coordinator's with copies of the files), and request.created, in the caller's transaction or
// its own. A request the same asker made with this ID is answered as it is, Created false; another asker's ID is
// ErrInvalid. A file that is no unclaimed upload of the asker is ErrInvalid, and nothing is stored.
func (q *Queries) CreateRequest(ctx context.Context, n NewRequest) (CreatedRequest, error) {
	var out CreatedRequest
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		state := RequestAtOwner
		if n.CoordinatorLaneID != "" {
			state = RequestAtCoordinator
		}
		// A request at the owner has a message in the owner's inbox only when approvals_in_inbox is on.
		inInbox := false
		var ownerMessage *string
		if state == RequestAtOwner {
			var err error
			if inInbox, err = q.ApprovalsInInboxNow(ctx); err != nil {
				return err
			}
			if inInbox {
				ownerMessage = &n.ID
			}
		}
		rows, err := q.db.Query(ctx, `
INSERT INTO owner_requests (id, asker_lane_id, asker_generation, project_id, coordinator_lane_id, kind, question, options,
  detail, state, owner_message_id, attachment_count, item, created_at, expires_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $15, $13, $14, $13)
ON CONFLICT (id) DO NOTHING RETURNING `+requestCols,
			n.ID, n.AskerLaneID, n.AskerGeneration, nullString(n.ProjectID), nullString(n.CoordinatorLaneID), n.Kind,
			n.Question, n.Options, nullString(n.Detail), state, ownerMessage, len(n.Attachments), now, n.ExpiresAt, nullString(n.Item))
		if err != nil {
			return fmt.Errorf("store: create request: %w", mapErr(err))
		}
		inserted, err := collect(rows, scanStruct[Request])
		if err != nil {
			return fmt.Errorf("store: create request: %w", mapErr(err))
		}
		if len(inserted) == 0 {
			existing, err := q.GetRequest(ctx, n.ID)
			if err != nil {
				return err
			}
			if existing.AskerLaneID != n.AskerLaneID {
				return invalid("this request ID is in use")
			}
			out = CreatedRequest{Request: existing}
			return nil
		}
		out = CreatedRequest{Request: inserted[0], Created: true}
		if out.Files, err = q.claimRequestFiles(ctx, n); err != nil {
			return err
		}
		msg := NewMessage{
			ID: n.ID, ThreadID: n.ID, Address: protocol.AddressOwner, FromKind: FromSession, FromID: n.AskerLaneID,
			Kind: MsgInstruction, RequestID: n.ID, ExpiresAt: n.ExpiresAt,
			Body: protocol.RequestBody(requestText(out.Request, "", state == RequestAtCoordinator)),
		}
		if state == RequestAtCoordinator {
			generation := n.CoordinatorGeneration
			msg.Address, msg.ToLaneID, msg.ToGeneration = n.CoordinatorAddress, n.CoordinatorLaneID, &generation
		}
		if state == RequestAtCoordinator || inInbox {
			stored, err := q.sendRequestMessage(ctx, msg)
			if err != nil {
				return err
			}
			if state == RequestAtCoordinator && len(out.Files) > 0 {
				if out.Copies, err = q.CopyAttachments(ctx, out.Files, stored.ID); err != nil {
					return err
				}
			}
		}
		refs := make([]protocol.RequestAttachmentRef, 0, len(out.Files))
		for _, f := range out.Files {
			refs = append(refs, protocol.RequestAttachmentRef{ID: f.ID, MediaType: f.MediaType, SizeBytes: f.SizeBytes})
		}
		to := "owner"
		if state == RequestAtCoordinator {
			to = "coordinator"
		}
		detail := 0
		if out.Request.Detail != nil {
			detail = len(*out.Request.Detail)
		}
		if state == RequestAtOwner {
			if err := q.enqueueNotification(ctx, "request", n.ID, "at_owner", n.ProjectID); err != nil {
				return err
			}
		}
		return q.emit(ctx, SessionActor(n.AskerLaneID), protocol.EventRequestCreated, Subject{SubjectRequest, n.ID}, protocol.RequestCreated{
			Kind: n.Kind, AskerLaneID: n.AskerLaneID, ProjectID: n.ProjectID, To: to, CoordinatorLaneID: n.CoordinatorLaneID,
			OptionCount: len(n.Options), QuestionBytes: len(n.Question), DetailBytes: detail, ItemBytes: len(n.Item), Attachments: refs,
			ExpiresAt: n.ExpiresAt, Redacted: n.Redacted,
		})
	})
	return out, err
}

// claimRequestFiles gives a request the uploads it names, in their order, keeping them RequestFilesKeep after the
// request's expiry: one update, which must claim every one.
func (q *Queries) claimRequestFiles(ctx context.Context, n NewRequest) ([]Attachment, error) {
	if len(n.Attachments) == 0 {
		return nil, nil
	}
	claimed, err := queryAll[Attachment](ctx, q.db, `
UPDATE attachments SET request_id = $1, expires_at = $5
WHERE id = ANY($2::text[]) AND message_id IS NULL AND request_id IS NULL AND delivery_id IS NULL AND uploaded_by_kind = 'session'
  AND uploaded_by_id = $3 AND expires_at > $4
RETURNING `+attachmentCols, n.ID, n.Attachments, n.AskerLaneID, q.nowMs(), n.ExpiresAt+protocol.RequestFilesKeep.Milliseconds())
	if err != nil {
		return nil, fmt.Errorf("store: claim request files: %w", err)
	}
	if len(claimed) != len(n.Attachments) {
		return nil, invalid("a file of the request is no upload of the asker that waits for its message: upload it again")
	}
	byID := make(map[string]Attachment, len(claimed))
	for _, a := range claimed {
		byID[a.ID] = a
	}
	out := make([]Attachment, 0, len(claimed))
	for _, id := range n.Attachments {
		out = append(out, byID[id])
	}
	return out, nil
}

// RequestFiles returns the files of requests, by request, in the order they were claimed.
func (q *Queries) RequestFiles(ctx context.Context, requestIDs []string) (map[string][]Attachment, error) {
	out := map[string][]Attachment{}
	if len(requestIDs) == 0 {
		return out, nil
	}
	rows, err := queryAll[Attachment](ctx, q.db, "SELECT "+attachmentCols+
		" FROM attachments WHERE request_id = ANY($1::text[]) ORDER BY request_id, created_at, id", requestIDs)
	if err != nil {
		return nil, fmt.Errorf("store: request files: %w", err)
	}
	for _, a := range rows {
		out[*a.RequestID] = append(out[*a.RequestID], a)
	}
	return out, nil
}

// requestText is what the messages of a request show of it.
func requestText(r Request, escalated string, forCoordinator bool) protocol.RequestText {
	t := protocol.RequestText{
		ID: r.ID, Kind: r.Kind, ExpiresAt: r.ExpiresAt, Question: r.Question, Options: r.Options,
		Escalated: escalated, ForCoordinator: forCoordinator,
	}
	if r.Detail != nil {
		t.Detail = *r.Detail
	}
	return t
}

// sendRequestMessage stores one message of a request with the sender's next sequence number. Its thread is the
// request's.
func (q *Queries) sendRequestMessage(ctx context.Context, m NewMessage) (Message, error) {
	seq, err := q.NextSenderSeq(ctx, m.FromKind, m.FromID)
	if err != nil {
		return Message{}, err
	}
	m.SenderSeq = seq
	if m.ThreadID == "" {
		m.ThreadID = m.RequestID
	}
	if m.ToLaneID != "" {
		now := q.nowMs()
		if m.ExpiresAt == 0 || m.ExpiresAt <= now {
			m.ExpiresAt = now + protocol.DefaultMessageExpiry.Milliseconds()
		}
		m.StaleAt = now + min(protocol.MessageStaleAfter.Milliseconds(), m.ExpiresAt-now)
	}
	if len(m.Body) > MaxBodyBytes {
		return Message{}, invalid("the message of the request is %d bytes, and at most %d fit", len(m.Body), MaxBodyBytes)
	}
	msg, _, err := q.createMessage(ctx, m)
	return msg, err
}

// noticeToLane sends a notice of the console about a request to a live session's current generation. An ended or
// missing session gets none.
func (q *Queries) noticeToLane(ctx context.Context, laneID, requestID, body string) error {
	s, err := q.GetSession(ctx, laneID)
	if errors.Is(err, ErrNotFound) || err == nil && s.State == StateEnded {
		return nil
	}
	if err != nil {
		return err
	}
	generation := s.Generation
	_, err = q.sendRequestMessage(ctx, NewMessage{
		Address: protocol.AddressLane + laneID, ToLaneID: laneID, ToGeneration: &generation, FromKind: FromSystem,
		FromID: SystemActor.ID, Kind: MsgNotice, Body: body, RequestID: requestID,
	})
	return err
}

// GetRequest returns one request.
func (q *Queries) GetRequest(ctx context.Context, id string) (Request, error) {
	return queryOne[Request](ctx, q.db, "SELECT "+requestCols+" FROM owner_requests WHERE id = $1", id)
}

func (q *Queries) lockRequest(ctx context.Context, id string) (Request, error) {
	r, err := queryOne[Request](ctx, q.db, "SELECT "+requestCols+" FROM owner_requests WHERE id = $1 FOR UPDATE", id)
	if err != nil {
		return Request{}, fmt.Errorf("store: request %s: %w", id, err)
	}
	return r, nil
}

// RequestAnswer is an answer to store.
type RequestAnswer struct {
	Notes   *RequestNotes
	Index   int
	Comment string
	// CoordinatorLaneID is the coordinator that answers, empty for the owner. A coordinator answers only a request
	// that waits on it.
	CoordinatorLaneID string
	// Owner is the owner's login, for the event's actor.
	Owner string
	// Source is where the owner answered, for the event: empty, or protocol.AnswerSourceNotification.
	Source string
}

// RequestNotes are owner content delivered to the asker alone.
type RequestNotes struct {
	Body        string
	Attachments []string
	Annotations []Annotation
}

// AnswerRequest answers an open request (owner-requests.md, "Checks"): the update, the answer to the asker, the
// coordinator's copy when the owner answered a request that named one, the request's messages settled, and
// request.answered, in the caller's transaction or its own. A closed request is ErrRequestClosed, and one at the
// owner that a coordinator answers ErrRequestEscalated; both return the request as it is.
func (q *Queries) AnswerRequest(ctx context.Context, id string, a RequestAnswer) (Request, error) {
	var out Request
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		r, err := q.lockRequest(ctx, id)
		if err != nil {
			return err
		}
		out = r
		switch {
		case !r.Open():
			return ErrRequestClosed
		case a.CoordinatorLaneID != "" && r.State != RequestAtCoordinator:
			return ErrRequestEscalated
		case a.Index < 0 || a.Index >= len(r.Options):
			return invalid("the answer's index is out of the options")
		}
		if a.Notes != nil && a.CoordinatorLaneID != "" {
			return invalid("only the owner sends annotation drafts")
		}
		by := RequestAnsweredByOwner
		actor := OwnerActor(a.Owner)
		if a.CoordinatorLaneID != "" {
			by, actor = a.CoordinatorLaneID, SessionActor(a.CoordinatorLaneID)
		}
		now := q.nowMs()
		out, err = queryOne[Request](ctx, q.db, `
UPDATE owner_requests SET state = 'answered', answer_index = $2, answer_comment = $3, answered_by = $4, closed_at = $5,
  updated_at = $5 WHERE id = $1 RETURNING `+requestCols, id, a.Index, nullString(a.Comment), by, now)
		if err != nil {
			return fmt.Errorf("store: answer request: %w", err)
		}
		option := out.Options[a.Index]
		answerer := "the owner"
		from := NewMessage{FromKind: FromOwner, FromID: a.Owner}
		if a.CoordinatorLaneID != "" {
			answerer, from = q.coordinatorAddress(ctx, r), NewMessage{FromKind: FromSession, FromID: a.CoordinatorLaneID}
		}
		if err := q.answerAsker(ctx, out, from, protocol.AnswerBody(id, option, answerer, a.Comment), a.Notes); err != nil {
			return err
		}
		if a.CoordinatorLaneID == "" && r.CoordinatorLaneID != nil {
			if err := q.noticeToLane(ctx, *r.CoordinatorLaneID, id, protocol.AnswerBody(id, option, "the owner", a.Comment)); err != nil {
				return err
			}
		}
		if err := q.settleRequestMessages(ctx, out, actor); err != nil {
			return err
		}
		return q.emit(ctx, actor, protocol.EventRequestAnswered, Subject{SubjectRequest, id}, protocol.RequestAnswered{
			OptionIndex: a.Index, CommentBytes: len(a.Comment), FromState: r.State, Source: a.Source,
		})
	})
	return out, err
}

// answerAsker sends the answer to the asker's lane, as it is now, when it is live.
func (q *Queries) answerAsker(ctx context.Context, r Request, from NewMessage, body string, extras ...*RequestNotes) error {
	s, err := q.GetSession(ctx, r.AskerLaneID)
	if errors.Is(err, ErrNotFound) || err == nil && s.State == StateEnded {
		return nil
	}
	if err != nil {
		return err
	}
	generation := s.Generation
	from.Address, from.ToLaneID, from.ToGeneration = protocol.AddressLane+s.LaneID, s.LaneID, &generation
	var notes *RequestNotes
	if len(extras) > 0 {
		notes = extras[0]
	}
	if notes != nil {
		body = notes.Body
	}
	from.Kind, from.Body, from.RequestID = MsgAnswer, body, r.ID
	msg, err := q.sendRequestMessage(ctx, from)
	if err != nil || notes == nil {
		return err
	}
	for _, n := range notes.Annotations {
		a, e := q.GetAttachment(ctx, n.AttachmentID)
		if e != nil {
			return e
		}
		if a.RequestID == nil || *a.RequestID != r.ID {
			return invalid("annotation is outside the request")
		}
	}
	if _, err := q.AttachToMessage(ctx, notes.Attachments, FromOwner, from.FromID, msg.ID); err != nil {
		return err
	}
	return q.SendAnnotations(ctx, notes.Annotations, msg.ID, from.FromID)
}

// coordinatorAddress is how a request names its coordinator: coordinator:<slug> of its project, else its lane.
func (q *Queries) coordinatorAddress(ctx context.Context, r Request) string {
	if r.ProjectID != nil {
		if p, err := q.GetProject(ctx, *r.ProjectID); err == nil {
			return protocol.AddressCoordinator + p.Slug
		}
	}
	if r.CoordinatorLaneID != nil {
		return protocol.AddressLane + *r.CoordinatorLaneID
	}
	return "the coordinator"
}

// settleRequestMessages moves the request's messages to its coordinator and to the owner that wait (admitted) to
// replied, with the outcome as the reply.
func (q *Queries) settleRequestMessages(ctx context.Context, r Request, actor Actor) error {
	rows, err := queryAll[idRef](ctx, q.db, `
SELECT id FROM messages WHERE request_id = $1 AND state = 'admitted' AND from_kind <> 'system' AND kind = 'instruction'
ORDER BY created_at, id`, r.ID)
	if err != nil {
		return fmt.Errorf("store: settle request messages: %w", err)
	}
	for _, ref := range rows {
		if _, _, err := q.settleReplied(ctx, ref.ID, "Request "+r.Outcome()+".", actor); err != nil {
			return err
		}
	}
	return nil
}

// EscalateRequest passes a request that waits on its coordinator to the owner, as that coordinator asks
// (atc_escalate): the update, the owner's copy with the note, the asker's notice, the coordinator's message settled,
// and request.escalated. A closed request is ErrRequestClosed and one at the owner ErrRequestEscalated.
func (q *Queries) EscalateRequest(ctx context.Context, id, coordinatorLaneID, note string) (Request, error) {
	var out Request
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		r, err := q.lockRequest(ctx, id)
		if err != nil {
			return err
		}
		out = r
		switch {
		case !r.Open():
			return ErrRequestClosed
		case r.State != RequestAtCoordinator:
			return ErrRequestEscalated
		}
		out, err = q.escalateLocked(ctx, r, coordinatorLaneID, protocol.EscalatedByCoordinator, note)
		return err
	})
	return out, err
}

// escalateLocked moves a request at its coordinator to the owner. by is the coordinator's lane, or
// protocol.EscalatedBySystem with the console's reason.
func (q *Queries) escalateLocked(ctx context.Context, r Request, by, reason, note string) (Request, error) {
	now := q.nowMs()
	ownerMessage, err := q.newOwnerMessageID(ctx)
	if err != nil {
		return r, err
	}
	out, err := queryOne[Request](ctx, q.db, `
UPDATE owner_requests SET state = 'at_owner', escalated_by = $2, escalation_reason = $3, escalation_note = $4,
  escalated_at = $5, owner_message_id = $6, updated_at = $5
WHERE id = $1 AND state = 'at_coordinator' RETURNING `+requestCols, r.ID, by, reason, nullString(note), now, nullString(ownerMessage))
	if err != nil {
		return r, fmt.Errorf("store: escalate request: %w", err)
	}
	return out, q.escalated(ctx, out, ownerMessage)
}

// newOwnerMessageID is the ID of the inbox message of a request that an escalation passes to the owner, empty when the
// approvals_in_inbox setting is off and the request has none.
func (q *Queries) newOwnerMessageID(ctx context.Context) (string, error) {
	on, err := q.ApprovalsInInboxNow(ctx)
	if err != nil || !on {
		return "", err
	}
	return q.newID(), nil
}

// escalated writes what follows an escalation that the update made: the owner's copy when ownerMessage is not empty
// (the approvals_in_inbox setting is on), the asker's notice, the coordinator's message settled, and request.escalated.
func (q *Queries) escalated(ctx context.Context, r Request, ownerMessage string) error {
	bySystem := r.EscalatedBy != nil && *r.EscalatedBy == protocol.EscalatedBySystem
	reason, note := "", ""
	if r.EscalationReason != nil {
		reason = *r.EscalationReason
	}
	if r.EscalationNote != nil {
		note = *r.EscalationNote
	}
	line := protocol.SystemEscalatedLine(reason)
	actor := SystemActor
	if !bySystem {
		line = protocol.EscalatedLine(q.coordinatorAddress(ctx, r), note)
		actor = SessionActor(*r.EscalatedBy)
	}
	if ownerMessage != "" {
		if _, err := q.sendRequestMessage(ctx, NewMessage{
			ID: ownerMessage, Address: protocol.AddressOwner, FromKind: FromSession, FromID: r.AskerLaneID, Kind: MsgInstruction,
			RequestID: r.ID, Body: protocol.RequestBody(requestText(r, line, false)),
		}); err != nil {
			return err
		}
	}
	if err := q.noticeToLane(ctx, r.AskerLaneID, r.ID, protocol.EscalatedBody(r.ID, bySystem)); err != nil {
		return err
	}
	if err := q.settleCoordinatorMessage(ctx, r, actor); err != nil {
		return err
	}
	project := ""
	if r.ProjectID != nil {
		project = *r.ProjectID
	}
	if err := q.enqueueNotification(ctx, "request", r.ID, "at_owner", project); err != nil {
		return err
	}
	return q.emit(ctx, actor, protocol.EventRequestEscalated, Subject{SubjectRequest, r.ID}, protocol.RequestEscalated{
		Reason: reason, NoteBytes: len(note),
	})
}

// settleCoordinatorMessage moves the request's message to its coordinator to replied when it waits there.
func (q *Queries) settleCoordinatorMessage(ctx context.Context, r Request, actor Actor) error {
	m, err := q.GetMessage(ctx, r.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.ToLaneID == nil || m.State != MsgAdmitted {
		return nil
	}
	_, _, err = q.settleReplied(ctx, m.ID, "Request passed to the owner.", actor)
	return err
}

// escalateCoordinatorRequests passes every request that waits on a coordinator to the owner, as the console does
// when the coordinator can no longer answer (owner-requests.md, "Escalation"). which is the condition on the
// requests at_coordinator, with its arguments from $3 on. It is one conditional update that writes only when such a
// request exists.
func (q *Queries) escalateCoordinatorRequests(ctx context.Context, reason, which string, args ...any) error {
	now := q.nowMs()
	params := append([]any{reason, now}, args...)
	rows, err := queryAll[Request](ctx, q.db, `
UPDATE owner_requests SET state = 'at_owner', escalated_by = 'system', escalation_reason = $1, escalated_at = $2,
  updated_at = $2
WHERE state = 'at_coordinator' AND `+which+` RETURNING `+requestCols, params...)
	if err != nil {
		return fmt.Errorf("store: escalate requests: %w", err)
	}
	for _, r := range rows {
		ownerMessage, err := q.newOwnerMessageID(ctx)
		if err != nil {
			return err
		}
		if ownerMessage != "" {
			if _, err := q.exec(ctx, "UPDATE owner_requests SET owner_message_id = $2 WHERE id = $1", r.ID, ownerMessage); err != nil {
				return fmt.Errorf("store: escalate requests: %w", err)
			}
			r.OwnerMessageID = &ownerMessage
		}
		if err := q.escalated(ctx, r, ownerMessage); err != nil {
			return err
		}
	}
	return nil
}

// escalateForCoordinator escalates the requests that wait on a coordinator whose generation ended.
func (q *Queries) escalateForCoordinator(ctx context.Context, laneID string) error {
	return q.escalateCoordinatorRequests(ctx, protocol.EscalatedCoordinatorEnded, "coordinator_lane_id = $3::text", laneID)
}

// escalateForProject escalates the requests of a project that wait on a coordinator other than laneID (empty: any),
// when the project's coordinator changes or the project goes to manual.
func (q *Queries) escalateForProject(ctx context.Context, projectID, laneID string) error {
	return q.escalateCoordinatorRequests(ctx, protocol.EscalatedCoordinatorGone,
		"project_id = $3::text AND coordinator_lane_id IS DISTINCT FROM $4::text", projectID, nullString(laneID))
}

// escalateForProjectCoordinator escalates, when the project's coordinator changes, the requests of the project that wait
// on a coordinator other than laneID (empty: any), but not those that wait on a stream's coordinator the stream names:
// a stream's coordinator answers its own (coordinators.md, "Streams").
func (q *Queries) escalateForProjectCoordinator(ctx context.Context, projectID, laneID string) error {
	return q.escalateCoordinatorRequests(ctx, protocol.EscalatedCoordinatorGone,
		"project_id = $3::text AND coordinator_lane_id IS DISTINCT FROM $4::text AND coordinator_lane_id NOT IN "+
			"(SELECT w.coordinator_lane_id FROM workstreams w WHERE w.project_id = $3::text AND w.coordinator_lane_id IS NOT NULL)",
		projectID, nullString(laneID))
}

// escalateUndelivered escalates a request whose message to its coordinator was refused.
func (q *Queries) escalateUndelivered(ctx context.Context, requestID, laneID string) error {
	return q.escalateCoordinatorRequests(ctx, protocol.EscalatedUndelivered, "id = $3::text AND coordinator_lane_id = $4::text", requestID, laneID)
}

// cancelForAsker cancels the open requests of a lane that ended (asker_ended): one conditional update that writes
// only when the lane has one, then each coordinator's notice and request.canceled.
func (q *Queries) cancelForAsker(ctx context.Context, laneID string) error {
	var rows []canceledRow
	var err error
	if q.dialect.name == "sqlite" {
		rows, err = q.cancelForAskerSQLite(ctx, laneID)
	} else {
		rows, err = queryAll[canceledRow](ctx, q.db, `
WITH before AS (
  SELECT id, state FROM owner_requests WHERE asker_lane_id = $1 AND state IN ('at_coordinator', 'at_owner') FOR UPDATE
)
UPDATE owner_requests r SET state = 'canceled', cancel_reason = 'asker_ended', closed_at = $2, updated_at = $2
FROM before b WHERE r.id = b.id RETURNING b.state AS from_state, `+prefixed("r", requestCols), laneID, q.nowMs())
	}
	if err != nil {
		return fmt.Errorf("store: cancel requests: %w", err)
	}
	for _, row := range rows {
		if err := q.canceled(ctx, row.Request, row.FromState, SystemActor); err != nil {
			return err
		}
	}
	return nil
}

// cancelForAskerSQLite is cancelForAsker on SQLite, whose RETURNING cannot read the FROM table of an UPDATE. Its
// write transactions run one at a time, so the states read first are the states the update changes; a lane with no
// open request costs the read alone.
func (q *Queries) cancelForAskerSQLite(ctx context.Context, laneID string) ([]canceledRow, error) {
	type openRequest struct {
		ID    string `db:"id"`
		State string `db:"state"`
	}
	open, err := queryAll[openRequest](ctx, q.db,
		"SELECT id, state FROM owner_requests WHERE asker_lane_id = $1 AND state IN ('at_coordinator', 'at_owner')", laneID)
	if err != nil || len(open) == 0 {
		return nil, err
	}
	from := make(map[string]string, len(open))
	for _, o := range open {
		from[o.ID] = o.State
	}
	updated, err := queryAll[Request](ctx, q.db, `
UPDATE owner_requests SET state = 'canceled', cancel_reason = 'asker_ended', closed_at = $2, updated_at = $2
WHERE asker_lane_id = $1 AND state IN ('at_coordinator', 'at_owner') RETURNING `+requestCols, laneID, q.nowMs())
	if err != nil {
		return nil, err
	}
	rows := make([]canceledRow, 0, len(updated))
	for _, r := range updated {
		rows = append(rows, canceledRow{FromState: from[r.ID], Request: r})
	}
	return rows, nil
}

type canceledRow struct {
	FromState string `db:"from_state"`
	Request
}

// CancelRequest cancels an open request for its asker (atc_cancel_request): the update, the coordinator's notice
// when the request waited on it, the request's messages settled, and request.canceled. A closed request is
// ErrRequestClosed.
func (q *Queries) CancelRequest(ctx context.Context, id string) (Request, error) {
	var out Request
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		r, err := q.lockRequest(ctx, id)
		if err != nil {
			return err
		}
		out = r
		if !r.Open() {
			return ErrRequestClosed
		}
		now := q.nowMs()
		out, err = queryOne[Request](ctx, q.db, `
UPDATE owner_requests SET state = 'canceled', cancel_reason = 'asker', closed_at = $2, updated_at = $2 WHERE id = $1
RETURNING `+requestCols, id, now)
		if err != nil {
			return fmt.Errorf("store: cancel request: %w", err)
		}
		return q.canceled(ctx, out, r.State, SessionActor(r.AskerLaneID))
	})
	return out, err
}

func (q *Queries) canceled(ctx context.Context, r Request, from string, actor Actor) error {
	if from == RequestAtCoordinator && r.CoordinatorLaneID != nil {
		reason := protocol.CanceledByAsker
		if r.CancelReason != nil {
			reason = *r.CancelReason
		}
		if err := q.noticeToLane(ctx, *r.CoordinatorLaneID, r.ID, protocol.CanceledBody(r.ID, reason)); err != nil {
			return err
		}
	}
	if err := q.settleRequestMessages(ctx, r, actor); err != nil {
		return err
	}
	reason := ""
	if r.CancelReason != nil {
		reason = *r.CancelReason
	}
	return q.emit(ctx, actor, protocol.EventRequestCanceled, Subject{SubjectRequest, r.ID}, protocol.RequestCanceled{
		Reason: reason, FromState: from,
	})
}

// ExpireRequest expires an open request whose time is up: the update, the asker's notice and the coordinator's
// while it waited on it, the messages settled, and request.expired. A request that is closed, or not yet due,
// changes nothing; expired says whether it moved.
func (q *Queries) ExpireRequest(ctx context.Context, id string) (r Request, expired bool, err error) {
	err = q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		before, err := q.lockRequest(ctx, id)
		if err != nil {
			return err
		}
		r = before
		if !before.Open() || before.ExpiresAt > now {
			return nil
		}
		r, err = queryOne[Request](ctx, q.db, `
UPDATE owner_requests SET state = 'expired', closed_at = $2, updated_at = $2 WHERE id = $1 RETURNING `+requestCols, id, now)
		if err != nil {
			return fmt.Errorf("store: expire request: %w", err)
		}
		expired = true
		body := protocol.ExpiredBody(id, r.ExpiresAt)
		if err := q.noticeToLane(ctx, r.AskerLaneID, id, body); err != nil {
			return err
		}
		if before.State == RequestAtCoordinator && r.CoordinatorLaneID != nil {
			if err := q.noticeToLane(ctx, *r.CoordinatorLaneID, id, body); err != nil {
				return err
			}
		}
		if err := q.settleRequestMessages(ctx, r, SystemActor); err != nil {
			return err
		}
		return q.emit(ctx, SystemActor, protocol.EventRequestExpired, Subject{SubjectRequest, id}, protocol.RequestExpired{FromState: before.State})
	})
	return r, expired, err
}

// RequestDeadline is an open request's expiry, which the module's timer keeps in memory.
type RequestDeadline struct {
	ID        string `db:"id"`
	ExpiresAt int64  `db:"expires_at"`
}

// OpenRequestDeadlines reads the expiry of every open request, on owner_requests_open: the timer's one read at start.
func (q *Queries) OpenRequestDeadlines(ctx context.Context) ([]RequestDeadline, error) {
	return queryAll[RequestDeadline](ctx, q.db,
		"SELECT id, expires_at FROM owner_requests WHERE state IN ('at_coordinator', 'at_owner') ORDER BY expires_at")
}

// AskerCounts is what the limits of an asker count (owner-requests.md, "Limits").
type AskerCounts struct {
	Open     int    `db:"open"`
	LastHour int    `db:"last_hour"`
	Oldest   *int64 `db:"oldest"` // the oldest request of the hour
}

// CountAskerRequests counts a lane's open requests and those it made since a time, in one read on
// owner_requests_asker.
func (q *Queries) CountAskerRequests(ctx context.Context, laneID string, since int64) (AskerCounts, error) {
	return queryOne[AskerCounts](ctx, q.db, `
SELECT count(*) FILTER (WHERE state IN ('at_coordinator', 'at_owner')) AS open,
  count(*) FILTER (WHERE created_at >= $2) AS last_hour,
  min(created_at) FILTER (WHERE created_at >= $2) AS oldest
FROM owner_requests WHERE asker_lane_id = $1`, laneID, since)
}

// RequestFilter selects requests for the owner's list.
type RequestFilter struct {
	Item string
	// States are the states to list; empty lists the open ones.
	States []string
	// ClosedSince adds the requests closed since this time, when it is set.
	ClosedSince int64
	// ClosedOnly lists the closed requests alone (answered, expired, canceled), those closed since ClosedSince when
	// that is set, whatever States says.
	ClosedOnly  bool
	ProjectID   string
	AskerLaneID string
	Kind        string
	// After is the cursor: the created_at and ID of the last request of the page before.
	AfterCreated int64
	AfterID      string
	Limit        int
}

// ListRequests lists requests oldest first.
func (q *Queries) ListRequests(ctx context.Context, f RequestFilter) ([]Request, error) {
	states := f.States
	if len(states) == 0 {
		states = []string{RequestAtCoordinator, RequestAtOwner}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	// A list of the closed ones only keeps those closed since ClosedSince; otherwise ClosedSince adds them to the states.
	stateWhere := "(state = ANY($1::text[]) OR ($2::bigint > 0 AND closed_at >= $2::bigint))"
	if f.ClosedOnly {
		states = []string{RequestAnswered, RequestExpired, RequestCanceled}
		stateWhere = "(state = ANY($1::text[]) AND ($2::bigint = 0 OR closed_at >= $2::bigint))"
	}
	return queryAll[Request](ctx, q.db, `
SELECT `+requestCols+` FROM owner_requests
WHERE `+stateWhere+`
  AND ($3 = '' OR project_id = $3) AND ($4 = '' OR asker_lane_id = $4) AND ($5 = '' OR kind = $5)
  AND ($9 = '' OR item = $9)
  AND ($6::bigint = 0 OR (created_at, id) > ($6::bigint, $7))
ORDER BY created_at, id LIMIT $8`, states, f.ClosedSince, f.ProjectID, f.AskerLaneID, f.Kind, f.AfterCreated, f.AfterID, limit, f.Item)
}

// ListItemRequests lists a project's open requests that name a tracker item, oldest first, for its Work view
// (work.md, "Owner requests on an item"): one read on owner_requests_open, which the open limit keeps small.
func (q *Queries) ListItemRequests(ctx context.Context, projectID string) ([]Request, error) {
	return queryAll[Request](ctx, q.db, `
SELECT `+requestCols+` FROM owner_requests
WHERE state IN ('at_coordinator', 'at_owner') AND project_id = $1 AND item IS NOT NULL
ORDER BY created_at, id LIMIT 1000`, projectID)
}

// RequestTotals counts the open requests at the owner and at coordinators, on owner_requests_open.
func (q *Queries) RequestTotals(ctx context.Context) (atOwner, atCoordinator int, err error) {
	err = q.db.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE state = 'at_owner'), count(*) FILTER (WHERE state = 'at_coordinator')
FROM owner_requests WHERE state IN ('at_coordinator', 'at_owner')`).Scan(&atOwner, &atCoordinator)
	return atOwner, atCoordinator, mapErr(err)
}

// OpenRequestMessages says which of the message IDs carry a request that is still open: the inbox's mark skips
// them and its answer together refuses them, because only one of the request's options answers it.
func (q *Queries) OpenRequestMessages(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll[requestRef](ctx, q.db, `
SELECT m.id, m.request_id FROM messages m JOIN owner_requests r ON r.id = m.request_id
WHERE m.id = ANY($1::text[]) AND r.state IN ('at_coordinator', 'at_owner')`, ids)
	if err != nil {
		return nil, fmt.Errorf("store: open request messages: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = r.RequestID
	}
	return out, nil
}

// RequestStates reads the state of each request named, for the inbox's views.
func (q *Queries) RequestStates(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll[stateRef](ctx, q.db, "SELECT id, state FROM owner_requests WHERE id = ANY($1::text[])", ids)
	if err != nil {
		return nil, fmt.Errorf("store: request states: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = r.State
	}
	return out, nil
}

type requestRef struct {
	ID        string `db:"id"`
	RequestID string `db:"request_id"`
}

type stateRef struct {
	ID    string `db:"id"`
	State string `db:"state"`
}

// RequestRetention is how long a closed request is kept after it closed.
const RequestRetention = 180 * 24 * time.Hour
