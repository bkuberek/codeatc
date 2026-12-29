package terminal_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestLaunchInTheCheckoutOnTheManagedSocket(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Prompt = "fix the bug"; l.Model = "opus"; l.PermissionMode = "plan" })
	r.applyLaunch(item)

	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.LaunchID != item.LaunchID || !started.TmuxConsole || started.CWD != rp.checkout || started.WorktreePath != "" {
		t.Errorf("launch_started = %+v", started)
	}
	if want := session(item.LaneID) + ":"; !strings.HasPrefix(started.TmuxTarget, want) || !strings.Contains(started.TmuxTarget, ".%") {
		t.Errorf("tmux_target = %q, want %s@<window>.%%<pane>", started.TmuxTarget, want)
	}
	if !strings.HasSuffix(started.TmuxSocket, "/"+r.socket) {
		t.Errorf("tmux_socket = %q, want the full path of %s", started.TmuxSocket, r.socket)
	}
	if started.PID < 1 || started.ProcessStartedAt < 1 || started.CLIVersion != "9.9.9" {
		t.Errorf("process facts = %+v", started)
	}
	started0 := r.events.ofType(protocol.EventSessionLaunchStarted)[0]
	if started0.LaneID != protocol.NullString(item.LaneID) || started0.Generation != 1 {
		t.Errorf("the event names lane %q generation %d", started0.LaneID, started0.Generation)
	}

	// The session carries the options that make it recognizable after any restart.
	ctx := context.Background()
	for key, want := range map[string]string{"@lab_lane": item.LaneID, "@lab_launch": item.LaunchID, "@lab_generation": "1"} {
		if got, err := r.console.SessionOption(ctx, session(item.LaneID), key); err != nil || got != want {
			t.Errorf("%s = %q, %v, want %q", key, got, err, want)
		}
	}
	// The pane is the CLI's own process, named after the provider.
	sessions, err := r.console.ListSessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].Name != session(item.LaneID) {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}

	// The provider's session ID is the one passed with --session-id, bound with method flag.
	rec := r.record()
	bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
	if bound.Method != protocol.BindFlag || bound.Generation != 1 {
		t.Errorf("bound = %+v", bound)
	}
	name := "demo-worker-" + strings.ToLower(item.LaneID[len(item.LaneID)-6:])
	wantArgs := []string{"--session-id", bound.ProviderSessionID, "--name", name, "--remote-control", name, "--settings", `{"promptSuggestionEnabled":false}`,
		"--model", "opus", "--permission-mode", "plan", promptInstruction(r, item)}
	if !slices.Equal(rec.Args, wantArgs) {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, wantArgs)
	}
	if len(bound.ProviderSessionID) != 36 || bound.ProviderSessionID[14] != '4' {
		t.Errorf("session ID %q is not a version 4 UUID", bound.ProviderSessionID)
	}
	if rec.PID != started.PID || !strings.HasSuffix(rec.CWD, filepath.Base(rp.checkout)) {
		t.Errorf("the CLI is process %d in %s, want %d in %s", rec.PID, rec.CWD, started.PID, rp.checkout)
	}
	for key, want := range map[string]string{
		"ATC_LANE_ID": item.LaneID, "ATC_HANDLE": item.Handle, "ATC_GENERATION": "1", "ATC_LAUNCH_ID": item.LaunchID, "ATC_ROLE": "worker",
		"ATC_PROJECT": "demo", "ATC_MACHINE": "testbox", "CODEX_HOME": r.codexHome, "HOME": r.home,
		// The old names, until v1.0.0 (deployment.md, "Old environment names").
		"LAB_LANE_ID": item.LaneID, "LAB_HANDLE": item.Handle, "LAB_GENERATION": "1", "LAB_LAUNCH_ID": item.LaunchID,
		"LAB_ROLE": "worker", "LAB_PROJECT": "demo", "LAB_MACHINE": "testbox",
	} {
		if rec.Env[key] != want {
			t.Errorf("the CLI's %s = %q, want %q", key, rec.Env[key], want)
		}
	}
	if _, set := rec.Env["ATC_ISSUE"]; set {
		t.Error("ATC_ISSUE is set for a launch with no issue")
	}
	if _, set := rec.Env["LAB_BEADS_ISSUE"]; set {
		t.Error("LAB_BEADS_ISSUE is set for a launch with no issue")
	}
	if !strings.Contains(rec.Env["PATH"], ".local/share/mise/shims") {
		t.Errorf("PATH = %q", rec.Env["PATH"])
	}

	// Discovery is told of the process before the provider writes anything.
	noted := r.discovery.noted()
	if len(noted) != 1 || noted[0] != (terminal.Launch{
		LaunchID: item.LaunchID,
		LaneID:   item.LaneID, Generation: 1, Provider: "claude", ProviderSessionID: bound.ProviderSessionID,
		PID: started.PID, ProcessStartedAt: started.ProcessStartedAt,
	}) {
		t.Errorf("NoteLaunch got %+v", noted)
	}
	waitFor(t, "the pane to show the CLI", func() bool { return r.screenHas(session(item.LaneID), "fake claude ready") })
	if r.host.outcome("launch:"+item.LaunchID) != "started" {
		t.Errorf("the journal records %q for the launch", r.host.outcome("launch:"+item.LaunchID))
	}
}

