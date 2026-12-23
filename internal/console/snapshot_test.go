package console_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The first snapshot of an observed session gives it a lane. The console returns the assignment in every
// heartbeat until a row of the daemon carries the lane.
func TestASnapshotRowWithNoLaneStartsAnObservedSessionAndGetsOne(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	row := h.row(100)

	beat := d.mustBeat(report(), []protocol.SessionRow{row})
	if len(beat.Lanes) != 1 {
		t.Fatalf("assignments = %+v", beat.Lanes)
	}
	lane := beat.Lanes[0]
	if lane.PID != row.PID || lane.ProcessStartedAt != row.ProcessStartedAt || lane.Generation != 1 || !protocol.ValidULID(lane.LaneID) {
		t.Errorf("assignment = %+v", lane)
	}
	sessions := h.sessions(d.machineID)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d", len(sessions))
	}
	s := sessions[0]
	if s.LaneID != lane.LaneID || s.Kind != store.KindObserved || s.Role != store.RoleDriven || s.State != store.StateIdle ||
		s.Provider != "claude" || *s.CWD != row.CWD || *s.TmuxTarget != row.TmuxTarget || *s.ProviderSessionID != row.ProviderSessionID ||
		*s.Title != "a session" || *s.PID != 100 || *s.ProcessStartedAt != row.ProcessStartedAt || s.StateAt != row.StateAt {
		t.Errorf("session = %+v", s)
	}
	gens, _ := h.st.ListGenerations(h.ctx(), s.LaneID)
	if len(gens) != 1 || gens[0].StartReason != store.StartDiscovered {
		t.Errorf("generations = %+v", gens)
	}

	// The same snapshot again, still without the lane: the same lane, no second session.
	again := d.mustBeat(nil, []protocol.SessionRow{row})
	if len(again.Lanes) != 1 || again.Lanes[0].LaneID != lane.LaneID || len(h.sessions(d.machineID)) != 1 {
		t.Errorf("second answer = %+v", again.Lanes)
	}
	// A heartbeat with no snapshot repeats the assignment until the daemon confirms it.
	if plain := d.mustBeat(nil, nil); len(plain.Lanes) != 1 || plain.Lanes[0].LaneID != lane.LaneID {
		t.Errorf("a heartbeat with no snapshot answered %+v", plain.Lanes)
	}

	// The row carries the lane now: the assignment is confirmed and goes away.
	row.LaneID = protocol.NullString(lane.LaneID)
	if confirmed := d.mustBeat(nil, []protocol.SessionRow{row}); len(confirmed.Lanes) != 0 {
		t.Errorf("a confirmed assignment came back: %+v", confirmed.Lanes)
	}
	if plain := d.mustBeat(nil, nil); len(plain.Lanes) != 0 {
		t.Errorf("a heartbeat after the confirmation answered %+v", plain.Lanes)
	}
	if types := h.eventTypes(); countOf(types, "session.discovered") != 1 {
		t.Errorf("events = %v: one discovery", types)
	}
}

