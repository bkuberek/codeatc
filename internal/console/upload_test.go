package console_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

func unbound(d *daemon, lane string, generation int) protocol.Event {
	return d.event(protocol.EventSessionUnbound, lane, generation, protocol.SessionUnbound{Reason: protocol.UnboundNoRollout})
}

// The first event of a batch must follow the stored high-water mark. A gap is refused with the mark, so atcd
// resends from there; events at or below it were processed and are skipped, which makes a replay harmless.
func TestUploadsFollowTheHighWaterMark(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	lane := d.mustBeat(nil, []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID

	skipped := d.event(protocol.EventSessionUnbound, lane, 1, protocol.SessionUnbound{Reason: protocol.UnboundAmbiguous}) // seq 1, held back
	three := []protocol.Event{unbound(d, lane, 1), unbound(d, lane, 1), unbound(d, lane, 1)}                              // seq 2 to 4
	_, err := d.client.Upload(h.ctx(), protocol.UploadRequest{Epoch: d.epoch, Events: three})
	refused := refusedWith(t, err, protocol.CodeSeqGap)
	if refused.Detail.HighWater == nil || *refused.Detail.HighWater != 0 {
		t.Errorf("seq_gap high water = %v, want 0 and present", refused.Detail.HighWater)
	}
	if decision := link.Classify(err); decision.Action != link.ActionResend || decision.HighWater != 0 {
		t.Errorf("atcd's decision = %+v", decision)
	}
	if h.countEvents("session.unbound") != 0 {
		t.Error("a batch with a gap was stored")
	}

	reply := d.upload(append([]protocol.Event{skipped}, three...)...)
	if reply.HighWater != 4 || len(reply.Rejected) != 0 || h.countEvents("session.unbound") != 4 {
		t.Fatalf("reply = %+v, stored %d", reply, h.countEvents("session.unbound"))
	}
	if m, _ := h.st.GetMachine(h.ctx(), d.machineID); m.EventsHighWater != 4 {
		t.Errorf("stored high water = %d", m.EventsHighWater)
	}

	// The same batch again, and a batch that overlaps the mark: only what is new is applied.
	again := d.upload(append([]protocol.Event{skipped}, three...)...)
	if again.HighWater != 4 || h.countEvents("session.unbound") != 4 {
		t.Errorf("replay: reply %+v, stored %d", again, h.countEvents("session.unbound"))
	}
	fresh := unbound(d, lane, 1)
	overlap := d.upload(three[2], fresh)
	if overlap.HighWater != 5 || h.countEvents("session.unbound") != 5 {
		t.Errorf("overlap: reply %+v, stored %d", overlap, h.countEvents("session.unbound"))
	}

	// A batch beyond the mark names it again.
	gap := d.event(protocol.EventSessionUnbound, lane, 1, protocol.SessionUnbound{Reason: protocol.UnboundNoRollout})
	gap.Seq += 3
	_, err = d.client.Upload(h.ctx(), protocol.UploadRequest{Epoch: d.epoch, Events: []protocol.Event{gap}})
	if refused := refusedWith(t, err, protocol.CodeSeqGap); *refused.Detail.HighWater != 5 {
		t.Errorf("high water = %d, want 5", *refused.Detail.HighWater)
	}
}

// Events the console will not take are answered and still counted: atcd never sends them again.
func TestRejectedEventsAreAnsweredAndCountTowardTheHighWaterMark(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID

	unknown := d.event("session.bogus", "", 0, map[string]any{})
	derived := d.event(protocol.EventSessionStateChanged, lane, 1, protocol.StateChanged{From: "idle", To: "working"})
	console := d.event(protocol.EventProjectPaused, "", 0, protocol.NoData{})
	malformed := d.event(protocol.EventSessionProviderSessionBound, lane, 1, protocol.ProviderSessionBound{Generation: 1, Method: "registry"})
	badID := d.event(protocol.EventSessionUnbound, lane, 1, protocol.SessionUnbound{Reason: protocol.UnboundNoRollout})
	badID.ID = "not-a-ulid"
	good := unbound(d, lane, 1)

	reply := d.upload(unknown, derived, console, malformed, badID, good)
	if reply.HighWater != 6 || len(reply.Rejected) != 5 {
		t.Fatalf("reply = %+v", reply)
	}
	for i, r := range reply.Rejected {
		if r.Seq != int64(i+1) || r.Status != protocol.UploadInvalid || r.Detail == "" {
			t.Errorf("rejection %d = %+v", i, r)
		}
	}
	if h.countEvents("session.unbound") != 1 || h.countEvents("session.state_changed") != 0 || h.countEvents("project.paused") != 0 {
		t.Error("a rejected event was stored")
	}
}

// An event with the ID of one already stored counts as stored: a retried upload stores it once.
func TestAnEventWithAStoredIDIsNotStoredAgain(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID
	first := unbound(d, lane, 1)
	d.upload(first)
	second := unbound(d, lane, 1)
	second.ID = first.ID
	reply := d.upload(second)
	if reply.HighWater != 2 || len(reply.Rejected) != 0 || h.countEvents("session.unbound") != 1 {
		t.Errorf("reply %+v, stored %d", reply, h.countEvents("session.unbound"))
	}
}

// Rollups are added to their minute and never stored in the log; a dropped marker is stored and adds nothing.
func TestRollupsAreAddedToTheirMinuteAndNotStored(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	row := h.row(100)
	lane := d.mustBeat(report(), []protocol.SessionRow{row}).Lanes[0].LaneID
	minute := h.nowMs() / 60_000 * 60_000
	cost := 0.25
	rollup := protocol.UsageMinute{
		MinuteAt: minute, Provider: protocol.ProviderClaude, ProviderSessionID: row.ProviderSessionID, Model: "claude-opus",
		InputTokens: 100, OutputTokens: 40, CostUSD: &cost, RequestCount: 2, Detail: map[string]any{"lines_added": 10},
	}
	batch := []protocol.Event{d.event(protocol.EventUsageMinute, lane, 1, rollup), d.event(protocol.EventUsageMinute, lane, 1, rollup)}
	d.upload(batch...)
	// A batch whose answer was lost is sent again: the sequence rule skips it, because a rollup is additive.
	if again := d.upload(batch...); again.HighWater != 2 {
		t.Errorf("replay reply = %+v", again)
	}

	rows, err := h.st.ListUsageMinutes(h.ctx(), store.UsageMinuteFilter{MachineID: d.machineID})
	if err != nil || len(rows) != 1 {
		t.Fatalf("minutes = %+v, %v", rows, err)
	}
	got := rows[0]
	if got.InputTokens != 200 || got.OutputTokens != 80 || got.RequestCount != 4 || *got.CostUSD != 0.5 ||
		got.LaneID == nil || *got.LaneID != lane || got.Generation == nil || *got.Generation != 1 {
		t.Errorf("minute = %+v", got)
	}
	if jsonField(t, got.Detail, "lines_added") != float64(20) {
		t.Errorf("detail = %s", got.Detail)
	}

	// A rollup that no session could label, and one of a lane the console does not know, count unattributed.
	loose := rollup
	loose.Model, loose.ProviderSessionID = "other", ""
	strange := rollup
	strange.Model = "strange"
	d.upload(d.event(protocol.EventUsageMinute, "", 0, loose), d.event(protocol.EventUsageMinute, protocol.NewULID(), 1, strange))
	rows, _ = h.st.ListUsageMinutes(h.ctx(), store.UsageMinuteFilter{MachineID: d.machineID})
	if len(rows) != 3 {
		t.Fatalf("minutes = %d", len(rows))
	}
	for _, r := range rows {
		if (r.Model == "other" || r.Model == "strange") && r.LaneID != nil {
			t.Errorf("minute of %s has the lane %s", r.Model, *r.LaneID)
		}
	}

	marker := protocol.UsageMinute{MinuteAt: minute - 60_000, Dropped: true}
	d.upload(d.event(protocol.EventUsageMinute, "", 0, marker))
	if h.countEvents("usage.minute") != 1 {
		t.Errorf("usage.minute events = %d: only the dropped marker is stored", h.countEvents("usage.minute"))
	}
	evs, _ := h.st.EventsOfType(h.ctx(), "usage.minute", 0, 10)
	if evs[0].SubjectKind != store.SubjectMachine || evs[0].SubjectID != d.machineID || jsonField(t, evs[0].Data, "dropped") != true {
		t.Errorf("marker = %+v", evs[0])
	}
	if rows, _ = h.st.ListUsageMinutes(h.ctx(), store.UsageMinuteFilter{MachineID: d.machineID}); len(rows) != 3 {
		t.Errorf("a marker changed the minutes: %d", len(rows))
	}
}

func TestUsageSessionAndWindowFactsAreStoredAndRecorded(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID
	ctxTokens := int64(5000)
	d.upload(
		d.event(protocol.EventUsageSession, lane, 1, protocol.UsageSession{
			Generation: 1, Model: "claude-opus", InputTokens: 1000, OutputTokens: 200, ContextTokens: &ctxTokens, Source: protocol.UsageSourceTranscript,
		}),
		d.event(protocol.EventUsageWindow, "", 0, protocol.UsageWindow{
			Provider: protocol.ProviderClaude, WindowName: "five_hour", UsedPct: 42.5, ResetsAt: h.nowMs() + 3600_000,
			WindowMinutes: 300, PlanType: "max", Source: protocol.WindowSourceStatusline,
		}),
	)
	usage, err := h.st.LatestSessionUsage(h.ctx(), lane, 1)
	if err != nil || usage.InputTokens != 1000 || usage.Provider != "claude" || usage.MachineID != d.machineID || *usage.ContextTokens != 5000 {
		t.Errorf("session usage = %+v, %v", usage, err)
	}
	windows, _ := h.st.LatestProviderWindows(h.ctx())
	if len(windows) != 1 || windows[0].UsedPct != 42.5 || windows[0].MachineID != d.machineID || *windows[0].WindowMinutes != 300 {
		t.Errorf("windows = %+v", windows)
	}
	if h.countEvents("usage.session") != 1 || h.countEvents("usage.window") != 1 {
		t.Errorf("events = %v", h.eventTypes())
	}
}

// The owner API shows how full a session's context window is, from its newest usage.session, and null before any.
func TestOwnerSessionsShowTheContextUse(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID
	o := h.owner()
	var before struct {
		Session console.SessionView `json:"session"`
	}
	o.get("/v1/sessions/"+lane).json(t, &before)
	if before.Session.ContextPct != nil || before.Session.ContextWindowTokens != nil || before.Session.ContextUsedTokens != nil {
		t.Fatalf("a session with no usage has a context use: %+v", before.Session)
	}
	used, window, pct := int64(536000), int64(1000000), 53.6
	d.upload(d.event(protocol.EventUsageSession, lane, 1, protocol.UsageSession{
		Generation: 1, Source: protocol.UsageSourceTranscript, ContextUsedTokens: &used, ContextWindowTokens: &window, ContextPct: &pct,
	}))
	var list struct {
		Sessions []console.SessionView `json:"sessions"`
	}
	o.get("/v1/sessions").json(t, &list)
	var one struct {
		Session console.SessionView `json:"session"`
	}
	o.get("/v1/sessions/"+lane).json(t, &one)
	for name, v := range map[string]console.SessionView{"list": list.Sessions[0], "detail": one.Session} {
		if v.ContextUsedTokens == nil || *v.ContextUsedTokens != used || *v.ContextWindowTokens != window || *v.ContextPct != pct {
			t.Errorf("%s: context = %v %v %v", name, v.ContextUsedTokens, v.ContextWindowTokens, v.ContextPct)
		}
	}
}

// The session list carries what atc_progress said, which the radar places a session by: null before any report.
func TestOwnerSessionsCarryTheProgressReport(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID
	o := h.owner()
	var list struct {
		Sessions []console.SessionView `json:"sessions"`
	}
	o.get("/v1/sessions").json(t, &list)
	if v := list.Sessions[0]; v.WorkState != nil || v.WorkDone != nil || v.WorkTotal != nil || v.WorkNote != nil {
		t.Fatalf("a session with no report has one: %+v", v)
	}
	done, total := 3, 7
	if _, _, err := h.st.ReportProgress(h.ctx(), lane, store.Progress{State: "in_progress", Note: "tests green", Done: &done, Total: &total}); err != nil {
		t.Fatal(err)
	}
	o.get("/v1/sessions").json(t, &list)
	v := list.Sessions[0]
	if v.WorkState == nil || *v.WorkState != "in_progress" || v.WorkNote == nil || *v.WorkNote != "tests green" ||
		v.WorkDone == nil || *v.WorkDone != 3 || v.WorkTotal == nil || *v.WorkTotal != 7 || v.WorkAt == nil {
		t.Fatalf("list = %+v", v)
	}
}

// A message report moves the message as its daemon says. The reply goes to the message row alone: the stored
// event drops it, so that message retention decides how long the text lives.
func TestAMessageReportMovesTheMessageAndTheEventKeepsNoReply(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID
	msg, _, err := h.st.CreateMessage(h.ctx(), store.NewMessage{
		Address: "lane:" + lane, ToLaneID: lane, FromKind: store.FromOwner, FromID: ownerLogin, SenderSeq: 1,
		Kind: store.MsgInstruction, Body: "please look at the failing test",
	})
	if err != nil {
		t.Fatal(err)
	}
	state := d.desired()
	if len(state.Messages) != 1 || state.Messages[0].ID != msg.ID || state.Messages[0].LaneID != lane || state.Messages[0].Body != msg.Body ||
		state.Messages[0].From.Kind != protocol.FromOwner || state.Messages[0].Generation != 1 {
		t.Fatalf("desired messages = %+v", state.Messages)
	}

	reply := d.upload(
		d.event(protocol.EventMessageReport, "", 0, protocol.MessageReport{MessageID: msg.ID, State: protocol.MessageAtWorker}),
		d.event(protocol.EventMessageReport, "", 0, protocol.MessageReport{
			MessageID: msg.ID, State: protocol.MessageReplied, Reply: "the test is fixed", DeliveredVia: protocol.ViaClaudeSocket,
		}),
	)
	if len(reply.Rejected) != 0 {
		t.Fatalf("rejected %+v", reply.Rejected)
	}
	got, _ := h.st.GetMessage(h.ctx(), msg.ID)
	if got.State != store.MsgReplied || *got.Reply != "the test is fixed" || *got.DeliveredVia != "claude_socket" {
		t.Errorf("message = %+v", got)
	}
	evs, _ := h.st.EventsOfType(h.ctx(), "message.report", 0, 10)
	if len(evs) != 2 || evs[1].SubjectKind != store.SubjectMessage || evs[1].SubjectID != msg.ID {
		t.Fatalf("events = %+v", evs)
	}
	for _, e := range evs {
		if _, ok := jsonFieldOK(t, e.Data, "reply"); ok {
			t.Errorf("a stored report holds the reply: %s", e.Data)
		}
	}
	if len(d.desired().Messages) != 0 {
		t.Error("a message that left queued stayed in desired state")
	}

	// A move the table does not allow is refused alone.
	bad := d.upload(d.event(protocol.EventMessageReport, "", 0, protocol.MessageReport{MessageID: msg.ID, State: protocol.MessageRefused}))
	if len(bad.Rejected) != 1 {
		t.Errorf("rejected = %+v", bad.Rejected)
	}
}

// What a daemon reports is about its own machine. Facts about another machine's lanes, launches and messages are
// refused, and the other machine's records do not move.
func TestAMachineCannotReportAboutAnotherMachinesRecords(t *testing.T) {
	h := newHarness(t)
	beta, alpha := h.joined("beta"), h.joined("alpha")
	foreign := alpha.mustBeat(report(), []protocol.SessionRow{h.row(200)}).Lanes[0].LaneID
	pending := h.launch(alpha, "codex")
	msg, _, err := h.st.CreateMessage(h.ctx(), store.NewMessage{
		Address: "lane:" + foreign, ToLaneID: foreign, FromKind: store.FromOwner, FromID: ownerLogin, SenderSeq: 1,
		Kind: store.MsgNotice, Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	beta.mustBeat(report(), nil)
	exit := 0
	reply := beta.upload(
		beta.event(protocol.EventSessionStopped, foreign, 1, protocol.SessionStopped{Mode: protocol.StopKill, EndReason: protocol.EndKilled, ExitCode: &exit}),
		beta.event(protocol.EventSessionProviderSessionBound, foreign, 1, protocol.ProviderSessionBound{Generation: 1, ProviderSessionID: "x", Method: protocol.BindFlag}),
		beta.event(protocol.EventSessionLaunchFailed, pending.LaneID, 1, protocol.LaunchFailed{LaunchID: *pending.LaunchID, Code: protocol.LaunchSpawnFailed}),
		beta.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, protocol.LaunchStarted{
			LaunchID: *pending.LaunchID, PID: 9, ProcessStartedAt: 9, TmuxSocket: "/s", TmuxTarget: "t:@1.%1", CWD: "/x",
		}),
		beta.event(protocol.EventMessageReport, "", 0, protocol.MessageReport{MessageID: msg.ID, State: protocol.MessageAtWorker}),
		beta.event(protocol.EventUsageSession, foreign, 1, protocol.UsageSession{Generation: 1, Source: protocol.UsageSourceTranscript}),
	)
	if len(reply.Rejected) != 6 {
		t.Fatalf("rejected = %+v", reply.Rejected)
	}
	if s, _ := h.st.GetSession(h.ctx(), foreign); s.State == store.StateEnded || s.ProviderSessionID == nil || *s.ProviderSessionID == "x" {
		t.Errorf("another machine's session changed: %+v", s)
	}
	if s, _ := h.st.GetSession(h.ctx(), pending.LaneID); s.State != store.StatePending {
		t.Errorf("another machine's launch changed: %s", s.State)
	}
	if got, _ := h.st.GetMessage(h.ctx(), msg.ID); got.State != store.MsgQueued {
		t.Errorf("another machine's message moved: %s", got.State)
	}
}

// A launch travels as desired state, atcd reports it started, and the item leaves desired state with it.
func TestALaunchRunsFromDesiredStateToStarted(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	pending := h.launch(d, "codex")

	state := d.desired()
	if !state.AcceptLaunches || len(state.Launches) != 1 {
		t.Fatalf("desired = %+v", state)
	}
	item := state.Launches[0]
	if item.LaneID != pending.LaneID || item.LaunchID != *pending.LaunchID || item.Generation != 1 || item.ExpiresAt != *pending.LaunchExpiresAt ||
		item.Provider != "codex" || item.Prompt != "do the work" || item.Project.CheckoutPath == "" {
		t.Errorf("launch item = %+v", item)
	}
	if err := item.Validate(); err != nil {
		t.Errorf("the item does not validate: %v", err)
	}
	if state.Rev < 1 {
		t.Errorf("rev = %d", state.Rev)
	}

	started := protocol.LaunchStarted{
		LaunchID: item.LaunchID, PID: 4242, ProcessStartedAt: h.nowMs(), TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true,
		TmuxTarget: "lab-x:@1.%1", CWD: item.Project.CheckoutPath, CLIVersion: "0.177.3", Warnings: []string{"fetch_failed"},
	}
	reply := d.upload(d.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, started))
	if len(reply.Rejected) != 0 {
		t.Fatalf("rejected %+v", reply.Rejected)
	}
	s, _ := h.st.GetSession(h.ctx(), pending.LaneID)
	if s.State != store.StateStarting || *s.PID != 4242 || *s.TmuxTarget != "lab-x:@1.%1" || !s.TmuxConsole || *s.CLIVersion != "0.177.3" ||
		!equalStrings(s.Warnings, []string{"fetch_failed"}) {
		t.Errorf("session = %+v", s)
	}
	if got := d.desired(); len(got.Launches) != 0 {
		t.Errorf("a started launch stayed in desired state: %+v", got.Launches)
	}
	if h.countEvents("session.launch_started") != 1 || h.countEvents("session.state_changed") != 1 {
		t.Errorf("events = %v", h.eventTypes())
	}
	// The row reports that follow carry the managed lane and move it on.
	row := h.row(4242)
	row.Kind, row.LaneID, row.Provider, row.ProcessStartedAt = protocol.KindManaged, protocol.NullString(pending.LaneID), "codex", started.ProcessStartedAt
	// A managed Codex session keeps the name its launch gave: discovery's title is Codex's thread name.
	named := *s.Title
	if named != "alpha-app-reader" {
		t.Fatalf("the launch's name = %q", named)
	}
	row.State, row.StateAt, row.Title = protocol.StateWorking, h.nowMs()+1, "the thread's title"
	reply = d.upload(d.event(protocol.EventSessionUpdated, pending.LaneID, 1, row))
	if s, _ = h.st.GetSession(h.ctx(), pending.LaneID); s.State != store.StateWorking || *s.Title != named || len(reply.Lanes) != 0 {
		t.Errorf("after the row: %s %v, assignments %+v, want the title %q", s.State, s.Title, reply.Lanes, named)
	}
}

// A managed Claude Code session takes the name its row reports, which is the launch's name or a /rename; an observed
// Codex session has no launch name and takes its thread's title.
func TestOnlyAManagedCodexSessionKeepsItsLaunchName(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	claude := h.launch(d, "claude")
	started := h.nowMs()
	d.upload(d.event(protocol.EventSessionLaunchStarted, claude.LaneID, 1, protocol.LaunchStarted{
		LaunchID: *claude.LaunchID, PID: 4343, ProcessStartedAt: started, TmuxSocket: "/s", TmuxTarget: "t:@1.%1", CWD: "/x",
	}))
	row := h.row(4343)
	row.Kind, row.LaneID, row.ProcessStartedAt = protocol.KindManaged, protocol.NullString(claude.LaneID), started
	row.State, row.StateAt, row.Title = protocol.StateWorking, h.nowMs()+1, "renamed by the worker"
	d.mustBeat(nil, []protocol.SessionRow{row})
	if s, _ := h.st.GetSession(h.ctx(), claude.LaneID); *s.Title != "renamed by the worker" {
		t.Errorf("a managed Claude session's title = %q", *s.Title)
	}

	observed := h.row(4444)
	observed.Provider, observed.Title = protocol.ProviderCodex, "thread one"
	d.mustBeat(nil, []protocol.SessionRow{observed})
	observed.Title, observed.StateAt = "thread two", h.nowMs()+2
	d.mustBeat(nil, []protocol.SessionRow{observed})
	found := false
	for _, s := range h.sessions(d.machineID) {
		if s.Kind == store.KindObserved && s.Provider == protocol.ProviderCodex {
			found = true
			if *s.Title != "thread two" {
				t.Errorf("an observed Codex session's title = %q", *s.Title)
			}
		}
	}
	if !found {
		t.Error("the observed Codex session was not stored")
	}
}

func TestAFailedLaunchEndsAndAnExpiredOneIsEndedByTheSweep(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	failing, expiring := h.launch(d, "codex"), h.launch(d, "claude")

	shot := 1
	reply := d.upload(d.event(protocol.EventSessionLaunchFailed, failing.LaneID, 1, protocol.LaunchFailed{
		LaunchID: *failing.LaunchID, Code: protocol.LaunchCLIMissing, Detail: "codex is not installed", ExitCode: &shot, ScreenTail: "command not found",
	}))
	if len(reply.Rejected) != 0 {
		t.Fatal(reply.Rejected)
	}
	if s, _ := h.st.GetSession(h.ctx(), failing.LaneID); s.State != store.StateEnded || *s.EndReason != store.EndLaunchFailed {
		t.Errorf("failed launch = %s %v", s.State, s.EndReason)
	}
	if left := d.desired().Launches; len(left) != 1 || left[0].LaneID != expiring.LaneID {
		t.Errorf("desired launches = %+v", left)
	}

	h.clock.Advance(11 * time.Minute)
	if err := h.con.Sweep(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if s, _ := h.st.GetSession(h.ctx(), expiring.LaneID); s.State != store.StateEnded || *s.EndReason != store.EndLaunchExpired {
		t.Errorf("expired launch = %s %v", s.State, s.EndReason)
	}
	evs, _ := h.st.EventsOfType(h.ctx(), "session.launch_failed", 0, 10)
	if len(evs) != 2 || evs[1].ActorKind != store.ActorSystem || jsonField(t, evs[1].Data, "code") != "launch_expired" {
		t.Errorf("launch_failed events = %+v", evs)
	}
}

// A daemon that saw the process of a launch before it reported the launch left a duplicate observed row; the
// launch takes the process, and the duplicate ends. The assignment that waited for the duplicate's lane is
// withdrawn with it: no answer names the lane, and the process is assigned the launch's lane alone.
func TestALaunchTakesTheProcessDiscoveryFoundFirst(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	pending := h.launch(d, "claude")
	row := h.row(5000)
	first := d.upload(d.event(protocol.EventSessionUpdated, "", 0, row)).Lanes
	if len(first) != 1 || first[0].Replaces != "" {
		t.Fatalf("the row with no lane is assigned one: %+v", first)
	}
	dup := first[0].LaneID

	reply := d.upload(d.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, protocol.LaunchStarted{
		LaunchID: *pending.LaunchID, PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: "lab-x:@1.%1", CWD: "/home/user/repo",
	}))
	if len(reply.Rejected) != 0 {
		t.Fatalf("rejected %+v", reply.Rejected)
	}
	if s, _ := h.st.GetSession(h.ctx(), pending.LaneID); s.State != store.StateStarting || *s.PID != row.PID {
		t.Errorf("launch = %+v", s)
	}
	if s, _ := h.st.GetSession(h.ctx(), dup); s.State != store.StateEnded || *s.EndReason != store.EndProcessGone {
		t.Errorf("duplicate = %s %v", s.State, s.EndReason)
	}
	if len(reply.Lanes) != 0 {
		t.Errorf("the reply that ended the duplicate still assigns %+v", reply.Lanes)
	}
	if beat := d.mustBeat(nil, nil); len(beat.Lanes) != 0 {
		t.Errorf("a heartbeat after the launch assigns %+v", beat.Lanes)
	}

	// The daemon has not taken a lane yet and reports the process with none: the process belongs to the launch's
	// lane now, and that is the only lane any answer names.
	for name, lanes := range map[string][]protocol.LaneAssignment{
		"upload":    d.upload(d.event(protocol.EventSessionUpdated, "", 0, row)).Lanes,
		"heartbeat": d.mustBeat(nil, []protocol.SessionRow{row}).Lanes,
		"plain":     d.mustBeat(nil, nil).Lanes,
	} {
		if len(lanes) != 1 || lanes[0].LaneID != pending.LaneID || lanes[0].PID != row.PID || lanes[0].Replaces != "" {
			t.Errorf("%s: assignments %+v, want the launch's lane %s alone", name, lanes, pending.LaneID)
		}
	}
	// A daemon still on the duplicate's lane (it took the assignment before the launch was reported) is pointed at
	// the launch's lane, never back at the duplicate.
	stale := row
	stale.LaneID = protocol.NullString(dup)
	if lanes := d.upload(d.event(protocol.EventSessionUpdated, dup, 1, stale)).Lanes; len(lanes) != 1 || lanes[0].LaneID != pending.LaneID {
		t.Errorf("a row of the ended duplicate is answered with %+v, want the launch's lane %s", lanes, pending.LaneID)
	}
	// The row of the launch's lane confirms it, and nothing is left to assign.
	managed := row
	managed.Kind, managed.LaneID = protocol.KindManaged, protocol.NullString(pending.LaneID)
	if lanes := d.upload(d.event(protocol.EventSessionUpdated, pending.LaneID, 1, managed)).Lanes; len(lanes) != 0 {
		t.Errorf("after the row of the launch's lane: %+v", lanes)
	}
}

// The same race in one batch: the row with no lane and the launch_started are applied one after the other, and the
// reply names no lane of the duplicate.
func TestALaunchStartedInTheBatchOfTheRowItDuplicatesLeavesNoAssignment(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	pending := h.launch(d, "claude")
	row := h.row(5001)

	reply := d.upload(
		d.event(protocol.EventSessionUpdated, "", 0, row),
		d.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, protocol.LaunchStarted{
			LaunchID: *pending.LaunchID, PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, TmuxSocket: "/tmp/tmux-1000/codeatc",
			TmuxConsole: true, TmuxTarget: "lab-x:@1.%1", CWD: "/home/user/repo",
		}),
	)
	if len(reply.Rejected) != 0 {
		t.Fatalf("rejected %+v", reply.Rejected)
	}
	if len(reply.Lanes) != 0 {
		t.Errorf("the reply assigns %+v", reply.Lanes)
	}
	if live := h.sessions(d.machineID); len(live) != 2 {
		t.Errorf("sessions = %d, want the launch and the ended duplicate", len(live))
	}
}