func TestLaunchInANewWorktree(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	// An item stored before handles: no handle, so the CLI's name is the old default, <project>-<role>-<issue>.
	item := r.legacyItem(rp, func(l *protocol.LaunchItem) { l.BeadsIssue = "cfg-42" })
	r.worktreeOf(&item, "lab/cfg-42")
	// A commit on origin that the checkout has not fetched: the worktree must start from the fetched base.
	other := filepath.Join(filepath.Dir(rp.checkout), "other")
	git(t, filepath.Dir(rp.checkout), "clone", rp.origin, other)
	if err := os.WriteFile(filepath.Join(other, "NEW.md"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, other, "add", ".")
	git(t, other, "commit", "-m", "second")
	git(t, other, "push", "origin", "main")

	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.WorktreePath != item.Worktree.Path || started.Branch != "lab/cfg-42" || started.CWD != item.Worktree.Path {
		t.Errorf("launch_started = %+v", started)
	}
	if len(started.Warnings) != 0 {
		t.Errorf("warnings = %v", started.Warnings)
	}
	if got := git(t, item.Worktree.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "lab/cfg-42" {
		t.Errorf("the worktree is on %q", got)
	}
	if _, err := os.Stat(filepath.Join(item.Worktree.Path, "NEW.md")); err != nil {
		t.Errorf("the worktree does not start from the fetched origin/main: %v", err)
	}
	rec := r.record()
	if rec.Env["ATC_ISSUE"] != "cfg-42" {
		t.Error("missing ATC_ISSUE")
	}
	if rec.Env["LAB_ISSUE"] != "cfg-42" {
		t.Errorf("LAB_ISSUE = %q", rec.Env["LAB_ISSUE"])
	}
	if rec.Env["LAB_BEADS_ISSUE"] != "cfg-42" {
		t.Errorf("LAB_BEADS_ISSUE = %q", rec.Env["LAB_BEADS_ISSUE"])
	}
	if !strings.HasSuffix(rec.CWD, item.LaneID) {
		t.Errorf("the CLI runs in %q, want the worktree of the lane", rec.CWD)
	}
	if want := "demo-worker-cfg-42"; !slices.Contains(rec.Args, want) {
		t.Errorf("the session name is not %q: %q", want, rec.Args)
	}
}

func TestAWorktreeLaunchSurvivesAFailedFetchAndReusesAWorktree(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	// Break the remote: the fetch fails, and the worktree starts from the local main with a warning.
	if err := os.Rename(rp.origin, rp.origin+".gone"); err != nil {
		t.Fatal(err)
	}
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/"+strings.ToLower(item.LaneID))
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if !slices.Equal(started.Warnings, []string{"fetch_failed"}) {
		t.Errorf("warnings = %v, want fetch_failed", started.Warnings)
	}

	// A retried launch of the same lane (a new launch ID, as a relaunch has) finds its worktree on the branch.
	if err := r.console.Close(context.Background(), session(item.LaneID)); err != nil {
		t.Fatal(err)
	}
	again := item
	again.LaunchID, again.Generation = protocol.NewULID(), 2
	alias := filepath.Join(t.TempDir(), "Worktrees")
	if err := os.Symlink(filepath.Dir(item.Worktree.Path), alias); err != nil {
		t.Fatal(err)
	}
	worktree := *item.Worktree
	worktree.Path = filepath.Join(alias, filepath.Base(item.Worktree.Path))
	again.Worktree = &worktree
	r.applyLaunch(again)
	second := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 2))
	if second.WorktreePath != again.Worktree.Path {
		t.Errorf("the second launch used %q", second.WorktreePath)
	}
}

