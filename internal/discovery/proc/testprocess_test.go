package proc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

// A location proves nothing: a real provider unpacked under /tmp, /var/tmp or a macOS temporary directory, or a
// real agent under a portable tmux there, is discovered. Only explicit test provenance excludes a process: the fake
// agent marker, a test socket in TMUX, or the test-run marker that tmuxtest gives every test binary and so every
// tmux server, pane and agent it starts (session-discovery.md, "Test process isolation").
func TestProductionFilterKeepsRealProvidersInTemporaryDirectories(t *testing.T) {
	marked := map[int]bool{60: true, 61: true}
	source := markedSource{Static: &Static{Procs: NewTable([]Proc{
		{PID: 1, Comm: "systemd", Exe: "/usr/lib/systemd/systemd"},
		{PID: 10, PPID: 1, Comm: "claude", Exe: "/tmp/claude-unpacked/claude"},
		{PID: 11, PPID: 1, Comm: "codex", Exe: "/var/tmp/codex/bin/codex (deleted)"},
		{PID: 12, PPID: 1, Comm: "claude", Exe: "/var/folders/ab/xyz/T/claude/claude"},
		{PID: 20, PPID: 1, Comm: "tmux: server", Exe: "/tmp/portable/tmux"},
		{PID: 21, PPID: 20, Comm: "codex", Exe: "/home/user/.local/share/mise/installs/codex/0.172.0/bin/codex"},
		// A test's tmux server and the agent in its pane carry the test-run marker.
		{PID: 60, PPID: 1, Comm: "claude", Exe: "/home/user/.local/share/claude/versions/2.1.353"},
		{PID: 61, PPID: 20, Comm: "codex", Exe: "/tmp/lt-1/bin/codex"},
		{PID: 62, PPID: 61, Comm: "node", Exe: "/usr/bin/node"},
	})}, marked: marked}
	table, err := (&testFiltered{Source: source}).Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{10, 11, 12, 21} {
		if _, ok := table.Get(pid); !ok {
			t.Errorf("excluded the real provider %d", pid)
		}
	}
	for _, pid := range []int{60, 61, 62} {
		if _, ok := table.Get(pid); ok {
			t.Errorf("kept the test process %d", pid)
		}
	}
}

type markedSource struct {
	*Static
	marked map[int]bool
}

func (s markedSource) TestProcess(_ context.Context, pid int) (bool, error) {
	return s.marked[pid], nil
}

func TestTheTestRunMarkerIsTestProvenance(t *testing.T) {
	for environment, want := range map[string]bool{
		TestProcessEnv + "=1\x00":                         true,
		"HOME=/home/user\x00" + TestProcessEnv + "=1\x00": true,
		TestProcessEnv + "=\x00":                          false,
		TestProcessEnv + "=0\x00":                         false,
		TestProcessEnv + "=10\x00":                        false,
		"OTHER_" + TestProcessEnv + "=1\x00":              false,
		"PROMPT=" + TestProcessEnv + "=1\x00":             false,
	} {
		if got := TestEnvironment(environment); got != want {
			t.Errorf("TestEnvironment(%q) = %v, want %v", environment, got, want)
		}
	}
}

// pendingSource reads the environment of a process in the middle of execve on its first reads: empty, so pending.
type pendingSource struct {
	*Static
	pending map[int]int
	reads   map[int]int
}

func (s *pendingSource) TestProcess(_ context.Context, pid int) (bool, error) {
	s.reads[pid]++
	if s.reads[pid] <= s.pending[pid] {
		return false, ErrEnvironmentPending
	}
	return true, nil
}