// A snapshot of unchanged sessions writes nothing, and a changed row changes its session: the state with its
// event, the fields in place.
func TestASnapshotUpdatesWhatChangedAndNothingElse(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	row := h.row(100)
	lane := d.mustBeat(report(), []protocol.SessionRow{row}).Lanes[0]
	row.LaneID = protocol.NullString(lane.LaneID)
	before, _ := h.st.GetSession(h.ctx(), lane.LaneID)
	eventsBefore := len(h.eventTypes())

	h.clock.Advance(time.Minute)
	d.mustBeat(nil, []protocol.SessionRow{row})
	after, _ := h.st.GetSession(h.ctx(), lane.LaneID)
	if after.UpdatedAt != before.UpdatedAt || len(h.eventTypes()) != eventsBefore {
		t.Errorf("an unchanged snapshot wrote: updated_at %d -> %d, %d events -> %d", before.UpdatedAt, after.UpdatedAt, eventsBefore, len(h.eventTypes()))
	}

	working := row
	working.State, working.StateReason, working.StateAt = protocol.StateWorking, "turn_started", h.nowMs()
	working.Title, working.Branch, working.Subagents, working.LastActivityAt = "renamed", "main", 2, h.nowMs()
	working.Warnings = []string{"untested_version"}
	working.Messaging = &protocol.Messaging{SocketPath: "/tmp/cc-socks/100.sock", PeerProtocol: 1, PeerFeatures: []string{"queue"}}
	working.WorktreePath = "/home/user/development/.worktrees/repo/x"
	d.mustBeat(nil, []protocol.SessionRow{working})
	s, _ := h.st.GetSession(h.ctx(), lane.LaneID)
	if s.State != store.StateWorking || *s.StateReason != "turn_started" || *s.Title != "renamed" || *s.Branch != "main" || s.Subagents != 2 ||
		!slices.Equal(s.Warnings, []string{"untested_version"}) || s.WorktreeState != store.WorktreePresent || *s.WorktreePath != working.WorktreePath {
		t.Errorf("session = %+v", s)
	}
	if got := jsonField(t, s.Messaging, "socket_path"); got != "/tmp/cc-socks/100.sock" {
		t.Errorf("messaging = %s", s.Messaging)
	}
	if got := h.eventTypes(); countOf(got, "session.state_changed") != 1 || countOf(got, "session.activity") != 1 {
		t.Errorf("events = %v", got)
	}

	// Repeating it changes nothing more.
	h.clock.Advance(time.Minute)
	frozen, _ := h.st.GetSession(h.ctx(), lane.LaneID)
	d.mustBeat(nil, []protocol.SessionRow{working})
	if again, _ := h.st.GetSession(h.ctx(), lane.LaneID); again.UpdatedAt != frozen.UpdatedAt {
		t.Error("a repeated snapshot rewrote the session")
	}
}

// A snapshot has no place in the order of the journal: one that was built before a change and arrives after it
// must not move the lane back.
func TestAnOlderSnapshotDoesNotMoveALaneBackwards(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	row := h.row(100)
	lane := d.mustBeat(report(), []protocol.SessionRow{row}).Lanes[0]
	row.LaneID = protocol.NullString(lane.LaneID)

	working := row
	working.State, working.StateAt = protocol.StateWorking, row.StateAt+10_000
	working.ProviderSessionID = "after-clear"
	d.upload(d.event(protocol.EventSessionUpdated, lane.LaneID, 1, working))
	s, _ := h.st.GetSession(h.ctx(), lane.LaneID)
	if s.Generation != 2 || s.State != store.StateWorking {
		t.Fatalf("after the report: generation %d, state %s", s.Generation, s.State)
	}

	d.mustBeat(nil, []protocol.SessionRow{row}) // built before the report: idle, the old provider session
	s, _ = h.st.GetSession(h.ctx(), lane.LaneID)
	if s.Generation != 2 || s.State != store.StateWorking || *s.ProviderSessionID != "after-clear" {
		t.Errorf("an older snapshot moved the lane: generation %d, state %s, provider session %s", s.Generation, s.State, *s.ProviderSessionID)
	}
}