func TestLaunchFailuresAreReportedWithTheirCodes(t *testing.T) {
	rp := func(r *rig) repo { return r.newRepo("demo") }
	cases := []struct {
		name   string
		setup  func(r *rig)
		mutate func(r *rig, rp repo, l *protocol.LaunchItem)
		code   string
		detail string
	}{
		{name: "expired", mutate: func(_ *rig, _ repo, l *protocol.LaunchItem) { l.ExpiresAt = time.Now().Add(-time.Second).UnixMilli() },
			code: protocol.LaunchExpired},
		{name: "cli missing", setup: func(r *rig) { _ = os.Remove(filepath.Join(r.bin, "claude")) }, code: protocol.LaunchCLIMissing},
		{name: "signed out", setup: func(r *rig) {
			if err := os.WriteFile(filepath.Join(r.bin, "signed-out"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, code: protocol.LaunchNotLoggedIn},
		{name: "env file readable by others", setup: func(r *rig) {
			if err := os.Chmod(r.envFile, 0o644); err != nil {
				t.Fatal(err)
			}
		}, code: protocol.LaunchSpawnFailed, detail: "mode 0644"},
		{name: "permission mode of another provider", mutate: func(_ *rig, _ repo, l *protocol.LaunchItem) { l.PermissionMode = "full_auto" },
			code: protocol.LaunchSpawnFailed},
		{name: "checkout missing and not cloneable", mutate: func(r *rig, _ repo, l *protocol.LaunchItem) {
			l.Project.CheckoutPath = filepath.Join(r.home, "nowhere", "checkout")
			l.Project.RepoURL = filepath.Join(r.home, "no-such-repo.git")
		}, code: protocol.LaunchCheckoutMissing, detail: "nowhere/checkout could not be cloned: fatal:"},
		{name: "invalid branch", mutate: func(r *rig, _ repo, l *protocol.LaunchItem) { r.worktreeOf(l, "bad..branch") }, code: protocol.LaunchWorktreeFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			repository := rp(r)
			if tc.setup != nil {
				tc.setup(r)
			}
			item := r.launchItem(repository)
			if tc.mutate != nil {
				tc.mutate(r, repository, &item)
			}
			r.applyLaunch(item)
			failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
			if failed.Code != tc.code || failed.LaunchID != item.LaunchID {
				t.Errorf("launch_failed = %+v, want code %s", failed, tc.code)
			}
			if tc.detail != "" && !strings.Contains(failed.Detail, tc.detail) {
				t.Errorf("detail = %q, want it to hold %q", failed.Detail, tc.detail)
			}
			waitFor(t, "the outcome in the journal", func() bool { return r.host.outcome("launch:"+item.LaunchID) == "failed:"+tc.code })
			if got := r.events.ofType(protocol.EventSessionLaunchStarted); len(got) != 0 {
				t.Errorf("a failed launch reported a start: %+v", got)
			}
			if sessions, err := r.console.ListSessions(context.Background()); err == nil && len(sessions) != 0 {
				t.Errorf("a failed launch left tmux sessions: %+v", sessions)
			}
		})
	}
}

func TestLaunchWithoutTmuxFailsWithTmuxMissing(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.noTmux = true })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.applyLaunch(item)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchTmuxMissing {
		t.Errorf("code = %s", failed.Code)
	}
}

func TestACloneIsMadeWhenTheCheckoutIsMissing(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Project.CheckoutPath = filepath.Join(r.home, "development", "owner", "demo")
	})
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.CWD != item.Project.CheckoutPath {
		t.Errorf("cwd = %q", started.CWD)
	}
	if _, err := os.Stat(filepath.Join(item.Project.CheckoutPath, "README.md")); err != nil {
		t.Errorf("the checkout was not cloned: %v", err)
	}
}

// An empty directory at the checkout path is missing too: the launch clones into it, as Clone here does, so a
// checkout reported missing is there after the next launch (terminal.md, "Worktrees").
func TestACloneFillsAnEmptyCheckoutDirectory(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Project.CheckoutPath = filepath.Join(r.home, "development", "owner", "empty")
	})
	if err := os.MkdirAll(item.Project.CheckoutPath, 0o755); err != nil {
		t.Fatal(err)
	}
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.CWD != item.Project.CheckoutPath {
		t.Errorf("cwd = %q", started.CWD)
	}
	if _, err := os.Stat(filepath.Join(item.Project.CheckoutPath, "README.md")); err != nil {
		t.Errorf("the empty directory was not cloned into: %v", err)
	}
}

