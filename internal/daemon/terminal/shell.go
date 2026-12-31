package terminal

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

func (h *Handler) loginShell(ctx context.Context, fallback string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		if u, err := user.Current(); err == nil {
			if out, err := h.cfg.Run(ctx, "dscl", ".", "-read", "/Users/"+u.Username, "UserShell"); err == nil {
				_, path, _ := strings.Cut(string(out), "UserShell:")
				if path = strings.TrimSpace(path); path != "" {
					return path
				}
			}
		}
	} else if out, err := h.cfg.Run(ctx, "getent", "passwd", strconv.Itoa(os.Getuid())); err == nil {
		if fields := strings.Split(strings.TrimSpace(string(out)), ":"); len(fields) == 7 && fields[6] != "" {
			return fields[6]
		}
	}
	return cmp.Or(fallback, "/bin/sh")
}

func (h *Handler) targetSession(ctx context.Context, item protocol.RelayItem) (tmux.SessionInfo, error) {
	if item.TerminalID == "" {
		return h.relaySession(ctx, item.LaneID, item.TmuxTarget)
	}
	return h.shellSession(ctx, item.TerminalID)
}

func (h *Handler) shellSession(ctx context.Context, id string) (tmux.SessionInfo, error) {
	sessions, err := h.listSessions(ctx)
	if err != nil {
		return tmux.SessionInfo{}, err
	}
	for _, s := range sessions {
		if s.Terminal == id && s.Lane == "" {
			return s, nil
		}
	}
	return tmux.SessionInfo{}, tmux.ErrNotFound
}

func (h *Handler) openShell(item protocol.TerminalItem) {
	h.shells.Lock()
	defer h.shells.Unlock()
	id := item.TerminalID
	fail := func(code string) {
		if h.emit(protocol.EventTerminalOpenFailed, "", 0, protocol.TerminalOpenFailed{TerminalID: id, Code: code}) {
			h.markApplied("terminal:"+id, code)
		}
	}
	if h.cfg.Now().UnixMilli() >= item.ExpiresAt {
		fail(protocol.TerminalOpenExpired)
		return
	}
	if h.tmuxMissing() {
		fail(protocol.TerminalTmuxMissing)
		return
	}
	s, err := h.shellSession(h.ctx, id)
	cwd := cmp.Or(item.CWD, h.cfg.Home)
	vars := h.baseEnvironment(h.ctx, false)
	shell := h.loginShell(h.ctx, vars.values["SHELL"])
	if errors.Is(err, tmux.ErrNotFound) {
		s.Name = "term-" + strings.ToLower(id)
		if code := h.startShell(s.Name, id, cwd, shell); code != "" {
			fail(code)
			return
		}
	} else if err != nil {
		fail(protocol.TerminalSpawnFailed)
		return
	}
	facts, f := h.paneFacts(h.ctx, s.Name)
	if f != nil {
		_ = h.console.Close(h.ctx, s.Name)
		fail(protocol.TerminalSpawnFailed)
		return
	}
	h.shells.live[id] = shellProcess{PID: facts.pid, StartedAt: facts.startedAt, seen: true}
	if err := h.shells.save(); err != nil {
		_ = h.console.Close(h.ctx, s.Name)
		delete(h.shells.live, id)
		fail(protocol.TerminalSpawnFailed)
		return
	}
	opened := protocol.TerminalOpened{TerminalID: id, PID: facts.pid, ProcessStartedAt: facts.startedAt, TmuxTarget: facts.target, CWD: cwd, Shell: shell}
	if h.emit(protocol.EventTerminalOpened, "", 0, opened) {
		h.markApplied("terminal:"+id, "opened")
	}
}

func (h *Handler) startShell(name, id, cwd, shell string) string {
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return protocol.TerminalCWDMissing
	}
	if st, err := os.Stat(shell); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return protocol.TerminalShellMissing
	}
	vars, err := h.shellEnvironment(h.ctx)
	if err != nil {
		return protocol.TerminalSpawnFailed
	}
	vars.setSession("ATC_MACHINE", h.host.MachineName())
	vars.setSession("ATC_TERMINAL_ID", id)
	command, removeEnv, err := paneCommand(h.host.Paths().Dir, vars, shell, []string{"-l"})
	if err != nil {
		return protocol.TerminalSpawnFailed
	}
	_, err = h.console.Open(h.ctx, tmux.PaneSpec{
		Name: name, Window: "shell", Dir: cwd, Width: 200, Height: 50, CloseOnExit: true,
		Command: command,
		Options: []tmux.Option{{Key: "@lab_terminal", Value: id}},
	})
	if err != nil {
		removeEnv()
		return protocol.TerminalSpawnFailed
	}
	return ""
}

// shellEnvironment composes the owner’s terminal environment, which keeps the SSH agent.
func (h *Handler) shellEnvironment(ctx context.Context) (*variables, error) {
	vars := h.baseEnvironment(ctx, false)
	own := map[string]string{agentenv.PassSSHAgent: "1", "SSH_AUTH_SOCK": agentenv.Lookup(h.cfg.Environ(), "SSH_AUTH_SOCK")}
	if sock := h.sshAuthSock(ctx, own); sock != "" {
		vars.set("SSH_AUTH_SOCK", sock)
	}
	pairs, err := agentenv.ReadFile(h.cfg.EnvFile)
	if err != nil {
		return nil, err
	}
	for _, pair := range pairs {
		switch pair[0] {
		case "ATC_LANE_ID", "ATC_HANDLE", "ATC_ROLE", "ATC_PROJECT", "ATC_LAUNCH_ID", "ATC_GENERATION", "ATC_COORDINATOR_LANE_ID",
			"LAB_LANE_ID", "LAB_HANDLE", "LAB_ROLE", "LAB_PROJECT", "LAB_LAUNCH_ID", "LAB_GENERATION", "LAB_COORDINATOR_LANE_ID":
			continue
		}
		vars.set(pair[0], pair[1])
	}
	return vars, nil
}