// Row reports go through the upload: they are applied and never stored, and the console writes the events they
// imply. A new provider session ID under the same process is a new generation.
func TestRowReportsAreAppliedAndNotStored(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	row := h.row(100)

	first := d.upload(d.event(protocol.EventSessionUpdated, "", 0, row))
	if first.HighWater != 1 || len(first.Rejected) != 0 || len(first.Lanes) != 1 {
		t.Fatalf("upload reply = %+v", first)
	}
	lane := first.Lanes[0].LaneID
	row.LaneID = protocol.NullString(lane)

	working := row
	working.State, working.StateReason, working.StateAt = protocol.StateWorking, "turn_started", h.nowMs()
	d.upload(d.event(protocol.EventSessionUpdated, lane, 1, working))
	cleared := working
	cleared.ProviderSessionID = "after-clear"
	reply := d.upload(d.event(protocol.EventSessionUpdated, lane, 1, cleared))
	if len(reply.Lanes) != 0 {
		t.Errorf("a row carrying its lane left an assignment: %+v", reply.Lanes)
	}

	s, _ := h.st.GetSession(h.ctx(), lane)
	if s.Generation != 2 || *s.ProviderSessionID != "after-clear" || s.State != store.StateWorking {
		t.Errorf("session = generation %d, provider %v, state %s", s.Generation, s.ProviderSessionID, s.State)
	}
	gens, _ := h.st.ListGenerations(h.ctx(), lane)
	if len(gens) != 2 || gens[1].StartReason != store.StartClear || gens[0].EndedAt == nil {
		t.Errorf("generations = %+v", gens)
	}
	types := h.eventTypes()
	for _, want := range []string{"session.discovered", "session.state_changed", "session.generation_started"} {
		if countOf(types, want) != 1 {
			t.Errorf("events = %v, want one %s", types, want)
		}
	}
	if countOf(types, "session.updated") != 0 {
		t.Errorf("a row report was stored: %v", types)
	}

	// The report with the lane in the envelope only.
	bare := cleared
	bare.LaneID = ""
	bare.Title = "named by the envelope"
	d.upload(d.event(protocol.EventSessionUpdated, lane, 2, bare))
	if s, _ := h.st.GetSession(h.ctx(), lane); *s.Title != "named by the envelope" {
		t.Errorf("title = %v", s.Title)
	}
}

func TestAnEndedReportEndsTheLaneAndTheProcessMayStartAgain(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	row := h.row(100)
	lane := d.upload(d.event(protocol.EventSessionUpdated, "", 0, row)).Lanes[0].LaneID
	row.LaneID = protocol.NullString(lane)

	exit := 137
	ended := protocol.SessionEnded{
		SessionRow:     func() protocol.SessionRow { r := row; r.State = protocol.StateEnded; r.StateAt = h.nowMs(); return r }(),
		SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndKilled, ExitCode: &exit, Signal: "SIGKILL"},
	}
	d.upload(d.event(protocol.EventSessionEnded, lane, 1, ended))
	s, _ := h.st.GetSession(h.ctx(), lane)
	if s.State != store.StateEnded || *s.EndReason != protocol.EndKilled || *s.StateSource != protocol.SourceRegistry {
		t.Fatalf("session = %+v", s)
	}
	evs, _ := h.st.EventsOfType(h.ctx(), "session.ended", 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "end_reason") != "killed" || jsonField(t, evs[0].Data, "signal") != "SIGKILL" || jsonField(t, evs[0].Data, "exit_code") != float64(137) {
		t.Errorf("session.ended events = %+v", evs)
	}
	if _, ok := jsonFieldOK(t, evs[0].Data, "cwd"); ok {
		t.Errorf("the stored end holds the row, which has no place in it: %s", evs[0].Data)
	}

	// A second end changes nothing, and a row of the dead lane starts a new session for the process: the
	// daemon is told the lane it has now.
	d.upload(d.event(protocol.EventSessionEnded, lane, 1, ended))
	if len(h.sessions(d.machineID)) != 1 || h.countEvents("session.ended") != 1 {
		t.Errorf("a second end changed something: %d sessions, %d ended events", len(h.sessions(d.machineID)), h.countEvents("session.ended"))
	}
	beat := d.mustBeat(nil, []protocol.SessionRow{row})
	if len(beat.Lanes) != 1 || beat.Lanes[0].LaneID == lane || len(h.sessions(d.machineID)) != 2 {
		t.Errorf("a row of an ended lane: assignments %+v, %d sessions", beat.Lanes, len(h.sessions(d.machineID)))
	}
}

