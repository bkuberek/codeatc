package store_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// requestRig is a project with a coordinator and a worker it launched, both running on one machine.
type requestRig struct {
	m                   store.Machine
	p                   store.Project
	coordinator, worker store.Session
}

func newRequestRig(t *testing.T, f *fixture) requestRig {
	t.Helper()
	m := f.machine(t, "alpha")
	p := f.project(t, "lab")
	coordinator := f.startedAs(t, m.ID, p.ID, store.RoleCoordinator, "", 100)
	worker := f.startedAs(t, m.ID, p.ID, store.RoleWorker, coordinator.LaneID, 101)
	return requestRig{m: m, p: p, coordinator: coordinator, worker: worker}
}

// startedAs launches a session of a role, launched by a coordinator when one is named, and reports its process.
func (f *fixture) startedAs(t *testing.T, machineID, projectID, role, coordinatorLane string, pid int) store.Session {
	t.Helper()
	s, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: machineID, ProjectID: projectID, Provider: store.ProviderCodex,
		Role: role, Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(owner), CoordinatorLaneID: coordinatorLane,
	})
	if err != nil || !created {
		t.Fatalf("create launch: created=%v err=%v", created, err)
	}
	out, _, err := f.ApplyLaunchStarted(f.ctx, store.LaunchStarted{
		LaunchID: *s.LaunchID, PID: pid, ProcessStartedAt: f.ms(), TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: "lab-x:@1.%1",
	})
	if err != nil {
		t.Fatalf("apply launch started: %v", err)
	}
	return out
}

// ask stores a request of the rig's worker, to its coordinator when toCoordinator.
func (r requestRig) ask(t *testing.T, f *fixture, toCoordinator bool) store.Request {
	t.Helper()
	n := store.NewRequest{
		ID: f.NewID(), AskerLaneID: r.worker.LaneID, AskerGeneration: r.worker.Generation, ProjectID: r.p.ID,
		Kind: protocol.RequestDecision, Question: "Which store?", Options: []string{"Postgres", "SQLite"},
		Detail: "Some *detail*.", ExpiresAt: f.ms() + time.Hour.Milliseconds(),
	}
	if toCoordinator {
		n.CoordinatorLaneID, n.CoordinatorGeneration, n.CoordinatorAddress = r.coordinator.LaneID, r.coordinator.Generation, "coordinator:lab"
	}
	got, err := f.CreateRequest(f.ctx, n)
	if err != nil || !got.Created {
		t.Fatalf("create request: created=%v err=%v", got.Created, err)
	}
	return got.Request
}

