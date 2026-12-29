package terminal

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type childSource struct {
	*proc.Static
	markers map[int]proc.LaneEnvironment
	// unreadable holds the PIDs whose environment cannot be read, and owners the user of a PID when it is not ours.
	unreadable map[int]bool
	owners     map[int]int
}

func (s childSource) LaneEnvironment(_ context.Context, pid int) (proc.LaneEnvironment, error) {
	if s.unreadable[pid] {
		return proc.LaneEnvironment{}, os.ErrPermission
	}
	return s.markers[pid], nil
}

func (s childSource) Owner(_ context.Context, pid int) (int, error) {
	if uid, ok := s.owners[pid]; ok {
		return uid, nil
	}
	return os.Getuid(), nil
}

// remove drops processes from the table, as a signal that ended them would.
func (s childSource) remove(pids ...int) {
	table, _ := s.Table(context.Background())
	var rest []proc.Proc
	for _, p := range table.All() {
		if !slices.Contains(pids, p.PID) {
			rest = append(rest, p)
		}
	}
	s.Procs = proc.NewTable(rest)
}

// fakeScopes is a scope controller over one invented unit; nothing reaches systemd.
type fakeScopes struct {
	mu      sync.Mutex
	alive   bool
	members []int
	stops   int
	fail    error
}

func (s *fakeScopes) Pane(int) string { return "" }
func (s *fakeScopes) Alive(string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}
func (s *fakeScopes) Members(string) ([]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.members), nil
}
func (s *fakeScopes) Stop(context.Context, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stops++
	if s.fail != nil {
		return s.fail
	}
	s.alive, s.members = false, nil
	return nil
}

const launchStart int64 = 2000

func at(ms int64) time.Time { return time.UnixMilli(ms) }

func testHandler(source proc.Source, scopes Scopes) *Handler {
	return &Handler{cfg: Config{
		Procs: source, Scopes: scopes, Home: "/home/user", CodexHome: "/home/user/.codex",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Timing: Timing{StopGrace: time.Second, KillWait: 2 * time.Second},
	}}
}

func TestOwnedChildrenRequireExactLaunchIdentity(t *testing.T) {
	source := childSource{
		Static: &proc.Static{Procs: proc.NewTable([]proc.Proc{
			{PID: 40, PPID: 1, Start: at(launchStart)},
			{PID: 41, PPID: 40, Start: at(3000)},
			{PID: 42, PPID: 1, Start: at(3000)},
			{PID: 43, PPID: 1, Start: at(3000)},
			{PID: 44, PPID: 1, Start: at(3000)},
			{PID: 45, PPID: 1, Start: at(1000)},
			{PID: 46, PPID: 1, Start: at(3000)},
			{PID: 47, PPID: 1, Start: at(4000)},
		})},
		markers: map[int]proc.LaneEnvironment{
			42: {LaneID: "alpha", Generation: "2"},
			43: {LaneID: "beta", Generation: "2"},
			44: {LaneID: "alpha", Generation: "1"},
			45: {LaneID: "alpha", Generation: "2"},
		},
	}
	e := entry{LaneID: "alpha", Generation: 2, PID: 40, ProcessStartedAt: launchStart,
		Children: []protocol.ProcessKey{{PID: 46, ProcessStartedAt: 3000}, {PID: 47, ProcessStartedAt: 3000}},
	}
	h := testHandler(source, &fakeScopes{})
	if h.childMatches(t.Context(), protocol.ProcessKey{PID: 47, ProcessStartedAt: 3000}) {
		t.Fatal("a reused child PID passed the final identity check")
	}
	var got []int
	for _, p := range h.ownedChildren(t.Context(), source.Procs, e) {
		got = append(got, p.PID)
	}
	if want := []int{41, 42, 46}; !reflect.DeepEqual(got, want) {
		t.Fatalf("owned children = %v; want %v", got, want)
	}
	e.ProcessStartedAt = 1000
	if got := launchDescendants(source.Procs, e); len(got) != 0 {
		t.Fatalf("reused parent PID adopted children: %v", got)
	}
}

