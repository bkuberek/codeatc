package localsock_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/localsock"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// table is a process table of a test: pid to its record.
type table map[int]localsock.ProcInfo

func (t table) Read(pid int) (localsock.ProcInfo, error) {
	if info, ok := t[pid]; ok {
		return info, nil
	}
	return localsock.ProcInfo{}, fmt.Errorf("read process %d: %w", pid, localsock.ErrNoProcess)
}

func row(pid int, startedAt int64, state string) protocol.SessionRow {
	return protocol.SessionRow{
		LaneID: protocol.NullString(protocol.NewULID()), Generation: 1, Provider: protocol.ProviderCodex, Kind: protocol.KindObserved,
		PID: pid, ProcessStartedAt: startedAt, State: state, StateAt: 1,
	}
}

func TestResolverWalksUpToTheSession(t *testing.T) {
	procs := table{
		400: {PID: 400, PPID: 300, StartedAtMs: 4_000},
		300: {PID: 300, PPID: 200, StartedAtMs: 3_000},
		200: {PID: 200, PPID: 100, StartedAtMs: 2_000, HasTTY: true},
		100: {PID: 100, PPID: 1, StartedAtMs: 1_000},
	}
	session := row(200, 2_500, protocol.StateWorking) // 500 ms apart: one reading is whole seconds
	r := &localsock.Resolver{Procs: procs, Sessions: func() []protocol.SessionRow { return []protocol.SessionRow{session} }}

	got := r.Resolve(localsock.Peer{PID: 400})
	if got.Kind != localapi.CallerSession || got.LaneID != string(session.LaneID) || got.SessionPID != 200 || got.Provider != protocol.ProviderCodex {
		t.Fatalf("caller = %+v, want the session at pid 200", got)
	}
	if got.PID != 400 {
		t.Fatalf("the caller's own PID is %d, want the peer's 400", got.PID)
	}
}

func TestResolverNeverTakesAReusedPIDForTheSession(t *testing.T) {
	procs := table{
		400: {PID: 400, PPID: 200, StartedAtMs: 900_000},
		200: {PID: 200, PPID: 1, StartedAtMs: 800_000}, // a new process on the session's old PID
	}
	old := row(200, 2_000, protocol.StateWorking)
	r := &localsock.Resolver{Procs: procs, Sessions: func() []protocol.SessionRow { return []protocol.SessionRow{old} }}
	if got := r.Resolve(localsock.Peer{PID: 400}); got.Kind != localapi.CallerRefused {
		t.Fatalf("a process that reuses a session's PID resolved as %+v", got)
	}
}

func TestResolverIgnoresEndedSessions(t *testing.T) {
	procs := table{400: {PID: 400, PPID: 200, StartedAtMs: 1}, 200: {PID: 200, PPID: 1, StartedAtMs: 1_000}}
	ended := row(200, 1_000, protocol.StateEnded)
	r := &localsock.Resolver{Procs: procs, Sessions: func() []protocol.SessionRow { return []protocol.SessionRow{ended} }}
	if got := r.Resolve(localsock.Peer{PID: 400}); got.Kind != localapi.CallerRefused {
		t.Fatalf("an ended session resolved as %+v", got)
	}
}

func TestResolverKeepsASessionWithoutALaneASession(t *testing.T) {
	procs := table{
		400: {PID: 400, PPID: 200, StartedAtMs: 1, HasTTY: true},
		200: {PID: 200, PPID: 1, StartedAtMs: 1_000, HasTTY: true},
	}
	unassigned := row(200, 1_000, protocol.StateIdle)
	unassigned.LaneID = ""
	r := &localsock.Resolver{Procs: procs, Sessions: func() []protocol.SessionRow { return []protocol.SessionRow{unassigned} }}
	got := r.Resolve(localsock.Peer{PID: 400})
	if got.Kind != localapi.CallerSession || got.LaneID != "" || got.Reason == "" {
		t.Fatalf("a session with no lane yet resolved as %+v: it is never the owner, though it has a terminal", got)
	}
}

