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
		400: {PID: 400, PPID: 300, StartedAtMs: 4, HasTTY: true},
		300: {PID: 300, PPID: 1, StartedAtMs: 3, HasTTY: true},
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
