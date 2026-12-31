package messaging_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// notice stores a notice of the console: to a session's lane, or to the owner (lane empty) about a session (about
// empty for none).
func (r *rig) notice(lane, about, body string, kinds ...string) store.Message {
	r.t.Helper()
	var msg store.Message
	err := r.st.InTx(r.ctx(), func(ctx context.Context, tx *store.Tx) error {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		m := store.NewMessage{Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: store.SystemActor.ID, SenderSeq: seq,
			Kind: store.MsgNotice, Body: body, AboutLaneID: about}
		if len(kinds) > 0 {
			m.NoticeKind = kinds[0]
		}
		if lane != "" {
			m.Address, m.ToLaneID = protocol.AddressLane+lane, lane
		}
		msg, _, err = tx.CreateMessage(ctx, m)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return msg
}

// launchedBy records that a coordinator launched a session, as a launch's coordinator_lane_id does.
func (r *rig) launchedBy(s, coordinator store.Session) {
	r.t.Helper()
	if err := r.st.RawExec(r.ctx(), "UPDATE sessions SET coordinator_lane_id = $2 WHERE lane_id = $1", s.LaneID, coordinator.LaneID); err != nil {
		r.t.Fatal(err)
	}
}

// inbox reads the owner's inbox.
func (r *rig) inbox() (views []messaging.MessageView, awaiting, unread int) {
	r.t.Helper()
	got := r.owner.get(protocol.PathInbox)
	if got.StatusCode != http.StatusOK {
		r.t.Fatalf("inbox = %d %s", got.StatusCode, got.Body)
	}
	var answer struct {
		Messages []messaging.MessageView `json:"messages"`
		Awaiting int                     `json:"awaiting"`
		Unread   int                     `json:"unread"`
	}
	got.json(r.t, &answer)
	return answer.Messages, answer.Awaiting, answer.Unread
}

// thread reads a thread as the owner's browser does.
func (r *rig) thread(id string) []messaging.MessageView {
	r.t.Helper()
	got := r.owner.get(protocol.PathThreads + "/" + id)
	if got.StatusCode != http.StatusOK {
		r.t.Fatalf("thread = %d %s", got.StatusCode, got.Body)
	}
	var answer struct {
		Messages []messaging.MessageView `json:"messages"`
	}
	got.json(r.t, &answer)
	return answer.Messages
}

// inboxView is the inbox's view of one message.
func (r *rig) inboxView(id string) messaging.MessageView {
	r.t.Helper()
	views, _, _ := r.inbox()
	for _, v := range views {
		if v.ID == id {
			return v
		}
	}
	r.t.Fatalf("message %s is not in the inbox", id)
	return messaging.MessageView{}
}

// A session answers a notice of the console with --reply and no address, and the answer goes to the console: it joins
// the notice's thread, moves the notice to replied, and stays out of the owner's inbox, its counts and its badge. An
// answer addressed to owner, as older notices asked, goes to the console too; one addressed to a session goes there.
func TestASessionsReplyToANoticeOfTheConsoleGoesToTheConsole(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	coord := r.session(alpha, seat{name: "coordinator", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/c.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	notice := r.notice(coord.LaneID, "", "Worker lane:"+worker.LaneID+" has been idle with no pending message for 30 minutes.", store.NoticeAcknowledgement)
	for _, state := range []string{store.MsgAtWorker, store.MsgAdmitted} {
		if _, _, err := r.st.TransitionMessage(r.ctx(), notice.ID, state, store.Transition{Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
	}

	id := protocol.NewULID()
	sent, err := alpha.as(coord.LaneID, protocol.SendBody{ID: id, ReplyTo: notice.ID, Body: "Waiting for CI."})
	if err != nil {
		t.Fatal(err)
	}
	if len(sent.Messages) != 1 || sent.Messages[0].To != protocol.AddressConsole || sent.Messages[0].LaneID != "" ||
		sent.Messages[0].State != store.MsgAdmitted || sent.Messages[0].ExpiresAt != 0 || sent.ThreadID != notice.ThreadID {
		t.Fatalf("the reply = %+v", sent)
	}
	stored := r.stored(id)
	if stored.Address != protocol.AddressConsole || stored.ToLaneID != nil || stored.FromKind != store.FromSession ||
		stored.FromID != coord.LaneID || stored.Kind != store.MsgAnswer || stored.ReplyTo == nil || *stored.ReplyTo != notice.ID {
		t.Errorf("the stored reply = %+v", stored)
	}
	if got := r.stored(notice.ID); got.State != store.MsgReplied || got.Reply == nil || *got.Reply != "Waiting for CI." {
		t.Errorf("the notice after the reply = %+v", got)
	}
	again, err := alpha.as(coord.LaneID, protocol.SendBody{ID: id, ReplyTo: notice.ID, Body: "Waiting for CI."})
	if err != nil || !again.Duplicate || again.Messages[0].ID != id {
		t.Fatalf("a retry = %+v, %v", again, err)
	}

	legacy, err := alpha.as(coord.LaneID, protocol.SendBody{ID: protocol.NewULID(), To: protocol.AddressOwner, ReplyTo: notice.ID, Body: "Waiting for review."})
	if err != nil || legacy.Messages[0].To != protocol.AddressConsole {
		t.Fatalf("a reply addressed to owner = %+v, %v; want it with the console", legacy, err)
	}
	asked, err := alpha.as(coord.LaneID, protocol.SendBody{ID: protocol.NewULID(), ReplyTo: notice.ID, Kind: protocol.MessageInstruction, Body: "Keep it."})
	if err != nil || asked.Messages[0].To != protocol.AddressConsole {
		t.Fatalf("an instruction to the console = %+v, %v", asked, err)
	}
	onward, err := alpha.as(coord.LaneID, protocol.SendBody{ID: protocol.NewULID(), To: "lane:" + worker.LaneID, ReplyTo: notice.ID, Body: "Rebase and push."})
	if err != nil || onward.Messages[0].LaneID != worker.LaneID || onward.ThreadID != notice.ThreadID {
		t.Fatalf("a reply addressed to a session = %+v, %v", onward, err)
	}
	_, err = alpha.as(coord.LaneID, protocol.SendBody{ID: protocol.NewULID(), To: "project:example", ReplyTo: notice.ID, Body: "ok"})
	refusedWith(t, err, protocol.CodeInvalid)

	views, awaiting, unread := r.inbox()
	if len(views) != 0 || awaiting != 0 || unread != 0 {
		t.Fatalf("the inbox = %d messages, %d awaiting, %d unread; replies to the console are none of it", len(views), awaiting, unread)
	}
	thread := r.thread(notice.ThreadID)
	if len(thread) != 5 {
		t.Fatalf("the notice's thread holds %d messages, want the notice and four replies", len(thread))
	}
	for _, v := range thread[1:] {
		if v.ID == onward.Messages[0].ID {
			continue
		}
		if v.To.Kind != store.FromSystem || v.To.Name != "the console" || v.Unread || v.NeedsAnswer {
			t.Errorf("a reply to the console in the thread = %+v", v)
		}
	}

	ownerReply := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: id, Body: "Noted."})
	if ownerReply.StatusCode != http.StatusForbidden {
		t.Errorf("the owner's reply to a message to the console = %d %s, want 403", ownerReply.StatusCode, ownerReply.Body)
	}
	_, err = alpha.as(worker.LaneID, protocol.SendBody{ID: protocol.NewULID(), ReplyTo: id, Body: "Noted."})
	refusedWith(t, err, protocol.CodeForbidden)
	ownerNotice := r.notice("", worker.LaneID, "Worker ended unexpectedly.")
	for _, lane := range []string{worker.LaneID, coord.LaneID} {
		_, err = alpha.as(lane, protocol.SendBody{ID: protocol.NewULID(), To: protocol.AddressOwner, ReplyTo: ownerNotice.ID, Body: "Hijack."})
		refusedWith(t, err, protocol.CodeForbidden)
	}
}

// The owner's reply to a notice of the console goes to the session the console names for it: the coordinator that
// launched the session the notice is about, else that session itself. It joins the notice's thread, quotes the notice
// above the owner's text, and a retry sends once. The inbox names the recipient before the owner writes, and the same
// reply from the owner's shell goes the same way.
func TestTheOwnersReplyToANoticeGoesToTheSessionItIsAbout(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	coord := r.session(alpha, seat{name: "coordinator", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/c.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	r.launchedBy(worker, coord)
	driven := r.claude(alpha, "driven")

	for _, c := range []struct {
		name  string
		about store.Session
		want  store.Session
	}{{"a worker", worker, coord}, {"a coordinator", coord, coord}, {"a session no coordinator launched", driven, driven}} {
		text := "Session " + c.about.Handle + " (lane:" + c.about.LaneID + ") reached its limit of owner requests.\nSecond line."
		notice := r.notice("", c.about.LaneID, text)
		view := r.inboxView(notice.ID)
		if view.NoticeReply == nil || view.NoticeReply.To == nil || view.NoticeReply.To.ID != c.want.LaneID || view.NoticeReply.Unavailable != "" {
			t.Fatalf("%s: notice_reply = %+v, want to lane:%s", c.name, view.NoticeReply, c.want.LaneID)
		}
		id := protocol.NewULID()
		sent := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ID: id, ReplyTo: notice.ID, Body: "Look into it."})
		if sent.StatusCode != http.StatusCreated {
			t.Fatalf("%s: the owner's reply = %d %s", c.name, sent.StatusCode, sent.Body)
		}
		stored := r.stored(id)
		want := "Re: the console's notice " + notice.ID + " to the owner\n> Session " + c.about.Handle + " (lane:" + c.about.LaneID +
			") reached its limit of owner requests.\n> Second line.\n\nLook into it."
		if stored.ToLaneID == nil || *stored.ToLaneID != c.want.LaneID || stored.FromKind != store.FromOwner ||
			stored.ThreadID != notice.ThreadID || stored.Body != want || stored.Address != "lane:"+c.want.LaneID {
			t.Fatalf("%s: the stored reply = %+v\nwant body %q to lane:%s", c.name, stored, want, c.want.LaneID)
		}
		if got := r.stored(notice.ID); got.State != store.MsgReplied {
			t.Errorf("%s: the notice after the reply = %s, want replied", c.name, got.State)
		}
		if view := r.inboxView(notice.ID); view.NoticeReply == nil || view.NoticeReply.To == nil {
			t.Errorf("%s: a replied notice takes another reply: notice_reply = %+v", c.name, view.NoticeReply)
		}
		retry := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ID: id, ReplyTo: notice.ID, Body: "Look into it."})
		var dup protocol.SendReply
		retry.json(t, &dup)
		if retry.StatusCode != http.StatusOK || !dup.Duplicate || dup.Messages[0].ID != id {
			t.Fatalf("%s: a retry = %d %s", c.name, retry.StatusCode, retry.Body)
		}
		if n := len(r.thread(notice.ThreadID)); n != 2 {
			t.Fatalf("%s: the thread holds %d messages after a retry, want the notice and one reply", c.name, n)
		}

		named := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: "lane:" + driven.LaneID, ReplyTo: notice.ID, Body: "x"})
		if named.StatusCode != http.StatusBadRequest || named.code() != protocol.CodeInvalid {
			t.Errorf("%s: a reply that names its own address = %d %s, want 400 invalid", c.name, named.StatusCode, named.Body)
		}
		shell, err := alpha.asOwner(protocol.SendBody{ID: protocol.NewULID(), ReplyTo: notice.ID, Body: "From a shell."})
		if err != nil || shell.Messages[0].LaneID != c.want.LaneID {
			t.Fatalf("%s: the owner's reply from a shell = %+v, %v", c.name, shell, err)
		}
		if body := r.stored(shell.Messages[0].ID).Body; !strings.HasPrefix(body, "Re: the console's notice "+notice.ID) || !strings.HasSuffix(body, "\n\nFrom a shell.") {
			t.Errorf("%s: the reply from a shell = %q", c.name, body)
		}
	}
}

