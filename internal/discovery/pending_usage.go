package discovery

import (
	"reflect"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// pendingUsage keeps a retired Claude generation's scan ownership after its record
// binds another transcript or exits. lanes.json persists it alongside lane assignments.
type pendingUsage struct {
	PID               int                    `json:"pid"`
	StartedAt         int64                  `json:"process_started_at"`
	LaneID            string                 `json:"lane_id,omitempty"`
	Generation        int                    `json:"generation"`
	ProviderSessionID string                 `json:"provider_session_id"`
	CWD               string                 `json:"cwd"`
	LastReported      *protocol.UsageSession `json:"last_reported,omitempty"`
}

func (e *Engine) deferUsage(r *record, generation int, psid string, sent usageSnap, sentSet bool) {
	cwd := r.sess.CWD
	if t := e.transcripts[psid]; t != nil {
		cwd = t.cwd
	}
	pending := pendingUsage{
		PID: r.proc.PID, StartedAt: r.proc.StartedAt(), LaneID: r.laneID,
		Generation: generation, ProviderSessionID: psid, CWD: cwd,
	}
	if sentSet {
		payload := sent.payload(generation)
		pending.LastReported = &payload
	}
	e.lanes.pendingUsage = append(e.lanes.pendingUsage, pending)
	e.lanes.dirty = true
}

// A scan that reached EOF once can still have unread appended usage when the
// generation ends. Final counters must include those bytes too.
func (e *Engine) usageScanPending(psid string) bool {
	t := e.transcripts[psid]
	if t == nil || scanPending(t.scan) {
		return true
	}
	for _, sub := range t.subs {
		if scanPending(sub.scan) {
			return true
		}
	}
	return false
}

func scanPending(s *scan) bool {
	return s == nil || !s.complete || s.seen < s.size
}

// emitPendingUsage runs after rows and lane assignments, so delayed final counters
// can name their original lane even when the generation ended before its assignment.
func (e *Engine) emitPendingUsage() {
	kept := e.lanes.pendingUsage[:0]
	for _, pending := range e.lanes.pendingUsage {
		if pending.LaneID == "" {
			if entry := e.lanes.get(pending.PID, pending.StartedAt, ""); entry != nil && entry.LaneID != "" {
				pending.LaneID = entry.LaneID
				e.lanes.dirty = true
			}
		}
		r := &record{provider: protocol.ProviderClaude, psid: pending.ProviderSessionID}
		u := e.usageOf(r)
		if pending.LaneID == "" || !u.ok || e.usageScanPending(pending.ProviderSessionID) {
			kept = append(kept, pending)
			continue
		}
		payload := u.payload(pending.Generation)
		if e.usageDue(u, usageSnap{}, false, e.now, true) && !reflect.DeepEqual(pending.LastReported, &payload) {
			e.emit(protocol.EventUsageSession, e.now.UnixMilli(), pending.LaneID, pending.Generation,
				e.usagePayload(protocol.ProviderClaude, pending.ProviderSessionID, u, pending.Generation))
		}
		e.lanes.dirty = true
	}
	e.lanes.pendingUsage = kept
}
