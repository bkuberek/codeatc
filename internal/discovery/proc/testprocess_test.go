package proc

import (
	"context"
	"testing"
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
		{"HOME=/home/user TMUX=/tmp/tmux-1000/labtest,123,0", true},
		{"OTHER_ATC_FAKE_AGENT=1\x00TMUX=/tmp/tmux-1000/codeatc,123,0", false},
		{"PROMPT=ATC_FAKE_AGENT=1\x00", false},
	} {
		if got := TestEnvironment(tc.environment); got != tc.test {
			t.Errorf("marker decision=%v want=%v", got, tc.test)
		}
	}
}

type testMarkerSource struct{ *Static }

func (testMarkerSource) TestProcess(_ context.Context, pid int) bool { return pid == 20 }

func TestProductionFilterExcludesFakeDescendants(t *testing.T) {
	source := testMarkerSource{&Static{Procs: NewTable([]Proc{{PID: 10, Comm: "claude"}, {PID: 20, Comm: "codex"}, {PID: 21, PPID: 20, Comm: "codex"}, {PID: 22, PPID: 21, Comm: "node"}})}}
	table, err := (testFiltered{Source: source}).Table(t.Context())
	if err != nil || table.Len() != 1 {
		t.Fatalf("table=%v err=%v", table, err)
	}
	if _, ok := table.Get(10); !ok {
		t.Fatal("excluded the real provider")
	}
}
