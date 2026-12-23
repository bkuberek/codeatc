package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// socketPath is the file of the console's tmux server: `/tmp/tmux-<uid>/<name>`. atcd runs with TMUX_TMPDIR
// unset, so this is the directory its shells and session discovery use (terminal.md, "tmux sockets"). It is not
// os.TempDir(), which on macOS is a per-user directory that tmux does not use.
func (h *Handler) socketPath() string {
	dir := "/tmp"
	if h.cfg.TmuxTmpDir != "" {
		dir = h.cfg.TmuxTmpDir
	}
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), h.cfg.SocketName)
}

// recoverSocket brings back a tmux socket that macOS's cleanup of /tmp deleted while the server kept running:
// if the socket file is missing and a tmux server for it still runs, the server gets SIGUSR1, which makes tmux
// recreate the socket. It reports whether it did. atcd calls it before it reports any managed session as gone.
func (h *Handler) recoverSocket(ctx context.Context) bool {
	path := h.socketPath()
	if _, err := os.Lstat(path); err == nil {
		return false
	}
	pids := h.serverPIDs(ctx, path)
	if len(pids) == 0 {
		return false
	}
	for _, pid := range pids {
		if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil {
			h.cfg.Logger.Warn("the tmux server could not be signaled", "pid", pid, "error", err)
		}
	}
	deadline := time.Now().Add(h.cfg.Timing.RecoverWait)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(path); err == nil {
			h.cfg.Logger.Warn("the tmux socket was missing while its server ran: tmux recreated it", "socket", path, "servers", len(pids))
			return true
		}
		if !h.sleep(ctx, 50*time.Millisecond) {
			return false
		}
	}
	h.cfg.Logger.Error("the tmux socket is missing and the server did not recreate it", "socket", path)
	return false
}

// psLine is one process of `ps -axo pid=,ppid=,uid=,command=`.
type psLine struct {
	pid, ppid, uid int
	command        []string
}

// parsePS reads the output of `ps -axo pid=,ppid=,uid=,command=`.
func parsePS(out string) []psLine {
	var lines []psLine
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		uid, err3 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		lines = append(lines, psLine{pid: pid, ppid: ppid, uid: uid, command: fields[3:]})
	}
	return lines
}

// serverPIDs finds the tmux servers that were started for this socket: processes of this user that tmux names
// as its server, or whose command line is a tmux started with `-L <name>`, and that have a child (a server holds
// the processes of its panes, and a client that happens to run with the same command line holds none, which
// matters because SIGUSR1 would end it).
func (h *Handler) serverPIDs(ctx context.Context, socketFile string) []int {
	out, err := h.cfg.Run(ctx, "ps", "-axo", "pid=,ppid=,uid=,command=")
	if err != nil && !exitStatus(err) {
		h.cfg.Logger.Warn("the process list could not be read to look for the tmux server", "error", err)
		return nil
	}
	table := parsePS(string(out))
	hasChild := map[int]bool{}
	for _, p := range table {
		hasChild[p.ppid] = true
	}
	var pids []int
	for _, p := range table {
		if p.uid == os.Getuid() && hasChild[p.pid] && p.pid != os.Getpid() && namesServer(p.command, h.cfg.SocketName, socketFile) {
			pids = append(pids, p.pid)
		}
	}
	return pids
}

// namesServer says whether a command line is the tmux server of a socket: `tmux: server (<path>)`, which tmux sets
// as its process title where it can, or the command line of the tmux that started the server, `tmux ... -L <name> ...`.
func namesServer(command []string, name, socketFile string) bool {
	if len(command) == 0 {
		return false
	}
	joined := strings.Join(command, " ")
	if strings.HasPrefix(joined, "tmux: server") {
		// The title carries the path as tmux resolved it, which on macOS is under /private.
		return strings.Contains(joined, "/"+name+")") || strings.Contains(joined, socketFile)
	}
	if filepath.Base(command[0]) != tmux.Binary {
		return false
	}
	for i, field := range command {
		if field == "-L" && i+1 < len(command) && command[i+1] == name {
			return true
		}
	}
	return false
}

// withRecovery runs a tmux operation on the console's server. When the server answers that it is not there, and
// its socket file is missing while its process runs, the socket is brought back and the operation runs once more.
func (h *Handler) withRecovery(ctx context.Context, op func() error) error {
	err := op()
	if errors.Is(err, tmux.ErrNotFound) && h.recoverSocket(ctx) {
		return op()
	}
	return err
}
