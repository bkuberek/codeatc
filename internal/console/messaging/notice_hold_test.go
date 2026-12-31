package messaging_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// reportWaiting uploads message.waiting as atcd's tmux route does when a session's input holds unsent text.
func (m *machine) reportWaiting(w protocol.MessageWaiting) {
	m.r.t.Helper()
	m.seq++
	ev, err := protocol.NewEvent(m.seq, protocol.NewULID(), protocol.EventMessageWaiting, m.r.clock.Now().UnixMilli(), "", 0, w)
	if err != nil {
		m.r.t.Fatal(err)
	}
	if _, err := m.client.Upload(m.r.ctx(), protocol.UploadRequest{Epoch: m.epoch, Events: []protocol.Event{ev}}); err != nil {
		m.r.t.Fatalf("upload message.waiting: %v", err)
	}
}

// Console notices "bypass message holds" (messaging.md, "What the recipient sees", and "Guards"): the project's
// hourly hold (store.DesiredMessages) holds what sessions and the owner send to a project past 300 messages in the
// hour, which is when its sessions are most likely in a loop, but a console notice to one of them is still offered to
// its machine.
func TestConsoleNoticeToASessionOfASaturatedProjectIsNotHeld(t *testing.T) {
	r := newRig(t)
	alpha, beta, gamma := r.machine("alpha"), r.machine("beta"), r.machine("gamma")
	p := r.project("zeta")
	busy := r.session(gamma, seat{name: "busy", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/busy.sock"})
	sender := r.session(alpha, seat{name: "sender", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/sender.sock"})
	target := r.session(beta, seat{name: "target", tmux: true})

	// The project's hour is full.
	err := r.st.InTx(r.ctx(), func(ctx context.Context, tx *store.Tx) error {
		for seq := range int64(store.ProjectMessageLimit) {
			if _, _, err := tx.CreateMessage(ctx, store.NewMessage{
				Address: "lane:" + busy.LaneID, ToLaneID: busy.LaneID, FromKind: store.FromOwner, FromID: ownerLogin, SenderSeq: seq + 1,
				Kind: store.MsgInstruction, Body: "chatter",
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(time.Second)

	// The sender's message to a session of no project is not held; its recipient's input holds unsent text, and the
	// console tells the sender with a notice of its own.
	sent, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "please look"))
	if err != nil {
		t.Fatal(err)
	}
	if ids := beta.messageIDs(); !slices.Contains(ids, sent.Messages[0].ID) {
		t.Fatalf("the sender's message to a session of no project was not offered: %v", ids)
	}
	beta.reportWaiting(protocol.MessageWaiting{MessageID: sent.Messages[0].ID, Reason: protocol.WaitingInputNotEmpty, NewDraft: true})

	open, err := r.st.ListOpenMessages(r.ctx(), sender.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	var notice *store.Message
	for i := range open {
		if open[i].FromKind == store.FromSystem {
			notice = &open[i]
		}
	}
	if notice == nil {
		t.Fatalf("the console sent the sender no notice: %+v", open)
	}
	if ids := alpha.messageIDs(); !slices.Contains(ids, notice.ID) {
		t.Errorf("the console's notice %s to lane:%s (a session of the saturated project) is not offered to its machine: "+
			"the project's hourly hold holds it; offered %v", notice.ID, sender.LaneID, ids)
	}
}