// messagesOf lists a request's messages, oldest first.
func (f *fixture) messagesOf(t *testing.T, requestID string) []store.Message {
	t.Helper()
	all, err := f.ListThread(f.ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func firstLine(body string) string {
	line, _, _ := strings.Cut(body, "\n")
	return line
}

func TestCreateRequestToTheCoordinatorStoresItsMessageAndEvent(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	if r.State != store.RequestAtCoordinator || *r.CoordinatorLaneID != rig.coordinator.LaneID || r.OwnerMessageID != nil {
		t.Fatalf("request = %+v", r)
	}
	msgs := f.messagesOf(t, r.ID)
	if len(msgs) != 1 {
		t.Fatalf("messages = %d", len(msgs))
	}
	m := msgs[0]
	if m.ID != r.ID || m.ThreadID != r.ID || *m.ToLaneID != rig.coordinator.LaneID || m.FromID != rig.worker.LaneID ||
		m.Kind != store.MsgInstruction || *m.RequestID != r.ID || m.Address != "coordinator:lab" {
		t.Fatalf("message = %+v", m)
	}
	if !strings.HasPrefix(m.Body, "[request "+r.ID+" · decision · expires ") || !strings.Contains(m.Body, "atc_answer_request") {
		t.Fatalf("body = %q", m.Body)
	}
	f.hasEvents(t, store.SubjectRequest, r.ID, protocol.EventRequestCreated)

	again, err := f.CreateRequest(f.ctx, store.NewRequest{ID: r.ID, AskerLaneID: rig.worker.LaneID, Kind: "decision", Question: "x",
		Options: []string{"a", "b"}, ExpiresAt: f.ms() + 60000})
	if err != nil || again.Created || again.Request.Question != "Which store?" {
		t.Fatalf("a retry = %+v, %v", again, err)
	}
	if _, err := f.CreateRequest(f.ctx, store.NewRequest{ID: r.ID, AskerLaneID: rig.coordinator.LaneID, Kind: "decision", Question: "x",
		Options: []string{"a", "b"}, ExpiresAt: f.ms() + 60000}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("another asker's ID: %v", err)
	}
}

func TestCreateRequestToTheOwnerPutsItInTheInboxWhenTheSettingIsOn(t *testing.T) {
	f := newFixture(t)
	f.approvalsInInbox(t, true)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, false)
	if r.State != store.RequestAtOwner || r.OwnerMessageID == nil || *r.OwnerMessageID != r.ID {
		t.Fatalf("request = %+v", r)
	}
	m := f.messagesOf(t, r.ID)[0]
	if m.ToLaneID != nil || m.State != store.MsgAdmitted || strings.Contains(m.Body, "atc_answer_request") {
		t.Fatalf("message = %+v", m)
	}
	n, err := f.CountInboxAwaiting(f.ctx)
	if err != nil || n != 1 {
		t.Fatalf("awaiting = %d, %v", n, err)
	}
}

func TestCreateRequestClaimsOnlyTheAskersUnclaimedUploads(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	upload := func(by string) store.Attachment {
		a, err := f.CreateAttachment(f.ctx, store.NewAttachment{Filename: "a.png", MediaType: "image/png", SizeBytes: 10,
			SHA256: strings.Repeat("a", 64), UploadedByKind: store.FromSession, UploadedByID: by})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	mine, theirs := upload(rig.worker.LaneID), upload(rig.coordinator.LaneID)
	base := store.NewRequest{AskerLaneID: rig.worker.LaneID, AskerGeneration: 1, ProjectID: rig.p.ID, Kind: "check",
		Question: "Is the board on?", Options: []string{"Yes", "No"}, ExpiresAt: f.ms() + time.Hour.Milliseconds(),
		CoordinatorLaneID: rig.coordinator.LaneID, CoordinatorGeneration: 1, CoordinatorAddress: "coordinator:lab"}

	refused := base
	refused.ID, refused.Attachments = f.NewID(), []string{mine.ID, theirs.ID}
	if _, err := f.CreateRequest(f.ctx, refused); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("another sender's upload: %v", err)
	}
	if _, err := f.GetRequest(f.ctx, refused.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a refused ask stored its request: %v", err)
	}

	ok := base
	ok.ID, ok.Attachments = f.NewID(), []string{mine.ID}
	got, err := f.CreateRequest(f.ctx, ok)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || len(got.Copies) != 1 || got.Copies[0].ID == mine.ID || *got.Copies[0].MessageID != ok.ID {
		t.Fatalf("files = %+v copies = %+v", got.Files, got.Copies)
	}
	want := ok.ExpiresAt + protocol.RequestFilesKeep.Milliseconds()
	if got.Files[0].ExpiresAt != want || got.Copies[0].ExpiresAt != want || *got.Files[0].RequestID != ok.ID {
		t.Fatalf("expiry = %d / %d, want %d", got.Files[0].ExpiresAt, got.Copies[0].ExpiresAt, want)
	}
	again := base
	again.ID, again.Attachments = f.NewID(), []string{mine.ID}
	if _, err := f.CreateRequest(f.ctx, again); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("an upload claimed already: %v", err)
	}
	files, err := f.RequestFiles(f.ctx, []string{ok.ID})
	if err != nil || len(files[ok.ID]) != 1 {
		t.Fatalf("request files = %v, %v", files, err)
	}
}

