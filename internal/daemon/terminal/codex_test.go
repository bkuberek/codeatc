package terminal_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// codexRig is a rig whose Codex launches look for their thread quickly.
func codexRig(t *testing.T, mode string, opts ...func(*rigOptions)) (*rig, repo) {
	t.Helper()
	opts = append([]func(*rigOptions){func(o *rigOptions) {
		o.timing.CodexPoll, o.timing.CodexBind = 50*time.Millisecond, 1500*time.Millisecond
		o.timing.StartWatch = []time.Duration{time.Hour}
	}}, opts...)
	r := newRig(t, opts...)
	r.writeEnv(map[string]string{fakeCodexEnv: mode})
	return r, r.newRepo("demo")
}

func codexItem(r *rig, rp repo, mutate ...func(*protocol.LaunchItem)) protocol.LaunchItem {
	return r.launchItem(rp, append([]func(*protocol.LaunchItem){func(l *protocol.LaunchItem) { l.Provider = protocol.ProviderCodex }}, mutate...)...)
}

// trustedTable is the -c value that trusts a working directory for one Codex process.
func trustedTable(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return `projects={"` + resolved + `"={trust_level="trusted"}}`
}

func TestACodexLaunchBindsItsThreadThroughTheWriterLock(t *testing.T) {
	r, rp := codexRig(t, "lock")
	item := codexItem(r, rp, func(l *protocol.LaunchItem) { l.Model = "gpt-x"; l.Prompt = "do the thing" })
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)

	bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
	if bound.Method != protocol.BindWriterLock || bound.ProviderSessionID != fakeThread || bound.Generation != 1 {
		t.Errorf("bound = %+v", bound)
	}
	rec := r.record()
	if want := []string{"--no-daemon", "-m", "gpt-x", "-c", trustedTable(t, rp.checkout), promptInstruction(r, item)}; !slices.Equal(rec.Args, want) {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
	}
	// A Codex launch has no session ID to tell discovery: the thread is found later.
	noted := r.discovery.noted()
	if len(noted) != 1 || noted[0].ProviderSessionID != "" || noted[0].Provider != "codex" {
		t.Errorf("NoteLaunch got %+v", noted)
	}
}

func TestACodexLaunchWithNoLockBindsItsRollout(t *testing.T) {
	r, rp := codexRig(t, "rollout")
	r.applyLaunch(codexItem(r, rp))
	bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
	if bound.Method != protocol.BindRolloutMatch || bound.ProviderSessionID != fakeThread {
		t.Errorf("bound = %+v", bound)
	}
}

func TestACodexLaunchWithTwoCandidateRolloutsIsLeftUnbound(t *testing.T) {
	r, rp := codexRig(t, "two")
	r.applyLaunch(codexItem(r, rp))
	unbound := decode[protocol.SessionUnbound](t, r.waitEvent(protocol.EventSessionUnbound, 1))
	if unbound.Reason != protocol.UnboundAmbiguous || len(unbound.Candidates) != 2 {
		t.Errorf("unbound = %+v", unbound)
	}
	if got := r.events.ofType(protocol.EventSessionProviderSessionBound); len(got) != 0 {
		t.Errorf("an ambiguous launch was bound: %+v", got)
	}
	// The lane keeps running without a provider ID.
	if !r.screenHas(session(codexItemLane(r)), "fake codex ready") {
		t.Error("the session did not keep running")
	}
}

// codexItemLane returns the lane of the only launch of a rig.
func codexItemLane(r *rig) string {
	return string(r.events.ofType(protocol.EventSessionLaunchStarted)[0].LaneID)
}

func TestACodexLaunchThatWritesNothingIsUnboundAfterItsWait(t *testing.T) {
	r, rp := codexRig(t, "none")
	r.applyLaunch(codexItem(r, rp))
	unbound := decode[protocol.SessionUnbound](t, r.waitEvent(protocol.EventSessionUnbound, 1))
	if unbound.Reason != protocol.UnboundNoRollout {
		t.Errorf("unbound = %+v", unbound)
	}
}

func TestCodexLaunchesInOneDirectoryTakeTurnsUntilTheFirstIsBound(t *testing.T) {
	r, rp := codexRig(t, "none")
	first, second := codexItem(r, rp), codexItem(r, rp)
	r.apply(protocol.DesiredState{Rev: 1, Launches: []protocol.LaunchItem{first, second}})
	r.waitEvent(protocol.EventSessionLaunchStarted, 2)
	// The first launch looks for its thread until its wait is over, and the second starts only after that.
	var order []string
	for _, e := range r.events.all() {
		switch e.Type {
		case protocol.EventSessionLaunchStarted, protocol.EventSessionUnbound:
			order = append(order, e.Type)
		}
	}
	want := []string{protocol.EventSessionLaunchStarted, protocol.EventSessionUnbound, protocol.EventSessionLaunchStarted}
	if !slices.Equal(order, want) {
		t.Errorf("events = %v, want %v", order, want)
	}
}

