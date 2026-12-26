package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Actor kinds of the event log (data-model.md, "Events").
const (
	ActorOwner   = "owner"
	ActorMachine = "machine"
	ActorSession = "session"
	ActorSystem  = "system"
)

// Subject kinds of the event log.
const (
	SubjectMachine   = "machine"
	SubjectSession   = "session"
	SubjectProject   = "project"
	SubjectMessage   = "message"
	SubjectApproval  = "approval"
	SubjectJoinGrant = "join_grant"
	SubjectConsole   = "console"
	// SubjectTerminal, SubjectSchedule and SubjectRequest are proposal 0002's (migration 0013 widens the check).
	SubjectTerminal = "terminal"
	SubjectSchedule = "schedule"
	SubjectRequest  = "request"
)

// Ref names an actor or a subject: its kind and ID.
type Ref struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Event is one journaled event as atcd uploads it (worker-protocol.md, "Event upload"). Seq runs for the
// machine's whole life, not per epoch. ID is a ULID atcd assigns at journaling time, which makes a
// retried upload store once. LaneID is null for what no session could label, such as a usage.minute
// rollup of unattributed points; Generation then is absent.
type Event struct {
	Seq        int64           `json:"seq"`
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	OccurredAt int64           `json:"occurred_at"`
	LaneID     NullString      `json:"lane_id"`
	Generation int             `json:"generation,omitempty"`
	Data       json.RawMessage `json:"data"`
}

// NewEvent builds an event envelope around a typed payload. The caller supplies the sequence number,
// the ID and the time, because atcd's journal owns all three.
func NewEvent(seq int64, id, eventType string, occurredAt int64, laneID string, generation int, payload any) (Event, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return Event{}, fmt.Errorf("encode %s payload: %w", eventType, err)
	}
	return Event{Seq: seq, ID: id, Type: eventType, OccurredAt: occurredAt, LaneID: NullString(laneID), Generation: generation, Data: data}, nil
}

// EventRecord is a stored event as the console's API renders it: RopeShift's nested envelope.
type EventRecord struct {
	Rev         int64           `json:"rev"`
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Actor       Ref             `json:"actor"`
	Subject     Ref             `json:"subject"`
	Data        json.RawMessage `json:"data"`
	OccurredAt  int64           `json:"occurred_at,omitempty"`
	RecordedAt  int64           `json:"recorded_at"`
	Traceparent string          `json:"traceparent,omitempty"`
}

// How an event type is written, in the terms of the event catalog.
type Writer int

const (
	// WriterConsole events are written by the console for an owner, session or system action.
	WriterConsole Writer = iota
	// WriterDerived events are written by the console when a row report changes a session.
	WriterDerived
	// WriterFact events are uploaded by atcd, and the console stores and applies each one.
	WriterFact
	// WriterRow events are the row reports session.updated and session.ended: applied, never stored.
	WriterRow
	// WriterRollup events are usage.minute: added to usage_minute, stored only as a dropped marker.
	WriterRollup
)

// Uploaded says whether atcd uploads events of this kind.
func (w Writer) Uploaded() bool { return w == WriterFact || w == WriterRow || w == WriterRollup }

// EventInfo describes one event type of the catalog.
type EventInfo struct {
	Type    string
	Writer  Writer
	Actors  []string
	Subject string
	// New returns a pointer to a zero payload of the type's Data.
	New func() any
}

// Lookup returns the catalog entry of an event type.
func Lookup(eventType string) (EventInfo, bool) {
	info, ok := catalogIndex[eventType]
	return info, ok
}

// EventTypes returns every event type of the catalog, sorted.
func EventTypes() []string {
	types := make([]string, 0, len(catalogIndex))
	for t := range catalogIndex {
		types = append(types, t)
	}
	slices.Sort(types)
	return types
}

// Validate checks everything about an uploaded event except its payload: the envelope. A batch
// rejects an event that fails this or ValidatePayload with status invalid and goes on.
func (e Event) Validate() error {
	switch {
	case e.Seq < 1:
		return errors.New("seq is at least 1")
	case !ValidULID(e.ID):
		return errors.New("id is not a ULID")
	case e.OccurredAt < 1:
		return errors.New("occurred_at is epoch milliseconds")
	case e.LaneID != "" && !ValidULID(string(e.LaneID)):
		return errors.New("lane_id is null or a ULID")
	case e.LaneID != "" && e.Generation < 1:
		return errors.New("an event of a lane names its generation")
	case e.LaneID == "" && e.Generation != 0:
		return errors.New("an event with no lane has no generation")
	case len(e.Data) == 0 || !bytes.HasPrefix(bytes.TrimSpace(e.Data), []byte("{")):
		return errors.New("data is a JSON object")
	}
	return nil
}

// Payload decodes Data into the typed payload that the event catalog names for Type, and validates
// it when the payload type has a Validate method. An unknown type is refused.
func (e Event) Payload() (any, error) {
	info, ok := Lookup(e.Type)
	if !ok {
		return nil, fmt.Errorf("unknown type %s", e.Type)
	}
	payload := info.New()
	if err := json.Unmarshal(e.Data, payload); err != nil {
		return nil, fmt.Errorf("%s data is malformed", e.Type)
	}
	if v, ok := payload.(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return nil, fmt.Errorf("%s data: %w", e.Type, err)
		}
	}
	return payload, nil
}

// ValidateUpload is what the console checks on every uploaded event: the envelope, that atcd may
// upload this type, and the payload. Its error text goes into the rejected list as the detail.
func (e Event) ValidateUpload() error {
	if err := e.Validate(); err != nil {
		return err
	}
	info, ok := Lookup(e.Type)
	switch {
	case !ok:
		return fmt.Errorf("unknown type %s", e.Type)
	case !info.Writer.Uploaded():
		return fmt.Errorf("type %s is not one a machine uploads", e.Type)
	}
	if _, err := e.Payload(); err != nil {
		return err
	}
	return nil
}