// Observed on Linux on December 26, 2026, under load: /proc/<pid>/environ read empty while comm already named the new
// program, because execve sets comm before the new environment is in place. An empty read decides nothing: the
// provider and its descendants are held out of that scan, nothing is cached, and the next scan reads it again, so a
// test agent caught mid-exec is never taken for a real provider.
func TestAnEnvironmentNotInPlaceDecidesNothing(t *testing.T) {
	source := &pendingSource{Static: &Static{Procs: NewTable([]Proc{
		{PID: 10, Comm: "codex", Exe: "/home/user/.local/bin/codex"},
		{PID: 11, PPID: 10, Comm: "sleep", Exe: "/usr/bin/sleep"},
	})}, pending: map[int]int{10: 1}, reads: map[int]int{}}
	filtered := &testFiltered{Source: source}
	first, err := filtered.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if first.Len() != 0 {
		t.Fatalf("a provider whose environment is not in place was kept: %v", first.All())
	}
	if len(filtered.decisions) != 0 {
		t.Fatalf("a pending read was cached: %+v", filtered.decisions)
	}
	second, err := filtered.Table(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if second.Len() != 0 || source.reads[10] != 2 {
		t.Fatalf("the second scan kept %d processes after %d reads, want the test provider excluded on a fresh read", second.Len(), source.reads[10])
	}
}

func TestProcfsReadsAnEmptyEnvironmentAsPending(t *testing.T) {
	root := t.TempDir()
	for pid, environment := range map[string]string{"20": "", "21": TestProcessEnv + "=1\x00HOME=/home/user\x00", "22": "HOME=/home/user\x00"} {
		if err := os.MkdirAll(filepath.Join(root, pid), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, pid, "environ"), []byte(environment), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/usr/bin/codex", filepath.Join(root, "22", "exe")); err != nil {
		t.Fatal(err)
	}
	source := Procfs{Root: root}
	if _, err := source.TestProcess(t.Context(), 20); !errors.Is(err, ErrEnvironmentPending) {
		t.Errorf("an empty environment = %v, want ErrEnvironmentPending", err)
	}
	if test, err := source.TestProcess(t.Context(), 21); err != nil || !test {
		t.Errorf("a marked environment = %v, %v", test, err)
	}
	if test, err := source.TestProcess(t.Context(), 22); err != nil || test {
		t.Errorf("an unmarked environment = %v, %v", test, err)
	}
}

// A pane inherits the tmux server process's kernel environment until exec, even when tmux's global environment
// already contains the test marker. That unmarked read must not become a cached decision about the new program.
func TestProcfsTmuxChildWaitsForExec(t *testing.T) {
	for _, tc := range []struct {
		name, childExe, parentExe, environment string
		pending, marked                        bool
	}{
		{name: "forked pane", childExe: "/usr/bin/tmux", parentExe: "/usr/bin/tmux", environment: "HOME=/home/user\x00", pending: true},
		{name: "new comm before exec finishes", childExe: "/usr/bin/tmux", parentExe: "/usr/bin/tmux", environment: "HOME=/home/user\x00", pending: true},
		{name: "marked fork", childExe: "/usr/bin/tmux", parentExe: "/usr/bin/tmux", environment: TestProcessEnv + "=1\x00", marked: true},
		{name: "exec completed", childExe: "/usr/bin/sleep", parentExe: "/usr/bin/tmux", environment: TestProcessEnv + "=1\x00", marked: true},
		{name: "real unmarked pane", childExe: "/usr/bin/codex", parentExe: "/usr/bin/tmux", environment: "HOME=/home/user\x00"},
		{name: "different tmux executable", childExe: "/opt/bin/tmux", parentExe: "/usr/bin/tmux", environment: "HOME=/home/user\x00"},
		{name: "non tmux fork", childExe: "/usr/bin/codex", parentExe: "/usr/bin/codex", environment: "HOME=/home/user\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for pid, exe := range map[string]string{"20": tc.childExe, "10": tc.parentExe} {
				dir := filepath.Join(root, pid)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(exe, filepath.Join(dir, "exe")); err != nil {
					t.Fatal(err)
				}
			}
			comm := "tmux: server"
			if tc.name == "new comm before exec finishes" {
				comm = "codex"
			}
			stat := "20 (" + comm + ") S 10 20 20 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0 0"
			if err := os.WriteFile(filepath.Join(root, "20", "stat"), []byte(stat), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "20", "environ"), []byte(tc.environment), 0o600); err != nil {
				t.Fatal(err)
			}
			source := Procfs{Root: root}
			marked, err := source.TestProcess(t.Context(), 20)
			if tc.pending {
				if marked || !errors.Is(err, ErrEnvironmentPending) {
					t.Fatalf("forked pane = %v, %v, want pending", marked, err)
				}
				// The same PID becomes decidable once exec supplies the marked environment.
				if err := os.Remove(filepath.Join(root, "20", "exe")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("/usr/bin/codex", filepath.Join(root, "20", "exe")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "20", "environ"), []byte(TestProcessEnv+"=1\x00"), 0o600); err != nil {
					t.Fatal(err)
				}
				marked, err = source.TestProcess(t.Context(), 20)
				if err != nil || !marked {
					t.Fatalf("exec'd pane = %v, %v, want marked", marked, err)
				}
			} else if err != nil || marked != tc.marked {
				t.Fatalf("marker = %v, %v, want %v", marked, err, tc.marked)
			}
		})
	}
}
