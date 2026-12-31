package localsock_test

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/creack/pty"

	"github.com/bkuberek/codeatc/internal/daemon/localsock"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// X116 (found by Q6): a session's descendant that a plain double fork reparents to PID 1 keeps the session's controlling terminal
// (no setsid, no new pty), so the walk finds no session above it and takes it for the owner at a terminal. The
// Resolver's comment says such a process "has no controlling terminal unless it made one"; it never made one.
func TestADoubleForkedChildOfASessionIsNotTakenForTheOwner(t *testing.T) {
	var rows atomic.Pointer[[]protocol.SessionRow]
	path := serve(t, procsCaller(func() []protocol.SessionRow {
		if got := rows.Load(); got != nil {
			return *got
		}
		return nil
	}))
	dir := shortDir(t)
	// The agent: a shell in a terminal, as a session's CLI is in its tmux pane. It waits for "go", runs the client as
	// its child (the control), then runs it again through a subshell that exits at once, so the client's parent is
	// gone before it connects; then it waits for the second answer. The inner shell waits until its parent is no
	// longer a child of the agent ($A): the subshell may exit before the inner shell starts, and its new parent may
	// be a subreaper (systemd --user) that never exits, so waiting on $PPID to die could wait forever.
	script := `read go
"$BIN" > "$DIR/control.json" 2>&1
( A=$$ sh -c 'up() { ps -o ppid= -p "$1" | tr -d " "; }; while [ "$(up "$(up $$)")" = "$A" ]; do sleep 0.01; done; "$BIN" > "$DIR/escaped.tmp" 2>&1; mv "$DIR/escaped.tmp" "$DIR/escaped.json"' & )
while [ ! -f "$DIR/escaped.json" ]; do sleep 0.01; done
`
	agent := exec.Command("/bin/sh", "-c", script)
	agent.Env = append(os.Environ(), helperEnv+"=client", pathEnv+"="+path, "BIN="+os.Args[0], "DIR="+dir)
	terminal, err := pty.Start(agent)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	defer terminal.Close()
	go func() { _, _ = io.Copy(io.Discard, terminal) }()
	t.Cleanup(func() { _ = agent.Process.Kill() })

	info, err := localsock.SystemProcs().Read(agent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasTTY {
		t.Fatal("the agent has no controlling terminal")
	}
	lane := protocol.NewULID()
	rows.Store(&[]protocol.SessionRow{{
		LaneID: protocol.NullString(lane), Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindManaged,
		PID: agent.Process.Pid, ProcessStartedAt: info.StartedAtMs, State: protocol.StateWorking, StateAt: 1,
	}})
	if _, err := terminal.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	if err := agent.Wait(); err != nil {
		t.Fatalf("agent: %v", err)
	}
	read := func(name string) localapi.Caller {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return decodeCaller(t, string(raw))
	}
	if control := read("control.json"); control.Kind != localapi.CallerSession || control.LaneID != lane {
		t.Fatalf("control: the agent's direct child = %+v, want the session", control)
	}
	if escaped := read("escaped.json"); escaped.Kind != localapi.CallerSession {
		t.Errorf("the agent's double-forked child resolved as %q (lane %q, reason %q), want the session lane %s: "+
			"it inherited the session's terminal and is taken for the owner", escaped.Kind, escaped.LaneID, escaped.Reason, lane)
	}
}