// A launch never starts in a directory that is not a repository: one that holds files of its own is refused, and
// one that holds only other checkouts of the registry is cloned around them (terminal.md, "Worktrees").
func TestALaunchNeedsARepositoryAtItsCheckout(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	plain := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Project.CheckoutPath = filepath.Join(r.home, "development", "owner", "plain")
	})
	if err := os.MkdirAll(plain.Project.CheckoutPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain.Project.CheckoutPath, "notes.md"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.applyLaunch(plain)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchCheckoutMissing || !strings.Contains(failed.Detail, "is not a Git repository") {
		t.Fatalf("launch_failed = %+v", failed)
	}
	if body, err := os.ReadFile(filepath.Join(plain.Project.CheckoutPath, "notes.md")); err != nil || string(body) != "mine\n" {
		t.Fatalf("the directory's file after the refusal: %q, %v", body, err)
	}

	// A workspace that holds only a checkout the registry names inside it is cloned around it.
	workspace := filepath.Join(r.home, "development", "owner", "workspace")
	inner := filepath.Join(workspace, "docs")
	git(t, filepath.Dir(rp.checkout), "clone", rp.origin, inner)
	r.host.mu.Lock()
	r.host.projects = []protocol.ProjectRef{{ID: protocol.NewULID(), Slug: "demo", Repositories: []protocol.RepositoryRef{
		{ID: protocol.NewULID(), Slug: "demo", RepoURL: rp.origin, CheckoutPath: workspace, DefaultBranch: "main"},
		{ID: protocol.NewULID(), Slug: "docs", RepoURL: rp.origin, CheckoutPath: inner, DefaultBranch: "main"},
	}}}
	r.host.mu.Unlock()
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.Project.CheckoutPath = workspace })
	r.apply(protocol.DesiredState{Rev: 2, Launches: []protocol.LaunchItem{plain, item}})
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.CWD != workspace {
		t.Errorf("cwd = %q", started.CWD)
	}
	for _, want := range []string{filepath.Join(workspace, ".git"), filepath.Join(workspace, "README.md"), filepath.Join(inner, ".git")} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("after the launch: %v", err)
		}
	}
}

// A launch refuses a repository URL with credentials, as Clone here does.
func TestALaunchRefusesAURLWithCredentials(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Project.CheckoutPath = filepath.Join(r.home, "development", "owner", "secret")
		l.Project.RepoURL = "https://user:token@example.invalid/owner/secret.git"
	})
	r.applyLaunch(item)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchCheckoutMissing || !strings.Contains(failed.Detail, "cannot be cloned") || strings.Contains(failed.Detail, "token") {
		t.Fatalf("launch_failed = %+v", failed)
	}
	if _, err := os.Stat(item.Project.CheckoutPath); !os.IsNotExist(err) {
		t.Fatalf("a refused launch wrote its checkout: %v", err)
	}
}

func TestACliThatExitsAtStartIsReportedWithItsScreen(t *testing.T) {
	r := newRig(t, fastStart())
	r.writeEnv(map[string]string{fakeModeEnv: "exit"})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.applyLaunch(item)

	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchExitedAtStart || failed.ExitCode == nil || *failed.ExitCode != 3 {
		t.Fatalf("launch_failed = %+v", failed)
	}
	if !strings.Contains(failed.ScreenTail, "boom: the fake CLI cannot start") || !strings.Contains(failed.ScreenTail, "second line of the failure") {
		t.Errorf("screen_tail = %q", failed.ScreenTail)
	}
	if len(failed.ScreenTail) > protocol.MaxScreenTail {
		t.Errorf("screen_tail is %d bytes", len(failed.ScreenTail))
	}
	// The dead pane stays, so the owner can read it.
	if !r.screenHas(session(item.LaneID), "boom") {
		t.Error("the dead pane is not readable")
	}
}

