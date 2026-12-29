package terminal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDedicatedScopeRejectsSharedScopes(t *testing.T) {
	const pane = "/user.slice/tmux-spawn-alpha.scope"
	const other = "/user.slice/tmux-spawn-beta.scope"
	for _, tc := range []struct {
		name, scope, parent, caller, want string
	}{
		{"dedicated", pane, other, other, pane},
		{"caller", pane, other, pane, ""},
		{"tmux server", pane, pane, other, ""},
		{"service", "/user.slice/atcd.service", other, other, ""},
		{"traversal", "/user.slice/../tmux-spawn-alpha.scope", other, other, ""},
		{"relative", "tmux-spawn-alpha.scope", other, other, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := dedicatedScope(tc.scope, tc.parent, tc.caller); got != tc.want {
				t.Fatalf("scope = %q, want %q", got, tc.want)
			}
		})
	}
	if got := paneScope("0::" + pane + "\n"); got != pane {
		t.Fatalf("cgroup scope = %q", got)
	}
}

func TestScopeCommandsOnlyTargetRecordedUnit(t *testing.T) {
	const laneA = "/user.slice/tmux-spawn-alpha.scope"
	const laneB = "/user.slice/tmux-spawn-beta.scope"
	const runner = "/user.slice/tmux-spawn-runner.scope"
	alive := map[string]bool{laneA: true, laneB: true, runner: true}
	var calls [][]string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "systemctl" {
			t.Fatalf("unexpected executable: %s", name)
		}
		calls = append(calls, append([]string(nil), args...))
		if args[len(args)-1] != "tmux-spawn-alpha.scope" {
			t.Fatalf("targeted a foreign unit: %v", args)
		}
		alive[laneA] = false
		return nil, nil
	}
	if err := stopScopeUsing(t.Context(), laneA, func(unit string) bool { return alive[unit] }, run); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"--user", "kill", "--kill-whom=all", "--signal=KILL", "tmux-spawn-alpha.scope"}, {"--user", "stop", "tmux-spawn-alpha.scope"}}
	if !reflect.DeepEqual(calls, want) || alive[laneA] || !alive[laneB] || !alive[runner] {
		t.Fatalf("scope commands crossed the launch boundary: %v", calls)
	}
	for _, scope := range []string{"", "/user.slice/atcd.service", laneA} {
		if err := stopScopeUsing(t.Context(), scope, func(unit string) bool { return alive[unit] }, run); err != nil {
			t.Fatal(err)
		}
	}
	if len(calls) != 2 {
		t.Fatalf("inactive or shared scope was signaled: %v", calls)
	}
}

func TestScopeCommandFailureKeepsCleanupIncomplete(t *testing.T) {
	failure := errors.New("scope kill refused")
	calls := 0
	err := stopScopeUsing(t.Context(), "/user.slice/tmux-spawn-alpha.scope", func(string) bool { return true },
		func(_ context.Context, _ string, _ ...string) ([]byte, error) { calls++; return nil, failure })
	if !errors.Is(err, failure) || calls != 1 {
		t.Fatalf("scope kill failure = %v, calls = %d", err, calls)
	}
}

// TestStopRefusesTheDaemonsOwnScope uses invented scope paths and a fake runner: it resolves no unit from this
// process and reaches no systemd.
func TestStopRefusesTheDaemonsOwnScope(t *testing.T) {
	const own = "/user.slice/tmux-spawn-own.scope"
	const lane = "/user.slice/tmux-spawn-alpha.scope"
	var calls [][]string
	run := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, args)
		return nil, nil
	}
	alive := func(string) bool { return true }
	if err := stopOtherScope(t.Context(), own, own, alive, run); err == nil {
		t.Fatal("the daemon's own scope was not refused")
	}
	if len(calls) != 0 {
		t.Fatalf("a refused scope reached systemctl: %v", calls)
	}
	if err := stopOtherScope(t.Context(), lane, own, func(string) bool { return len(calls) == 0 }, run); err != nil {
		t.Fatal(err)
	}
	if len(calls) == 0 || calls[0][len(calls[0])-1] != "tmux-spawn-alpha.scope" {
		t.Fatalf("the lane's scope was not stopped: %v", calls)
	}
}

func TestScopeMembersReadsCgroupProcs(t *testing.T) {
	root := t.TempDir()
	const scope = "/user.slice/tmux-spawn-alpha.scope"
	if err := os.MkdirAll(filepath.Join(root, scope), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, scope, "cgroup.procs"), []byte("41\n42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := scopeMembers(root, scope)
	if err != nil || !reflect.DeepEqual(got, []int{41, 42}) {
		t.Fatalf("members = %v, %v", got, err)
	}
	if got, err := scopeMembers(root, "/user.slice/tmux-spawn-gone.scope"); err != nil || got != nil {
		t.Fatalf("a gone scope has members %v, %v", got, err)
	}
	if got, err := scopeMembers(root, "/user.slice/atcd.service"); err != nil || got != nil {
		t.Fatalf("a service was read as a launch scope: %v, %v", got, err)
	}
}