func TestResolverOwnerIsAProcessWithATerminal(t *testing.T) {
	procs := table{
		400: {PID: 400, PPID: 300, StartedAtMs: 4, HasTTY: true, SID: 300},
		300: {PID: 300, PPID: 1, StartedAtMs: 3, HasTTY: true, SID: 300},
	}
	r := &localsock.Resolver{Procs: procs}
	if got := r.Resolve(localsock.Peer{PID: 400}); got.Kind != localapi.CallerOwner {
		t.Fatalf("an interactive process resolved as %+v", got)
	}
	procs[400] = localsock.ProcInfo{PID: 400, PPID: 300, StartedAtMs: 4}
	got := r.Resolve(localsock.Peer{PID: 400})
	if got.Kind != localapi.CallerRefused || got.Reason == "" {
		t.Fatalf("a process with no terminal resolved as %+v", got)
	}
}

func TestResolverRefusesAGoneProcess(t *testing.T) {
	r := &localsock.Resolver{Procs: table{}}
	if got := r.Resolve(localsock.Peer{PID: 999}); got.Kind != localapi.CallerRefused {
		t.Fatalf("a process that is gone resolved as %+v", got)
	}
}

func TestResolverStopsOnACycleAndOnDepth(t *testing.T) {
	cycle := table{
		10: {PID: 10, PPID: 20, StartedAtMs: 1},
		20: {PID: 20, PPID: 10, StartedAtMs: 1},
	}
	r := &localsock.Resolver{Procs: cycle}
	if got := r.Resolve(localsock.Peer{PID: 10}); got.Kind != localapi.CallerRefused {
		t.Fatalf("a cycle resolved as %+v", got)
	}

	deep := table{}
	for pid := 100; pid > 1; pid-- {
		deep[pid] = localsock.ProcInfo{PID: pid, PPID: pid - 1, StartedAtMs: int64(pid)}
	}
	// The session sits 99 levels above the peer, past the limit of 64.
	far := row(2, 2, protocol.StateIdle)
	r = &localsock.Resolver{Procs: deep, Sessions: func() []protocol.SessionRow { return []protocol.SessionRow{far} }, StartTolerance: time.Second}
	if got := r.Resolve(localsock.Peer{PID: 100}); got.Kind == localapi.CallerSession {
		t.Fatal("the walk went past its depth limit")
	}
	r.MaxDepth = 200
	if got := r.Resolve(localsock.Peer{PID: 100}); got.Kind != localapi.CallerSession {
		t.Fatalf("with a deeper limit the session at the top is found: %+v", got)
	}
}

func TestResolverOwnerNeedsTheLeaderOfItsTerminalAmongItsAncestors(t *testing.T) {
	// 300 is an interactive shell, the leader of terminal session 300; 400 is a command it runs.
	procs := table{
		400: {PID: 400, PPID: 300, StartedAtMs: 4, HasTTY: true, SID: 300},
		300: {PID: 300, PPID: 1, StartedAtMs: 3, HasTTY: true, SID: 300},
	}
	r := &localsock.Resolver{Procs: procs}
	if got := r.Resolve(localsock.Peer{PID: 400}); got.Kind != localapi.CallerOwner {
		t.Fatalf("a command of an interactive shell resolved as %+v, want the owner", got)
	}
	// A process that is its own session leader, as a command run with a new terminal is.
	procs[500] = localsock.ProcInfo{PID: 500, PPID: 1, StartedAtMs: 5, HasTTY: true, SID: 500}
	if got := r.Resolve(localsock.Peer{PID: 500}); got.Kind != localapi.CallerOwner {
		t.Fatalf("a session leader with a terminal resolved as %+v, want the owner", got)
	}
	// The owner suspended a session started from the shell and runs a command beside it: the session shares the
	// terminal session, but the shell is the command's parent, so the command is still the owner.
	procs[350] = localsock.ProcInfo{PID: 350, PPID: 300, StartedAtMs: 35, HasTTY: true, SID: 300}
	r.Sessions = func() []protocol.SessionRow { return []protocol.SessionRow{row(350, 35, protocol.StateIdle)} }
	if got := r.Resolve(localsock.Peer{PID: 400}); got.Kind != localapi.CallerOwner {
		t.Fatalf("a command beside a session in the owner's shell resolved as %+v, want the owner", got)
	}
}