func TestCodexLaunchesInDifferentDirectoriesDoNotWaitForEachOther(t *testing.T) {
	r, rp := codexRig(t, "none", func(o *rigOptions) { o.timing.CodexBind = 30 * time.Second })
	first := codexItem(r, rp)
	second := codexItem(r, rp)
	r.worktreeOf(&second, "lab/second")
	r.apply(protocol.DesiredState{Rev: 1, Launches: []protocol.LaunchItem{first, second}})
	// Neither launch finds a thread for half a minute, and both start.
	r.waitEvent(protocol.EventSessionLaunchStarted, 2)
	if got := r.events.ofType(protocol.EventSessionUnbound); len(got) != 0 {
		t.Errorf("the launches did not run side by side: %+v", got)
	}
}

func TestPermissionModesBecomeProviderFlags(t *testing.T) {
	cases := []struct {
		provider, mode string
		want           []string
	}{
		{"claude", "default", nil},
		{"claude", "acceptEdits", []string{"--permission-mode", "acceptEdits"}},
		{"claude", "bypassPermissions", []string{"--permission-mode", "bypassPermissions"}},
		{"codex", "default", nil},
		{"codex", "full_auto", []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}},
		{"codex", "bypass", []string{"--dangerously-bypass-approvals-and-sandbox"}},
	}
	for _, tc := range cases {
		t.Run(tc.provider+"/"+tc.mode, func(t *testing.T) {
			r, rp := codexRig(t, "none")
			item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Provider, l.PermissionMode = tc.provider, tc.mode })
			r.applyLaunch(item)
			r.waitEvent(protocol.EventSessionLaunchStarted, 1)
			rec := r.record()
			for _, flag := range tc.want {
				if !slices.Contains(rec.Args, flag) {
					t.Errorf("args %q lack %q", rec.Args, flag)
				}
			}
			if tc.want == nil && (slices.Contains(rec.Args, "--permission-mode") || slices.Contains(rec.Args, "--sandbox")) {
				t.Errorf("the default mode passed a permission flag: %q", rec.Args)
			}
		})
	}
}

func TestResumeLaunches(t *testing.T) {
	t.Run("claude resumes the session it is given and binds it", func(t *testing.T) {
		r, rp := codexRig(t, "none")
		item := r.launchItem(rp, func(l *protocol.LaunchItem) {
			l.Generation = 2
			l.ResumeProviderSessionID = "6f1c0000-0000-4000-8000-000000000001"
		})
		r.applyLaunch(item)
		bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
		if bound.ProviderSessionID != item.ResumeProviderSessionID || bound.Method != protocol.BindFlag || bound.Generation != 2 {
			t.Errorf("bound = %+v", bound)
		}
		rec := r.record()
		if slices.Contains(rec.Args, "--session-id") || !slices.Contains(rec.Args, "--resume") {
			t.Errorf("the CLI ran with %q: a resume passes --resume and no --session-id", rec.Args)
		}
	})
	t.Run("codex resumes through its resume command", func(t *testing.T) {
		r, rp := codexRig(t, "none")
		item := codexItem(r, rp, func(l *protocol.LaunchItem) {
			l.ResumeProviderSessionID = "6f1c0000-0000-4000-8000-000000000002"
			l.Prompt = "carry on"
		})
		r.applyLaunch(item)
		r.waitEvent(protocol.EventSessionLaunchStarted, 1)
		want := []string{"--no-daemon", "-c", trustedTable(t, rp.checkout), "resume", item.ResumeProviderSessionID, promptInstruction(r, item)}
		if rec := r.record(); !slices.Equal(rec.Args, want) {
			t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
		}
	})
}

func TestEveryPromptGoesToAFile(t *testing.T) {
	for _, provider := range []string{protocol.ProviderClaude, protocol.ProviderCodex} {
		for _, long := range []string{"assignment line", strings.Repeat("assignment line\n", 700), "--dangerous"} {
			t.Run(provider+"/"+fmt.Sprint(len(long)), func(t *testing.T) {
				r, rp := codexRig(t, "none")
				item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Prompt = long; l.Provider = provider })
				r.applyLaunch(item)
				r.waitEvent(protocol.EventSessionLaunchStarted, 1)
				path := filepath.Join(r.state, "launch", item.LaunchID, "prompt.md")
				want := "Read your assignment in " + path + " and follow it."
				if rec := r.record(); rec.Args[len(rec.Args)-1] != want {
					t.Errorf("last argument = %q, want %q", rec.Args[len(rec.Args)-1], want)
				}
				if raw, err := os.ReadFile(path); err != nil || string(raw) != long {
					t.Errorf("the prompt file: %d bytes, %v", len(raw), err)
				}
				if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
					t.Errorf("prompt file mode = %v, %v", info, err)
				}
			})
		}
	}
}