func TestADeadPaneIsClosedAfterItsTimeAndItsWorktreeCleaned(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) {
		o.timing.DeadPaneKept, o.timing.ReapEvery = 300*time.Millisecond, 100*time.Millisecond
	})
	r.writeEnv(map[string]string{fakeModeEnv: "exit"})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.worktreeOf(&item, "lab/dead")
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchFailed, 1)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("logs:\n%s", r.logs.String())
		}
	})
	waitFor(t, "the dead pane to be closed", func() bool {
		sessions, err := r.console.ListSessions(context.Background())
		return err != nil || len(sessions) == 0
	})
	// The worktree of the dead launch had nothing in it, so it is removed with its branch.
	waitFor(t, "the worktree to be removed", func() bool { return len(r.events.ofType(protocol.EventSessionWorktreeRemoved)) == 1 })
	if _, err := os.Stat(item.Worktree.Path); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
}

func TestADuplicateLaunchStartsOneSession(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)

	// The same snapshot arrives several times while the launch runs, and once more after it finished.
	for range 3 {
		r.applyLaunch(item)
	}
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	waitFor(t, "the outcome in the journal", func() bool { return r.host.outcome("launch:"+item.LaunchID) == "started" })
	r.applyLaunch(item)
	time.Sleep(300 * time.Millisecond)
	if got := len(r.events.ofType(protocol.EventSessionLaunchStarted)); got != 1 {
		t.Errorf("%d launch_started events for one launch", got)
	}
	sessions, err := r.console.ListSessions(context.Background())
	if err != nil || len(sessions) != 1 {
		t.Errorf("sessions = %+v, %v", sessions, err)
	}
	if got := len(r.discovery.noted()); got != 1 {
		t.Errorf("discovery was told of %d launches", got)
	}
}

func TestALaunchForARunningLaneIsBusyAndTouchesNothing(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))

	// Another launch for the same lane (a new launch ID) while the pane runs.
	other := item
	other.LaunchID, other.Generation = protocol.NewULID(), 2
	r.applyLaunch(other)
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchLaneBusy || failed.LaunchID != other.LaunchID {
		t.Errorf("launch_failed = %+v", failed)
	}
	pane, err := r.console.Pane(context.Background(), session(item.LaneID))
	if err != nil || pane.Dead || pane.PID != started.PID {
		t.Errorf("the running process was touched: %+v, %v", pane, err)
	}
}

func TestADeadPaneOfAnEarlierGenerationIsReplaced(t *testing.T) {
	r := newRig(t, fastStart())
	r.writeEnv(map[string]string{fakeModeEnv: "exit"})
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchFailed, 1)

	r.writeEnv(nil)
	next := item
	next.LaunchID, next.Generation = protocol.NewULID(), 2
	r.applyLaunch(next)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.LaunchID != next.LaunchID {
		t.Errorf("launch_started = %+v", started)
	}
	got, err := r.console.SessionOption(context.Background(), session(item.LaneID), "@lab_launch")
	if err != nil || got != next.LaunchID {
		t.Errorf("@lab_launch = %q, %v", got, err)
	}
}

func TestALaunchLabdCrashedInTheMiddleOfIsReportedFromItsSession(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	// The session exists with this launch's @lab_launch, as it does when atcd died between creating it and
	// reporting it, and the journal has no outcome.
	_, err := r.console.Open(context.Background(), openSpec(item, r))
	if err != nil {
		t.Fatal(err)
	}
	pane, err := r.console.Pane(context.Background(), session(item.LaneID))
	if err != nil {
		t.Fatal(err)
	}

	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.PID != pane.PID {
		t.Errorf("the recovered launch names process %d, want the pane's %d", started.PID, pane.PID)
	}
	time.Sleep(200 * time.Millisecond)
	sessions, _ := r.console.ListSessions(context.Background())
	if len(sessions) != 1 {
		t.Errorf("recovery started another session: %+v", sessions)
	}
	if r.host.outcome("launch:"+item.LaunchID) != "started" {
		t.Errorf("outcome = %q", r.host.outcome("launch:"+item.LaunchID))
	}
}