func TestResolverMapsADoubleForkedChildToTheSessionOfItsTerminal(t *testing.T) {
	// The session 200 runs in terminal session 100 (a pane's shell); 600 is its descendant that a double fork
	// re-parented to a subreaper (50), keeping the terminal and the session ID.
	procs := table{
		600: {PID: 600, PPID: 50, StartedAtMs: 6_000, HasTTY: true, SID: 100},
		50:  {PID: 50, PPID: 1, StartedAtMs: 1},
		200: {PID: 200, PPID: 100, StartedAtMs: 2_000, HasTTY: true, SID: 100},
		100: {PID: 100, PPID: 1, StartedAtMs: 1_000, HasTTY: true, SID: 100},
	}
	session := row(200, 2_000, protocol.StateWorking)
	rows := []protocol.SessionRow{session}
	r := &localsock.Resolver{Procs: procs, Sessions: func() []protocol.SessionRow { return rows }}
	got := r.Resolve(localsock.Peer{PID: 600})
	if got.Kind != localapi.CallerSession || got.LaneID != string(session.LaneID) || got.SessionPID != 200 || got.PID != 600 {
		t.Fatalf("a double-forked child of a session resolved as %+v, want the session at pid 200", got)
	}

	refused := func(what string, rows []protocol.SessionRow) {
		t.Helper()
		r.Sessions = func() []protocol.SessionRow { return rows }
		if got := r.Resolve(localsock.Peer{PID: 600}); got.Kind != localapi.CallerRefused || got.Reason == "" {
			t.Errorf("%s: resolved as %+v, want a refusal with a reason, never the owner", what, got)
		}
	}
	// No live session shares the terminal session: the session ended, or a new process holds its PID.
	refused("no session", nil)
	refused("the session ended", []protocol.SessionRow{row(200, 2_000, protocol.StateEnded)})
	refused("a reused PID", []protocol.SessionRow{row(200, 900_000, protocol.StateWorking)})
	// A session in another terminal session is not this one.
	procs[300] = localsock.ProcInfo{PID: 300, PPID: 1, StartedAtMs: 3_000, HasTTY: true, SID: 300}
	refused("a session elsewhere", []protocol.SessionRow{row(300, 3_000, protocol.StateWorking)})
	// Two sessions share the terminal session: the caller could be either.
	procs[250] = localsock.ProcInfo{PID: 250, PPID: 100, StartedAtMs: 2_500, HasTTY: true, SID: 100}
	refused("two sessions", []protocol.SessionRow{session, row(250, 2_500, protocol.StateWorking)})
	// An unknown session ID is never the owner.
	procs[600] = localsock.ProcInfo{PID: 600, PPID: 50, StartedAtMs: 6_000, HasTTY: true}
	refused("an unknown session ID", nil)
}

func TestResolverDoesNotMapAnOrphanOfAnEndedSessionToALaterSession(t *testing.T) {
	// Session A (200) ended; its child 600 outlived it. Session B (250) started later in the same terminal session.
	procs := table{
		600: {PID: 600, PPID: 50, StartedAtMs: 10_000, HasTTY: true, SID: 100},
		50:  {PID: 50, PPID: 1, StartedAtMs: 1},
		250: {PID: 250, PPID: 100, StartedAtMs: 60_000, HasTTY: true, SID: 100},
		100: {PID: 100, PPID: 1, StartedAtMs: 1_000, HasTTY: true, SID: 100},
	}
	rows := []protocol.SessionRow{row(200, 2_000, protocol.StateEnded), row(250, 60_000, protocol.StateWorking)}
	r := &localsock.Resolver{Procs: procs, Sessions: func() []protocol.SessionRow { return rows }}
	if got := r.Resolve(localsock.Peer{PID: 600}); got.Kind != localapi.CallerRefused {
		t.Fatalf("an orphan of an ended session resolved as %+v, want a refusal", got)
	}
	// A session that started within the clock tolerance of the caller still counts.
	rows = []protocol.SessionRow{row(250, 11_000, protocol.StateWorking)}
	procs[250] = localsock.ProcInfo{PID: 250, PPID: 100, StartedAtMs: 11_000, HasTTY: true, SID: 100}
	if got := r.Resolve(localsock.Peer{PID: 600}); got.Kind != localapi.CallerSession || got.SessionPID != 250 {
		t.Fatalf("a session within the tolerance resolved as %+v, want the session", got)
	}
}

func TestResolverRefusesACallerWhoseTerminalLeaderIsPID1(t *testing.T) {
	// The leader is a container's init: the walk never reads PID 1, so it is never among the ancestors.
	procs := table{
		400: {PID: 400, PPID: 1, StartedAtMs: 4, HasTTY: true, SID: 1},
	}
	r := &localsock.Resolver{Procs: procs}
	if got := r.Resolve(localsock.Peer{PID: 400}); got.Kind != localapi.CallerRefused {
		t.Fatalf("a caller led by PID 1 resolved as %+v, want a refusal", got)
	}
}
