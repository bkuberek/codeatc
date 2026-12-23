package terminal

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// Serialize open, close, attach exits and upkeep so only one reports the close.
type shellLedger struct {
	sync.Mutex
	path string
	live map[string]shellProcess
}

type shellProcess struct {
	PID       int   `json:"pid"`
	StartedAt int64 `json:"process_started_at"`
	seen      bool
}

func (h *Handler) loadShells() error {
	l := &h.shells
	l.live = make(map[string]shellProcess)
	l.path = filepath.Join(h.host.Paths().Dir, "terminals.json")
	data, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &l.live); err != nil {
		return err
	}
	if l.live == nil {
		return errors.New("invalid terminals.json")
	}
	return nil
}

func (l *shellLedger) save() error {
	f, err := os.CreateTemp(filepath.Dir(l.path), ".terminals-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(l.live)
	if closeErr := f.Close(); closeErr != nil {
		return closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), l.path)
}

func (h *Handler) closeShell(id string) {
	h.shells.Lock()
	defer h.shells.Unlock()
	if h.tmuxMissing() {
		return
	}
	s, err := h.shellSession(h.ctx, id)
	if err == nil {
		err = h.console.Close(h.ctx, s.ID)
	}
	if err != nil && !errors.Is(err, tmux.ErrNotFound) {
		return
	}
	if h.reportClosed(id, protocol.TerminalClosedByOwner) {
		h.markApplied("terminal_close:"+id, "closed")
	}
}

func (h *Handler) shellExited(id string) {
	h.shells.Lock()
	defer h.shells.Unlock()
	if _, ok := h.shells.live[id]; ok {
		h.reportClosed(id, protocol.TerminalExited)
	}
}

func (h *Handler) reportClosed(id, reason string) bool {
	key := "terminal_closed:" + id
	_, done, err := h.host.Applied(h.ctx, key)
	if err != nil {
		return false
	}
	if !done {
		if !h.emit(protocol.EventTerminalClosed, "", 0, protocol.TerminalClosed{TerminalID: id, Reason: reason}) {
			return false
		}
		h.markApplied(key, reason)
	}
	if _, ok := h.shells.live[id]; ok {
		delete(h.shells.live, id)
		if err := h.shells.save(); err != nil {
			h.cfg.Logger.Error("cannot save terminals.json", "error", err)
		}
	}
	return true
}

func (h *Handler) reapShells(ctx context.Context) {
	h.shells.Lock()
	defer h.shells.Unlock()
	if len(h.shells.live) == 0 || h.tmuxMissing() {
		return
	}
	sessions, err := h.listSessions(ctx)
	if err != nil && !errors.Is(err, tmux.ErrNotFound) {
		return
	}
	byID := map[string]tmux.SessionInfo{}
	for _, s := range sessions {
		if s.Terminal != "" && s.Lane == "" {
			byID[s.Terminal] = s
		}
	}
	for id, p := range h.shells.live {
		s, ok := byID[id]
		if !ok {
			reason := protocol.TerminalExited
			if err != nil || !p.seen {
				reason = protocol.TerminalProcessGone
			}
			h.reportClosed(id, reason)
			continue
		}
		p.seen = true
		h.shells.live[id] = p
		last := cmp.Or(s.LastAttached, s.Created)
		if s.Attached == 0 && last > 0 && h.cfg.Now().Sub(time.Unix(last, 0)) >= 24*time.Hour {
			if h.console.Close(ctx, s.ID) == nil {
				h.reportClosed(id, protocol.TerminalIdle)
			}
		}
	}
}
