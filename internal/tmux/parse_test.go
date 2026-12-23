package tmux_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// How tmux says a dead pane's process ended, in the dialects of macOS and of Linux.
func TestParsePane(t *testing.T) {
	tests := []struct {
		name  string
		out   string
		pane  tmux.Pane
		known bool
		fails bool
	}{
		{"alive", "42|0||\n", tmux.Pane{Name: "n", PID: 42}, true, false},
		{"dead with a code", "42|1|7|\n", tmux.Pane{Name: "n", Dead: true, Exit: tmux.ExitStatus{Code: 7}}, true, false},
		{"dead and clean", "42|1|0|\n", tmux.Pane{Name: "n", Dead: true}, true, false},
		{"killed, named the C library's way", "42|1||kill\n", tmux.Pane{Name: "n", Dead: true, Exit: tmux.ExitStatus{Signal: tmux.SignalKill}}, true, false},
		{"killed, as a number", "42|1||9\n", tmux.Pane{Name: "n", Dead: true, Exit: tmux.ExitStatus{Signal: tmux.SignalKill}}, true, false},
		{"terminated, as a number", "42|1||15\n", tmux.Pane{Name: "n", Dead: true, Exit: tmux.ExitStatus{Signal: tmux.SignalTerminate}}, true, false},
		{"interrupted", "42|1||int\n", tmux.Pane{Name: "n", Dead: true, Exit: tmux.ExitStatus{Signal: tmux.SignalInterrupt}}, true, false},
		{"another signal keeps its name", "42|1||hup\n", tmux.Pane{Name: "n", Dead: true, Exit: tmux.ExitStatus{Signal: "hup"}}, true, false},
		// tmux has not reaped the process yet: no code and no signal is no answer, never a clean end.
		{"dead, status not learned", "42|1||\n", tmux.Pane{}, false, false},
		{"too few fields", "42|0\n", tmux.Pane{}, false, true},
		{"pid not a number", "x|0||\n", tmux.Pane{}, false, true},
		{"code not a number", "42|1|x|\n", tmux.Pane{}, false, true},
	}
	for _, tt := range tests {
		pane, known, err := tmux.ParsePane("n", tt.out)
		if (err != nil) != tt.fails || known != tt.known || pane != tt.pane {
			t.Errorf("%s: %+v known %v err %v; want %+v known %v fails %v", tt.name, pane, known, err, tt.pane, tt.known, tt.fails)
		}
	}
}