func TestCoordinatorAnswerSendsTheAnswerAndSettles(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	if _, _, err := f.TransitionMessage(f.ctx, r.ID, store.MsgAtWorker, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.TransitionMessage(f.ctx, r.ID, store.MsgAdmitted, store.Transition{}); err != nil {
		t.Fatal(err)
	}
	got, err := f.AnswerRequest(f.ctx, r.ID, store.RequestAnswer{Index: 1, Comment: "smaller", CoordinatorLaneID: rig.coordinator.LaneID, Owner: owner})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RequestAnswered || got.Answer() != "SQLite" || *got.AnsweredBy != rig.coordinator.LaneID || got.ClosedAt == nil {
		t.Fatalf("request = %+v", got)
	}
	msgs := f.messagesOf(t, r.ID)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d", len(msgs))
	}
	if msgs[0].State != store.MsgReplied || !strings.Contains(*msgs[0].Reply, "SQLite") {
		t.Fatalf("the request's message = %+v", msgs[0])
	}
	answer := msgs[1]
	if answer.Body != "[answer "+r.ID+"] SQLite\nAnswered by coordinator:lab.\nComment: smaller\n" ||
		*answer.ToLaneID != rig.worker.LaneID || answer.FromID != rig.coordinator.LaneID || answer.Kind != store.MsgAnswer {
		t.Fatalf("answer = %+v", answer)
	}
	if _, err := f.AnswerRequest(f.ctx, r.ID, store.RequestAnswer{Index: 0, Owner: owner}); !errors.Is(err, store.ErrRequestClosed) {
		t.Fatalf("a second answer: %v", err)
	}
	f.hasEvents(t, store.SubjectRequest, r.ID, protocol.EventRequestCreated, protocol.EventRequestAnswered)
}

func TestOwnerAnswerAtTheCoordinatorCopiesTheCoordinator(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	if _, err := f.AnswerRequest(f.ctx, r.ID, store.RequestAnswer{Index: 0, Owner: owner}); err != nil {
		t.Fatal(err)
	}
	msgs := f.messagesOf(t, r.ID)
	// The two answers are written in one millisecond, so their order among themselves is not fixed: match them by
	// recipient.
	byLane := map[string]store.Message{}
	for _, m := range msgs[1:] {
		byLane[*m.ToLaneID] = m
	}
	toWorker, okW := byLane[rig.worker.LaneID]
	toCoordinator, okC := byLane[rig.coordinator.LaneID]
	if len(msgs) != 3 || !okW || !okC {
		t.Fatalf("messages = %d, to the worker %v, to the coordinator %v", len(msgs), okW, okC)
	}
	want := "[answer " + r.ID + "] Postgres"
	if firstLine(toWorker.Body) != want || firstLine(toCoordinator.Body) != want {
		t.Fatalf("answers = %q, %q, want %q", firstLine(toWorker.Body), firstLine(toCoordinator.Body), want)
	}
	if toWorker.FromKind != store.FromOwner || toCoordinator.FromKind != store.FromSystem || toCoordinator.Kind != store.MsgNotice {
		t.Fatalf("senders = %s, %s", toWorker.FromKind, toCoordinator.FromKind)
	}
}

func TestTwoAnswersAtOnceOneWins(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := store.RequestAnswer{Index: i, Owner: owner}
			if i == 1 {
				a.CoordinatorLaneID = rig.coordinator.LaneID
			}
			_, errs[i] = f.AnswerRequest(f.ctx, r.ID, a)
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, store.ErrRequestClosed):
			t.Fatalf("the loser's error: %v", err)
		}
	}
	if won != 1 || f.countEvents(t, protocol.EventRequestAnswered) != 1 {
		t.Fatalf("winners = %d", won)
	}
}

func TestEscalateByTheCoordinator(t *testing.T) {
	f := newFixture(t)
	f.approvalsInInbox(t, true)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	got, err := f.EscalateRequest(f.ctx, r.ID, rig.coordinator.LaneID, "beyond me")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RequestAtOwner || *got.EscalatedBy != rig.coordinator.LaneID || *got.EscalationReason != "coordinator" ||
		got.OwnerMessageID == nil || *got.OwnerMessageID == r.ID {
		t.Fatalf("request = %+v", got)
	}
	msgs := f.messagesOf(t, r.ID)
	if len(msgs) != 3 {
		t.Fatalf("messages = %d", len(msgs))
	}
	ownerCopy, notice := msgs[1], msgs[2]
	if ownerCopy.ToLaneID != nil && notice.ToLaneID == nil {
		ownerCopy, notice = notice, ownerCopy
	}
	if ownerCopy.ToLaneID != nil || !strings.Contains(ownerCopy.Body, "\nEscalated by coordinator:lab: beyond me\n") ||
		strings.Contains(ownerCopy.Body, "atc_answer_request") {
		t.Fatalf("owner's copy = %q", ownerCopy.Body)
	}
	if notice.Body != "[escalated "+r.ID+"]\nThe coordinator passed your request to the owner.\n" || *notice.ToLaneID != rig.worker.LaneID {
		t.Fatalf("notice = %+v", notice)
	}
	if _, err := f.EscalateRequest(f.ctx, r.ID, rig.coordinator.LaneID, ""); !errors.Is(err, store.ErrRequestEscalated) {
		t.Fatalf("a second escalation: %v", err)
	}
	if _, err := f.AnswerRequest(f.ctx, r.ID, store.RequestAnswer{Index: 0, CoordinatorLaneID: rig.coordinator.LaneID}); !errors.Is(err, store.ErrRequestEscalated) {
		t.Fatalf("the coordinator's answer of an escalated request: %v", err)
	}
	if _, err := f.AnswerRequest(f.ctx, r.ID, store.RequestAnswer{Index: 0, Owner: owner}); err != nil {
		t.Fatalf("the owner's answer: %v", err)
	}
	settled, err := f.GetMessage(f.ctx, ownerCopy.ID)
	if err != nil || settled.State != store.MsgReplied {
		t.Fatalf("the owner's copy was not settled: %+v, %v", settled, err)
	}
}

