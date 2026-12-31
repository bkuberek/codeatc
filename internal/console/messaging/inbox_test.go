package messaging_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ask sends a session's message to the owner's inbox, and answers its ID.
func (m *machine) ask(lane, body string) string {
	m.r.t.Helper()
	got, err := m.as(lane, protocol.SendBody{ID: protocol.NewULID(), To: "owner", Body: body, Kind: protocol.MessageInstruction})
	if err != nil {
		m.r.t.Fatal(err)
	}
	return got.Messages[0].ID
}

// view reads one message as the owner's browser does.
func (r *rig) view(id string) messaging.MessageView {
	r.t.Helper()
	var v messaging.MessageView
	got := r.owner.get(protocol.PathOwnerMessages + "/" + id)
	if got.StatusCode != http.StatusOK {
		r.t.Fatalf("message %s = %d %s", id, got.StatusCode, got.Body)
	}
	got.json(r.t, &v)
	return v
}

// inboxAwaiting is the inbox's count of what waits for the owner.
func (r *rig) inboxAwaiting() int {
	r.t.Helper()
	var inbox struct {
		Awaiting int `json:"awaiting"`
	}
	r.owner.get(protocol.PathInbox).json(r.t, &inbox)
	return inbox.Awaiting
}

// eventsOf lists the events of one type, oldest first.
func (r *rig) eventsOf(eventType string) []protocol.EventRecord {
	r.t.Helper()
	var list struct {
		Events []protocol.EventRecord `json:"events"`
	}
	r.owner.get("/v1/events?limit=1000&type="+eventType).json(r.t, &list)
	return list.Events
}

// pendingApproval stores a launch approval of a coordinator with its request in the owner's inbox, as the
// coordinators feature does, and answers the request's ID.
func (r *rig) pendingApproval(p store.Project, coordinator store.Session) string {
	r.t.Helper()
	a, _, err := r.st.CreateApproval(r.ctx(), store.NewApproval{
		ID: r.st.NewID(), ProjectID: p.ID, RequestedByLaneID: coordinator.LaneID, LaunchID: r.st.NewID(), Provider: "codex",
		Request: json.RawMessage(`{"provider":"codex"}`),
	})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, _, err := r.st.CreateMessage(r.ctx(), store.NewMessage{
		ID: a.ID, Address: protocol.AddressOwner, FromKind: store.FromSession, FromID: coordinator.LaneID, SenderSeq: 1000,
		Kind: store.MsgInstruction, Body: "Launch approval: approve or deny it in the console",
	}); err != nil {
		r.t.Fatal(err)
	}
	return a.ID
}