// TestCleanupLeavesSharedProcesses covers terminal.md, "Stop": a tmux server, a Codex helper of the user's real
// CODEX_HOME, one whose environment is unreadable, and another user's process survive a stop even when they carry
// the lane's markers; a helper with a CODEX_HOME private to the lane does not.
func TestCleanupLeavesSharedProcesses(t *testing.T) {
	marker := proc.LaneEnvironment{LaneID: "alpha", Generation: "1"}
	withHome := func(home string) proc.LaneEnvironment {
		m := marker
		m.CodexHome, m.CodexHomeSet = home, true
		return m
	}
	realHome := t.TempDir()
	linked := filepath.Join(t.TempDir(), "codex-link")
	if err := os.Symlink(realHome, linked); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		p          proc.Proc
		flags      []string
		env        proc.LaneEnvironment
		unreadable bool
		owner      int
		killed     bool
	}{
		{name: "lane child", p: proc.Proc{Comm: "node"}, env: marker, killed: true},
		{name: "tmux server", p: proc.Proc{Comm: "tmux: server", Exe: "/usr/bin/tmux"}, env: marker},
		{name: "tmux client", p: proc.Proc{Comm: "tmux", Exe: "/usr/bin/tmux"}, env: marker},
		{name: "helper with unset CODEX_HOME", p: proc.Proc{Comm: "codex"}, flags: []string{"app-server"}, env: marker},
		{name: "helper with empty CODEX_HOME", p: proc.Proc{Comm: "codex"}, flags: []string{"app-server"}, env: withHome("")},
		{name: "helper of the real CODEX_HOME", p: proc.Proc{Comm: "codex"}, flags: []string{"pid-update-loop"}, env: withHome(realHome)},
		{name: "helper of a link to the real CODEX_HOME", p: proc.Proc{Comm: "codex"}, flags: []string{"app-server"}, env: withHome(linked)},
		{name: "helper of a relative CODEX_HOME", p: proc.Proc{Comm: "codex"}, flags: []string{"app-server"}, env: withHome("codex")},
		{name: "daemon executable", p: proc.Proc{Exe: "/home/user/.codex/packages/app-server-daemon/1/codex"}, env: marker},
		{name: "listening codex", p: proc.Proc{Comm: "codex", Exe: "/opt/codex/bin/codex"}, flags: []string{"--listen"}, env: marker},
		{name: "helper with unreadable environment", p: proc.Proc{Comm: "codex"}, flags: []string{"app-server"}, unreadable: true},
		{name: "another user", p: proc.Proc{Comm: "sudo"}, env: marker, owner: os.Getuid() + 1},
		{name: "private helper", p: proc.Proc{Comm: "codex"}, flags: []string{"app-server"}, env: withHome(filepath.Join(t.TempDir(), "lane-codex")), killed: true},
		{name: "listening non-codex", p: proc.Proc{Comm: "node", Exe: "/usr/bin/node"}, flags: []string{"--listen"}, env: marker, killed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			child := tc.p
			child.PID, child.PPID, child.Start = 50, 1, at(3000)
			source := childSource{
				Static:     &proc.Static{Procs: proc.NewTable([]proc.Proc{child}), FlagsOf: map[int][]string{50: tc.flags}},
				markers:    map[int]proc.LaneEnvironment{50: tc.env},
				unreadable: map[int]bool{50: tc.unreadable},
				owners:     map[int]int{},
			}
			if tc.owner != 0 {
				source.owners[50] = tc.owner
			}
			if tc.unreadable {
				// Ownership by marker needs a readable environment; record the helper as a descendant instead.
				source.markers = nil
			}
			h := testHandler(source, &fakeScopes{})
			h.cfg.CodexHome = realHome
			e := entry{LaneID: "alpha", Generation: 1, PID: 40, ProcessStartedAt: launchStart,
				Children: []protocol.ProcessKey{{PID: 50, ProcessStartedAt: 3000}}}
			var signaled []int
			h.childSignal = func(pid int, _ syscall.Signal) error {
				signaled = append(signaled, pid)
				source.remove(pid)
				return nil
			}
			if err := h.stopChildren(t.Context(), e, protocol.StopKill, time.Time{}); err != nil {
				t.Fatal(err)
			}
			if killed := len(signaled) > 0; killed != tc.killed {
				t.Fatalf("killed = %v, want %v", killed, tc.killed)
			}
		})
	}
}

