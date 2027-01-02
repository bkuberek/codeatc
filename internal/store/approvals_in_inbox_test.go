package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// approvalsInInbox sets the approvals_in_inbox setting, as the owner's Settings page does.
func (f *fixture) approvalsInInbox(t *testing.T, on bool) {
	t.Helper()
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingApprovalsInInbox: on}, owner, nil); err != nil {
		t.Fatalf("set approvals_in_inbox: %v", err)
	}
}

// inboxCounts are the awaiting and unread counts of the owner's inbox.
func (f *fixture) inboxCounts(t *testing.T) (awaiting, unread int) {
	t.Helper()
	awaiting, err := f.CountInboxAwaiting(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	unread, err = f.CountInboxUnread(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return awaiting, unread
}

// notificationActive says whether the push of a request or an approval would still be sent.
func (f *fixture) notificationActive(t *testing.T, kind, id string) bool {
	t.Helper()
	jobs, err := f.DueNotificationJobs(f.ctx, f.ms()+time.Hour.Milliseconds())
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.Kind == kind && j.SourceID == id {
			_, _, active, err := f.NotificationSource(f.ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			return active
		}
	}
	t.Fatalf("no notification job for %s %s", kind, id)
	return false
}

func TestApprovalsInInboxSetting(t *testing.T) {
	f := newFixture(t)
	s, err := f.GetSettings(f.ctx)
	if err != nil || s.ApprovalsInInbox {
		t.Fatalf("default = %v, %v", s.ApprovalsInInbox, err)
	}
	if on, err := f.ApprovalsInInboxNow(f.ctx); err != nil || on {
		t.Fatalf("the stored row of a fresh database = %v, %v", on, err)
	}
	f.approvalsInInbox(t, true)
	if on, err := f.ApprovalsInInboxNow(f.ctx); err != nil || !on {
		t.Fatalf("the stored row after on = %v, %v", on, err)
	}
	if s, _ = f.GetSettings(f.ctx); !s.ApprovalsInInbox {
		t.Fatal("the memory copy did not follow")
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingApprovalsInInbox: "yes"}, owner, nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a string: %v", err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingApprovalsInInbox: nil}, owner, nil); err != nil {
		t.Fatal(err)
	}
	if s, _ = f.GetSettings(f.ctx); s.ApprovalsInInbox {
		t.Fatal("a reset is not off")
	}
}

func TestARequestAtTheOwnerHasNoInboxMessageWithTheSettingOff(t *testing.T) {
	f := newFixture(t)
	notificationDestination(t, f)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, false)
	if r.State != store.RequestAtOwner || r.OwnerMessageID != nil {
		t.Fatalf("request = %+v", r)
	}
	if msgs := f.messagesOf(t, r.ID); len(msgs) != 0 {
		t.Fatalf("messages = %+v", msgs)
	}
	if awaiting, unread := f.inboxCounts(t); awaiting != 0 || unread != 0 {
		t.Fatalf("inbox counts = %d awaiting, %d unread", awaiting, unread)
	}
	if !f.notificationActive(t, "request", r.ID) {
		t.Fatal("the push of a request with no inbox message is not active")
	}
	if atOwner, _, err := f.RequestTotals(f.ctx); err != nil || atOwner != 1 {
		t.Fatalf("the Approvals badge counts %d at the owner, %v", atOwner, err)
	}
	if _, err := f.AnswerRequest(f.ctx, r.ID, store.RequestAnswer{Index: 0, Owner: owner}); err != nil {
		t.Fatalf("the owner's answer: %v", err)
	}
	msgs := f.messagesOf(t, r.ID)
	if len(msgs) != 1 || msgs[0].ToLaneID == nil || *msgs[0].ToLaneID != rig.worker.LaneID || msgs[0].Kind != store.MsgAnswer {
		t.Fatalf("the answer did not come back to the asker alone: %+v", msgs)
	}
}