func TestAMachineThatTakesNoLaunchesLeavesThemPending(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	// accept_launches is false while the machine is unavailable: stops and relays still apply, launches wait.
	if err := r.handler.Apply(r.ctx, protocol.DesiredState{Rev: 1, AcceptLaunches: false, Launches: []protocol.LaunchItem{item}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.events.all(); len(got) != 0 {
		t.Errorf("a machine that takes no launches reported %+v", got)
	}
	if r.host.outcome("launch:"+item.LaunchID) != "" {
		t.Error("an item that was not started was recorded as applied")
	}
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
}

// The owner's launch over the machine's safeties (owner_override) is taken while the machine reports no capacity,
// beside a normal launch that stays pending; and it still fails what cannot work.
func TestANoCapacityMachineTakesOnlyTheOwnerOverride(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	normal := r.launchItem(rp)
	override := r.launchItem(rp, func(l *protocol.LaunchItem) { l.OwnerOverride = true })
	missing := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.OwnerOverride = true
		l.Mode, l.Directory = protocol.ModeDirectory, filepath.Join(r.home, "nowhere")
	})
	desired := protocol.DesiredState{Rev: 1, AcceptLaunches: false, Launches: []protocol.LaunchItem{normal, override, missing}}
	if err := r.handler.Apply(r.ctx, desired); err != nil {
		t.Fatal(err)
	}
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.LaunchID != override.LaunchID {
		t.Errorf("launch_started names %s, want the override %s", started.LaunchID, override.LaunchID)
	}
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.LaunchID != missing.LaunchID || failed.Code != protocol.LaunchCheckoutMissing {
		t.Errorf("launch_failed = %+v, want checkout_missing for the override in a missing directory", failed)
	}
	time.Sleep(300 * time.Millisecond)
	if got := r.host.outcome("launch:" + normal.LaunchID); got != "" {
		t.Errorf("a normal launch on a machine with no capacity was applied: %q", got)
	}
	sessions, err := r.console.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Name != session(override.LaneID) {
		t.Errorf("tmux sessions = %v, want only the override's", sessions)
	}
}

func TestApplyBeforeBindIsAnError(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.noBind = true })
	if err := r.handler.Apply(r.ctx, protocol.DesiredState{Rev: 1}); err == nil {
		t.Error("a handler that was never bound applied a snapshot")
	}
}

// A directory launch runs in the directory it names, as it is: no clone of a missing checkout, and no worktree.
func TestADirectoryLaunchRunsWhereItSays(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	dir := filepath.Join(r.home, "development", "workspace", "handoff")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	item := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Mode, l.Directory = protocol.ModeDirectory, dir
		l.Project.CheckoutPath = filepath.Join(r.home, "development", "owner", "missing")
	})
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if started.CWD != dir || started.WorktreePath != "" {
		t.Errorf("launch_started = %+v", started)
	}
	if _, err := os.Stat(item.Project.CheckoutPath); !os.IsNotExist(err) {
		t.Errorf("a directory launch cloned the checkout: %v", err)
	}

	// A directory that does not exist fails the launch.
	gone := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Mode, l.Directory = protocol.ModeDirectory, filepath.Join(r.home, "nowhere")
	})
	r.apply(protocol.DesiredState{Rev: 2, Launches: []protocol.LaunchItem{item, gone}})
	failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
	if failed.Code != protocol.LaunchCheckoutMissing || !strings.Contains(failed.Detail, "nowhere") {
		t.Errorf("launch_failed = %+v", failed)
	}
}

func TestDaemonCloneAndFetchKeepSSHAgentButSessionDropsIt(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.noBind = true })
	rp := r.newRepo("example")
	if err := os.RemoveAll(rp.checkout); err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	gitPath := filepath.Join(r.bin, "git")
	if err := os.Remove(gitPath); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(r.home, "git-calls")
	script := `#!/bin/sh
[ "$SSH_AUTH_SOCK" = /tmp/alpha.sock ] || exit 91
[ "$ATC_TEST_DAEMON" = alpha ] || exit 92
printf '%s\n' "$1" >> '` + calls + `'
exec '` + realGit + `' "$@"
`
	if err := os.WriteFile(gitPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	own := r.cfg.Environ()
	r.cfg.Environ = func() []string {
		return append(append([]string(nil), own...), "SSH_AUTH_SOCK=/tmp/alpha.sock", "ATC_TEST_DAEMON=alpha")
	}
	r.handler = terminal.New(r.cfg)
	if err := r.handler.Bind(r.ctx, r.host); err != nil {
		t.Fatal(err)
	}
	item := r.launchItem(rp)
	r.worktreeOf(&item, "feature/alpha")
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if len(started.Warnings) != 0 {
		t.Fatal("daemon fetch did not retain its credentials")
	}
	rec := r.record()
	if rec.Env["SSH_AUTH_SOCK"] != "" || rec.Env["ATC_TEST_DAEMON"] != "" {
		t.Fatal("session inherited daemon environment")
	}
	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"clone", "fetch"} {
		if !slices.Contains(strings.Fields(string(data)), command) {
			t.Fatalf("daemon did not run %s", command)
		}
	}
}
