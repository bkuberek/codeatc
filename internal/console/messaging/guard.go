package messaging

import (
	"context"
	"fmt"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// noticeEvery is how often the same guard raises a notice for the same sender: a loop that trips a guard a
// hundred times is one notice in the owner's inbox, not a hundred.
const noticeEvery = 10 * time.Minute

// ownerNotice is a notice of the console to the owner that a guard raises: its text, the session it is about (empty
// for none), and key, what makes two notices one.
type ownerNotice struct {
	key, about, text string
}

// guard enforces the limits of messaging.md, "Guards", before a message is routed. They are against loops and
// misuse by sessions, so they bind session senders: the owner types at human speed, and the console's own notices
// are its own. The one limit on the owner's messages is the owner broadcast's, on a project message that arrives
// through a machine's route, where an agent can pass for the owner (limitedAsBroadcast). A refusal comes back as a
// *limited, which the transaction rolls back on. What the guard lets through but holds back is returned as notices,
// raised after the commit.
// A message to the owner or console reaches no session, and no project holds it.
//
// It may drop recipients of a broadcast that are over their own limit; they are named in the answer.
func (m *Module) guard(ctx context.Context, q *store.Queries, b *book, from sender, address string, t *target) ([]ownerNotice, error) {
	now := q.Now().UnixMilli()
	switch {
	case from.kind == protocol.FromSession:
		if err := m.guardSender(ctx, q, b, from, address, t, now); err != nil {
			return nil, err
		}
	case t.broadcast && limitedAsBroadcast(from):
		if err := guardOwnerBroadcast(ctx, q, t); err != nil {
			return nil, err
		}
	}
	if t.owner || t.console {
		return nil, nil
	}
	return m.holdProject(ctx, q, b, t, now)
}

// limitedAsBroadcast says a project message of this sender is an owner broadcast: the cap on its recipients, the
// owner's hourly rate and the event that records it. It is the owner's message through a machine's route, which an
// agent can fake at the local socket. The browser's own project messages are the owner's, and are not.
func limitedAsBroadcast(from sender) bool { return from.kind == protocol.FromOwner && from.viaMachine }

// guardOwnerBroadcast applies the limits of an owner broadcast to a project message of the owner at a shell: the
// owner's rate, shared with the browser's broadcasts, and the cap on the sessions it reaches.
func guardOwnerBroadcast(ctx context.Context, q *store.Queries, t *target) error {
	rate, err := rateOf(ctx, q)
	if err != nil {
		return err
	}
	if err := rateRefusal(rate); err != nil {
		return err
	}
	return capRefusal(len(t.sessions), fmt.Sprintf("send to the sessions of %s one at a time, or use the console's Broadcast form", t.project.Slug))
}

// guardSender applies the limits on what one session sends: its broadcasts, and its messages to one target.
func (m *Module) guardSender(ctx context.Context, q *store.Queries, b *book, from sender, address string, t *target, now int64) error {
	if t.broadcast {
		since := now - store.BroadcastWindow.Milliseconds()
		n, err := q.CountBroadcasts(ctx, from.id, since)
		if err != nil {
			return err
		}
		if n >= store.BroadcastLimit {
			wait := untilRoom(now, store.BroadcastWindow, func() (int64, bool, error) { return q.OldestBroadcastSince(ctx, from.id, since) })
			return &limited{err: protocol.NewError(protocol.CodeLimitReached,
				"you sent %d project broadcasts in the last hour, and the limit is %d: wait, or ask the owner", n, store.BroadcastLimit).WaitFor(wait)}
		}
	}
	if t.owner || t.console {
		return nil
	}

	since := now - store.SenderTargetWindow.Milliseconds()
	kept := make([]store.Session, 0, len(t.sessions))
	var tripped *store.Session
	for _, s := range t.sessions {
		n, err := q.CountMessagesToLane(ctx, from.id, s.LaneID, since)
		if err != nil {
			return err
		}
		if n < store.SenderTargetLimit {
			kept = append(kept, s)
			continue
		}
		tripped = &s
		t.skipped = append(t.skipped, protocol.SkippedRecipient{
			LaneID: s.LaneID, Reason: fmt.Sprintf("you sent it %d messages in %s", n, store.SenderTargetWindow),
		})
	}
	if len(kept) == 0 {
		wait := untilRoom(now, store.SenderTargetWindow, func() (int64, bool, error) {
			return q.OldestToLaneSince(ctx, from.id, tripped.LaneID, since)
		})
		return &limited{
			err: protocol.NewError(protocol.CodeLimitReached,
				"you sent %d messages to %s in the last %s, and the limit is %d: wait, or ask the owner",
				store.SenderTargetLimit, address, store.SenderTargetWindow, store.SenderTargetLimit).WaitFor(wait),
			notice: ownerNotice{key: "target|" + from.id + "|" + tripped.LaneID, about: from.id,
				text: fmt.Sprintf("%s sent more than %d messages to %s in %s. The last one was refused; check that the two are not in a loop.",
					b.describeSender(from), store.SenderTargetLimit, b.describeLane(tripped.LaneID), store.SenderTargetWindow)},
		}
	}
	t.sessions = kept
	return nil
}

// holdProject says when the project of the recipients is at its hourly limit. The limit refuses nothing: the
// messages are stored, queued, and held back from desired state until the hour has room (store.DesiredMessages).
// The owner is told once.
func (m *Module) holdProject(ctx context.Context, q *store.Queries, b *book, t *target, now int64) ([]ownerNotice, error) {
	project := t.project
	if project == nil && len(t.sessions) == 1 && t.sessions[0].ProjectID != nil {
		if p, ok := b.projects[*t.sessions[0].ProjectID]; ok {
			project = &p
		}
	}
	if project == nil {
		return nil, nil
	}
	n, err := q.CountProjectMessages(ctx, project.ID, now-store.ProjectMessageWindow.Milliseconds())
	if err != nil {
		return nil, err
	}
	if n+len(t.sessions) <= store.ProjectMessageLimit {
		return nil, nil
	}
	return []ownerNotice{{key: "project|" + project.ID, text: fmt.Sprintf(
		"Project %s has had %d messages in the last hour, and the limit is %d. New messages wait, queued, until the hour has room.",
		project.Slug, n+len(t.sessions), store.ProjectMessageLimit)}}, nil
}

// untilRoom is how long until the oldest message of a window leaves it, which is when the sender may send again.
// It is at least a second, and the whole window when the oldest cannot be read.
func untilRoom(now int64, window time.Duration, oldest func() (int64, bool, error)) time.Duration {
	at, ok, err := oldest()
	if err != nil || !ok {
		return window
	}
	return max(time.Duration(at+window.Milliseconds()-now)*time.Millisecond, time.Second)
}

// describeSender names a sender for the owner's notice.
func (b *book) describeSender(from sender) string {
	if from.session == nil {
		return from.id
	}
	return b.describeLane(from.session.LaneID)
}

// describeLane names a lane for the owner's notice: its name, provider and machine, and the lane.
func (b *book) describeLane(lane string) string {
	for _, s := range b.sessions {
		if s.LaneID != lane {
			continue
		}
		name := title(s)
		if name == "" {
			name = s.Provider + " session"
		}
		return fmt.Sprintf("%s (%s on %s, lane:%s)", name, s.Provider, b.machineName(s), s.LaneID)
	}
	return protocol.AddressLane + lane
}

// noticeDue says whether a notice with this key may be raised now, and counts it as raised.
func (m *Module) noticeDue(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for k, at := range m.noticed {
		if now.Sub(at) >= noticeEvery {
			delete(m.noticed, k)
		}
	}
	if _, ok := m.noticed[key]; ok {
		return false
	}
	m.noticed[key] = now
	return true
}

// notify puts a notice of the console in the owner's inbox (messaging.md, "Guards"), naming the session it is about. A
// notice that cannot be written is logged: the guard has already done its work.
func (m *Module) notify(ctx context.Context, n ownerNotice) {
	if n.text == "" || !m.noticeDue(n.key) {
		return
	}
	err := m.st.InTx(context.WithoutCancel(ctx), func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		_, _, err = tx.CreateMessage(ctx, store.NewMessage{
			Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: store.SystemActor.ID, SenderSeq: seq,
			Kind: store.MsgNotice, Body: n.text, AboutLaneID: n.about,
		})
		return err
	})
	if err != nil {
		m.log.Warn("an owner notice could not be written", "error", err)
	}
}