// TestCleanupNeverStopsScopeHoldingProtectedProcess checks that a scope holding a tmux server or a shared helper is
// never stopped as a unit, and that its other members are ended one by one.
func TestCleanupNeverStopsScopeHoldingProtectedProcess(t *testing.T) {
	for _, tc := range []struct {
		name      string
		protected proc.Proc
		flags     []string
	}{
		{name: "tmux server", protected: proc.Proc{Comm: "tmux: server", Exe: "/usr/bin/tmux"}},
		{name: "shared helper", protected: proc.Proc{Comm: "codex"}, flags: []string{"app-server"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protected := tc.protected
			protected.PID, protected.PPID, protected.Start = 60, 1, at(3000)
			source := childSource{Static: &proc.Static{
				Procs: proc.NewTable([]proc.Proc{
					protected,
					{PID: 61, PPID: 1, Start: at(3000), Comm: "node"},
					{PID: 62, PPID: 1, Start: at(1000), Comm: "node"},
				}),
				FlagsOf: map[int][]string{60: tc.flags},
			}}
			scopes := &fakeScopes{alive: true, members: []int{60, 61, 62}}
			h := testHandler(source, scopes)
			var signaled []int
			h.childSignal = func(pid int, _ syscall.Signal) error {
				signaled = append(signaled, pid)
				source.remove(pid)
				return nil
			}
			e := entry{LaneID: "alpha", Generation: 1, PID: 40, ProcessStartedAt: launchStart, Scope: "/user.slice/tmux-spawn-alpha.scope"}
			if err := h.stopChildren(t.Context(), e, protocol.StopKill, time.Time{}); err != nil {
				t.Fatal(err)
			}
			if scopes.stops != 0 {
				t.Fatal("a scope holding a protected process was stopped as a unit")
			}
			if !reflect.DeepEqual(signaled, []int{61}) {
				t.Fatalf("signaled %v, want only the lane's own member 61", signaled)
			}
		})
	}
}