// The owner closes what waits in the inbox without answering it: answered elsewhere, or dismissed. Only a message
// that waits is written, and the inbox says how each was closed.
func TestOwnerMarksInboxMessagesAnsweredOrDismissed(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	boss := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	question := alpha.ask(boss.LaneID, "may I launch a worker on beta?")
	other := alpha.ask(worker.LaneID, "which branch?")
	later := alpha.ask(worker.LaneID, "tests are green")
	notice, _, err := r.st.CreateMessage(r.ctx(), store.NewMessage{
		Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: "console", SenderSeq: 1, Kind: store.MsgNotice, Body: "a guard tripped",
	})
	if err != nil {
		t.Fatal(err)
	}
	approval := r.pendingApproval(p, boss)
	if v := r.view(approval); !v.ApprovalPending || !v.NeedsAnswer {
		t.Fatalf("the approval's request = %+v", v)
	}
	if v := r.view(question); v.ApprovalPending || !v.NeedsAnswer {
		t.Fatalf("the coordinator's question = %+v", v)
	}
	if r.inboxAwaiting() != 2 {
		t.Fatalf("awaiting = %d, want the question and the approval", r.inboxAwaiting())
	}

	r.clock.Advance(time.Second)
	unknown := protocol.NewULID()
	got := r.owner.send(http.MethodPost, protocol.PathInboxMark, protocol.InboxMark{
		IDs: []string{question, other, notice.ID, approval, unknown, question}, As: protocol.InboxAnswered,
	})
	if got.StatusCode != http.StatusOK {
		t.Fatalf("mark = %d %s", got.StatusCode, got.Body)
	}
	var marked protocol.InboxMarkReply
	got.json(t, &marked)
	want := []protocol.InboxMarkResult{
		{ID: question, Result: protocol.InboxMarked}, {ID: other, Result: protocol.InboxMarked}, {ID: notice.ID, Result: protocol.InboxSkipped},
		{ID: approval, Result: protocol.InboxSkipped}, {ID: unknown, Result: protocol.InboxNotFound},
	}
	if marked.Marked != 2 || !slices.Equal(marked.Results, want) {
		t.Fatalf("mark = %+v", marked)
	}
	if v := r.view(question); v.State != store.MsgReplied || v.Resolution != protocol.InboxAnswered || v.NeedsAnswer || v.Reply != "" {
		t.Errorf("the question answered elsewhere = %+v", v)
	}
	if v := r.view(approval); v.State != store.MsgAdmitted || !v.ApprovalPending {
		t.Errorf("the approval's request = %+v, want it left for the decision", v)
	}
	if r.inboxAwaiting() != 1 {
		t.Errorf("awaiting after the mark = %d, want the approval only", r.inboxAwaiting())
	}
	events := r.eventsOf(protocol.EventMessageMarkedAnswered)
	if len(events) != 2 || events[0].Actor.Kind != store.ActorOwner || events[0].Actor.ID != ownerLogin || events[0].Subject.ID != question {
		t.Fatalf("message.marked_answered = %+v", events)
	}
	var data protocol.MessageClosed
	if err := json.Unmarshal(events[0].Data, &data); err != nil || data.FromID != boss.LaneID || data.ThreadID != question {
		t.Errorf("message.marked_answered data = %s", events[0].Data)
	}

	// A message closed already stays as it is: nothing is written, whichever way it is marked again.
	changed := len(r.eventsOf(protocol.EventMessageChanged))
	before := r.stored(question)
	got = r.owner.send(http.MethodPost, protocol.PathInboxMark, protocol.InboxMark{IDs: []string{question}, As: protocol.InboxDismissed})
	got.json(t, &marked)
	if got.StatusCode != http.StatusOK || marked.Marked != 0 || marked.Results[0].Result != protocol.InboxUnchanged {
		t.Fatalf("a second mark = %d %+v", got.StatusCode, marked)
	}
	if after := r.stored(question); after.UpdatedAt != before.UpdatedAt || len(r.eventsOf(protocol.EventMessageChanged)) != changed ||
		len(r.eventsOf(protocol.EventMessageDismissed)) != 0 {
		t.Errorf("a mark that changed nothing wrote: %+v", after)
	}

	got = r.owner.send(http.MethodPost, protocol.PathInboxMark, protocol.InboxMark{IDs: []string{later}, As: protocol.InboxDismissed})
	if got.StatusCode != http.StatusOK {
		t.Fatalf("dismiss = %d %s", got.StatusCode, got.Body)
	}
	var thread struct {
		Messages []messaging.MessageView `json:"messages"`
	}
	r.owner.get(protocol.PathThreads+"/"+later).json(t, &thread)
	if len(thread.Messages) != 1 || thread.Messages[0].Resolution != protocol.InboxDismissed || thread.Messages[0].State != store.MsgReplied {
		t.Errorf("the dismissed message's thread = %+v", thread.Messages)
	}
	var threads struct {
		Threads []messaging.ThreadView `json:"threads"`
	}
	r.owner.get(protocol.PathThreads).json(t, &threads)
	resolved := map[string]string{}
	for _, th := range threads.Threads {
		if th.Root != nil {
			resolved[th.ThreadID] = th.Root.Resolution
		}
	}
	if resolved[later] != protocol.InboxDismissed || resolved[question] != protocol.InboxAnswered || resolved[approval] != "" {
		t.Errorf("the roots of the thread list = %v", resolved)
	}
}

// What the mark route refuses before it reads anything, and who may call it.
func TestInboxMarkRefusesWhatItCannotDo(t *testing.T) {
	r := newRig(t)
	id := protocol.NewULID()
	many := make([]string, protocol.MaxInboxMark+1)
	for i := range many {
		many[i] = protocol.NewULID()
	}
	for name, body := range map[string]protocol.InboxMark{
		"no IDs":       {As: protocol.InboxAnswered},
		"too many IDs": {IDs: many, As: protocol.InboxAnswered},
		"no way":       {IDs: []string{id}},
		"another way":  {IDs: []string{id}, As: "archived"},
		"not an ID":    {IDs: []string{"nope"}, As: protocol.InboxDismissed},
	} {
		if got := r.owner.send(http.MethodPost, protocol.PathInboxMark, body); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
			t.Errorf("%s = %d %s", name, got.StatusCode, got.Body)
		}
	}
	if got := r.newBrowser().send(http.MethodPost, protocol.PathInboxMark, protocol.InboxMark{IDs: []string{id}, As: protocol.InboxAnswered}); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("a mark without a session = %d", got.StatusCode)
	}
	if got := r.newBrowser().send(http.MethodPost, protocol.PathInboxReply, protocol.InboxReply{IDs: []string{id}, Body: "x"}); got.StatusCode != http.StatusUnauthorized {
		t.Errorf("an answer without a session = %d", got.StatusCode)
	}
}

