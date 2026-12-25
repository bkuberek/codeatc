package proc

import (
	"encoding/binary"
	"strings"
	"testing"
)

func processArgsFixture(args, environment []string) []byte {
	data := make([]byte, 4)
	binary.NativeEndian.PutUint32(data, uint32(len(args)))
	data = append(data, []byte("/usr/bin/codex\x00\x00\x00")...)
	data = append(data, []byte(strings.Join(args, "\x00")+"\x00")...)
	return append(data, []byte(strings.Join(environment, "\x00")+"\x00\x00")...)
}

func TestProcessArgsNeverTreatsTaskArgumentsAsEnvironment(t *testing.T) {
	args := []string{"codex", "--no-daemon", "Inspect ATC_FAKE_AGENT=1 and TMUX=/tmp/tmux-1000/labtest,1,0", "HOME=/home/user", "PATH=/usr/bin"}
	for _, tc := range []struct {
		env  []string
		test bool
	}{
		{[]string{"HOME=/home/user", "PATH=/usr/bin"}, false},
		{[]string{"NOTE=contains ATC_FAKE_AGENT=1 and TMUX=/tmp/tmux-1000/labtest,1,0"}, false},
		{[]string{"ATC_FAKE_AGENT="}, true},
		{[]string{"TMUX=/tmp/tmux-1000/labtest,1,0"}, true},
	} {
		got, err := testProcessArgs(processArgsFixture(args, tc.env))
		if err != nil || got != tc.test {
			t.Fatalf("decision=%v want=%v err=%v", got, tc.test, err)
		}
	}
	for _, data := range [][]byte{nil, {1, 0, 0}, {255, 255, 255, 127, 0}} {
		if _, err := testProcessArgs(data); err == nil {
			t.Fatal("accepted malformed boundaries")
		}
	}
}