func TestAnEscalatedRequestHasNoInboxMessageWithTheSettingOff(t *testing.T) {
	f := newFixture(t)
	notificationDestination(t, f)
	rig := newRequestRig(t, f)

	byCoordinator := rig.ask(t, f, true)
	got, err := f.EscalateRequest(f.ctx, byCoordinator.ID, rig.coordinator.LaneID, "beyond me")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RequestAtOwner || got.OwnerMessageID != nil {
		t.Fatalf("request = %+v", got)
	}
	bySystem := rig.ask(t, f, true)
	if _, _, err := f.EndSession(f.ctx, rig.coordinator.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	ended, err := f.GetRequest(f.ctx, bySystem.ID)
	if err != nil || ended.State != store.RequestAtOwner || ended.OwnerMessageID != nil {
		t.Fatalf("after the coordinator ended: %+v, %v", ended, err)
	}

	for _, id := range []string{byCoordinator.ID, bySystem.ID} {
		for _, m := range f.messagesOf(t, id) {
			if m.ToLaneID == nil {
				t.Fatalf("a message of the owner's inbox for %s: %+v", id, m)
			}
		}
		// The asker's notice and the coordinator's copy, settled, as with the setting on.
		msgs := f.messagesOf(t, id)
		if len(msgs) != 2 {
			t.Fatalf("messages of %s = %d", id, len(msgs))
		}
		if !f.notificationActive(t, "request", id) {
			t.Fatalf("the push of %s is not active", id)
		}
	}
	if awaiting, unread := f.inboxCounts(t); awaiting != 0 || unread != 0 {
		t.Fatalf("inbox counts = %d awaiting, %d unread", awaiting, unread)
	}
	if f.countEvents(t, protocol.EventRequestEscalated) != 2 {
		t.Fatal("an escalation wrote no request.escalated")
	}
}

func TestHideApprovalCopiesSettlesOnlyWhatWaits(t *testing.T) {
	f := newFixture(t)
	f.approvalsInInbox(t, true)
	notificationDestination(t, f)
	rig := newRequestRig(t, f)

	direct := rig.ask(t, f, false)
	toCoordinator := rig.ask(t, f, true)
	escalated, err := f.EscalateRequest(f.ctx, toCoordinator.ID, rig.coordinator.LaneID, "")
	if err != nil {
		t.Fatal(err)
	}
	approval := newApproval(t, f, rig.p, "launch-hidden", rig.coordinator.LaneID)
	if _, _, err := f.CreateMessage(f.ctx, store.NewMessage{ID: approval.ID, Address: "owner", FromKind: store.FromSession,
		FromID: rig.coordinator.LaneID, SenderSeq: 900, Kind: store.MsgInstruction, Body: "Launch approval"}); err != nil {
		t.Fatal(err)
	}
	answered := rig.ask(t, f, false)
	if _, err := f.AnswerRequest(f.ctx, answered.ID, store.RequestAnswer{Index: 0, Owner: owner}); err != nil {
		t.Fatal(err)
	}
	notice, _, err := f.CreateMessage(f.ctx, store.NewMessage{Address: "owner", FromKind: store.FromSystem, FromID: store.SystemActor.ID,
		SenderSeq: 1, Kind: store.MsgNotice, Body: "A notice of the console"})
	if err != nil {
		t.Fatal(err)
	}
	if awaiting, unread := f.inboxCounts(t); awaiting != 3 || unread != 5 {
		t.Fatalf("before: %d awaiting, %d unread", awaiting, unread)
	}

	// On: nothing moves.
	if n, err := f.HideApprovalCopies(f.ctx); err != nil || n != 0 {
		t.Fatalf("hidden with the setting on = %d, %v", n, err)
	}
	f.approvalsInInbox(t, false)
	if n, err := f.HideApprovalCopies(f.ctx); err != nil || n != 3 {
		t.Fatalf("hidden = %d, %v", n, err)
	}
	if awaiting, unread := f.inboxCounts(t); awaiting != 0 || unread != 2 {
		t.Fatalf("after: %d awaiting, %d unread (the closed request's message and the notice stay unread)", awaiting, unread)
	}
	for _, id := range []string{direct.ID, *escalated.OwnerMessageID, approval.ID} {
		m, err := f.GetMessage(f.ctx, id)
		if err != nil || m.State != store.MsgReplied || m.ReadAt == nil || m.Reply == nil || *m.Reply != "Moved to the Approvals page." {
			t.Fatalf("the copy %s = %+v, %v", id, m, err)
		}
	}
	if m, err := f.GetMessage(f.ctx, notice.ID); err != nil || m.State != store.MsgAdmitted || m.ReadAt != nil {
		t.Fatalf("a notice of the console was touched: %+v, %v", m, err)
	}
	for _, source := range []struct{ kind, id string }{{"request", direct.ID}, {"request", escalated.ID}, {"approval", approval.ID}} {
		if !f.notificationActive(t, source.kind, source.id) {
			t.Fatalf("hiding silenced %s push", source.kind)
		}
	}
	// Nothing is decided: the approval and the requests wait on the owner's page.
	if a, err := f.GetApproval(f.ctx, approval.ID); err != nil || a.State != store.ApprovalPending {
		t.Fatalf("approval = %+v, %v", a, err)
	}
	for _, id := range []string{direct.ID, escalated.ID} {
		if r, err := f.GetRequest(f.ctx, id); err != nil || r.State != store.RequestAtOwner {
			t.Fatalf("request = %+v, %v", r, err)
		}
	}
	if n, err := f.HideApprovalCopies(f.ctx); err != nil || n != 0 {
		t.Fatalf("a second pass hid %d, %v", n, err)
	}
}

func TestAnApprovalWithNoInboxMessageOwesItsNoticeUntilItIsRecorded(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	approval := newApproval(t, f, rig.p, "launch-no-copy", rig.coordinator.LaneID)
	if owed, err := f.ApprovalsAwaitingNotice(f.ctx, 10); err != nil || len(owed) != 0 {
		t.Fatalf("a pending approval owes a notice: %+v, %v", owed, err)
	}
	if _, _, err := f.DecideApproval(f.ctx, approval.ID, store.Decision{Approve: false, By: owner}); err != nil {
		t.Fatal(err)
	}
	owed, err := f.ApprovalsAwaitingNotice(f.ctx, 10)
	if err != nil || len(owed) != 1 || owed[0].ID != approval.ID {
		t.Fatalf("owed = %+v, %v", owed, err)
	}
	if changed, err := f.MarkApprovalNoticed(f.ctx, approval.ID); err != nil || !changed {
		t.Fatal(err)
	}
	if owed, err = f.ApprovalsAwaitingNotice(f.ctx, 10); err != nil || len(owed) != 0 {
		t.Fatalf("owed after the notice = %+v, %v", owed, err)
	}
}

func TestAnApprovalsPushStaysActiveWithoutAnInboxMessage(t *testing.T) {
	f := newFixture(t)
	notificationDestination(t, f)
	rig := newRequestRig(t, f)
	approval := newApproval(t, f, rig.p, "launch-push", rig.coordinator.LaneID)
	if !f.notificationActive(t, "approval", approval.ID) {
		t.Fatal("the push of an approval with no inbox message is not active")
	}
	if _, _, err := f.DecideApproval(f.ctx, approval.ID, store.Decision{Approve: false, By: owner}); err != nil {
		t.Fatal(err)
	}
	if f.notificationActive(t, "approval", approval.ID) {
		t.Fatal("the push of a decided approval is still active")
	}
}
