package terminal

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// twoServers is a new and an old console server on disposable sockets, with a session on each: "atc-own" on the new
// one, and on the old one "lab-adopted", as a labd left it, with @lab_lane set. Each runs cat, which ignores SIGTERM,
// so a signal reaches it and leaves it running, on a terminal out of canonical mode: macOS holds a canonical line to
// MAX_CANON (1024 bytes), so a pasted line longer than that would block the input that follows it.
func twoServers(t *testing.T) (*consoles, string, string) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	suffix := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano()%1_000_000)
	newSocket, oldSocket := "cxn-"+suffix, "cxo-"+suffix
	for _, s := range []struct{ socket, name string }{{newSocket, "atc-own"}, {oldSocket, "lab-adopted"}} {
		tmuxtest.Own(t, tmuxtest.Socket("", s.socket))
		out, err := exec.Command("tmux", "-f", "/dev/null", "-L", s.socket, "new-session", "-d", "-x", "100", "-y", "30",
			"-s", s.name, "sh", "-c", `trap "" TERM; stty -icanon; tmux wait-for -S tty-ready; exec cat`).CombinedOutput()
		if err != nil {
			t.Fatalf("start %s: %v %s", s.socket, err, out)
		}
		// Nothing is typed before the terminal is out of canonical mode.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, err = exec.CommandContext(ctx, "tmux", "-L", s.socket, "wait-for", "tty-ready").CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("the pane of %s did not start: %v %s", s.socket, err, out)
		}
	}
	if out, err := exec.Command("tmux", "-L", oldSocket, "set-option", "-t", "lab-adopted", "@lab_lane", "L1").CombinedOutput(); err != nil {
		t.Fatalf("set the lane: %v %s", err, out)
	}
	own, err := tmux.NewConsole(tmux.Options{SocketName: newSocket})
	if err != nil {
		t.Fatal(err)
	}
	old, err := tmux.NewConsole(tmux.Options{SocketName: oldSocket})
	if err != nil {
		t.Fatal(err)
	}
	return &consoles{Console: own, legacy: old}, newSocket, oldSocket
}

// sessionsOn lists the session names of one server.
func sessionsOn(t *testing.T, socket string) []string {
	t.Helper()
	out, err := exec.Command("tmux", "-L", socket, "list-sessions", "-F", "#{session_name}").Output()
	if err != nil {
		return nil
	}
	return strings.Fields(string(out))
}

// oldID is the tagged ID of the old server's session.
func oldID(t *testing.T, c *consoles) string {
	t.Helper()
	sessions, err := c.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.Name == "lab-adopted" {
			if !strings.HasPrefix(s.ID, legacyID) {
				t.Fatalf("the old server's session has an untagged ID %q", s.ID)
			}
			return s.ID
		}
	}
	t.Fatalf("lab-adopted is not listed: %+v", sessions)
	return ""
}

