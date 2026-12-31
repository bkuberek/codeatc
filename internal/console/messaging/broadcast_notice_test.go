package messaging_test

import (
	"context"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Broadcast answers belong to the owner; acknowledgement answers belong to the console,
// including when the notice shares the broadcast's thread.
func TestBroadcastAndNoticeRepliesStayInTheirOwnDestinations(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	s := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/worker.sock"})
	sent := r.broadcast(protocol.BroadcastSelect{Project: p.Slug}, "Report status.")
	row := r.rows(sent.BroadcastID)[0]
	var notice store.Message
	err := r.st.InTx(r.ctx(), func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		notice, _, err = tx.CreateMessage(ctx, store.NewMessage{
			Address: protocol.AddressLane + s.LaneID, ToLaneID: s.LaneID,
			FromKind: store.FromSystem, FromID: store.SystemActor.ID, SenderSeq: seq,
			Kind: store.MsgNotice, NoticeKind: store.NoticeAcknowledgement,
			Body: "Please acknowledge.", ThreadID: row.ThreadID,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := alpha.as(s.LaneID, protocol.SendBody{ReplyTo: row.ID, Body: "Ready."})
	if err != nil {
		t.Fatal(err)
	}
	ack, err := alpha.as(s.LaneID, protocol.SendBody{To: protocol.AddressOwner, ReplyTo: notice.ID, Body: "Acknowledged."})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Messages[0].To != protocol.AddressOwner || ack.Messages[0].To != protocol.AddressConsole {
		t.Fatalf("destinations: broadcast=%+v notice=%+v", answer, ack)
	}
	inbox, _, _ := r.inbox()
	if len(inbox) != 1 || inbox[0].ID != answer.Messages[0].ID || inbox[0].ReplyToBroadcastID != sent.BroadcastID {
		t.Fatalf("inbox = %+v", inbox)
	}
	var conv messaging.Conversation
	r.owner.get("/v1/sessions/"+s.LaneID+"/messages").json(t, &conv)
	if len(conv.Messages) != 2 {
		t.Fatalf("conversation = %+v", conv.Messages)
	}
	for _, msg := range conv.Messages {
		if msg.ID != row.ID && msg.ID != answer.Messages[0].ID {
			t.Fatalf("unexpected conversation message: %+v", msg)
		}
	}
	view := r.broadcastView(sent.BroadcastID)
	if len(view.Recipients) != 1 || len(view.Recipients[0].Replies) != 1 || view.Recipients[0].Replies[0].ID != answer.Messages[0].ID {
		t.Fatalf("broadcast recipients = %+v", view.Recipients)
	}
	if len(r.thread(row.ThreadID)) != 4 {
		t.Fatal("the thread must retain both replies and their parents")
	}
}
