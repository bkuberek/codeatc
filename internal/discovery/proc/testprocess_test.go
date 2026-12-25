package proc

import (
	"context"
	"errors"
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