// Every operation reaches a session on the old server, by its name and by its tagged ID, while the new server runs
// sessions of its own: the ones that say a session is missing (and so fall back) and the ones that do not (a command
// only built, a close that takes a missing session for done, an option read as ""), which ask first (deployment.md,
// "Old tmux socket").
func TestEveryOperationReachesASessionOnTheOldServer(t *testing.T) {
	ctx := context.Background()
	c, newSocket, oldSocket := twoServers(t)
	for _, ref := range []string{"lab-adopted", oldID(t, c)} {
		t.Run(ref, func(t *testing.T) {
			if lane, err := c.SessionOption(ctx, ref, "@lab_lane"); err != nil || lane != "L1" {
				t.Errorf("SessionOption = %q, %v", lane, err)
			}
			pane, err := c.Pane(ctx, ref)
			if err != nil || pane.Dead || pane.PID == 0 || pane.Name != ref {
				t.Errorf("Pane = %+v, %v", pane, err)
			}
			if err := c.Type(ctx, ref, strings.Repeat("long ", tmux.PasteThreshold)+"\n"); err != nil {
				t.Errorf("Type through a paste buffer: %v", err)
			}
			if err := c.Type(ctx, ref, "typed-"+strings.Repeat("x", 3)); err != nil {
				t.Errorf("Type: %v", err)
			}
			if err := c.Keys(ctx, ref, "Enter"); err != nil {
				t.Errorf("Keys: %v", err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				screen, err := c.Capture(ctx, ref)
				if err == nil && strings.Contains(screen, "typed-xxx") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("Capture = %q, %v", screen, err)
				}
				time.Sleep(50 * time.Millisecond)
			}
			if screen, err := c.Screen(ctx, ref); err != nil || !strings.Contains(screen, "typed-xxx") {
				t.Errorf("Screen = %q, %v", screen, err)
			}
			if tail, err := c.Tail(ctx, ref, 5); err != nil || !strings.Contains(tail, "long") {
				t.Errorf("Tail = %q, %v", tail, err)
			}
			if _, err := c.History(ctx, ref, 10); err != nil {
				t.Errorf("History: %v", err)
			}
			if cols, rows, err := c.WindowSize(ctx, ref); err != nil || cols != 100 || rows < 29 || rows > 30 { // 29 once a client shows the status line
				t.Errorf("WindowSize = %dx%d, %v", cols, rows, err)
			}
			if n, err := c.Clients(ctx, ref); err != nil || n != 0 {
				t.Errorf("Clients = %d, %v", n, err)
			}

			// The attach client is built for the old server's socket, and attaches there.
			cmd, err := c.AttachCommand(ctx, ref, true)
			if err != nil {
				t.Fatalf("AttachCommand: %v", err)
			}
			if !slices.Contains(cmd.Args, oldSocket) || slices.Contains(cmd.Args, newSocket) {
				t.Fatalf("AttachCommand targets %q, want the old server %s", cmd.Args, oldSocket)
			}
			ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				buf := make([]byte, 4096)
				for {
					if _, err := ptmx.Read(buf); err != nil {
						return
					}
				}
			}()
			deadline = time.Now().Add(5 * time.Second)
			for n, _ := c.Clients(ctx, ref); n != 1; n, _ = c.Clients(ctx, ref) {
				if time.Now().After(deadline) {
					t.Fatalf("the client did not attach to the old server's session: %d clients", n)
				}
				time.Sleep(50 * time.Millisecond)
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = ptmx.Close()
		})
	}

	// Rename by name and back by tagged ID; the session stays on the old server.
	if err := c.Rename(ctx, "lab-adopted", "atc-demo-worker-1"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if got := sessionsOn(t, oldSocket); !slices.Equal(got, []string{"atc-demo-worker-1"}) {
		t.Fatalf("the old server holds %q after the rename", got)
	}
	if err := c.Signal(ctx, "atc-demo-worker-1", tmux.SignalTerminate); err != nil {
		t.Errorf("Signal: %v", err)
	}

	// A close by name ends the old server's session, and nothing of the new server's.
	if err := c.Close(ctx, "atc-demo-worker-1"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := sessionsOn(t, oldSocket); len(got) != 0 {
		t.Errorf("the old server still holds %q", got)
	}
	if got := sessionsOn(t, newSocket); !slices.Equal(got, []string{"atc-own"}) {
		t.Errorf("the new server holds %q", got)
	}
}

// A name both servers hold is the new server's, and a name neither holds goes to the new server, as before.
func TestTheNewServerWinsAName(t *testing.T) {
	ctx := context.Background()
	c, newSocket, oldSocket := twoServers(t)
	if out, err := exec.Command("tmux", "-L", oldSocket, "new-session", "-d", "-s", "atc-own", "cat").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	cmd, err := c.AttachCommand(ctx, "atc-own", false)
	if err != nil || !slices.Contains(cmd.Args, newSocket) {
		t.Fatalf("AttachCommand = %q, %v", cmd.Args, err)
	}
	if err := c.Close(ctx, "atc-nowhere"); err != nil {
		t.Errorf("a close of no session = %v", err)
	}
	if lane, err := c.SessionOption(ctx, "atc-nowhere", "@lab_lane"); err != nil || lane != "" {
		t.Errorf("an option of no session = %q, %v", lane, err)
	}
	if err := c.Close(ctx, "atc-own"); err != nil {
		t.Fatal(err)
	}
	if got := sessionsOn(t, oldSocket); !slices.Contains(got, "atc-own") || slices.Contains(sessionsOn(t, newSocket), "atc-own") {
		t.Errorf("new %q, old %q", sessionsOn(t, newSocket), got)
	}
}