func TestCleanupStopsScopeWithoutProtectedProcess(t *testing.T) {
	source := childSource{Static: &proc.Static{Procs: proc.NewTable([]proc.Proc{{PID: 61, PPID: 1, Start: at(3000), Comm: "node"}})}}
	scopes := &fakeScopes{alive: true, members: []int{61}}
	h := testHandler(source, scopes)
	h.childSignal = func(int, syscall.Signal) error {
		t.Fatal("a member was signaled although the unit could be stopped")
		return nil
	}
	e := entry{LaneID: "alpha", Generation: 1, PID: 40, ProcessStartedAt: launchStart, Scope: "/user.slice/tmux-spawn-alpha.scope"}
	if err := h.stopChildren(t.Context(), e, protocol.StopKill, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if scopes.stops != 1 || scopes.alive {
		t.Fatalf("scope stops = %d, alive = %v", scopes.stops, scopes.alive)
	}
}

func TestCleanupSkipsRefusedSignal(t *testing.T) {
	source := childSource{
		Static:  &proc.Static{Procs: proc.NewTable([]proc.Proc{{PID: 70, PPID: 1, Start: at(3000)}, {PID: 71, PPID: 1, Start: at(3000)}})},
		markers: map[int]proc.LaneEnvironment{70: {LaneID: "alpha", Generation: "1"}, 71: {LaneID: "alpha", Generation: "1"}},
	}
	h := testHandler(source, &fakeScopes{})
	h.childSignal = func(pid int, _ syscall.Signal) error {
		if pid == 70 {
			return syscall.EPERM
		}
		source.remove(pid)
		return nil
	}
	e := entry{LaneID: "alpha", Generation: 1, PID: 40, ProcessStartedAt: launchStart}
	if err := h.stopChildren(t.Context(), e, protocol.StopKill, time.Time{}); err != nil {
		t.Fatalf("a refused signal blocked the stop: %v", err)
	}
}

// countingSource drops a child after a number of table reads, as a child that exits during the graceful window.
type countingSource struct {
	childSource
	mu       sync.Mutex
	reads    int
	exitsAt  int
	exitedAt chan struct{}
}

func (s *countingSource) Table(ctx context.Context) (*proc.Table, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.reads == s.exitsAt {
		s.remove(80)
		close(s.exitedAt)
	}
	return s.childSource.Table(ctx)
}

func TestGracefulCleanupEndsWhenChildrenExit(t *testing.T) {
	source := &countingSource{
		childSource: childSource{
			Static:  &proc.Static{Procs: proc.NewTable([]proc.Proc{{PID: 80, PPID: 1, Start: at(3000)}})},
			markers: map[int]proc.LaneEnvironment{80: {LaneID: "alpha", Generation: "1"}},
		},
		exitsAt: 3, exitedAt: make(chan struct{}),
	}
	h := testHandler(source, &fakeScopes{})
	h.cfg.Timing.StopGrace = time.Hour
	h.childSignal = func(int, syscall.Signal) error {
		t.Fatal("a child that exited in the graceful window was killed")
		return nil
	}
	done := make(chan error, 1)
	go func() {
		done <- h.stopChildren(context.Background(), entry{LaneID: "alpha", Generation: 1, PID: 40, ProcessStartedAt: launchStart}, protocol.StopGraceful, time.Now())
	}()
	<-source.exitedAt
	// With a grace of an hour, only the end of the children ends the wait.
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRememberChildrenPrunesAndWritesOnlyChanges(t *testing.T) {
	dir := t.TempDir()
	l, err := openLedger(filepath.Join(dir, "launches.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := entry{LaneID: "alpha", LaunchID: "launch-1", Generation: 1, PID: 40, ProcessStartedAt: launchStart, State: stateLive,
		Children: []protocol.ProcessKey{{PID: 90, ProcessStartedAt: 3000}, {PID: 91, ProcessStartedAt: 3000}}}
	if err := l.put(e); err != nil {
		t.Fatal(err)
	}
	h := &Handler{ledger: l}
	table := proc.NewTable([]proc.Proc{
		{PID: 40, PPID: 1, Start: at(launchStart)},
		{PID: 41, PPID: 40, Start: at(3000)},
		{PID: 90, PPID: 1, Start: at(3000)},
		{PID: 91, PPID: 1, Start: at(5000)},
	})
	if err := h.rememberChildren(table, e); err != nil {
		t.Fatal(err)
	}
	got, _ := l.get("alpha")
	if want := []protocol.ProcessKey{{PID: 90, ProcessStartedAt: 3000}, {PID: 41, ProcessStartedAt: 3000}}; !reflect.DeepEqual(got.Children, want) {
		t.Fatalf("children = %v, want %v", got.Children, want)
	}
	if err := os.Remove(filepath.Join(dir, "launches.json")); err != nil {
		t.Fatal(err)
	}
	if err := h.rememberChildren(table, got); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "launches.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an unchanged set of children rewrote launches.json")
	}
	many := []proc.Proc{{PID: 40, PPID: 1, Start: at(launchStart)}}
	for pid := 1000; pid < 1000+2*maxRecordedChildren; pid++ {
		many = append(many, proc.Proc{PID: pid, PPID: 40, Start: at(3000)})
	}
	if err := h.rememberChildren(proc.NewTable(many), got); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.get("alpha"); len(got.Children) != maxRecordedChildren {
		t.Fatalf("recorded %d children, want the bound %d", len(got.Children), maxRecordedChildren)
	}
}
