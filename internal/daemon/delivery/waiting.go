package delivery

import (
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/localapi"
)

var _ daemon.WaitingSource = (*Delivery)(nil)

// Waiting lists the messages the delivery holds for a lane's generation that no turn of the session has taken
// yet: those not handed off, and those handed off and not admitted (messaging.md, "Waiting messages"). A Codex
// session gets a message from `codex queue` only when its turn ends, so these are what a busy Codex worker has
// not seen. With notice, only the messages that no earlier notice named are listed, and they are marked named.
// It reads memory only, under the delivery's lock.
func (d *Delivery) Waiting(lane string, generation int, notice bool) []localapi.WaitingMessage {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []localapi.WaitingMessage
	for _, p := range d.pending {
		if p.item.LaneID != lane || p.item.Generation != generation || (notice && p.noticed) {
			continue
		}
		out = append(out, localapi.WaitingMessage{Body: p.item.Body, ID: p.item.ID, From: senderText(p.item.From, p.item.Schedule), Kind: p.item.Kind})
		p.noticed = p.noticed || notice
	}
	for _, w := range d.watching {
		if w.rec.Lane != lane || w.rec.Generation != generation || (notice && w.noticed) {
			continue
		}
		out = append(out, localapi.WaitingMessage{Body: w.body, ID: w.id, From: w.from, Kind: w.kind, HandedOff: true})
		w.noticed = w.noticed || notice
	}
	// Message IDs are ULIDs, so their order is the order they were sent in.
	slices.SortFunc(out, func(a, b localapi.WaitingMessage) int { return strings.Compare(a.ID, b.ID) })
	return out
}