func TestParseListings(t *testing.T) {
	sep := tmux.FieldSep
	line := strings.Join([]string{"lab-x", "@3", "%7", "4120", "1", "/dev/ttys004", "/home/user/dir with space", "L", "K", "2", "$5"}, sep)
	panes, err := tmux.ParsePanes(line + "\n" + line + "\n")
	if err != nil || len(panes) != 2 {
		t.Fatalf("panes %+v, %v", panes, err)
	}
	want := tmux.PaneInfo{Session: "lab-x", SessionID: "$5", WindowID: "@3", PaneID: "%7", PID: 4120, Dead: true, TTY: "/dev/ttys004", CurrentPath: "/home/user/dir with space", Lane: "L", Launch: "K", Generation: "2"}
	if panes[0] != want || panes[0].Target() != "lab-x:@3.%7" {
		t.Errorf("pane %+v", panes[0])
	}
	// An unset option is empty, and a name with a pipe or a space survives, because the separator is not either.
	line = strings.Join([]string{"a|b c", "@0", "%0", "1", "0", "", "/", "", "", "", "$0"}, sep)
	if panes, err := tmux.ParsePanes(line); err != nil || panes[0].Session != "a|b c" || panes[0].Lane != "" {
		t.Errorf("odd names: %+v, %v", panes, err)
	}
	// A dead pane has no process in tmux 3.8, which prints it as nothing; a live pane with none is not a listing.
	deadLine := strings.Join([]string{"lab-x", "@0", "%0", "", "1", "", "/", "L", "K", "1", "$0"}, sep)
	if panes, err := tmux.ParsePanes(deadLine); err != nil || panes[0].PID != 0 || !panes[0].Dead {
		t.Errorf("a dead pane with no process: %+v, %v", panes, err)
	}
	if _, err := tmux.ParsePanes(strings.Replace(deadLine, sep+"1"+sep+sep+"/", sep+"0"+sep+sep+"/", 1)); err == nil {
		t.Error("a live pane with no process parsed")
	}
	if panes, err := tmux.ParsePanes(""); err != nil || len(panes) != 0 {
		t.Errorf("no panes: %+v, %v", panes, err)
	}
	for _, bad := range []string{"a" + sep + "b", strings.Replace(line, "1"+sep+"0", "x"+sep+"0", 1)} {
		if _, err := tmux.ParsePanes(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}

	row := strings.Join([]string{"lab-x", "$2", "1", "3", "L", "K", "4"}, sep)
	sessions, err := tmux.ParseSessions(row)
	if err != nil || len(sessions) != 1 || sessions[0] != (tmux.SessionInfo{Name: "lab-x", ID: "$2", Windows: 1, Attached: 3, Lane: "L", Launch: "K", Generation: "4"}) {
		t.Errorf("sessions %+v, %v", sessions, err)
	}
	for _, bad := range []string{"x", strings.Replace(row, "1"+sep+"3", "w"+sep+"3", 1), strings.Replace(row, "1"+sep+"3", "1"+sep+"z", 1)} {
		if _, err := tmux.ParseSessions(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestEscapeSemicolon(t *testing.T) {
	for in, want := range map[string]string{"plain": "plain", ";": `\;`, "a;": `a\;`, "a;b": "a;b", `a\;`: `a\\;`, "": "", ";;": `;\;`} {
		if got := tmux.EscapeSemicolon(in); got != want {
			t.Errorf("%q escapes to %q, want %q", in, got, want)
		}
	}
}

func TestPrintableKeepsLineFeedsAndTabsOnly(t *testing.T) {
	tests := map[string]string{
		"plain":          "plain",
		"a\r\nb":         "a\nb",
		"a\rb":           "ab",
		"a\x1b[31mb":     "a[31mb",
		"tab\there":      "tab\there",
		"del\x7fx":       "delx",
		"c1\u0085x":      "c1x",
		"bell\x07":       "bell",
		"ünï ✓":          "ünï ✓",
		"two\n\nlines\n": "two\n\nlines\n",
	}
	for in, want := range tests {
		if got := tmux.Printable(in); got != want {
			t.Errorf("%q becomes %q, want %q", in, got, want)
		}
	}
}

func TestTmuxVariablesAreDroppedFromTheEnvironment(t *testing.T) {
	got := tmux.WithoutTmuxVars([]string{"PATH=/bin", "TMUX=/tmp/tmux-1/default,1,0", "TMUX_PANE=%3", "TMUX_TMPDIR=/x", "HOME=/h"})
	if !slices.Equal(got, []string{"PATH=/bin", "TMUX_TMPDIR=/x", "HOME=/h"}) {
		t.Errorf("environment %v", got)
	}
}

// tmux 3.4 and 3.5 (Ubuntu 24.04, Debian 13) print the separator escaped, as the four characters \037.
func TestParseListingsOfATmuxThatEscapesTheSeparator(t *testing.T) {
	const escaped = `\037`
	line := strings.Join([]string{"lab-x", "@3", "%7", "4120", "0", "/dev/pts/2", "/home/user/dir", "L", "K", "2", "$5"}, escaped)
	panes, err := tmux.ParsePanes(line + "\n")
	if err != nil || len(panes) != 1 || panes[0].Target() != "lab-x:@3.%7" || panes[0].PID != 4120 || panes[0].Generation != "2" || panes[0].SessionID != "$5" {
		t.Fatalf("panes %+v, %v", panes, err)
	}
	row := strings.Join([]string{"lab-x", "$2", "1", "3", "L", "K", "4"}, escaped)
	if sessions, err := tmux.ParseSessions(row + "\n"); err != nil || len(sessions) != 1 || sessions[0].Name != "lab-x" {
		t.Fatalf("sessions %+v, %v", sessions, err)
	}
}

func TestLaneSessionAndLanePaneFindByTheOptionAndNeverByName(t *testing.T) {
	sessions := []tmux.SessionInfo{
		{Name: "lab-01jf2", ID: "$0"},
		{Name: "lab-handle", ID: "$1", Lane: "01JF2", Launch: "K1", Generation: "1"},
		{Name: "lab-other", ID: "$2", Lane: "01JF3", Generation: "1"},
		{Name: "lab-handle-again", ID: "$3", Lane: "01JF2", Launch: "K2", Generation: "2"},
	}
	// The lane's session is the one with its @lab_lane, whatever its name; a crash that left two gives the newer generation.
	if got, ok := tmux.LaneSession(sessions, "01JF2"); !ok || got.ID != "$3" {
		t.Errorf("LaneSession = %+v, %v", got, ok)
	}
	if got, ok := tmux.LaneSession(sessions[:3], "01JF2"); !ok || got.ID != "$1" {
		t.Errorf("LaneSession = %+v, %v", got, ok)
	}
	// A session named like the lane (the old atc-<lane> name) but with no option is not the lane's.
	if _, ok := tmux.LaneSession(sessions[:1], "01JF2"); ok {
		t.Error("a session was taken for the lane by its name")
	}
	if _, ok := tmux.LaneSession(sessions, ""); ok {
		t.Error("the empty lane matched a session")
	}
	panes := []tmux.PaneInfo{{Session: "a", PaneID: "%0"}, {Session: "b", PaneID: "%1", Lane: "L", Generation: "3"}, {Session: "c", PaneID: "%2", Lane: "L", Generation: "x"}}
	if got, ok := tmux.LanePane(panes, "L"); !ok || got.PaneID != "%1" {
		t.Errorf("LanePane = %+v, %v", got, ok)
	}
	if _, ok := tmux.LanePane(panes, "M"); ok {
		t.Error("a pane of no lane matched")
	}
}