// The snapshot of a heartbeat can find the process first as well: the assignment it made for the duplicate is gone
// when the launch is reported, and the next snapshot assigns the launch's lane.
func TestALaunchTakesTheProcessASnapshotFoundFirst(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	pending := h.launch(d, "claude")
	row := h.row(5002)
	first := d.mustBeat(nil, []protocol.SessionRow{row}).Lanes
	if len(first) != 1 {
		t.Fatalf("assignments = %+v", first)
	}
	dup := first[0].LaneID

	d.upload(d.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, protocol.LaunchStarted{
		LaunchID: *pending.LaunchID, PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: "lab-x:@1.%1", CWD: "/home/user/repo",
	}))
	if s, _ := h.st.GetSession(h.ctx(), dup); s.State != store.StateEnded {
		t.Fatalf("duplicate = %s", s.State)
	}
	if lanes := d.mustBeat(nil, nil).Lanes; len(lanes) != 0 {
		t.Errorf("a heartbeat after the launch assigns %+v", lanes)
	}
	lanes := d.mustBeat(nil, []protocol.SessionRow{row}).Lanes
	if len(lanes) != 1 || lanes[0].LaneID != pending.LaneID {
		t.Errorf("the snapshot is answered with %+v, want the launch's lane %s alone", lanes, pending.LaneID)
	}
}

