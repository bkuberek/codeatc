package delivery

import (
	"context"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// handedOff records that the provider's mechanism took the message, and moves it from the pending messages to the
// watched ones. The record is written before the console is told, because a message that was delivered must never
// be delivered again: if atcd stops between the two, it resumes the watch and reports the handoff then.
func (d *Delivery) handedOff(ctx context.Context, p *pending, via string, info watchInfo, row protocol.SessionRow) {
	item := p.item
	rec := record{
		Phase: phaseHandedOff, Via: via, Lane: item.LaneID, Generation: item.Generation, Provider: info.provider,
		SessionID: info.sessionID, CWD: info.cwd, Path: info.path, Offset: info.offset, ExpiresAt: p.expires.UnixMilli(),
	}
	if err := d.save(ctx, item.ID, rec); err != nil && ctx.Err() == nil {
		d.log.Error("a delivered message's record could not be written; it may be delivered again after a restart",
			"message", item.ID, "error", err)
	}
	d.log.Info("a message was handed off", "message", item.ID, "lane", item.LaneID, "provider", row.Provider, "via", via)
	d.mu.Lock()
	delete(d.pending, item.ID)
	w := d.watchOf(item.ID, rec)
	w.body = item.Body
	w.from, w.kind, w.noticed = senderText(item.From, item.Schedule), item.Kind, p.noticed
	d.watching[item.ID] = w
	d.mu.Unlock()
	d.reportHandoff(ctx, w)
}

// reportHandoff tells the console the message was handed off, once.
func (d *Delivery) reportHandoff(ctx context.Context, w *watch) {
	if w.rec.Reported {
		return
	}
	err := d.report(ctx, itemOf(w), protocol.MessageReport{State: protocol.MessageHandedOff, DeliveredVia: w.rec.Via})
	if err != nil {
		d.log.Warn("the handoff could not be journaled; it is tried again", "message", w.id, "error", err)
		return
	}
	w.rec.Reported = true
	if err := d.save(ctx, w.id, w.rec); err != nil && ctx.Err() == nil {
		d.log.Warn("a message's record cannot be written", "message", w.id, "error", err)
	}
}

// itemOf is the part of a message that its reports name.
func itemOf(w *watch) protocol.MessageItem {
	return protocol.MessageItem{ID: w.id, LaneID: w.rec.Lane, Generation: w.rec.Generation}
}

// admit reads what the session wrote since the handoff, and reports the message admitted when a turn holds it.
// The watch goes on past the message's expiry for a while, because the console lets an expired message be
// admitted late, and ends when the session has, once what it wrote has been read.
func (d *Delivery) admit(ctx context.Context, w *watch, rows map[string]protocol.SessionRow, now time.Time) {
	d.reportHandoff(ctx, w)
	if w.path == "" {
		w.path = d.locate(w.rec.Provider, w.rec.SessionID, w.rec.CWD)
		if w.path == "" && !w.lost && now.Sub(w.since) >= d.cfg.Timing.D(giveUp) {
			// Without the file the message can never be seen admitted, which is a message that stays handed off.
			w.lost = true
			d.log.Warn("the file that shows the admission of a message cannot be found", "message", w.id, "provider", w.rec.Provider)
		}
	}
	lines, err := w.read()
	if err != nil {
		d.log.Warn("a session's file cannot be read for the admission of a message", "message", w.id, "error", err)
	}
	for _, line := range lines {
		if !Admits(w.rec.Provider, line, w.id) {
			continue
		}
		report := protocol.MessageReport{State: protocol.MessageAdmitted, DeliveredVia: w.rec.Via}
		if err := d.report(ctx, itemOf(w), report); err != nil {
			d.log.Warn("the admission could not be journaled; it is read again", "message", w.id, "error", err)
			w.offset = w.rec.Offset
			return
		}
		d.log.Info("a message was admitted", "message", w.id, "lane", w.rec.Lane)
		d.finish(ctx, w.id, "admitted")
		return
	}
	row, known := rows[w.rec.Lane]
	switch {
	case now.After(w.expires):
		d.log.Info("a message was not admitted before the watch ended", "message", w.id, "lane", w.rec.Lane)
		d.finish(ctx, w.id, "dropped")
	case known && row.State == protocol.StateEnded && len(lines) == 0:
		d.finish(ctx, w.id, "dropped")
	}
}
