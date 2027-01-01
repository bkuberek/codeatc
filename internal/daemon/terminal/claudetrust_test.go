package terminal_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The variables that steer a fake Claude Code in "trust" mode (testdata/fakecli).
const (
	fakeTrustPathEnv   = "ATC_FAKE_TRUST_PATH"
	fakeTrustRepoEnv   = "ATC_FAKE_TRUST_REPO"
	fakeTrustBorderEnv = "ATC_FAKE_TRUST_BORDER"
	fakeTrustStuckEnv  = "ATC_FAKE_TRUST_STUCK"
	fakeKeysEnv        = "ATC_FAKE_KEYS"
)

func trustRig(t *testing.T) *rig { return trustRigWaiting(t, 20*time.Second) }

func trustRigWaiting(t *testing.T, wait time.Duration) *rig {
	return newRig(t, func(o *rigOptions) {
		o.timing.ClaudeDialogWait, o.timing.ClaudeDialogQuiet = wait, time.Second
	})
}

// keysRead is what a fake Claude Code read, one key a line, once it has read n keys.
func keysRead(t *testing.T, path string, n int) []string {
	t.Helper()
	var keys []string
	waitFor(t, fmt.Sprintf("%d keys read", n), func() bool {
		raw, _ := os.ReadFile(path)
		keys = strings.Fields(string(raw))
		return len(keys) >= n
	})
	return keys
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
		// Its own worktree, but with a path row that is only the box border: still the trust dialog, refused at once
		// rather than left unrecognized until the deadline.
		{"a path row holds only the border", protocol.DialogTrust, protocol.DialogOutsideProject, "❯ No, exit",
			func(rp repo) map[string]string {
				return map[string]string{fakeModeEnv: "trust", fakeTrustRepoEnv: rp.checkout, fakeTrustBorderEnv: "1"}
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

// A trust dialog of the launch's own worktree that stays after Enter gets Down once and Enter at most three times,
// each Enter after the first only once a fresh capture shows the very same dialog, and is then reported unanswered.
func TestAClaudeLaunchReportsATrustDialogThatStays(t *testing.T) {
	r := trustRig(t)
	rp := r.newRepo("example")
	keys := filepath.Join(t.TempDir(), "keys")
	r.writeEnv(map[string]string{fakeModeEnv: "trust", fakeTrustRepoEnv: rp.checkout, fakeTrustStuckEnv: "1", fakeKeysEnv: keys})
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { r.worktreeOf(l, "x19-trust"); l.TrustOwnDirs = true })
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	got := decode[protocol.DialogWaiting](t, r.waitEvent(protocol.EventSessionDialogWaiting, 1))
	want := protocol.DialogWaiting{LaunchID: item.LaunchID, Generation: item.Generation, Dialog: protocol.DialogTrust, Cause: protocol.DialogUnanswered}
	if got != want {
		t.Fatalf("dialog_waiting = %+v, want %+v", got, want)
	}
	if read := keysRead(t, keys, 4); strings.Join(read, " ") != "Down Enter Enter Enter" {
		t.Fatalf("the dialog read %q, want Down and three Enters", read)
	}
	if !r.screenHas(session(item.LaneID), "❯ Yes, I trust this repository") {
		t.Error("the dialog is not where atcd left it")
	}
}

// A launch that stops at a dialog atcd does not know, such as "Adding a new directory" for its added directories,
// gets no key and is reported as unknown when the watch ends with Claude Code's prompt never shown.
func TestAClaudeLaunchReportsADialogItDoesNotKnow(t *testing.T) {
	r := trustRigWaiting(t, 3*time.Second)
	rp := r.newRepo("example")
	keys := filepath.Join(t.TempDir(), "keys")
	r.writeEnv(map[string]string{fakeModeEnv: "adddir", fakeKeysEnv: keys})
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { r.worktreeOf(l, "x19-adddir"); l.TrustOwnDirs = true })
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	got := decode[protocol.DialogWaiting](t, r.waitEvent(protocol.EventSessionDialogWaiting, 1))
	want := protocol.DialogWaiting{LaunchID: item.LaunchID, Generation: item.Generation, Dialog: protocol.DialogUnknown, Cause: protocol.DialogNotRecognized}
	if got != want {
		t.Fatalf("dialog_waiting = %+v, want %+v", got, want)
	}
	if !r.screenHas(session(item.LaneID), "❯ No, start without it") {
		t.Error("the dialog is not where Claude Code drew it")
	}
	if raw, err := os.ReadFile(keys); err == nil || len(raw) != 0 {
		t.Errorf("keys reached the dialog: %q", raw)
	}
}
