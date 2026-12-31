package discovery

import (
	"reflect"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A retired generation's final scan is abandoned when it has not finished this long after the generation
// ended, for instance because its transcript was deleted or cannot be read, and the oldest pending scans
// go first when more than maxPendingUsage wait (session-discovery.md, "Reading files").
const (
	pendingUsageMaxAge = 15 * time.Minute
	maxPendingUsage    = 32
)

// pendingUsage keeps a retired Claude generation's scan ownership after its record
// binds another transcript or exits. lanes.json persists it alongside lane assignments.
type pendingUsage struct {
	PID               int    `json:"pid"`
	StartedAt         int64  `json:"process_started_at"`
	LaneID            string `json:"lane_id,omitempty"`
	Generation        int    `json:"generation"`
	ProviderSessionID string `json:"provider_session_id"`
	CWD               string `json:"cwd"`
	// DeferredAt is when the generation ended, in Unix milliseconds; 0 until the engine stamps it.
	DeferredAt int64 `json:"deferred_at,omitempty"`
	// LastReported is the last usage.session payload of the generation, cost included.
	LastReported *protocol.UsageSession `json:"last_reported,omitempty"`
}

// noteReported remembers the newest usage.session payload of the session, so a deferred final report
// compares its cost as well as its counters with what was reported.
func (r *record) noteReported(eventType string, payload any) {
	if p, ok := payload.(protocol.UsageSession); ok && eventType == protocol.EventUsageSession {
		r.reported = &p
	}
}

// deferRetired moves the generations whose scans are unfinished out of the record's retired list.
func (e *Engine) deferRetired(r *record) {
	if r.provider != protocol.ProviderClaude {
		return
	}
	kept := r.retired[:0]
	for _, rt := range r.retired {
		if rt.psid != "" && e.usageScanPending(rt.psid) {
			e.deferUsage(r, rt.generation, rt.psid, rt.sent, rt.sentSet)
			continue
		}
		kept = append(kept, rt)
	}
	r.retired = kept
}

func (e *Engine) deferUsage(r *record, generation int, psid string, sent usageSnap, sentSet bool) {
	cwd := r.sess.CWD
	if t := e.transcripts[psid]; t != nil {
		cwd = t.cwd
	}
	pending := pendingUsage{
		PID: r.proc.PID, StartedAt: r.proc.StartedAt(), LaneID: r.laneID,
		Generation: generation, ProviderSessionID: psid, CWD: cwd, DeferredAt: e.now.UnixMilli(),
	}
	switch {
	case r.reported != nil && r.reported.Generation == generation:
		payload := *r.reported
		pending.LastReported = &payload
	case sentSet:
		// The cost of that report is unknown here, so any known final cost differs from it.
		payload := sent.payload(generation)
		payload.Provider = protocol.ProviderClaude
		pending.LastReported = &payload
	}
	e.lanes.pendingUsage = append(e.lanes.pendingUsage, pending)
	e.trimPendingUsage()
	e.lanes.dirty = true
}

// trimPendingUsage drops the oldest pending scans beyond maxPendingUsage.
func (e *Engine) trimPendingUsage() {
	extra := len(e.lanes.pendingUsage) - maxPendingUsage
	if extra <= 0 {
		return
	}
	for _, p := range e.lanes.pendingUsage[:extra] {
		e.log.Warn("final usage scan dropped", "reason", "too many pending", "lane", p.LaneID,
			"generation", p.Generation, "pid", p.PID)
	}
	e.lanes.pendingUsage = append([]pendingUsage(nil), e.lanes.pendingUsage[extra:]...)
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

// finalUsagePayload is the usage.session payload of a retired generation, with the cost selected before it
// is compared with the last report, so a cost-only correction is not lost.
func (e *Engine) finalUsagePayload(psid string, u usageSnap, generation int) protocol.UsageSession {
	p := u.payload(generation)
	p.Provider = protocol.ProviderClaude
	p.CostUSD = e.costOf(protocol.ProviderClaude, psid, u)
	return p
}

// emitPendingUsage runs after rows and lane assignments, so delayed final counters
// can name their original lane even when the generation ended before its assignment.
func (e *Engine) emitPendingUsage() {
	kept := e.lanes.pendingUsage[:0]
	for _, pending := range e.lanes.pendingUsage {
		if pending.DeferredAt == 0 {
			pending.DeferredAt = e.now.UnixMilli()
			e.lanes.dirty = true
		}
		if pending.LaneID == "" {
			if entry := e.lanes.get(pending.PID, pending.StartedAt, ""); entry != nil && entry.LaneID != "" {
				pending.LaneID = entry.LaneID
				e.lanes.dirty = true
			}
		}
		r := &record{provider: protocol.ProviderClaude, psid: pending.ProviderSessionID}
		u := e.usageOf(r)
		if pending.LaneID == "" || !u.ok || e.usageScanPending(pending.ProviderSessionID) {
			if e.now.Sub(time.UnixMilli(pending.DeferredAt)) < pendingUsageMaxAge {
				kept = append(kept, pending)
				continue
			}
			e.log.Warn("final usage scan abandoned", "reason", "not finished in time", "lane", pending.LaneID,
				"generation", pending.Generation, "pid", pending.PID)
			e.lanes.dirty = true
			continue
		}
		payload := e.finalUsagePayload(pending.ProviderSessionID, u, pending.Generation)
		if e.usageDue(u, usageSnap{}, false, e.now, true) && !reflect.DeepEqual(pending.LastReported, &payload) {
			e.emit(protocol.EventUsageSession, e.now.UnixMilli(), pending.LaneID, pending.Generation, payload)
		}
		e.lanes.dirty = true
	}
	e.lanes.pendingUsage = kept
	e.trimPendingUsage()
}