func TestACoordinatorsEndEscalatesItsRequests(t *testing.T) {
	f := newFixture(t)
	f.approvalsInInbox(t, true)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	if _, _, err := f.EndSession(f.ctx, rig.coordinator.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	got, err := f.GetRequest(f.ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.RequestAtOwner || *got.EscalatedBy != "system" || *got.EscalationReason != protocol.EscalatedCoordinatorEnded {
		t.Fatalf("request = %+v", got)
	}
	got, err = f.GetRequest(f.ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	ownerCopy, err := f.GetMessage(f.ctx, *got.OwnerMessageID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ownerCopy.Body, "Escalated by the console: the coordinator ended before answering.") {
		t.Fatalf("owner's copy = %q", ownerCopy.Body)
	}
	// An end with no request waiting writes nothing of a request.
	before := f.countEvents(t, protocol.EventRequestEscalated)
	if _, _, err := f.EndSession(f.ctx, rig.worker.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, protocol.EventRequestEscalated) != before {
		t.Fatal("an end with nothing waiting escalated something")
	}
}

func TestACoordinatorsNewGenerationEscalates(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	if _, err := f.StartGeneration(f.ctx, rig.coordinator.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "p2"}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetRequest(f.ctx, r.ID)
	if got.State != store.RequestAtOwner || *got.EscalationReason != protocol.EscalatedCoordinatorEnded {
		t.Fatalf("request = %+v", got)
	}
}

func TestReleaseAndManualEscalate(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	released := rig.ask(t, f, true)
	if err := f.SetProjectCoordinator(f.ctx, rig.p.ID, rig.coordinator.LaneID, true, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetRequest(f.ctx, released.ID); got.State != store.RequestAtCoordinator {
		t.Fatalf("the same coordinator set again escalated: %+v", got)
	}
	if err := f.SetProjectCoordinator(f.ctx, rig.p.ID, "", false, store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetRequest(f.ctx, released.ID); got.State != store.RequestAtOwner || *got.EscalationReason != protocol.EscalatedCoordinatorGone {
		t.Fatalf("after a release: %+v", got)
	}
	if _, err := f.SetAutonomy(f.ctx, rig.p.ID, store.AutonomySupervised, owner); err != nil {
		t.Fatal(err)
	}
	manual := rig.ask(t, f, true)
	if _, err := f.SetAutonomy(f.ctx, rig.p.ID, store.AutonomyManual, owner); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetRequest(f.ctx, manual.ID); got.State != store.RequestAtOwner || *got.EscalationReason != protocol.EscalatedCoordinatorGone {
		t.Fatalf("after manual: %+v", got)
	}
}

func TestARefusedMessageEscalatesUndelivered(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	for _, to := range []string{store.MsgAtWorker, store.MsgRefused} {
		if _, _, err := f.TransitionMessage(f.ctx, r.ID, to, store.Transition{Reason: store.ReasonUndeliverable}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := f.GetRequest(f.ctx, r.ID); got.State != store.RequestAtOwner || *got.EscalationReason != protocol.EscalatedUndelivered {
		t.Fatalf("request = %+v", got)
	}
}

func TestTheAskersEndCancelsAndANewGenerationKeeps(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	if _, err := f.StartGeneration(f.ctx, rig.worker.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "w2"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetRequest(f.ctx, r.ID); got.State != store.RequestAtCoordinator {
		t.Fatalf("a new generation of the asker changed its request: %+v", got)
	}
	if _, _, err := f.EndSession(f.ctx, rig.worker.LaneID, store.EndParams{Reason: store.EndStopped}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetRequest(f.ctx, r.ID)
	if got.State != store.RequestCanceled || *got.CancelReason != protocol.CanceledAskerEnded {
		t.Fatalf("request = %+v", got)
	}
	msgs := f.messagesOf(t, r.ID)
	last := msgs[len(msgs)-1]
	if last.Body != "[canceled "+r.ID+"]\nThe asker's session ended.\n" || *last.ToLaneID != rig.coordinator.LaneID {
		t.Fatalf("notice = %+v", last)
	}
}

func TestCancelByTheAsker(t *testing.T) {
	f := newFixture(t)
	f.approvalsInInbox(t, true)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, false)
	got, err := f.CancelRequest(f.ctx, r.ID)
	if err != nil || got.State != store.RequestCanceled || *got.CancelReason != protocol.CanceledByAsker {
		t.Fatalf("cancel = %+v, %v", got, err)
	}
	if m := f.messagesOf(t, r.ID)[0]; m.State != store.MsgReplied {
		t.Fatalf("the inbox message = %+v", m)
	}
	if _, err := f.CancelRequest(f.ctx, r.ID); !errors.Is(err, store.ErrRequestClosed) {
		t.Fatalf("a second cancel: %v", err)
	}
}

func TestExpireRequest(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, true)
	if _, moved, err := f.ExpireRequest(f.ctx, r.ID); err != nil || moved {
		t.Fatalf("an early expiry: moved=%v %v", moved, err)
	}
	f.clock.Advance(time.Hour)
	got, moved, err := f.ExpireRequest(f.ctx, r.ID)
	if err != nil || !moved || got.State != store.RequestExpired {
		t.Fatalf("expire = %+v moved=%v %v", got, moved, err)
	}
	msgs := f.messagesOf(t, r.ID)
	var notices []string
	for _, m := range msgs[1:] {
		notices = append(notices, *m.ToLaneID)
		if !strings.HasPrefix(m.Body, "[expired "+r.ID+"]\nNo answer came before ") {
			t.Fatalf("notice = %q", m.Body)
		}
	}
	slices.Sort(notices)
	want := []string{rig.worker.LaneID, rig.coordinator.LaneID}
	slices.Sort(want)
	if !slices.Equal(notices, want) {
		t.Fatalf("notices to %v", notices)
	}
	if _, moved, _ := f.ExpireRequest(f.ctx, r.ID); moved {
		t.Fatal("expired twice")
	}
}

func TestAskerCountsAndOpenDeadlines(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	a := rig.ask(t, f, true)
	f.clock.Advance(time.Minute)
	b := rig.ask(t, f, false)
	if _, err := f.CancelRequest(f.ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	c, err := f.CountAskerRequests(f.ctx, rig.worker.LaneID, f.ms()-time.Hour.Milliseconds())
	if err != nil || c.Open != 1 || c.LastHour != 2 || c.Oldest == nil || *c.Oldest != a.CreatedAt {
		t.Fatalf("counts = %+v, %v", c, err)
	}
	deadlines, err := f.OpenRequestDeadlines(f.ctx)
	if err != nil || len(deadlines) != 1 || deadlines[0].ID != a.ID {
		t.Fatalf("deadlines = %+v, %v", deadlines, err)
	}
	atOwner, atCoordinator, err := f.RequestTotals(f.ctx)
	if err != nil || atOwner != 0 || atCoordinator != 1 {
		t.Fatalf("totals = %d, %d, %v", atOwner, atCoordinator, err)
	}
	list, err := f.ListRequests(f.ctx, store.RequestFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("open list = %d, %v", len(list), err)
	}
	all, err := f.ListRequests(f.ctx, store.RequestFilter{ClosedSince: 1})
	if err != nil || len(all) != 2 || all[0].ID != a.ID {
		t.Fatalf("with the closed = %+v, %v", all, err)
	}
	closed, err := f.ListRequests(f.ctx, store.RequestFilter{ClosedOnly: true})
	if err != nil || len(closed) != 1 || closed[0].ID != b.ID {
		t.Fatalf("the closed alone = %+v, %v", closed, err)
	}
	if later, err := f.ListRequests(f.ctx, store.RequestFilter{ClosedOnly: true, ClosedSince: f.ms() + 1}); err != nil || len(later) != 0 {
		t.Fatalf("the closed since later = %+v, %v", later, err)
	}
}

func TestInboxMarkSkipsAnOpenRequestsMessage(t *testing.T) {
	f := newFixture(t)
	f.approvalsInInbox(t, true)
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, false)
	res, err := f.MarkInbox(f.ctx, []string{r.ID}, store.InboxDismissed, owner)
	if err != nil || res[0].Result != store.MarkSkipped {
		t.Fatalf("mark = %+v, %v", res, err)
	}
	if _, err := f.AnswerRequest(f.ctx, r.ID, store.RequestAnswer{Index: 0, Owner: owner}); err != nil {
		t.Fatal(err)
	}
	res, err = f.MarkInbox(f.ctx, []string{r.ID}, store.InboxDismissed, owner)
	if err != nil || res[0].Result != store.MarkUnchanged {
		t.Fatalf("mark after the answer = %+v, %v", res, err)
	}
}

func TestRetentionDeletesAClosedRequestAfter180Days(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "UTC")
	rig := newRequestRig(t, f)
	r := rig.ask(t, f, false)
	open := rig.ask(t, f, false)
	if _, err := f.CancelRequest(f.ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(179 * 24 * time.Hour)
	if _, err := f.RunRetention(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.GetRequest(f.ctx, r.ID); err != nil {
		t.Fatalf("deleted before its time: %v", err)
	}
	f.clock.Advance(48 * time.Hour)
	report, err := f.RunRetention(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.GetRequest(f.ctx, r.ID); !errors.Is(err, store.ErrNotFound) || report.Deleted["owner_requests"] != 1 {
		t.Fatalf("after 181 days: %v, report %v", err, report.Deleted)
	}
	if _, err := f.GetRequest(f.ctx, open.ID); err != nil {
		t.Fatalf("an open request was deleted: %v", err)
	}
}

// A request may name the tracker item it is about (migration 0023): the item is stored and read back, its size goes
// into request.created, and ListItemRequests lists a project's open requests that name one, oldest first.
func TestARequestNamesItsItem(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	other := f.project(t, "other")
	plain := rig.ask(t, f, false)
	if plain.Item != nil {
		t.Fatalf("a request with no item = %v", *plain.Item)
	}
	ask := func(projectID, item string) store.Request {
		t.Helper()
		got, err := f.CreateRequest(f.ctx, store.NewRequest{
			ID: f.NewID(), AskerLaneID: rig.worker.LaneID, AskerGeneration: rig.worker.Generation, ProjectID: projectID, Item: item,
			Kind: protocol.RequestDecision, Question: "Raise the cap?", Options: []string{"Yes", "No"}, ExpiresAt: f.ms() + time.Hour.Milliseconds(),
		})
		if err != nil || !got.Created {
			t.Fatalf("create request: %v", err)
		}
		return got.Request
	}
	first := ask(rig.p.ID, "Print budget")
	if first.Item == nil || *first.Item != "Print budget" {
		t.Fatalf("item = %v", first.Item)
	}
	read, err := f.GetRequest(f.ctx, first.ID)
	if err != nil || read.Item == nil || *read.Item != "Print budget" {
		t.Fatalf("read back = %+v, %v", read, err)
	}
	second := ask(rig.p.ID, "K1")
	answered := ask(rig.p.ID, "K2")
	ask(other.ID, "K1")
	if _, err := f.AnswerRequest(f.ctx, answered.ID, store.RequestAnswer{Index: 0, Owner: owner}); err != nil {
		t.Fatal(err)
	}
	list, err := f.ListItemRequests(f.ctx, rig.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	want := []string{first.ID, second.ID}
	slices.Sort(want) // asked in the same millisecond: by ID
	if !slices.Equal(ids, want) {
		t.Fatalf("item requests = %v, want %v", ids, want)
	}
	var data protocol.RequestCreated
	events, err := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectRequest, ID: first.ID}, 0, 10)
	if err != nil || len(events) == 0 || json.Unmarshal(events[0].Data, &data) != nil || data.ItemBytes != len("Print budget") ||
		strings.Contains(string(events[0].Data), "Print budget") {
		t.Fatalf("request.created = %+v, %v", events, err)
	}
}