func TestAPromptThatLooksLikeAFlagFollowsTheEndOfOptions(t *testing.T) {
	r, rp := codexRig(t, "none")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Prompt = "--dangerous" })
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	args := r.record().Args
	if n := len(args); n < 1 || args[n-1] != promptInstruction(r, item) {
		t.Errorf("args = %q", args)
	}
}

// A Codex launch on a machine with `atc` gets the notice hook, trusted for the one process, after the folder trust;
// without `atc` it gets none (the other tests).
func TestACodexLaunchGetsTheMessageNoticeHook(t *testing.T) {
	r, rp := codexRig(t, "lock", func(o *rigOptions) { o.timing.CodexHookQuiet = 300 * time.Millisecond })
	atc := installLab(t, r)
	item := codexItem(r, rp, func(l *protocol.LaunchItem) { l.Prompt = "do the thing" })
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if len(started.Warnings) != 0 {
		t.Errorf("a Codex that trusts the hook started with warnings %q", started.Warnings)
	}
	notice := terminal.CodexNotice(atc, "9.9.9")
	if len(notice) != 2 {
		t.Fatalf("no notice for the fake Codex 9.9.9: %q", notice)
	}
	want := append(append([]string{"--no-daemon", "-c", trustedTable(t, rp.checkout)}, notice...), promptInstruction(r, item))
	if rec := r.record(); !slices.Equal(rec.Args, want) {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
	}
}

// installLab puts an `atc` where the handler looks for tools, so Codex launches get the notice hook.
func installLab(t *testing.T, r *rig) string {
	t.Helper()
	atc := filepath.Join(r.bin, "atc")
	if err := os.WriteFile(atc, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return atc
}

// A Codex that does not take the hook as trusted stops at "Hooks need review", a second after its composer shows
// (the fake does as Codex 0.172.0 does with a wrong hash). atcd presses Escape, the session goes on in the same
// process without the hook, and the launch reports the warning notice_hook_untrusted.
func TestACodexLaunchThatStopsAtTheHookReviewSkipsItAndWarns(t *testing.T) {
	r, rp := codexRig(t, "lock", func(o *rigOptions) { o.timing.CodexHookWait, o.timing.CodexHookQuiet = 10*time.Second, 3*time.Second })
	r.writeEnv(map[string]string{fakeCodexEnv: "lock", fakeModeEnv: "hookreview", fakeReviewDelayEnv: "1s"})
	installLab(t, r)
	item := codexItem(r, rp)
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if !slices.Equal(started.Warnings, []string{protocol.WarningNoticeHookUntrusted}) {
		t.Fatalf("warnings = %q, want %s", started.Warnings, protocol.WarningNoticeHookUntrusted)
	}
	if rec := r.record(); started.PID != rec.PID {
		t.Errorf("the launch reports pid %d, the CLI runs as %d: the process was replaced", started.PID, rec.PID)
	}
	waitFor(t, "the session past the dialog", func() bool { return r.screenHas(session(item.LaneID), "fake codex ready") })
	if r.screenHas(session(item.LaneID), "Hooks need review") {
		t.Error("the dialog is still on the screen")
	}
	if !strings.Contains(r.logs.String(), "codex hook trust did not match; launched without the mid-turn notice") {
		t.Errorf("the log does not say why:\n%s", r.logs.String())
	}
	bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
	if bound.ProviderSessionID != fakeThread {
		t.Errorf("bound = %+v", bound)
	}
}

// A dialog that shows after the launch was reported, later than the quiet wait, is skipped all the same by the watch
// that goes on in the background: the session never stays stopped at it. Only the log says so.
func TestALateHookReviewIsSkippedAfterTheLaunchIsReported(t *testing.T) {
	r, rp := codexRig(t, "lock", func(o *rigOptions) {
		o.timing.CodexHookWait, o.timing.CodexHookQuiet = 10*time.Second, 300*time.Millisecond
	})
	r.writeEnv(map[string]string{fakeCodexEnv: "lock", fakeModeEnv: "hookreview", fakeReviewDelayEnv: "1500ms"})
	installLab(t, r)
	item := codexItem(r, rp)
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if len(started.Warnings) != 0 {
		t.Fatalf("the launch was reported before the dialog, with warnings %q", started.Warnings)
	}
	waitFor(t, "the session past the late dialog", func() bool { return r.screenHas(session(item.LaneID), "fake codex ready") })
	if !strings.Contains(r.logs.String(), "codex hook trust did not match; launched without the mid-turn notice") {
		t.Errorf("the log does not say why:\n%s", r.logs.String())
	}
}

func promptInstruction(r *rig, item protocol.LaunchItem) string {
	return "Read your assignment in " + filepath.Join(r.state, "launch", item.LaunchID, "prompt.md") + " and follow it."
}
