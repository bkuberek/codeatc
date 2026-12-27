package terminal

import (
	"errors"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// renameKey is the journal key of a tmux_renames item: a lane's tmux session is renamed once per request, which its
// requested_at names (terminal.md, "Session naming", Renames), so a handle renamed back to an earlier name is a new
// request and the newest one wins.
func renameKey(laneID string, requestedAt int64) string {
	return "rename:" + laneID + ":" + strconv.FormatInt(requestedAt, 10)
}

// wantRenames records what the newest snapshot asks for: one request per lane. A rename that an earlier snapshot
// asked for and the newest does not (the owner renamed the session again, or its session ended) is superseded, and is
// not carried out.
func (h *Handler) wantRenames(items []protocol.TmuxRenameItem) {
	wanted := make(map[string]protocol.TmuxRenameItem, len(items))
	for _, item := range items {
		wanted[item.LaneID] = item
	}
	h.mu.Lock()
	h.renameWanted = wanted
	h.mu.Unlock()
}

// stillWanted says whether the newest snapshot still asks for this rename.
func (h *Handler) stillWanted(item protocol.TmuxRenameItem) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.renameWanted[item.LaneID] == item
}

// rename applies one tmux_renames item. It finds the lane's session by its @lab_lane option (one listing of the
// console's socket) and runs `rename-session -t =<current name> <name>`, taking the fallback
// `<name>-<the lane's last 6 characters in lowercase>` when another session holds the name (an ended lane's dead
// pane, kept 10 minutes). A lane it does not find, or one already named so (the name or its fallback), is done.
// Clients attached to the session stay attached, because tmux moves them with it. The outcome is journaled under
// `rename:<lane>:<requested_at>`, so the item is applied once; a failure that a later try could mend (tmux not answering,
// both names held) is not journaled.
func (h *Handler) rename(item protocol.TmuxRenameItem) {
	ctx := h.ctx
	if h.tmuxMissing() {
		return
	}
	// One rename at a time, so two names asked for a lane in quick succession are carried out in order.
	h.renameMu.Lock()
	defer h.renameMu.Unlock()
	if !h.stillWanted(item) {
		return
	}
	key := renameKey(item.LaneID, item.RequestedAt)

	sessions, err := h.listSessions(ctx)
	switch {
	case errors.Is(err, tmux.ErrNotFound):
		// No server runs, so the lane has no session to rename.
		h.markApplied(key, "gone")
		return
	case err != nil:
		if ctx.Err() == nil {
			h.cfg.Logger.Warn("the sessions of the console's tmux server could not be listed for a rename", "lane", item.LaneID, "error", err)
		}
		return
	}
	lane, ok := tmux.LaneSession(sessions, item.LaneID)
	if !ok {
		h.markApplied(key, "gone")
		return
	}
	fallback := item.Name + "-" + protocol.LaneSuffix(item.LaneID)
	if lane.Name == item.Name || lane.Name == fallback {
		if !h.followRename(item.LaneID, lane.Name) {
			return
		}
		h.markApplied(key, "named")
		return
	}

	target := item.Name
	if heldByAnother(sessions, item.Name, lane.ID) {
		target = fallback
	}
	err = h.console.Rename(ctx, lane.ID, target)
	if errors.Is(err, tmux.ErrDuplicate) && target == item.Name {
		// A session took the name between the listing and the call.
		target = fallback
		err = h.console.Rename(ctx, lane.ID, target)
	}
	switch {
	case err == nil:
	case errors.Is(err, tmux.ErrNotFound):
		h.markApplied(key, "gone")
		return
	default:
		if ctx.Err() == nil {
			h.cfg.Logger.Warn("a tmux session could not be renamed; the next snapshot asks again", "lane", item.LaneID, "name", target, "error", err)
		}
		return
	}
	if !h.followRename(item.LaneID, target) {
		return
	}
	h.markApplied(key, "renamed:"+target)
	h.cfg.Logger.Info("renamed a tmux session", "lane", item.LaneID, "from", lane.Name, "to", target)
}

// heldByAnother says whether a session other than the one with this ID holds the name.
func heldByAnother(sessions []tmux.SessionInfo, name, id string) bool {
	for _, s := range sessions {
		if s.Name == name && s.ID != id {
			return true
		}
	}
	return false
}

// followRename keeps the tmux target in the lane's ledger entry in step with the session's name: the entry's target
// is what the lane's session.ended row names if the session vanishes with its machine.
// It returns false if the ledger could not be persisted, so the rename remains retryable.
func (h *Handler) followRename(laneID, session string) bool {
	_, err := h.ledger.update(laneID, func(e *entry) {
		if _, rest, ok := strings.Cut(e.TmuxTarget, ":"); ok {
			e.TmuxTarget = session + ":" + rest
		}
	})
	if err != nil {
		h.cfg.Logger.Error("launches.json could not be written", "error", err)
		return false
	}
	return true
}
