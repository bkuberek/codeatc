package terminal_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	dterm "github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// fastTiming shortens the waits of atcd's terminal side that these tests do not exercise.
func fastTiming() dterm.Timing {
	return dterm.Timing{StartWatch: []time.Duration{time.Hour}, PaneInterval: 50 * time.Millisecond, EnterDelay: 100 * time.Millisecond}
}

// exitWatchTiming is fastTiming with a start watch that reads the pane every 50 ms for as long as waitFor waits. A CLI
// that exits at start is then reported as exited_at_start whether atcd finds its pane dead before it reports the
// launch started or only afterwards, in the watch: on a loaded machine the CLI can outlive atcd's first look at its
// pane, and with fastTiming's one-hour watch nothing would report it (X159).
func exitWatchTiming() dterm.Timing {
	t := fastTiming()
	t.StartWatch = nil
	for at := 50 * time.Millisecond; at <= waitTimeout; at += 50 * time.Millisecond {
		t.StartWatch = append(t.StartWatch, at)
	}
	return t
}

// launched is a managed session started through the owner's route on a running machine, up to the point where its
// process runs and the console knows its pane.
type launched struct {
	e       *env
	owner   *browser
	machine *machine
	project store.Project
	lane    string
}

func startLaunched(t *testing.T, extra map[string]any, modOpts ...terminal.Option) launched {
	t.Helper()
	e := newEnv(t, modOpts...)
	m := e.join("beta", newHome(t))
	project := m.project("demo")
	m.start(fastTiming())
	owner := e.owner()
	body := map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"}
	for k, v := range extra {
		body[k] = v
	}
	lane, r := e.launch(owner, body)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("launch = %d %s", r.StatusCode, r.Body)
	}
	e.waitSession(lane, "the launch to start", func(s store.Session) bool {
		return s.State == store.StateStarting && deref(s.TmuxTarget) != ""
	})
	return launched{e: e, owner: owner, machine: m, project: project, lane: lane}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func TestFromAPhoneLaunchAttachTypeDetachAndStop(t *testing.T) {
	l := startLaunched(t, map[string]any{"prompt": "hello there"})
	s := l.e.session(l.lane)
	if !s.TmuxConsole || s.Kind != store.KindManaged {
		t.Errorf("session = %+v", s)
	}
	if !strings.HasSuffix(deref(s.TmuxSocket), "/"+l.machine.socket) || !strings.HasPrefix(deref(s.TmuxTarget), "lab-"+s.Handle+":") {
		t.Errorf("tmux socket %q target %q", deref(s.TmuxSocket), deref(s.TmuxTarget))
	}
	// The provider session ID the console holds is the one atcd passed with --session-id.
	l.e.waitSession(l.lane, "the provider session to be bound", func(s store.Session) bool { return deref(s.ProviderSessionID) != "" })

	conn, refused := l.owner.dial(attachPath(l.lane, interactive()))
	if conn == nil {
		t.Fatalf("attach refused: %d %s\n%s", refused.StatusCode, refused.Body, l.e.log.String())
	}
	if conn.Subprotocol() != protocol.SubprotocolAttach {
		t.Errorf("subprotocol = %q", conn.Subprotocol())
	}
	tm := &term{t: t, conn: conn}
	if !tm.until("fake claude ready", 10*time.Second) {
		t.Fatalf("the screen never showed the CLI: %q\n%s", tm.seen.String(), l.e.log.String())
	}
	tm.send("from my phone\r")
	if !tm.until("echo: from my phone", 10*time.Second) {
		t.Fatalf("the CLI never answered: %q", tm.seen.String())
	}
	tm.resize(120, 40)
	waitFor(t, "the PTY to follow the resize", func() bool {
		return l.machine.tmux("list-clients", "-t", "=lab-"+s.Handle+":", "-F", "#{client_width}x#{client_height}") == "120x40"
	})

	// A tab that closes detaches: the client ends, and the process keeps running.
	if err := conn.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Logf("close: %v", err)
	}
	waitFor(t, "the tmux client to end", func() bool {
		return l.machine.tmux("list-clients", "-t", "=lab-"+s.Handle+":", "-F", "#{client_name}") == ""
	})

	// Reattaching finds the same process, with what was typed before still on its screen.
	conn2, refused := l.owner.dial(attachPath(l.lane, interactive()))
	if conn2 == nil {
		t.Fatalf("reattach refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm2 := &term{t: t, conn: conn2}
	if !tm2.until("echo: from my phone", 10*time.Second) {
		t.Fatalf("the reattach does not show the earlier screen: %q", tm2.seen.String())
	}
	if again := l.e.session(l.lane); deref(again.PID) != deref(s.PID) {
		t.Errorf("the process changed: %d to %d", deref(s.PID), deref(again.PID))
	}

	// The owner stops the session; the attached viewer hears that it ended, and the lane ends as stopped.
	r := l.owner.post("/v1/sessions/"+l.lane+"/stop", map[string]any{})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", r.StatusCode, r.Body)
	}
	ended := l.e.waitSession(l.lane, "the lane to end", func(s store.Session) bool { return s.State == store.StateEnded })
	if deref(ended.EndReason) != protocol.EndStopped {
		t.Errorf("end_reason = %q", deref(ended.EndReason))
	}
	if code := tm2.closeCode(10 * time.Second); code != websocket.StatusCode(protocol.CloseSessionEnded) {
		t.Errorf("the viewer's socket closed with %d, want %d", code, protocol.CloseSessionEnded)
	}
	if rejected := l.machine.host.rejected(); len(rejected) != 0 {
		t.Errorf("the console rejected events of atcd: %+v", rejected)
	}
}

func TestAWorktreeLaunchIsRemovedWhenItsSessionIsStopped(t *testing.T) {
	l := startLaunched(t, map[string]any{"mode": "worktree", "beads_issue": "cfg-42"})
	s := l.e.session(l.lane)
	wantPath := filepath.Join(l.machine.home, "development", ".worktrees", "demo", "demo", l.lane)
	if deref(s.WorktreePath) != wantPath || deref(s.Branch) != "lab/cfg-42" || s.WorktreeState != store.WorktreePresent {
		t.Fatalf("worktree = %q branch %q state %q, want %s", deref(s.WorktreePath), deref(s.Branch), s.WorktreeState, wantPath)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("the worktree is not there: %v", err)
	}
	if r := l.owner.post("/v1/sessions/"+l.lane+"/stop", map[string]any{"mode": "kill"}); r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", r.StatusCode, r.Body)
	}
	l.e.waitSession(l.lane, "the worktree to be removed", func(s store.Session) bool { return s.WorktreeState == store.WorktreeRemoved })
	if _, err := os.Stat(wantPath); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
}
