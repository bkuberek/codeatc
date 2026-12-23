package integration

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The console assigns the lane of an observed session, and atcd learns it from an answer. These tests make
// that exchange fail the two ways the worker protocol says it can, and look at what each side does.

func TestTheConsoleAssignsTheSameLanesAgainToALabdThatNeverHeardThem(t *testing.T) {
	s := newScene(t)
	// Every answer reaches atcd without its lane assignments, as when the connection drops after the console
	// committed them.
	run := s.startLabd(func(l *recordingLink) { l.loseLanes.Store(true) })
	lanes := s.lanes()
	eventually(t, "the console to repeat its assignments", func() bool { return len(run.link.assignments()) >= 3 })
	for pid, lane := range lanes {
		// A fact names its lane, so none can go out while atcd does not know it.
		if got := s.owner.events(protocol.EventSessionProviderSessionBound, lane); len(got) != 0 {
			t.Fatalf("process %d: a fact went out under lane %s before atcd had heard of it", pid, lane)
		}
	}

	// The console restarts and forgets the assignments that waited for atcd. The rows of atcd still name no lane,
	// and so the console finds the lane of each process in its tables and assigns that one again.
	s.console.Stop()
	s.owner.client.CloseIdleConnections()
	s.console.Start()
	run.link.loseLanes.Store(false)
	s.bound(lanes)

	views := byPID(s.owner.sessions())
	if len(views) != 3 {
		t.Fatalf("the console knows %d sessions, want the 3 of the machine: a forgotten assignment must not make a second lane", len(views))
	}
	for pid, lane := range lanes {
		if views[pid].LaneID != lane || views[pid].State == protocol.StateEnded {
			t.Errorf("process %d is lane %s (%s), and was lane %s", pid, views[pid].LaneID, views[pid].State, lane)
		}
	}
}

func TestALaneThatTheConsoleEndedInErrorComesBackWithANewLaneThatLabdTakes(t *testing.T) {
	s := newScene(t)
	run := s.startLabd()
	lanes := s.lanes()
	s.bound(lanes)
	pid := s.working.agent.proc.PID
	old := lanes[pid]

	// A snapshot that lacks a session that runs: the console takes it for ended, as the protocol says it must.
	run.link.hide.Store(int64(pid))
	eventually(t, "the console to end the lane the snapshot lacks", func() bool {
		return byPID(s.owner.sessions())[pid].State == protocol.StateEnded
	})
	ended := byPID(s.owner.sessions())[pid]
	if ended.LaneID != old || deref(ended.EndReason) != protocol.EndExited {
		t.Fatalf("the session ended as lane %s for %q, want lane %s for %q", ended.LaneID, deref(ended.EndReason), old, protocol.EndExited)
	}

	// The next snapshot lists it again. A lane that ended never comes back: the process gets a new one, and atcd
	// takes it, and reports the session under it from then on.
	run.link.hide.Store(0)
	var fresh string
	eventually(t, "the console to give the process a new lane", func() bool {
		for _, view := range s.owner.sessions() {
			if view.PID != nil && *view.PID == pid && view.State != protocol.StateEnded {
				fresh = view.LaneID
				return true
			}
		}
		return false
	})
	if fresh == old {
		t.Fatalf("the process has the lane %s that ended", old)
	}
	eventually(t, "atcd to take the new lane and report the session under it", func() bool {
		return len(s.owner.events(protocol.EventSessionProviderSessionBound, fresh)) > 0
	})
	for other, lane := range lanes {
		if other != pid && byPID(s.owner.sessions())[other].LaneID != lane {
			t.Errorf("the lane of process %d changed from %s", other, lane)
		}
	}
	if status, err := s.status(); err != nil || status.Sessions != 3 {
		t.Errorf("status = %+v, %v", status, err)
	}
}
