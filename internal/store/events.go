package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// Actor kinds and subject kinds from the events table's CHECK constraints.
const (
	ActorOwner   = "owner"
	ActorMachine = "machine"
	ActorSession = "session"
	ActorSystem  = "system"

	SubjectMachine   = "machine"
	SubjectSession   = "session"
	SubjectProject   = "project"
	SubjectMessage   = "message"
	SubjectApproval  = "approval"
	SubjectJoinGrant = "join_grant"
	SubjectConsole   = "console"
	SubjectTerminal  = "terminal"
	SubjectSchedule  = "schedule"
	SubjectRequest   = "request"
)

// ConsoleSubjectID is the subject ID of events whose subject is the console.
const ConsoleSubjectID = "console"

// eventsLockKey is the advisory lock that makes events commit in rev order
// (data-model.md, Event ordering).
const eventsLockKey = "atc_tower.events"

// Actor says who caused an event.
type Actor struct {
	Kind string
	ID   string
}

// OwnerActor returns the owner actor for a login.
func OwnerActor(login string) Actor { return Actor{ActorOwner, login} }

// MachineActor returns the actor for a machine's daemon.
func MachineActor(id string) Actor { return Actor{ActorMachine, id} }

// SessionActor returns the actor for a session lane.
func SessionActor(laneID string) Actor { return Actor{ActorSession, laneID} }

// SystemActor is the console acting on its own.
var SystemActor = Actor{ActorSystem, "console"}

// Subject says what an event is about.
type Subject struct {
	Kind string
	ID   string
}

// Event is one row of the append-only log.
type Event struct {
	Rev             int64           `db:"rev"`
	ID              string          `db:"id"`
	Type            string          `db:"type"`
	ActorKind       string          `db:"actor_kind"`
	ActorID         string          `db:"actor_id"`
	SubjectKind     string          `db:"subject_kind"`
	SubjectID       string          `db:"subject_id"`
	Data            json.RawMessage `db:"data"`
	OccurredAt      *int64          `db:"occurred_at"`
	RecordedAt      int64           `db:"recorded_at"`
	Traceparent     *string         `db:"traceparent"`
	SourceMachineID *string         `db:"source_machine_id"`
	SourceSeq       *int64          `db:"source_seq"`
}

const eventCols = `rev, id, type, actor_kind, actor_id, subject_kind, subject_id, data,
  occurred_at, recorded_at, traceparent, source_machine_id, source_seq`

// NewEvent describes an event to append.
type NewEvent struct {
	ID          string // generated when empty; atcd assigns it for uploaded events
	Type        string
	Actor       Actor
	Subject     Subject
	Data        any // marshaled to JSON; nil means {}
	OccurredAt  *int64
	Traceparent string

	// Set only for events a machine uploaded.
	SourceMachineID string
	SourceSeq       int64
}

func marshalData(v any) ([]byte, error) {
	if v == nil {
		return []byte("{}"), nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal event data: %w", err)
	}
	return b, nil
}

// AppendEvent appends a console-written event and returns it with its rev.
func (q *Queries) AppendEvent(ctx context.Context, e NewEvent) (Event, error) {
	var out Event
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var err error
		out, _, err = q.insertEvent(ctx, e)
		return err
	})
	return out, err
}

// AppendUploadedEvent stores an event a machine uploaded, keyed by the
// machine's sender sequence. It is idempotent: an event whose ID or
// (machine, seq) is already stored is not stored again, and inserted is false.
func (q *Queries) AppendUploadedEvent(ctx context.Context, e NewEvent) (ev Event, inserted bool, err error) {
	if e.SourceMachineID == "" || e.SourceSeq <= 0 {
		return Event{}, false, invalid("uploaded event needs a machine and a positive sequence")
	}
	if e.ID == "" {
		return Event{}, false, invalid("uploaded event needs an ID")
	}
	err = q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var err error
		ev, inserted, err = q.insertEvent(ctx, e)
		return err
	})
	return ev, inserted, err
}

// emit appends an event inside the caller's transaction.
func (q *Queries) emit(ctx context.Context, actor Actor, typ string, subject Subject, data any) error {
	_, _, err := q.insertEvent(ctx, NewEvent{Type: typ, Actor: actor, Subject: subject, Data: data})
	return err
}

