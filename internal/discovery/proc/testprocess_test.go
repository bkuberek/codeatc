package proc

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestTestEnvironment(t *testing.T) {
	for _, tc := range []struct {
		environment string
		test        bool
	}{
		{"HOME=/home/user\x00ATC_FAKE_AGENT=1\x00", true},
		{"ATC_FAKE_AGENT=\x00", true},
		{"TMUX=/tmp/tmux-1000/labtest,123,0\x00", true},
		{"TMUX=/tmp/tmux-1000/lab-test-example,123,0\x00", true},
		{"TMUX=/tmp/tmux-1000/queue-launch,123,0\x00", true},
		{"HOME=/home/user TMUX=/tmp/tmux-1000/labtest,123,0", false},
		{"OTHER_ATC_FAKE_AGENT=1\x00TMUX=/tmp/tmux-1000/codeatc,123,0", false},
		{"PROMPT=ATC_FAKE_AGENT=1\x00", false},
		{"PROMPT=read ATC_FAKE_AGENT=1\x00", false},
		{"PROMPT=read\nATC_FAKE_AGENT=1\x00", false},
	} {
		if got := TestEnvironment(tc.environment); got != tc.test {
			t.Errorf("marker decision=%v want=%v", got, tc.test)
		}
	}
}

type testMarkerSource struct{ *Static }

func (testMarkerSource) TestProcess(_ context.Context, pid int) (bool, error) { return pid == 20, nil }

func TestProductionFilterExcludesFakeDescendants(t *testing.T) {
	source := testMarkerSource{&Static{Procs: NewTable([]Proc{{PID: 10, Comm: "claude"}, {PID: 20, Comm: "codex"}, {PID: 21, PPID: 20, Comm: "codex"}, {PID: 22, PPID: 21, Comm: "node"}})}}
	filtered := &testFiltered{Source: source}
	table, err := filtered.Table(t.Context())
	if err != nil || table.Len() != 1 {
		t.Fatalf("table=%v err=%v", table, err)
	}
	if _, ok := table.Get(10); !ok {
		t.Fatal("excluded the real provider")
	}
}

type countedMarkerSource struct {
	*Static
	calls  map[int]int
	marked bool
	fail   bool
}

