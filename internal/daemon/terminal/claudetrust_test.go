package terminal_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The variables that steer a fake Claude Code in "trust" mode (testdata/fakecli).
const (
	fakeTrustPathEnv = "ATC_FAKE_TRUST_PATH"
	fakeTrustRepoEnv = "ATC_FAKE_TRUST_REPO"
)

func trustRig(t *testing.T) *rig {
	return newRig(t, func(o *rigOptions) {
		o.timing.ClaudeDialogWait, o.timing.ClaudeDialogQuiet = 20*time.Second, time.Second
	})
}

// A Claude Code worker in a worktree atcd made stops at "Trust this repository?", which names the project's checkout
// and the worktree it was opened from. With the project's setting on, atcd answers it, Down then Enter, and the
// session goes on in the same process; nothing is reported but the launch.
func TestAClaudeLaunchAnswersTheTrustDialogOfItsOwnWorktree(t *testing.T) {
	r := trustRig(t)
	rp := r.newRepo("example")
	r.writeEnv(map[string]string{fakeModeEnv: "trust", fakeTrustRepoEnv: rp.checkout})
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { r.worktreeOf(l, "x19-trust"); l.TrustOwnDirs = true })
	r.applyLaunch(item)
	started := r.launched(item)
	waitFor(t, "the session past the trust dialog", func() bool { return r.screenHas(session(item.LaneID), "fake claude ready") })
	if rec := r.record(); rec.PID != started.PID {
		t.Errorf("the launch reports pid %d, the CLI runs as %d", started.PID, rec.PID)
	}
	if !strings.Contains(r.logs.String(), "answered Claude Code's trust dialog") {
		t.Errorf("the log does not say it answered:\n%s", r.logs.String())
	}
	if got := r.events.ofType(protocol.EventSessionDialogWaiting); len(got) != 0 {
		t.Errorf("an answered dialog was reported: %+v", got)
	}
}

// In a checkout launch Claude Code asks about the folder, the checkout itself.
func TestAClaudeLaunchAnswersTheTrustDialogOfItsCheckout(t *testing.T) {
	r := trustRig(t)
	rp := r.newRepo("example")
	r.writeEnv(map[string]string{fakeModeEnv: "trust"})
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.TrustOwnDirs = true })
	r.applyLaunch(item)
	r.launched(item)
	waitFor(t, "the session past the trust dialog", func() bool { return r.screenHas(session(item.LaneID), "fake claude ready") })
}

// A trust dialog atcd may not answer, and any other first-run dialog, is reported once and left as it is: no key
// reaches it, and the selection stays on "No, exit".
func TestAClaudeLaunchReportsADialogItLeaves(t *testing.T) {
	for _, c := range []struct {
		name, dialog, cause, shows string
		env                        func(rp repo) map[string]string
		trust                      bool
	}{
		{"the setting is off", protocol.DialogTrust, protocol.DialogTrustOff, "❯ No, exit",
			func(rp repo) map[string]string {
				return map[string]string{fakeModeEnv: "trust", fakeTrustRepoEnv: rp.checkout}
			}, false},
		{"the dialog names another folder", protocol.DialogTrust, protocol.DialogOutsideProject, "❯ No, exit",
			func(rp repo) map[string]string {
				return map[string]string{fakeModeEnv: "trust", fakeTrustRepoEnv: rp.checkout, fakeTrustPathEnv: filepath.Dir(rp.checkout)}
			}, true},
		{"the dialog names another repository", protocol.DialogTrust, protocol.DialogOutsideProject, "❯ No, exit",
			func(rp repo) map[string]string {
				return map[string]string{fakeModeEnv: "trust", fakeTrustRepoEnv: filepath.Dir(rp.checkout)}
			}, true},
		{"the theme picker", protocol.DialogTheme, protocol.DialogNotAnswered, "Choose the text style",
			func(repo) map[string]string { return map[string]string{fakeModeEnv: "theme"} }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := trustRig(t)
			rp := r.newRepo("example")
			r.writeEnv(c.env(rp))
			item := r.launchItem(rp, func(l *protocol.LaunchItem) { r.worktreeOf(l, "x19-trust"); l.TrustOwnDirs = c.trust })
			r.applyLaunch(item)
			r.waitEvent(protocol.EventSessionLaunchStarted, 1)
			got := decode[protocol.DialogWaiting](t, r.waitEvent(protocol.EventSessionDialogWaiting, 1))
			want := protocol.DialogWaiting{LaunchID: item.LaunchID, Generation: item.Generation, Dialog: c.dialog, Cause: c.cause}
			if got != want {
				t.Fatalf("dialog_waiting = %+v, want %+v", got, want)
			}
			if !r.screenHas(session(item.LaneID), c.shows) || r.screenHas(session(item.LaneID), "fake claude ready") {
				t.Error("a key reached the dialog")
			}
		})
	}
}
