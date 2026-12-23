package terminal

import (
	"context"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// atcd finds the tmux session of a managed lane by its @lab_lane option whenever it acts on one (terminal.md,
// "Session naming"): never by a name computed from the lane, and never by the session part of a tmux_target, which
// may predate a rename. Each action lists the console server once, and addresses the session it found by its ID,
// which a rename does not change, so a rename that lands while the action runs moves nothing under it.

// listSessions lists the console server's sessions, bringing back a socket that macOS deleted first. A server that
// is not running holds none, which is tmux.ErrNotFound.
func (h *Handler) listSessions(ctx context.Context) ([]tmux.SessionInfo, error) {
	var sessions []tmux.SessionInfo
	err := h.withRecovery(ctx, func() error {
		var err error
		sessions, err = h.console.ListSessions(ctx)
		return err
	})
	return sessions, err
}

// laneSession finds the session of a managed lane. It is tmux.ErrNotFound when the lane has none, or the server is
// not running.
func (h *Handler) laneSession(ctx context.Context, laneID string) (tmux.SessionInfo, error) {
	sessions, err := h.listSessions(ctx)
	if err != nil {
		return tmux.SessionInfo{}, err
	}
	if s, ok := tmux.LaneSession(sessions, laneID); ok {
		return s, nil
	}
	return tmux.SessionInfo{}, tmux.ErrNotFound
}

// relaySession finds the session a relay on the console's server addresses. A managed session is the one whose
// @lab_lane is the relay's lane. An observed session on that server has no @lab_lane, and is named by the session
// part of the relay's tmux_target; that name is taken only for a session that carries no @lab_lane, so a stale name
// never reaches another lane's session. It is tmux.ErrNotFound when neither exists.
func (h *Handler) relaySession(ctx context.Context, laneID, tmuxTarget string) (tmux.SessionInfo, error) {
	sessions, err := h.listSessions(ctx)
	if err != nil {
		return tmux.SessionInfo{}, err
	}
	if s, ok := tmux.LaneSession(sessions, laneID); ok {
		return s, nil
	}
	name := sessionOfTarget(tmuxTarget)
	for _, s := range sessions {
		if s.Name == name && s.Lane == "" {
			return s, nil
		}
	}
	return tmux.SessionInfo{}, tmux.ErrNotFound
}