func (s *countedMarkerSource) TestProcess(_ context.Context, pid int) (bool, error) {
	s.calls[pid]++
	if s.fail {
		return false, errors.New("temporary read failure")
	}
	return s.marked, nil
}
func TestEnvironmentDecisionCacheUsesProcessIdentityAndPrunes(t *testing.T) {
	provider := Proc{PID: 20, Start: time.Unix(1, 0), StartKey: "1", Comm: "codex", Exe: "/usr/bin/codex"}
	source := &countedMarkerSource{Static: &Static{Procs: NewTable([]Proc{provider})}, calls: map[int]int{}, marked: true}
	filtered := &testFiltered{Source: source}
	read := func() *Table {
		t.Helper()
		table, err := filtered.Table(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return table
	}
	first, second := read(), read()
	if first.Len() != 0 || second.Len() != 0 || source.calls[20] != 1 {
		t.Fatal("did not cache the marker decision")
	}
	source.Procs = NewTable([]Proc{provider, {PID: 21, PPID: 20, Comm: "shell"}})
	if read().Len() != 0 || source.calls[20] != 1 {
		t.Fatal("new descendants escaped the cached decision")
	}
	provider.Start = time.Unix(2, 0)
	provider.StartKey = "2"
	source.marked = false
	source.Procs = NewTable([]Proc{provider})
	if read().Len() != 1 || source.calls[20] != 2 {
		t.Fatal("PID reuse kept the old decision")
	}
	provider.Exe = "/opt/example/codex"
	source.Procs = NewTable([]Proc{provider})
	if read().Len() != 1 || source.calls[20] != 3 {
		t.Fatal("exec did not invalidate the decision")
	}
	source.Procs = NewTable(nil)
	read()
	if len(filtered.decisions) != 0 {
		t.Fatal("exited identities retained")
	}
	source.Procs = NewTable([]Proc{provider})
	source.fail = true
	read()
	source.fail = false
	read()
	if source.calls[20] != 5 {
		t.Fatal("failed reads were cached")
	}
}

// Observed on Linux on December 25, 2026: a fake codex that a test built under /tmp, and fake agents in the panes of
// a leaked test tmux server whose tmux binary a test had copied under /tmp, were discovered into a real project by
// their working directory. A provider whose executable lies in a temporary directory, or whose tmux server's does, is
// a test's; no other ancestor counts.
func TestProductionFilterExcludesProvidersRunFromTemporaryDirectories(t *testing.T) {
	roots := []string{"/tmp", "/var/folders"}
	source := testMarkerSource{&Static{Procs: NewTable([]Proc{
		{PID: 1, Comm: "systemd", Exe: "/usr/lib/systemd/systemd"},
		// A real worker in the console's tmux server.
		{PID: 10, PPID: 1, Comm: "tmux: server", Exe: "/usr/bin/tmux"},
		{PID: 11, PPID: 10, Comm: "claude", Exe: "/home/user/.local/share/claude/versions/2.1.353"},
		// A fake codex built under /tmp, run from a real worker's shell, and the agent it started.
		{PID: 12, PPID: 11, Comm: "bash", Exe: "/usr/bin/bash"},
		{PID: 13, PPID: 12, Comm: "codex", Exe: "/tmp/fake-1/bin/codex"},
		{PID: 14, PPID: 13, Comm: "claude", Exe: "/home/user/.local/share/claude/versions/2.1.353"},
		// A leaked test server whose copied tmux was deleted, with a real-looking agent in its pane.
		{PID: 30, PPID: 1, Comm: "tmux: server", Exe: "/tmp/TestQueued42/006/tmux (deleted)"},
		{PID: 31, PPID: 30, Comm: "sh", Exe: "/usr/bin/dash"},
		{PID: 32, PPID: 31, Comm: "codex", Exe: "/home/user/.local/share/mise/installs/codex/0.172.0/bin/codex"},
		// A macOS test temporary directory.
		{PID: 40, PPID: 1, Comm: "claude", Exe: "/var/folders/ab/xyz/T/lt-1/bin/claude"},
		// An IDE run from an AppImage under /tmp: the agent of its terminal is real.
		{PID: 50, PPID: 1, Comm: "cursor", Exe: "/tmp/.mount_Cursor1/cursor"},
		{PID: 51, PPID: 50, Comm: "zsh", Exe: "/usr/bin/zsh"},
		{PID: 52, PPID: 51, Comm: "claude", Exe: "/home/user/.local/share/claude/versions/2.1.353"},
	})}}
	filtered := &testFiltered{Source: source, tempRoots: roots}
	table, err := filtered.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{11, 52} {
		if _, ok := table.Get(pid); !ok {
			t.Errorf("excluded the real provider %d", pid)
		}
	}
	for _, pid := range []int{13, 14, 32, 40} {
		if _, ok := table.Get(pid); ok {
			t.Errorf("kept the test provider %d", pid)
		}
	}
}

func TestUnderTemp(t *testing.T) {
	roots := []string{"/tmp", "/private/var/folders"}
	for exe, want := range map[string]bool{
		"/tmp/lt-1/bin/claude": true, "/tmp/x/tmux (deleted)": true, "/private/var/folders/x/T/codex": true,
		"/tmpfs/codex": false, "/home/user/tmp/codex": false, "codex": false, "": false, "/tmp/../usr/bin/tmux": false,
	} {
		if got := underTemp(exe, roots); got != want {
			t.Errorf("underTemp(%q) = %v, want %v", exe, got, want)
		}
	}
	if !slices.Contains(TempRoots(), "/tmp") {
		t.Errorf("TempRoots() = %v", TempRoots())
	}
}
