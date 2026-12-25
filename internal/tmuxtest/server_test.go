package tmuxtest

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCleanupStopsARealServerAndStubbornPane(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	socket := filepath.Join(t.TempDir(), "server")
	Own(t, socket)
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "sh", "-c", "trap '' HUP TERM; sleep 300").CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	Stop(t, socket)
	if exec.Command("tmux", "-S", socket, "list-sessions").Run() == nil {
		t.Fatal("test server survived")
	}
}