// A stop the owner asked for reaches the daemon in desired state, and leaves it when the daemon reports it ran.
func TestAStopRunsFromDesiredStateToStopped(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	lane := d.mustBeat(nil, []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID

	if _, _, err := h.st.RequestStop(h.ctx(), lane, store.StopRequest{Mode: store.StopGraceful, By: store.OwnerActor(ownerLogin)}); err == nil {
		t.Fatal("an observed session was stopped without confirmation")
	}
	if _, changed, err := h.st.RequestStop(h.ctx(), lane, store.StopRequest{Mode: store.StopKill, By: store.OwnerActor(ownerLogin), ObservedConfirmed: true}); err != nil || !changed {
		t.Fatalf("stop: %v %v", changed, err)
	}
	stops := d.desired().Stops
	if len(stops) != 1 {
		t.Fatalf("stops = %+v", stops)
	}
	got := stops[0]
	if got.LaneID != lane || got.Mode != "kill" || got.Kind != "observed" || !got.ObservedConfirmed || got.PID != 100 || got.TmuxTarget != "main:@1.%1" || got.Generation != 1 {
		t.Errorf("stop item = %+v", got)
	}

	exit := 0
	d.upload(d.event(protocol.EventSessionStopped, lane, 1, protocol.SessionStopped{Mode: protocol.StopKill, EndReason: protocol.EndKilled, ExitCode: &exit}))
	if s, _ := h.st.GetSession(h.ctx(), lane); s.State != store.StateEnded || *s.EndReason != store.EndKilled {
		t.Errorf("stopped session = %s %v", s.State, s.EndReason)
	}
	if left := d.desired().Stops; len(left) != 0 {
		t.Errorf("a done stop stayed: %+v", left)
	}
}

func TestProviderSessionAndWorktreeFacts(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	pending := h.launch(d, "codex")
	d.upload(d.event(protocol.EventSessionLaunchStarted, pending.LaneID, 1, protocol.LaunchStarted{
		LaunchID: *pending.LaunchID, PID: 77, ProcessStartedAt: 77, TmuxSocket: "/s", TmuxTarget: "t:@1.%1", CWD: "/x", WorktreePath: "/home/user/wt/x",
	}))
	reply := d.upload(
		d.event(protocol.EventSessionProviderSessionBound, pending.LaneID, 1, protocol.ProviderSessionBound{Generation: 1, ProviderSessionID: "thread-1", Method: protocol.BindWriterLock}),
		d.event(protocol.EventSessionWorktreeKept, pending.LaneID, 1, protocol.WorktreeKept{Path: "/home/user/wt/x", Reason: protocol.KeptUncommitted}),
		d.event(protocol.EventSessionUnbound, pending.LaneID, 1, protocol.SessionUnbound{Reason: protocol.UnboundAmbiguous, Candidates: []string{"a", "b"}}),
	)
	if len(reply.Rejected) != 0 {
		t.Fatal(reply.Rejected)
	}
	s, _ := h.st.GetSession(h.ctx(), pending.LaneID)
	if *s.ProviderSessionID != "thread-1" || s.WorktreeState != store.WorktreeKept {
		t.Errorf("session = %+v", s)
	}
	d.upload(d.event(protocol.EventSessionWorktreeRemoved, pending.LaneID, 1, protocol.WorktreeRemoved{Path: "/home/user/wt/x", BranchDeleted: true}))
	if s, _ = h.st.GetSession(h.ctx(), pending.LaneID); s.WorktreeState != store.WorktreeRemoved {
		t.Errorf("worktree = %s", s.WorktreeState)
	}
}

// Capacity decides accept_launches, so a change of it moves the revision, whether it arrives in a report or as
// an availability fact.
func TestACapacityChangeMovesTheRevision(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	rev := func() int64 { m, _ := h.st.GetMachine(h.ctx(), d.machineID); return m.DesiredRev }
	if !d.desired().AcceptLaunches {
		t.Fatal("a machine with capacity does not accept launches")
	}

	before := rev()
	low := report()
	low.Capacity = protocol.Capacity{Available: false, Reasons: []string{protocol.ReasonMemoryLow}}
	beat := d.mustBeat(low, nil)
	if beat.DesiredRev <= before || rev() != beat.DesiredRev || d.desired().AcceptLaunches {
		t.Errorf("revision %d -> %d, accept %v", before, beat.DesiredRev, d.desired().AcceptLaunches)
	}
	if same := d.mustBeat(low, nil); same.DesiredRev != beat.DesiredRev {
		t.Errorf("an unchanged report moved the revision: %d", same.DesiredRev)
	}

	d.upload(d.event(protocol.EventMachineAvailabilityChanged, "", 0, protocol.MachineAvailabilityChanged{Available: true, Reasons: []string{}}))
	if after := rev(); after <= beat.DesiredRev || !d.desired().AcceptLaunches {
		t.Errorf("availability fact: revision %d, accept %v", after, d.desired().AcceptLaunches)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
