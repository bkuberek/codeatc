package localsock

import (
	"fmt"
	"testing"
)

func TestParseStat(t *testing.T) {
	// Field 22 is the start time in clock ticks, field 7 the terminal, field 6 the session, field 4 the parent.
	const prefix = "4242 (%s) S 17 4242 4242 34816 4242 4194560 1 2 3 4 5 6 7 8 20 0 1 0 987654 "
	tests := []struct {
		name string
		line string
		want procStat
	}{
		{"plain command", fmt.Sprintf(prefix, "claude") + "1 2 3\n", procStat{ppid: 17, sid: 4242, ttyNr: 34816, startTicks: 987654}},
		{"command with spaces and parentheses", fmt.Sprintf(prefix, "tmux: server (x) y") + "1 2 3\n", procStat{ppid: 17, sid: 4242, ttyNr: 34816, startTicks: 987654}},
		{"no terminal", "9 (sh) S 1 9 9 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 55 1 2 3\n", procStat{ppid: 1, sid: 9, ttyNr: 0, startTicks: 55}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseStat(tt.line)
			if err != nil || got != tt.want {
				t.Fatalf("parseStat = %+v (%v), want %+v", got, err, tt.want)
			}
		})
	}
	for _, bad := range []string{"", "1 no parentheses", "1 (x) S 1", "1 (x) S notanumber 1 1 0 0 0 0 0 0 0 0 0 0 0 20 0 1 0 5 1"} {
		if _, err := parseStat(bad); err == nil {
			t.Errorf("parseStat(%q) accepted a malformed line", bad)
		}
	}
}