// SubjectOf returns the subject an uploaded event is about, as the console stores it: sessions by
// lane ID, messages by the message ID in the payload, a machine by its own ID, and the console for
// subscription windows.
func (e Event) SubjectOf(machineID string) (Ref, error) {
	info, ok := Lookup(e.Type)
	if !ok {
		return Ref{}, fmt.Errorf("unknown type %s", e.Type)
	}
	switch info.Subject {
	case SubjectSession:
		if e.LaneID == "" {
			return Ref{}, errors.New("an event about a session names its lane")
		}
		return Ref{Kind: SubjectSession, ID: string(e.LaneID)}, nil
	case SubjectMessage:
		payload, err := e.Payload()
		if err != nil {
			return Ref{}, err
		}
		switch p := payload.(type) {
		case *MessageReport:
			return Ref{Kind: SubjectMessage, ID: p.MessageID}, nil
		case *MessageWaiting:
			return Ref{Kind: SubjectMessage, ID: p.MessageID}, nil
		}
		return Ref{}, errors.New("an event about a message names it")
	case SubjectMachine:
		return Ref{Kind: SubjectMachine, ID: machineID}, nil
	case SubjectConsole:
		return Ref{Kind: SubjectConsole, ID: SubjectConsoleID}, nil
	case SubjectTerminal:
		payload, err := e.Payload()
		if err != nil {
			return Ref{}, err
		}
		terminal, ok := payload.(TerminalEvent)
		if !ok {
			return Ref{}, errors.New("an event about a terminal names it")
		}
		return Ref{Kind: SubjectTerminal, ID: terminal.TerminalRef()}, nil
	}
	if e.Type == EventTerminalFilesDelivered || e.Type == EventTerminalFilesFailed {
		payload, err := e.Payload()
		if err != nil {
			return Ref{}, err
		}
		delivery, ok := payload.(FileDeliveryEvent)
		if !ok {
			return Ref{}, errors.New("an event about a file delivery names it")
		}
		_, terminal := delivery.DeliveryRef()
		switch {
		case e.LaneID != "" && terminal != "":
			return Ref{}, errors.New("a file delivery is to a session or to a terminal, not both")
		case e.LaneID != "":
			return Ref{Kind: SubjectSession, ID: string(e.LaneID)}, nil
		case terminal != "":
			return Ref{Kind: SubjectTerminal, ID: terminal}, nil
		}
		return Ref{}, errors.New("an event about a file delivery names its lane or its terminal")
	}
	if e.Type == EventUsageMinute {
		payload, err := e.Payload()
		if err != nil {
			return Ref{}, err
		}
		if minute, ok := payload.(*UsageMinute); ok && minute.Dropped {
			return Ref{Kind: SubjectMachine, ID: machineID}, nil
		}
		if e.LaneID != "" {
			return Ref{Kind: SubjectSession, ID: string(e.LaneID)}, nil
		}
		return Ref{Kind: SubjectMachine, ID: machineID}, nil
	}
	return Ref{}, fmt.Errorf("type %s has no subject rule", e.Type)
}

// UploadRequest is the body of POST /v1/machines/{id}/events. A batch holds at most MaxBatchEvents events,
// in ascending seq with no gaps.
type UploadRequest struct {
	Epoch  int64   `json:"epoch"`
	Events []Event `json:"events"`
}

// Validate checks the batch as a whole: the epoch, the size and the order. It does not look at any
// event's type or payload, because a bad event is rejected alone and the batch goes on.
func (u UploadRequest) Validate() error {
	switch {
	case u.Epoch < 1:
		return errors.New("epoch is a positive number")
	case len(u.Events) == 0:
		return errors.New("a batch holds at least one event")
	case len(u.Events) > MaxBatchEvents:
		return fmt.Errorf("a batch holds at most %d events", MaxBatchEvents)
	}
	for i, e := range u.Events {
		if i > 0 && e.Seq != u.Events[i-1].Seq+1 {
			return errors.New("events are in ascending seq with no gaps")
		}
	}
	return nil
}

// FirstSeq returns the seq of the first event, 0 for an empty batch.
func (u UploadRequest) FirstSeq() int64 {
	if len(u.Events) == 0 {
		return 0
	}
	return u.Events[0].Seq
}

// LastSeq returns the seq of the last event, 0 for an empty batch.
func (u UploadRequest) LastSeq() int64 {
	if len(u.Events) == 0 {
		return 0
	}
	return u.Events[len(u.Events)-1].Seq
}

// The statuses of a rejected event.
const (
	UploadInvalid = "invalid"
)

// UploadRejection is the answer for one event the console did not take. A rejected event is answered,
// so it counts toward the high-water mark.
type UploadRejection struct {
	Seq    int64  `json:"seq"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// UploadReply is the 200 answer to an upload.
type UploadReply struct {
	HighWater int64             `json:"high_water"`
	Rejected  []UploadRejection `json:"rejected"`
	Lanes     []LaneAssignment  `json:"lanes"`
}

// ValidLanes returns the lane assignments that pass validation.
func (u UploadReply) ValidLanes() []LaneAssignment { return validLanes(u.Lanes) }

// MarshalJSON writes empty lists as [] and never as null.
func (u UploadReply) MarshalJSON() ([]byte, error) {
	type plain UploadReply
	u.Rejected, u.Lanes = nonNil(u.Rejected), nonNil(u.Lanes)
	return json.Marshal(plain(u))
}
