package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// ErrInvalidEvent says an event would be rejected by the console, so atcd never journals it.
var ErrInvalidEvent = errors.New("invalid event")

// EventSpec describes an event for Host.Emit. The daemon adds what the console needs of every event: the
// sequence number, which runs for the machine's whole life, and the ID.
type EventSpec struct {
	// Type is an event type of the catalog that atcd uploads.
	Type string
	// At is when the event happened. The zero value is now.
	At time.Time
	// LaneID and Generation name the session of the event, and are empty and 0 for an event of no session (a
	// usage rollup that no session could label, or a machine event).
	LaneID     string
	Generation int
	// Data is the typed payload of the type, from internal/protocol.
	Data any
	// ID is the event's ID when the producer chose one, a ULID, so that emitting the same event again journals it
	// once. Empty means a new ID.
	ID string
}

// Queue is the front of the journal: it validates an event, numbers it by journaling it, and wakes the
// uploader. It is safe for concurrent use.
type Queue struct {
	journal *journal.Journal
	now     func() time.Time
	epoch   atomic.Int64
	wake    chan struct{}
}

// NewQueue returns the queue of a journal.
func NewQueue(j *journal.Journal, now func() time.Time) *Queue {
	if now == nil {
		now = time.Now
	}
	return &Queue{journal: j, now: now, wake: make(chan struct{}, 1)}
}

// SetEpoch records the epoch of the open session; events are journaled under it.
func (q *Queue) SetEpoch(epoch int64) { q.epoch.Store(epoch) }

// Epoch returns the epoch of the open session, 0 before the first one opens.
func (q *Queue) Epoch() int64 { return q.epoch.Load() }

// Wake returns the channel that holds a token after an event was journaled since the uploader last looked.
func (q *Queue) Wake() <-chan struct{} { return q.wake }

// Emit validates and journals an event.
func (q *Queue) Emit(ctx context.Context, spec EventSpec) (protocol.Event, error) {
	data, err := json.Marshal(spec.Data)
	if err != nil {
		return protocol.Event{}, fmt.Errorf("%w: encode %s: %w", ErrInvalidEvent, spec.Type, err)
	}
	at := spec.At
	if at.IsZero() {
		at = q.now()
	}
	// Check the event as the console will, with a placeholder for what the journal assigns.
	id := spec.ID
	if id == "" {
		id = protocol.NewULID()
	}
	probe := protocol.Event{
		Seq: 1, ID: id, Type: spec.Type, OccurredAt: at.UnixMilli(),
		LaneID: protocol.NullString(spec.LaneID), Generation: spec.Generation, Data: data,
	}
	if err := probe.ValidateUpload(); err != nil {
		return protocol.Event{}, fmt.Errorf("%w: %s: %w", ErrInvalidEvent, spec.Type, err)
	}
	event, err := q.journal.Append(ctx, journal.Entry{
		Type: spec.Type, OccurredAt: probe.OccurredAt, LaneID: spec.LaneID, Generation: spec.Generation,
		Data: data, Epoch: q.epoch.Load(), ID: spec.ID,
	})
	if err != nil {
		return protocol.Event{}, err
	}
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return event, nil
}