// The snapshot is the whole truth about the live lanes: one that is absent from it has no process.
func TestALaneAbsentFromTheSnapshotEndsAsExited(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	one, two := h.row(100), h.row(101)
	lanes := d.mustBeat(report(), []protocol.SessionRow{one, two}).Lanes
	if len(lanes) != 2 {
		t.Fatalf("assignments = %+v", lanes)
	}
	laneOf := map[int]string{}
	for _, l := range lanes {
		laneOf[l.PID] = l.LaneID
	}
	one.LaneID = protocol.NullString(laneOf[100])

	// Within the grace the lane is spared: the snapshot may be older than its last change.
	d.mustBeat(nil, []protocol.SessionRow{one})
	if s, _ := h.st.GetSession(h.ctx(), laneOf[101]); s.State == store.StateEnded {
		t.Error("a lane that changed a moment ago was ended")
	}
	h.clock.Advance(time.Minute)
	d.mustBeat(nil, []protocol.SessionRow{one})
	gone, _ := h.st.GetSession(h.ctx(), laneOf[101])
	if gone.State != store.StateEnded || *gone.EndReason != protocol.EndExited {
		t.Errorf("absent lane = %s %v", gone.State, gone.EndReason)
	}
	if kept, _ := h.st.GetSession(h.ctx(), laneOf[100]); kept.State == store.StateEnded {
		t.Error("a lane in the snapshot ended")
	}
	// Ending the lane bumped the machine's revision, so a daemon that holds an older one reads desired state.
	if m, _ := h.st.GetMachine(h.ctx(), d.machineID); m.DesiredRev == 0 {
		t.Error("desired revision did not move")
	}
	if got := h.eventTypes(); countOf(got, "session.ended") != 1 {
		t.Errorf("events = %v", got)
	}
}

// A managed launch has no process until atcd reports it, so the snapshot does not list it and must not end it.
func TestAPendingLaunchSurvivesTheSnapshot(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	pending := h.launch(d, "codex")

	h.clock.Advance(time.Minute)
	d.mustBeat(nil, []protocol.SessionRow{})
	if s, _ := h.st.GetSession(h.ctx(), pending.LaneID); s.State != store.StatePending {
		t.Errorf("a pending launch became %s", s.State)
	}
	// Nor does a snapshot row for the managed lane move it before its launch_started is applied.
	row := h.row(300)
	row.Kind, row.LaneID, row.Provider = protocol.KindManaged, protocol.NullString(pending.LaneID), protocol.ProviderCodex
	d.mustBeat(nil, []protocol.SessionRow{row})
	if s, _ := h.st.GetSession(h.ctx(), pending.LaneID); s.State != store.StatePending || s.PID != nil {
		t.Errorf("a snapshot row moved a pending launch: %+v", s)
	}
}

// A managed lane the console never stored (its database was restored from a backup older than the launch) is
// adopted as an observed session of the process, and the daemon is told the lane, instead of being refused forever.
func TestAManagedLaneTheConsoleDoesNotKnowIsAdoptedAsObserved(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	lost := protocol.NewULID()
	row := h.row(400)
	row.Kind, row.LaneID = protocol.KindManaged, protocol.NullString(lost)

	beat := d.mustBeat(report(), []protocol.SessionRow{row})
	if len(beat.Lanes) != 1 || beat.Lanes[0].PID != 400 || beat.Lanes[0].LaneID == lost {
		t.Fatalf("assignments = %+v", beat.Lanes)
	}
	if beat.Lanes[0].Replaces != lost {
		t.Errorf("the assignment replaces %q, want the lane the console does not know, %s", beat.Lanes[0].Replaces, lost)
	}
	// The daemon has not taken the assignment yet and reports the lost lane again: the answer repeats the adoption,
	// for the same lane, and no second session starts.
	if repeat := d.mustBeat(nil, []protocol.SessionRow{row}); len(repeat.Lanes) != 1 || repeat.Lanes[0] != beat.Lanes[0] || len(h.sessions(d.machineID)) != 1 {
		t.Errorf("the adoption repeated as %+v, with %d sessions", repeat.Lanes, len(h.sessions(d.machineID)))
	}
	sessions := h.sessions(d.machineID)
	if len(sessions) != 1 || sessions[0].LaneID != beat.Lanes[0].LaneID || sessions[0].Kind != store.KindObserved {
		t.Fatalf("sessions = %+v", sessions)
	}
	if _, err := h.st.GetSession(h.ctx(), lost); err == nil {
		t.Error("the console stored the lane it did not know")
	}

	// The daemon reports under the new lane, as observed: one session, nothing assigned any more.
	row.Kind, row.LaneID = protocol.KindObserved, protocol.NullString(beat.Lanes[0].LaneID)
	if again := d.mustBeat(nil, []protocol.SessionRow{row}); len(again.Lanes) != 0 || len(h.sessions(d.machineID)) != 1 {
		t.Errorf("after the adoption: assignments %+v, %d sessions", again.Lanes, len(h.sessions(d.machineID)))
	}
}