// One answer to several messages of one session is one message to it, a reply in the thread of the newest, whose
// first line names them all; every one of them is replied, and the answer is delivered as any message of the owner.
func TestOwnerAnswersSeveralMessagesOfOneSessionAtOnce(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	worker := r.claude(alpha, "worker")
	first := alpha.ask(worker.LaneID, "which branch?")
	r.clock.Advance(time.Second)
	second := alpha.ask(worker.LaneID, "may I rebase?")
	r.clock.Advance(time.Second)
	third := alpha.ask(worker.LaneID, "and push?")
	// The owner answered the second in the terminal already.
	if got := r.owner.send(http.MethodPost, protocol.PathInboxMark, protocol.InboxMark{IDs: []string{second}, As: protocol.InboxAnswered}); got.StatusCode != http.StatusOK {
		t.Fatalf("mark = %d %s", got.StatusCode, got.Body)
	}

	r.clock.Advance(time.Second)
	request := protocol.InboxReply{ID: protocol.NewULID(), IDs: []string{third, first, second, first}, Body: "main, yes and yes"}
	got := r.owner.send(http.MethodPost, protocol.PathInboxReply, request)
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}
	var answer protocol.InboxReplyReply
	got.json(t, &answer)
	if !slices.Equal(answer.Answers, []string{first, second, third}) || len(answer.Messages) != 1 || answer.Messages[0].LaneID != worker.LaneID ||
		answer.ThreadID != third {
		t.Fatalf("answer = %+v", answer)
	}
	sent := r.stored(answer.Messages[0].ID)
	wantBody := "Answers " + first + ", " + second + ", " + third + "\n\nmain, yes and yes"
	if sent.Body != wantBody || sent.ReplyTo == nil || *sent.ReplyTo != third || sent.ThreadID != third || sent.Kind != store.MsgAnswer ||
		sent.FromKind != store.FromOwner || sent.State != store.MsgQueued {
		t.Fatalf("the answer = %+v", sent)
	}
	for _, id := range []string{first, third} {
		if m := r.stored(id); m.State != store.MsgReplied || m.Reply == nil || *m.Reply != wantBody {
			t.Errorf("message %s = %+v", id, m)
		}
		if v := r.view(id); v.Resolution != "" {
			t.Errorf("message %s answered in the console has resolution %q", id, v.Resolution)
		}
	}
	if m := r.stored(second); m.Reply != nil {
		t.Errorf("the message marked before = %+v, want it left as it was", m)
	}
	if v := r.view(second); v.Resolution != protocol.InboxAnswered {
		t.Errorf("the message marked before has resolution %q", v.Resolution)
	}
	if ids := alpha.messageIDs(); !slices.Equal(ids, []string{sent.ID}) {
		t.Errorf("desired messages = %v, want the answer", ids)
	}

	// A retry sends once.
	again := r.owner.send(http.MethodPost, protocol.PathInboxReply, request)
	var retried protocol.InboxReplyReply
	again.json(t, &retried)
	if again.StatusCode != http.StatusOK || !retried.Duplicate || retried.Messages[0].ID != sent.ID {
		t.Fatalf("retry = %d %+v", again.StatusCode, retried)
	}
	if ids := alpha.messageIDs(); len(ids) != 1 {
		t.Errorf("desired messages after the retry = %v", ids)
	}
}

