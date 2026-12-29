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
		environment, err := processArgsEnvironment(processArgsFixture(args, tc.env))
		got := TestEnvironment(string(environment))
		if err != nil || got != tc.test {
			t.Fatalf("decision=%v want=%v err=%v", got, tc.test, err)
		}
	}
	for _, data := range [][]byte{nil, {1, 0, 0}, {255, 255, 255, 127, 0}} {
		if _, err := processArgsEnvironment(data); err == nil {
			t.Fatal("accepted malformed boundaries")
		}
	}
}

func TestProcessArgsLaneEnvironmentNeverUsesArgv(t *testing.T) {
	args := []string{"claude", "ATC_LANE_ID=argument", "ATC_PROJECT=argument", "ATC_ROLE=argument", "", "Inspect\nATC_LANE_ID=argument"}
	want := LaneEnvironment{LaneID: "01JF4000000000000000000001", Project: "example", Role: "reviewer"}
	for _, tc := range []struct {
		name        string
		environment []string
		want        LaneEnvironment
	}{
		{"arguments only", []string{"NOTE=ATC_LANE_ID=ignored ATC_PROJECT=ignored", "OTHER_ATC_ROLE=ignored"}, LaneEnvironment{}},
		{"environment", []string{"ATC_LANE_ID=" + want.LaneID, "ATC_PROJECT=" + want.Project, "ATC_ROLE=" + want.Role}, want},
		{"empty environment", nil, LaneEnvironment{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			environment, err := processArgsEnvironment(processArgsFixture(args, tc.environment))
			if err != nil {
				t.Fatal(err)
			}
			if got := ParseLaneEnvironment(string(environment)); got != tc.want {
				t.Fatal("argv supplied lane metadata")
			}
		})
	}
	valid := processArgsFixture(args, []string{"ATC_PROJECT=example"})
	for _, data := range [][]byte{valid[:len(valid)-3], valid[:12]} {
		if _, err := processArgsEnvironment(data); err == nil {
			t.Fatal("truncated byte layout accepted")
		}
	}
}

func TestProcessArgsKeepQuotedPromptAsOneArgument(t *testing.T) {
	args := []string{"codex", "app-server crashes on start, investigate", "--model", "alpha"}
	got, err := processArgs(processArgsFixture(args, []string{"HOME=/home/user"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(args) || got[1] != args[1] {
		t.Fatalf("argv = %q, want %q", got, args)
	}
	flags := FlagsOf(got)
	for _, flag := range flags {
		if flag == "app-server" {
			t.Fatalf("a quoted prompt read as the app-server helper: %q", flags)
		}
	}
	helper, err := processArgs(processArgsFixture([]string{"codex", "app-server", "daemon"}, nil))
	if err != nil || len(FlagsOf(helper)) != 1 || FlagsOf(helper)[0] != "app-server" {
		t.Fatalf("helper flags = %q, %v", FlagsOf(helper), err)
	}
}
