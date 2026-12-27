package store_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

type idleRig struct {
	*fixture
	project store.Project
	coord   store.Session
	worker  store.Session
}

func newIdleRig(t *testing.T) *idleRig {
	t.Helper()
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p := f.project(t, "example")
	if _, err := f.SetAutonomy(f.ctx, p.ID, store.AutonomyAutonomous, owner); err != nil {
		t.Fatal(err)
	}
	c := f.started(t, m.ID, p.ID, 1)
	if _, err := f.SetSessionRole(f.ctx, c.LaneID, store.RoleCoordinator, p.ID, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCoordinatorLane(f.ctx, p.ID, c.LaneID); err != nil {
		t.Fatal(err)
	}
	w, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{LaunchID: f.NewID(), MachineID: m.ID, ProjectID: p.ID,
		Provider: store.ProviderCodex, Role: store.RoleWorker, CoordinatorLaneID: c.LaneID,
		Spec: json.RawMessage(`{"prompt":"work"}`), RequestedBy: store.SessionActor(c.LaneID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.ApplyLaunchStarted(f.ctx, store.LaunchStarted{LaunchID: *w.LaunchID, PID: 2, ProcessStartedAt: f.ms()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.SetSessionState(f.ctx, w.LaneID, store.StateChange{To: store.StateIdle}); err != nil {
		t.Fatal(err)
	}
	return &idleRig{fixture: f, project: p, coord: c, worker: w}
}

func (r *idleRig) tick(t *testing.T) {
	t.Helper()
	if _, err := r.SuperviseIdleWorkers(r.ctx); err != nil {
		t.Fatal(err)
	}
}

func (r *idleRig) warning(t *testing.T) store.Message {
	t.Helper()
	msgs, err := r.ListOpenMessages(r.ctx, r.coord.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Body, "five-minute grace") {
			if m.NoticeKind != store.NoticeAcknowledgement {
				t.Fatalf("warning kind = %q", m.NoticeKind)
			}
			return m
		}
	}
	t.Fatalf("no warning in %v", msgs)
	return store.Message{}
}

func (r *idleRig) admit(t *testing.T, m store.Message) {
	t.Helper()
	for _, state := range []string{store.MsgAtWorker, store.MsgAdmitted} {
		if _, _, err := r.TransitionMessage(r.ctx, m.ID, state, store.Transition{Actor: store.SystemActor}); err != nil {
			t.Fatal(err)
		}
	}
	r.tick(t)
}

func (r *idleRig) stopped(t *testing.T, want bool) {
	t.Helper()
	s, err := r.GetSession(r.ctx, r.worker.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if (s.StopRequestedAt != nil) != want {
		t.Fatalf("stop requested = %v, want %v", s.StopRequestedAt, want)
	}
	if want && (s.StopMode == nil || *s.StopMode != store.StopGraceful) {
		t.Fatal("stop was not graceful")
	}
}

func TestIdleWorkerWarningAndGrace(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30*time.Minute - time.Millisecond)
	r.tick(t)
	msgs, _ := r.ListOpenMessages(r.ctx, r.coord.LaneID)
	if len(msgs) != 0 {
		t.Fatal("warned before timeout")
	}
	r.clock.Advance(time.Millisecond)
	r.tick(t)
	warning := r.warning(t)
	r.clock.Advance(time.Hour)
	r.tick(t)
	r.stopped(t, false) // Grace does not run while warning is queued.
	r.admit(t, warning)
	r.clock.Advance(store.IdleWorkerGrace - time.Millisecond)
	r.tick(t)
	r.stopped(t, false)
	r.clock.Advance(time.Millisecond)
	r.tick(t)
	r.stopped(t, true)
	r.tick(t)
	if r.countEvents(t, "session.stop_requested") != 1 {
		t.Fatal("duplicate stop")
	}
}

func TestIdleWorkerCoordinatorReplyDefers(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	warning := r.warning(t)
	if !strings.Contains(warning.Body, "atc send --reply "+warning.ID+` "<reason>"`) || strings.Contains(warning.Body, "--to owner") {
		t.Fatalf("the warning does not ask for a reply to the console: %s", warning.Body)
	}
	r.admit(t, warning)
	reply, _, err := r.CreateMessage(r.ctx, store.NewMessage{FromKind: store.FromSession, FromID: r.coord.LaneID,
		SenderSeq: 1, Kind: store.MsgAnswer, Address: protocol.AddressConsole, ReplyTo: warning.ID, Body: "Waiting for CI."})
	if err != nil {
		t.Fatal(err)
	}
	if inbox, err := r.ListInbox(r.ctx, 100); err != nil || len(inbox) != 0 {
		t.Fatalf("the inbox holds the reply to the console: %+v, %v", inbox, err)
	}
	if n, err := r.CountInboxUnread(r.ctx); err != nil || n != 0 {
		t.Fatalf("unread = %d, %v; a reply to the console is no message of the inbox", n, err)
	}
	if thread, err := r.ListThread(r.ctx, warning.ThreadID); err != nil || len(thread) != 2 || thread[1].ID != reply.ID {
		t.Fatalf("the warning's thread = %+v, %v; want the warning and the reply", thread, err)
	}
	r.clock.Advance(store.IdleWorkerGrace)
	r.tick(t)
	r.stopped(t, false)
	r.clock.Advance(30*time.Minute - time.Millisecond)
	r.tick(t)
	r.stopped(t, false)
	r.clock.Advance(time.Millisecond)
	r.tick(t)
	if r.warning(t).ID == warning.ID {
		t.Fatal("warning was not renewed")
	}
}

// A keep is one more idle interval, however often the coordinator says it: a second reply in the thread of an
// answered warning moves nothing, and the next warning comes one interval after the first keep.
func TestIdleWorkerRepeatedKeepsExtendOnce(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	warning := r.warning(t)
	r.admit(t, warning)
	keep := func(seq int64, body string) {
		t.Helper()
		if _, _, err := r.CreateMessage(r.ctx, store.NewMessage{FromKind: store.FromSession, FromID: r.coord.LaneID,
			SenderSeq: seq, Kind: store.MsgAnswer, Address: protocol.AddressConsole, ReplyTo: warning.ID, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	keep(1, "Waiting for CI.")
	keep(2, "Still waiting for CI.")
	r.tick(t)
	r.clock.Advance(20 * time.Minute)
	keep(3, "CI is slow today.")
	r.tick(t)
	r.clock.Advance(10*time.Minute - time.Millisecond)
	r.tick(t)
	if msgs, _ := r.ListOpenMessages(r.ctx, r.coord.LaneID); len(msgs) != 0 {
		t.Fatalf("warned again before one interval after the keep: %+v", msgs)
	}
	r.clock.Advance(time.Millisecond)
	r.tick(t)
	if again := r.warning(t); again.ID == warning.ID || again.ThreadID == warning.ThreadID {
		t.Fatal("the later replies extended the keep: no new warning one interval after the first")
	}
	r.stopped(t, false)
}

func TestIdleWorkerExemptionsAndCancellation(t *testing.T) {
	for _, scenario := range []string{"working", "waiting_for_input", "pending message", "standing", "driven", "coordinator", "replaced coordinator", "off", "paused", "manual", "hands off", "ended coordinator"} {
		t.Run(scenario, func(t *testing.T) {
			r := newIdleRig(t)
			r.tick(t)
			r.clock.Advance(30 * time.Minute)
			r.tick(t)
			r.admit(t, r.warning(t))
			var err error
			switch scenario {
			case "working", "waiting_for_input":
				_, _, err = r.SetSessionState(r.ctx, r.worker.LaneID, store.StateChange{To: scenario})
			case "pending message":
				_, _, err = r.CreateMessage(r.ctx, store.NewMessage{FromKind: store.FromSession, FromID: r.coord.LaneID,
					SenderSeq: 1, Kind: store.MsgInstruction, Address: "lane:" + r.worker.LaneID, ToLaneID: r.worker.LaneID, Body: "Next task."})
			case "standing":
				role := r.role(t, r.project, "planner", "standing")
				_, err = r.SetSessionRole(r.ctx, r.worker.LaneID, role.Slug, r.project.ID, store.SystemActor)
			case "driven", "coordinator":
				_, err = r.SetSessionRole(r.ctx, r.worker.LaneID, scenario, r.project.ID, store.SystemActor)
			case "replaced coordinator":
				// Replacing the current coordinator makes the previous coordinator's worker ineligible.
				replacement := r.started(t, r.coord.MachineID, r.project.ID, 3)
				err = r.SetCoordinatorLane(r.ctx, r.project.ID, replacement.LaneID)
			case "off":
				_, err = r.UpdateProject(r.ctx, r.project.ID, store.ProjectUpdate{StopIdleWorkersAfterMinutes: ptr(0)}, owner)
			case "paused":
				_, err = r.SetPaused(r.ctx, r.project.ID, true, owner)
			case "manual":
				_, err = r.SetAutonomy(r.ctx, r.project.ID, store.AutonomyManual, owner)
			case "hands off":
				err = r.SetHandsOff(r.ctx, true, owner)
			case "ended coordinator":
				_, _, err = r.EndSession(r.ctx, r.coord.LaneID, store.EndParams{Reason: store.EndExited})
			}
			if err != nil {
				t.Fatal(err)
			}
			r.clock.Advance(store.IdleWorkerGrace)
			r.tick(t)
			r.stopped(t, false)
		})
	}
}

func TestIdleWorkerSetting(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "example")
	if p.StopIdleWorkersAfterMinutes != 30 {
		t.Fatal("default is not 30 minutes")
	}
	for _, value := range []int{0, 45, 10080} {
		got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StopIdleWorkersAfterMinutes: &value}, owner)
		if err != nil || got.StopIdleWorkersAfterMinutes != value {
			t.Fatalf("setting %d: %v", value, err)
		}
	}
	for _, value := range []int{-1, 10081} {
		if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StopIdleWorkersAfterMinutes: &value}, owner); err == nil {
			t.Fatalf("accepted %d", value)
		}
	}
}

func TestIdleWorkerForeignReplyCannotDefer(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	warning := r.warning(t)
	r.admit(t, warning)
	_, _, err := r.CreateMessage(r.ctx, store.NewMessage{FromKind: store.FromSession, FromID: r.worker.LaneID,
		SenderSeq: 1, Kind: store.MsgAnswer, Address: "owner", ReplyTo: warning.ID, Body: "Keep me."})
	if err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(store.IdleWorkerGrace)
	r.tick(t)
	// The foreign reply changes the parent to replied. It must not suppress the stop.
	r.stopped(t, true)
}

func TestIdleWorkerWorkingResetsInterval(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(29 * time.Minute)
	if _, _, err := r.SetSessionState(r.ctx, r.worker.LaneID, store.StateChange{To: store.StateWorking}); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	r.clock.Advance(time.Minute)
	if _, _, err := r.SetSessionState(r.ctx, r.worker.LaneID, store.StateChange{To: store.StateIdle}); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	r.clock.Advance(29 * time.Minute)
	r.tick(t)
	msgs, _ := r.ListOpenMessages(r.ctx, r.coord.LaneID)
	if len(msgs) != 0 {
		t.Fatal("working did not reset interval")
	}
	r.clock.Advance(time.Minute)
	r.tick(t)
	r.warning(t)
}

func TestIdleWorkerWarningSurvivesStoreReopen(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	warning := r.warning(t)
	r.admit(t, warning)
	url := r.DatabaseURL()
	r.Close()
	reopened, err := store.Open(r.ctx, url, store.WithClock(r.clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	r.Store = reopened
	r.clock.Advance(store.IdleWorkerGrace)
	if _, err := reopened.SuperviseIdleWorkers(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.stopped(t, true)
	if r.countEvents(t, "session.stop_requested") != 1 {
		t.Fatal("lost persisted warning")
	}
}

func TestIdleWorkerSettingChangeCancelsGrace(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	old := r.warning(t)
	r.admit(t, old)
	if _, err := r.UpdateProject(r.ctx, r.project.ID, store.ProjectUpdate{StopIdleWorkersAfterMinutes: ptr(60)}, owner); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	r.clock.Advance(store.IdleWorkerGrace)
	r.tick(t)
	r.stopped(t, false)
	r.clock.Advance(55 * time.Minute)
	r.tick(t)
	if r.warning(t).ID == old.ID {
		t.Fatal("timeout change did not start a fresh interval")
	}
}

func TestIdleWorkerCoordinatorGenerationResetsWarning(t *testing.T) {
	r := newIdleRig(t)
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	old := r.warning(t)
	r.admit(t, old)
	if _, err := r.StartGeneration(r.ctx, r.coord.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "next-conversation"}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(store.IdleWorkerGrace)
	r.tick(t)
	r.stopped(t, false)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	if r.warning(t).ID == old.ID {
		t.Fatal("coordinator generation kept old warning")
	}
}

func TestIdleWorkerOnDemandRoleIsEligible(t *testing.T) {
	r := newIdleRig(t)
	role := r.role(t, r.project, "reviewer", "on_demand")
	if _, err := r.SetSessionRole(r.ctx, r.worker.LaneID, role.Slug, r.project.ID, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	r.clock.Advance(30 * time.Minute)
	r.tick(t)
	r.admit(t, r.warning(t))
	r.clock.Advance(store.IdleWorkerGrace)
	r.tick(t)
	r.stopped(t, true)
}

func TestIdleWorkerOwnerLaunchIsExcluded(t *testing.T) {
	r := newIdleRig(t)
	if _, _, err := r.SetSessionState(r.ctx, r.worker.LaneID, store.StateChange{To: store.StateWorking}); err != nil {
		t.Fatal(err)
	}
	r.worker = r.started(t, r.coord.MachineID, r.project.ID, 3)
	if _, _, err := r.SetSessionState(r.ctx, r.worker.LaneID, store.StateChange{To: store.StateIdle}); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	r.clock.Advance(time.Hour)
	r.tick(t)
	r.stopped(t, false)
	msgs, err := r.ListOpenMessages(r.ctx, r.coord.LaneID)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("owner launch produced warning: %v, %v", msgs, err)
	}
}