// An answer that cannot go to one session, or that fails on its way, sends nothing and moves nothing.
func TestAnAnswerToSeveralMessagesIsRefusedWhole(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	boss := r.session(alpha, seat{name: "boss", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/boss.sock"})
	worker := r.claude(alpha, "worker")
	gone := r.claude(alpha, "gone")
	fromBoss := alpha.ask(boss.LaneID, "may I launch?")
	fromWorker := alpha.ask(worker.LaneID, "which branch?")
	alsoWorker := alpha.ask(worker.LaneID, "may I push?")
	fromGone := alpha.ask(gone.LaneID, "done?")
	alsoGone := alpha.ask(gone.LaneID, "really?")
	notice, _, err := r.st.CreateMessage(r.ctx(), store.NewMessage{
		Address: protocol.AddressOwner, FromKind: store.FromSystem, FromID: "console", SenderSeq: 1, Kind: store.MsgNotice, Body: "a guard tripped",
	})
	if err != nil {
		t.Fatal(err)
	}
	approval := r.pendingApproval(p, boss)
	toLane, err := alpha.asOwner(to("lane:"+worker.LaneID, "a message to a session"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.st.EndSession(r.ctx(), gone.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	upload := r.owner.upload(part{name: "shot.png", claimed: "image/png", data: pngBytes})
	var uploaded protocol.Attachments
	upload.json(t, &uploaded)

	// One more message than an answer names: refused before any of them is looked up.
	overCap := make([]string, protocol.MaxInboxReply+1)
	for i := range overCap {
		overCap[i] = protocol.NewULID()
	}
	tests := []struct {
		name   string
		in     protocol.InboxReply
		status int
		code   string
	}{
		{"two senders", protocol.InboxReply{IDs: []string{fromBoss, fromWorker}, Body: "x"}, http.StatusBadRequest, protocol.CodeInvalid},
		{"a notice of the console", protocol.InboxReply{IDs: []string{notice.ID}, Body: "x"}, http.StatusBadRequest, protocol.CodeInvalid},
		{"a pending approval", protocol.InboxReply{IDs: []string{fromBoss, approval}, Body: "x"}, http.StatusBadRequest, protocol.CodeInvalid},
		{"an unknown message", protocol.InboxReply{IDs: []string{fromWorker, protocol.NewULID()}, Body: "x"}, http.StatusNotFound, protocol.CodeNotFound},
		{"a message to a session", protocol.InboxReply{IDs: []string{toLane.Messages[0].ID}, Body: "x"}, http.StatusNotFound, protocol.CodeNotFound},
		{"no IDs", protocol.InboxReply{Body: "x"}, http.StatusBadRequest, protocol.CodeInvalid},
		{"more messages than an answer names", protocol.InboxReply{IDs: overCap, Body: "x"}, http.StatusBadRequest, protocol.CodeInvalid},
		{"no body", protocol.InboxReply{IDs: []string{fromWorker}, Body: "  "}, http.StatusBadRequest, protocol.CodeInvalid},
		{"a body that the line makes too long", protocol.InboxReply{IDs: []string{fromWorker, alsoWorker}, Body: strings.Repeat("a", protocol.MaxMessageBody-20)},
			http.StatusRequestEntityTooLarge, protocol.CodeTooLarge},
		{"a session that ended", protocol.InboxReply{IDs: []string{fromGone, alsoGone}, Body: "x"}, http.StatusConflict, protocol.CodeLaneEnded},
		{"an upload that is not the owner's", protocol.InboxReply{IDs: []string{fromWorker, alsoWorker}, Body: "x", Attachments: []string{protocol.NewULID()}},
			http.StatusBadRequest, protocol.CodeInvalid},
	}
	changed := len(r.eventsOf(protocol.EventMessageChanged))
	for _, tt := range tests {
		got := r.owner.send(http.MethodPost, protocol.PathInboxReply, tt.in)
		if tt.name == "a notice of the console" && !strings.Contains(string(got.Body), "which takes its own Reply, not an answer together") {
			t.Errorf("notice refusal = %s", got.Body)
		}
		if got.StatusCode != tt.status || got.code() != tt.code {
			t.Errorf("%s = %d %s, want %d %s", tt.name, got.StatusCode, got.Body, tt.status, tt.code)
		}
	}
	if n := len(r.eventsOf(protocol.EventMessageChanged)); n != changed {
		t.Errorf("refused answers wrote %d message.changed events", n-changed)
	}
	for _, id := range []string{fromBoss, fromWorker, alsoWorker, fromGone, alsoGone} {
		if m := r.stored(id); m.State != store.MsgAdmitted {
			t.Errorf("message %s = %s after refused answers", id, m.State)
		}
	}

	// The same answer with the owner's own upload goes, and the file goes with it.
	got := r.owner.send(http.MethodPost, protocol.PathInboxReply, protocol.InboxReply{
		IDs: []string{fromWorker, alsoWorker}, Body: "see the screenshot", Attachments: []string{uploaded.Attachments[0].ID},
	})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}
	var answer protocol.InboxReplyReply
	got.json(t, &answer)
	if answer.Attached != 1 || len(r.view(answer.Messages[0].ID).Attachments) != 1 {
		t.Errorf("answer = %+v", answer)
	}
	if r.stored(fromWorker).State != store.MsgReplied || r.stored(alsoWorker).State != store.MsgReplied {
		t.Error("the messages answered are not replied")
	}
}
