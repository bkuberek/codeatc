package messaging

import (
	"context"
	"errors"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// SendTarget resolves a schedule's address in its firing's transaction, as a send of the owner would, and returns
// the project of the session it reaches, empty for a session of no project: the gate of a paused project
// (schedules.md, "Gates"). An address that reaches nothing is the send's own refusal.
func (m *Module) SendTarget(ctx context.Context, tx *store.Tx, owner, address string) (string, error) {
	b, err := loadBook(ctx, tx.Queries)
	if err != nil {
		return "", err
	}
	t, err := b.resolve(ctx, tx.Queries, sender{kind: protocol.FromOwner, id: owner}, address)
	if err != nil {
		return "", err
	}
	switch {
	case t.project != nil:
		return t.project.ID, nil
	case len(t.sessions) > 0 && t.sessions[0].ProjectID != nil:
		return *t.sessions[0].ProjectID, nil
	}
	return "", nil
}

// SendScheduled is a schedule's send (schedules.md, "Actions"): the send of the owner's route in the firing's
// transaction, as the owner, with the message's schedule_id set. Redaction and the project's hourly hold apply as
// for any message. It returns the stored messages' IDs, and what to do once the transaction is over: the owner
// notices a guard raised, which a send writes in a transaction of its own.
func (m *Module) SendScheduled(ctx context.Context, tx *store.Tx, owner, scheduleID string, in protocol.SendBody) ([]string, func(context.Context), error) {
	body, redacted := Redact(in.Body)
	if len(body) > protocol.MaxMessageBody {
		return nil, nil, protocol.NewError(protocol.CodeTooLarge,
			"the body is at most %d bytes, and is %d after credentials are taken out", protocol.MaxMessageBody, len(body))
	}
	from := sender{kind: protocol.FromOwner, id: owner, scheduleID: scheduleID}
	reply, notes, err := m.sendIn(ctx, tx, from, in, body, redacted, nil)
	var refused *limited
	if errors.As(err, &refused) {
		return nil, func(ctx context.Context) { m.notify(ctx, refused.noticeKey, refused.notice) }, refused.err
	}
	if err != nil {
		return nil, nil, err
	}
	ids := make([]string, 0, len(reply.Messages))
	for _, msg := range reply.Messages {
		ids = append(ids, msg.ID)
	}
	after := func(ctx context.Context) {
		for _, n := range notes {
			key, text, _ := strings.Cut(n, "\x00")
			m.notify(ctx, key, text)
		}
	}
	return ids, after, nil
}