// A notice that names no session, or whose recipient is gone, has ended or cannot receive, takes no reply: the inbox
// says why, and a send is refused and stores nothing.
func TestANoticeWithNobodyToReplyToRefusesTheReply(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	coord := r.session(alpha, seat{name: "coordinator", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/c.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	r.launchedBy(worker, coord)
	mute := r.session(alpha, seat{name: "mute"})
	gone := r.claude(alpha, "gone")
	for _, s := range []store.Session{coord, gone} {
		if _, _, err := r.st.EndSession(r.ctx(), s.LaneID, store.EndParams{Reason: protocol.EndExited, Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, about, status, code, why string
	}{
		{"no session", "", "400", protocol.CodeInvalid, "No session is linked to this notice, so a reply has nowhere to go."},
		{"an ended coordinator", worker.LaneID, "409", protocol.CodeLaneEnded,
			"Its launching coordinator " + coord.Handle + " has ended; the project has no live coordinator to receive a reply."},
		{"an ended session", gone.LaneID, "409", protocol.CodeLaneEnded, "The session " + gone.Handle + " has ended, so it cannot get a reply."},
		{"a session that cannot receive", mute.LaneID, "409", protocol.CodeUndeliverable, "The session " + mute.Handle + " cannot receive messages: "},
	} {
		notice := r.notice("", c.about, "Project example has had 301 messages in the last hour, and the limit is 300.")
		view := r.inboxView(notice.ID)
		if view.NoticeReply == nil || view.NoticeReply.To != nil || !strings.HasPrefix(view.NoticeReply.Unavailable, c.why) {
			t.Errorf("%s: notice_reply = %+v, want the reason %q", c.name, view.NoticeReply, c.why)
		}
		sent := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: notice.ID, Body: "Look into it."})
		if code := sent.code(); code != c.code || !strings.HasPrefix(sent.Status, c.status) {
			t.Errorf("%s: the reply = %s %s, want %s %s", c.name, sent.Status, sent.Body, c.status, c.code)
		}
		if n := len(r.thread(notice.ThreadID)); n != 1 {
			t.Errorf("%s: the thread holds %d messages, want only the notice", c.name, n)
		}
		if got := r.stored(notice.ID); got.State != store.MsgAdmitted {
			t.Errorf("%s: the notice = %s, want admitted", c.name, got.State)
		}
	}
}

// The quote of a long notice is cut, and counts toward the body's limit: a reply that does not fit with it is refused.
func TestTheQuotedNoticeIsCutAndCountsTowardTheLimit(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	driven := r.claude(alpha, "driven")
	long := strings.Repeat("ä worktree line that goes on\n", 200)
	notice := r.notice("", driven.LaneID, long)
	id := protocol.NewULID()
	sent := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ID: id, ReplyTo: notice.ID, Body: "Short."})
	if sent.StatusCode != http.StatusCreated {
		t.Fatalf("the reply = %d %s", sent.StatusCode, sent.Body)
	}
	body := r.stored(id).Body
	quote := strings.TrimPrefix(body[:strings.Index(body, "\n\nShort.")], "Re: the console's notice "+notice.ID+" to the owner\n")
	plain := strings.ReplaceAll(quote, "> ", "")
	if len(plain) > 2048+len("…")+len("\n")*80 || !strings.HasSuffix(plain, "…") || !strings.HasSuffix(body, "\n\nShort.") {
		t.Fatalf("the quote is not cut at 2 KiB: %d bytes\n%s", len(plain), body)
	}
	tooLong := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: notice.ID, Body: strings.Repeat("x", 7500)})
	if tooLong.StatusCode != http.StatusRequestEntityTooLarge || tooLong.code() != protocol.CodeTooLarge {
		t.Fatalf("a reply over the limit with its quote = %d %s", tooLong.StatusCode, tooLong.Body)
	}
	if n := len(r.thread(notice.ThreadID)); n != 2 {
		t.Errorf("the thread holds %d messages, want the notice and the one reply", n)
	}
}

