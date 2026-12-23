package terminal

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Rename gives a live session a new name (terminal.md, "Session names"). In a Claude Code session in a tmux pane it
// types /rename <name>, which Claude Code runs at once, even during a turn, and which renames the session where Claude
// Code and Remote Control show it; the console's title takes the name at once, before discovery reports it. A Codex
// session, or one in no pane the console can type into, has its console title renamed only. A Claude Code session
// that has not reached its prompt (starting, or at a permission prompt) is refused: typed keys would answer the
// dialog it shows.
func (m *Module) Rename(ctx context.Context, laneID, name string, by store.Actor) (store.Session, error) {
	name = strings.TrimSpace(name)
	if err := protocol.ValidSessionName(name); err != nil {
		return store.Session{}, protocol.Invalid("%s", err)
	}
	st := m.routes.Store()
	s, err := st.GetSession(ctx, laneID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return s, protocol.NewError(protocol.CodeNotFound, "no session lane:%s", laneID)
	case err != nil:
		return s, err
	case s.State == store.StateEnded:
		return s, protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", s.LaneID)
	}
	if s.Provider == protocol.ProviderClaude && deref(s.TmuxTarget) != "" && deref(s.TmuxSocket) != "" {
		if err := RenameReady(s); err != nil {
			return s, err
		}
		if err := m.Type(ctx, s.LaneID, protocol.PaneInput{Text: protocol.CommandRename + " " + name, Enter: true}, true); err != nil {
			return s, err
		}
	}
	return st.UpdateSession(ctx, s.LaneID, store.SessionUpdate{Title: &name, Actor: by})
}

// RenameReady refuses a Claude Code session that cannot take /rename now: one that has not reached its prompt, and
// one that waits on a permission prompt, which typed keys would answer. A session at work takes it: Claude Code runs
// /rename at once.
func RenameReady(s store.Session) error {
	reason := deref(s.StateReason)
	switch {
	case s.State == store.StateIdle || s.State == store.StateWorking:
		return nil
	case s.State == store.StateWaitingForInput && reason == protocol.StateReasonAwaitingInput:
		return nil
	}
	return protocol.NewError(protocol.CodeBusy,
		"lane:%s is %s: /rename is typed once the session is at its prompt or at work, not while it shows a dialog", s.LaneID, s.State)
}

// RenameHandle sets a session's handle, live or ended (terminal.md, "Session handles", Renaming): 400 invalid for one
// that breaks the rules, 409 handle_taken for one another session holds. A live managed session's machine gets the
// tmux rename in its next desired state.
func (m *Module) RenameHandle(ctx context.Context, laneID, handle string, by store.Actor) (store.Session, error) {
	if err := m.checkHandle(ctx, laneID, handle); err != nil {
		return store.Session{}, err
	}
	s, _, err := m.routes.Store().SetHandle(ctx, laneID, handle, by)
	return s, err
}

// checkHandle refuses a handle that breaks the rules, or that a session other than laneID holds.
func (m *Module) checkHandle(ctx context.Context, laneID, handle string) error {
	if err := protocol.ValidHandle(handle); err != nil {
		return protocol.Invalid("%s", err)
	}
	holder, err := m.routes.Store().GetSessionByHandle(ctx, handle)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return err
	case holder.LaneID != laneID:
		return protocol.NewError(protocol.CodeHandleTaken, "another session holds the handle %s", handle)
	}
	return nil
}

// postRename is `POST /v1/sessions/{lane_id}/rename` with {"name"}, {"handle"} or both: the owner renames a session,
// its handle, or both. Both checks pass before either changes.
func (m *Module) postRename(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		Name   *string `json:"name"`
		Handle *string `json:"handle"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.Name == nil && in.Handle == nil {
		return protocol.Invalid("a rename names a name, a handle, or both")
	}
	ctx, laneID, by := r.Context(), r.PathValue("lane_id"), store.OwnerActor(owner.Login)
	st := m.routes.Store()
	s, err := st.GetSession(ctx, laneID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.NewError(protocol.CodeNotFound, "no session lane:%s", laneID)
	}
	if err != nil {
		return err
	}
	if in.Handle != nil {
		*in.Handle = strings.TrimSpace(*in.Handle)
		if err := m.checkHandle(ctx, s.LaneID, *in.Handle); err != nil {
			return err
		}
	}
	if in.Name != nil {
		if s, err = m.Rename(ctx, s.LaneID, *in.Name, by); err != nil {
			return err
		}
	}
	if in.Handle != nil {
		if s, err = m.RenameHandle(ctx, s.LaneID, *in.Handle, by); err != nil {
			return err
		}
	}
	m.routes.Hub().Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"lane_id": s.LaneID, "name": deref(s.Title), "handle": s.Handle})
	return nil
}