// A lane belongs to its machine: a row that names another machine's lane is refused, the rest of the snapshot is
// applied, and the other machine's session is untouched.
func TestARowOfAnotherMachinesLaneIsRefusedAlone(t *testing.T) {
	h := newHarness(t)
	beta, alpha := h.joined("beta"), h.joined("alpha")
	foreign := alpha.mustBeat(report(), []protocol.SessionRow{h.row(200)}).Lanes[0]

	hijack := h.row(201)
	hijack.LaneID = protocol.NullString(foreign.LaneID)
	hijack.Title = "stolen"
	fine := h.row(202)
	beat := beta.mustBeat(report(), []protocol.SessionRow{hijack, fine})
	if len(beat.Lanes) != 1 || beat.Lanes[0].PID != 202 {
		t.Errorf("assignments = %+v", beat.Lanes)
	}
	if s, _ := h.st.GetSession(h.ctx(), foreign.LaneID); *s.Title == "stolen" || s.MachineID != alpha.machineID {
		t.Errorf("another machine's session changed: %+v", s)
	}
	reply := beta.upload(beta.event(protocol.EventSessionUpdated, foreign.LaneID, 1, hijack))
	if len(reply.Rejected) != 1 || reply.Rejected[0].Status != protocol.UploadInvalid {
		t.Errorf("rejections = %+v", reply.Rejected)
	}
	if s, _ := h.st.GetSession(h.ctx(), foreign.LaneID); *s.Title == "stolen" {
		t.Error("an uploaded row changed another machine's session")
	}
}

// A heartbeat is the proof of life. A report or a row that a newer daemon wrote in a way this console does not read
// is dropped and said so, and never turns the heartbeat into a refusal that would make the machine unreachable.
func TestAHeartbeatSurvivesAReportOrARowItCannotRead(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	stored, _ := h.st.GetMachine(h.ctx(), d.machineID)

	strange := report()
	strange.Machine.MemoryPressure = "dire"
	badRow := h.row(100)
	badRow.Kind = "hovering"
	fine := h.row(101)
	h.clock.Advance(5 * time.Second)
	beat := d.mustBeat(strange, []protocol.SessionRow{badRow, fine})
	if !strings.Contains(beat.ReportError, "memory_pressure") {
		t.Errorf("report_error = %q", beat.ReportError)
	}
	m, _ := h.st.GetMachine(h.ctx(), d.machineID)
	if *m.LastBeatAt != h.nowMs() || !m.Reachable || string(m.LastReport) != string(stored.LastReport) {
		t.Errorf("machine = %+v: alive, with the report it had", m)
	}
	if len(beat.Lanes) != 1 || beat.Lanes[0].PID != 101 || len(h.sessions(d.machineID)) != 1 {
		t.Errorf("assignments %+v, %d sessions: the good row only", beat.Lanes, len(h.sessions(d.machineID)))
	}
	// The row that could not be read is not a row that is gone: its lane is not ended for being absent.
	bad := h.row(102)
	lane := d.mustBeat(nil, []protocol.SessionRow{bad}).Lanes[0].LaneID
	bad.LaneID, bad.Kind = protocol.NullString(lane), "hovering"
	h.clock.Advance(time.Minute)
	d.mustBeat(nil, []protocol.SessionRow{bad})
	if s, _ := h.st.GetSession(h.ctx(), lane); s.State == store.StateEnded {
		t.Error("a lane whose row could not be read was ended as absent")
	}

	// A heartbeat that is wrong in its own fields is still refused.
	_, err := d.client.Heartbeat(h.ctx(), protocol.HeartbeatRequest{Epoch: d.epoch, Protocol: 1, Nonce: "not-a-ulid"})
	refusedWith(t, err, protocol.CodeInvalid)
}

func countOf(list []string, want string) int {
	n := 0
	for _, s := range list {
		if s == want {
			n++
		}
	}
	return n
}