// insertEvent takes the events lock once per transaction, then inserts. A
// duplicate (id or source key) inserts nothing and returns inserted false.
func (q *Queries) insertEvent(ctx context.Context, e NewEvent) (Event, bool, error) {
	if e.Type == "" {
		return Event{}, false, invalid("event type is empty")
	}
	if err := q.lockEvents(ctx); err != nil {
		return Event{}, false, err
	}
	data, err := marshalData(e.Data)
	if err != nil {
		return Event{}, false, err
	}
	id := e.ID
	if id == "" {
		id = q.newID()
	}
	var srcMachine *string
	var srcSeq *int64
	if e.SourceMachineID != "" {
		srcMachine, srcSeq = &e.SourceMachineID, &e.SourceSeq
	}
	var trace *string
	if e.Traceparent != "" {
		trace = &e.Traceparent
	}
	rows, err := q.db.Query(ctx, `
INSERT INTO events (id, type, actor_kind, actor_id, subject_kind, subject_id, data,
                    occurred_at, recorded_at, traceparent, source_machine_id, source_seq)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT DO NOTHING
RETURNING `+eventCols,
		id, e.Type, e.Actor.Kind, e.Actor.ID, e.Subject.Kind, e.Subject.ID, data,
		e.OccurredAt, q.nowMs(), trace, srcMachine, srcSeq)
	if err != nil {
		return Event{}, false, fmt.Errorf("store: append event %s: %w", e.Type, mapErr(err))
	}
	evs, err := collectEvents(rows)
	if err != nil {
		return Event{}, false, fmt.Errorf("store: append event %s: %w", e.Type, mapErr(err))
	}
	if len(evs) == 0 {
		return Event{}, false, nil
	}
	if e.Type == "session.launch_failed" || e.Type == "launch.dequeued" {
		project := ""
		eligible := e.Type == "session.launch_failed"
		if e.Type == "launch.dequeued" {
			var d struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(data, &d)
			eligible = d.Reason == "expired"
			project = e.Subject.ID
		} else {
			var p *string
			if err := q.db.QueryRow(ctx, `SELECT project_id FROM sessions WHERE lane_id=$1`, e.Subject.ID).Scan(&p); err == nil && p != nil {
				project = *p
			}
		}
		if eligible && project != "" {
			if err := q.enqueueNotification(ctx, "notice", id, e.Type, project); err != nil {
				return Event{}, false, err
			}
		}
	}
	return evs[0], true, nil
}

// lockEvents takes the events advisory lock once per transaction. Outside a
// transaction it does nothing: each insert is then its own transaction.
func (q *Queries) lockEvents(ctx context.Context) error {
	if q.evLock == nil || *q.evLock {
		return nil
	}
	if err := q.lockXact(ctx, eventsLockKey, 0); err != nil {
		return fmt.Errorf("store: lock events: %w", err)
	}
	*q.evLock = true
	return nil
}

// GetEvent returns one event by rev.
func (q *Queries) GetEvent(ctx context.Context, rev int64) (Event, error) {
	return queryOne[Event](ctx, q.db, "SELECT "+eventCols+" FROM events WHERE rev = $1", rev)
}

// GetEventByID returns one event by its ULID.
func (q *Queries) GetEventByID(ctx context.Context, id string) (Event, error) {
	return queryOne[Event](ctx, q.db, "SELECT "+eventCols+" FROM events WHERE id = $1", id)
}

// EventsAfter returns up to limit events with rev greater than after, oldest
// first. A tailing reader keeps the last rev it saw and calls again.
func (q *Queries) EventsAfter(ctx context.Context, after int64, limit int) ([]Event, error) {
	return queryAll[Event](ctx, q.db,
		"SELECT "+eventCols+" FROM events WHERE rev > $1 ORDER BY rev LIMIT $2", after, clampLimit(limit))
}

// EventsForSubject returns up to limit events about one subject after a rev,
// oldest first.
func (q *Queries) EventsForSubject(ctx context.Context, subject Subject, after int64, limit int) ([]Event, error) {
	return queryAll[Event](ctx, q.db,
		"SELECT "+eventCols+" FROM events WHERE subject_kind = $1 AND subject_id = $2 AND rev > $3 ORDER BY rev LIMIT $4",
		subject.Kind, subject.ID, after, clampLimit(limit))
}

// EventsOfType returns up to limit events of one type after a rev, oldest
// first.
func (q *Queries) EventsOfType(ctx context.Context, typ string, after int64, limit int) ([]Event, error) {
	return queryAll[Event](ctx, q.db,
		"SELECT "+eventCols+" FROM events WHERE type = $1 AND rev > $2 ORDER BY rev LIMIT $3",
		typ, after, clampLimit(limit))
}

// LatestEventRev returns the highest rev, or 0 for an empty log.
func (q *Queries) LatestEventRev(ctx context.Context) (int64, error) {
	var rev int64
	err := q.db.QueryRow(ctx, "SELECT coalesce(max(rev), 0) FROM events").Scan(&rev)
	return rev, mapErr(err)
}

func collectEvents(rows interface {
	Close()
	Next() bool
	Err() error
	Scan(...any) error
}) ([]Event, error) {
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Rev, &e.ID, &e.Type, &e.ActorKind, &e.ActorID, &e.SubjectKind, &e.SubjectID,
			&e.Data, &e.OccurredAt, &e.RecordedAt, &e.Traceparent, &e.SourceMachineID, &e.SourceSeq); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

const (
	defaultLimit = 100
	maxLimit     = 1000
)

func clampLimit(n int) int {
	switch {
	case n <= 0:
		return defaultLimit
	case n > maxLimit:
		return maxLimit
	default:
		return n
	}
}