// A coordinator keeps an idle worker by replying to the console's warning, with no address or, as older warnings
// asked, addressed to owner: the reply grants another idle interval, and the owner's inbox stays empty.
func TestACoordinatorKeepsAnIdleWorkerByReplyingToTheConsole(t *testing.T) {
	for _, address := range []string{"", protocol.AddressOwner} {
		t.Run("to "+map[string]string{"": "no address", "owner": "owner"}[address], func(t *testing.T) {
			r := newRig(t)
			alpha := r.machine("alpha")
			p := r.project("example")
			if _, err := r.st.SetAutonomy(r.ctx(), p.ID, store.AutonomyAutonomous, ownerLogin); err != nil {
				t.Fatal(err)
			}
			coord := r.session(alpha, seat{name: "coordinator", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/c.sock"})
			if err := r.st.SetCoordinatorLane(r.ctx(), p.ID, coord.LaneID); err != nil {
				t.Fatal(err)
			}
			w, _, err := r.st.CreateLaunch(r.ctx(), store.LaunchRequest{LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID,
				Provider: store.ProviderCodex, Role: store.RoleWorker, CoordinatorLaneID: coord.LaneID,
				Spec: json.RawMessage(`{"prompt":"work"}`), RequestedBy: store.SessionActor(coord.LaneID)})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := r.st.ApplyLaunchStarted(r.ctx(), store.LaunchStarted{LaunchID: *w.LaunchID, PID: 4242, ProcessStartedAt: r.clock.Now().UnixMilli()}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := r.st.SetSessionState(r.ctx(), w.LaneID, store.StateChange{To: store.StateIdle}); err != nil {
				t.Fatal(err)
			}
			tick := func() {
				t.Helper()
				if _, err := r.st.SuperviseIdleWorkers(r.ctx()); err != nil {
					t.Fatal(err)
				}
			}
			tick()
			r.clock.Advance(30 * time.Minute)
			tick()
			open, err := r.st.ListOpenMessages(r.ctx(), coord.LaneID)
			if err != nil || len(open) != 1 {
				t.Fatalf("the coordinator's open messages = %+v, %v; want the warning", open, err)
			}
			warning := open[0]
			for _, state := range []string{store.MsgAtWorker, store.MsgAdmitted} {
				if _, _, err := r.st.TransitionMessage(r.ctx(), warning.ID, state, store.Transition{Actor: store.SystemActor}); err != nil {
					t.Fatal(err)
				}
			}
			tick()
			sent, err := alpha.as(coord.LaneID, protocol.SendBody{ID: protocol.NewULID(), To: address, ReplyTo: warning.ID, Body: "Waiting for CI."})
			if err != nil || sent.Messages[0].To != protocol.AddressConsole {
				t.Fatalf("the keep = %+v, %v", sent, err)
			}
			r.clock.Advance(5 * time.Minute)
			tick()
			if s, err := r.st.GetSession(r.ctx(), w.LaneID); err != nil || s.StopRequestedAt != nil {
				t.Fatalf("the kept worker = %+v, %v; want no stop", s.StopRequestedAt, err)
			}
			if views, awaiting, unread := r.inbox(); len(views) != 0 || awaiting != 0 || unread != 0 {
				t.Fatalf("the inbox after a keep = %d messages, %d awaiting, %d unread", len(views), awaiting, unread)
			}
		})
	}
}

// An escalation addressed to owner remains in the inbox unless the console explicitly asked for acknowledgement.
// Identical wording proves routing uses stored metadata rather than a text match.
func TestOnlyAcknowledgementNoticesRewriteAnOwnersAddress(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	coord := r.claude(alpha, "coordinator")
	for _, kind := range []string{"", store.NoticeAcknowledgement, store.NoticeInputWaiting} {
		t.Run("kind="+kind, func(t *testing.T) {
			notice := r.notice(coord.LaneID, "", "Reply to this notice to keep the worker.", kind)
			sent, err := alpha.as(coord.LaneID, protocol.SendBody{ID: protocol.NewULID(), To: protocol.AddressOwner, ReplyTo: notice.ID, Body: "Need your call."})
			if err != nil {
				t.Fatal(err)
			}
			want := protocol.AddressOwner
			if kind == store.NoticeAcknowledgement {
				want = protocol.AddressConsole
			}
			if len(sent.Messages) != 1 || sent.Messages[0].To != want {
				t.Fatalf("sent = %+v; want %s", sent, want)
			}
			stored := r.stored(sent.Messages[0].ID)
			if stored.Address != want {
				t.Fatalf("stored address = %s; want %s", stored.Address, want)
			}
		})
	}
	views, _, _ := r.inbox()
	if len(views) != 2 {
		t.Fatalf("inbox has %d escalations; want 2", len(views))
	}
}

// Owner replies fall back from an ended or missing launching coordinator to the same project's live coordinator,
// never to a different project's coordinator, and do not bypass receiving checks.
func TestANoticeFallsBackToTheProjectsCurrentCoordinator(t *testing.T) {
	for _, scenario := range []string{"ended", "wrong project", "fallback ended", "fallback cannot receive", "no current coordinator"} {
		t.Run(scenario, func(t *testing.T) {
			r := newRig(t)
			alpha := r.machine("alpha")
			p := r.project("example")
			old := r.session(alpha, seat{name: "old", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/old.sock"})
			worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/worker.sock"})
			r.launchedBy(worker, old)
			if _, _, err := r.st.EndSession(r.ctx(), old.LaneID, store.EndParams{Reason: protocol.EndExited, Actor: store.SystemActor}); err != nil {
				t.Fatal(err)
			}
			project := p.ID
			if scenario == "wrong project" {
				project = r.project("other").ID
			}
			socket := "/tmp/cc-socks/current.sock"
			if scenario == "fallback cannot receive" {
				socket = ""
			}
			current := r.session(alpha, seat{name: "current", role: store.RoleCoordinator, project: project, socket: socket})
			if err := r.st.SetCoordinatorLane(r.ctx(), p.ID, current.LaneID); err != nil {
				t.Fatal(err)
			}

			if scenario == "fallback ended" {
				if _, _, err := r.st.EndSession(r.ctx(), current.LaneID, store.EndParams{Reason: protocol.EndExited, Actor: store.SystemActor}); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "no current coordinator" {
				if err := r.st.SetCoordinatorLane(r.ctx(), p.ID, ""); err != nil {
					t.Fatal(err)
				}
			}
			notice := r.notice("", worker.LaneID, "Worker ended unexpectedly.")
			view := r.inboxView(notice.ID).NoticeReply
			sent := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: notice.ID, Body: "Recover its worktree."})
			available := scenario == "ended" || scenario == "gone"
			if available {
				if view == nil || view.To == nil || view.To.ID != current.LaneID || !strings.Contains(view.Note, "this goes to the project's coordinator "+current.Handle) {
					t.Fatalf("notice reply = %+v", view)
				}
				if sent.StatusCode != http.StatusCreated {
					t.Fatalf("reply = %d %s", sent.StatusCode, sent.Body)
				}
				thread := r.thread(notice.ThreadID)
				if len(thread) != 2 || thread[1].To.ID != current.LaneID {
					t.Fatalf("thread = %+v", thread)
				}
			} else {
				if view == nil || view.To != nil || view.Unavailable == "" {
					t.Fatalf("unavailable reply = %+v", view)
				}
				if sent.StatusCode != http.StatusConflict {
					t.Fatalf("reply = %d %s", sent.StatusCode, sent.Body)
				}
				if len(r.thread(notice.ThreadID)) != 1 {
					t.Fatal("refused reply was stored")
				}
			}
		})
	}
}

func TestAnInputWaitingNoticeWarnsBeforeTheOwnerReplies(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	s := r.claude(alpha, "worker")
	notice := r.notice("", s.LaneID, "A message waits.", store.NoticeInputWaiting)
	v := r.inboxView(notice.ID).NoticeReply
	if v == nil || v.To == nil || v.To.ID != s.LaneID || !strings.Contains(v.Note, "clear it in the terminal first") {
		t.Fatalf("notice reply = %+v", v)
	}
}
