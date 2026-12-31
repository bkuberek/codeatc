package terminal

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// StopRequest is the body of the stop route.
type StopRequest struct {
	// Mode is graceful (the default) or kill.
	Mode string `json:"mode,omitempty"`
	// ObservedConfirmed is the owner's confirmation, which the UI sets after the owner types the machine's name. A
	// session the console did not launch is stopped only with it.
	ObservedConfirmed bool `json:"observed_confirmed,omitempty"`
}

// Stop asks for a session to stop (terminal.md, "Stop"). A pending launch ends at once; a live session is asked
// through desired state, and ends when atcd reports session.stopped. Asking again changes nothing, and kill escalates
// a graceful request.
func (m *Module) Stop(ctx context.Context, laneID string, req StopRequest, by store.Actor) (store.Session, bool, error) {
	mode := cmpOr(req.Mode, protocol.StopGraceful)
	if mode != protocol.StopGraceful && mode != protocol.StopKill {
		return store.Session{}, false, protocol.Invalid("mode is graceful or kill")
	}
	s, changed, err := m.routes.Store().RequestStop(ctx, laneID, store.StopRequest{Mode: mode, By: by, ObservedConfirmed: req.ObservedConfirmed})
	switch {
	case errors.Is(err, store.ErrNotConfirmed):
		return s, false, protocol.NewError(protocol.CodeObservedConfirmationRequired, "stopping an observed session needs observed_confirmed")
	case err != nil:
		return s, false, err
	}
	if changed {
		m.routes.Hub().Poke()
	}
	return s, changed, nil
}

// postStop is `POST /v1/sessions/{lane_id}/stop`.
func (m *Module) postStop(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var req StopRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	s, changed, err := m.Stop(r.Context(), r.PathValue("lane_id"), req, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{
		"lane_id": s.LaneID, "state": s.State, "stop_mode": deref(s.StopMode), "stop_requested_at": deref(s.StopRequestedAt),
		"end_reason": deref(s.EndReason), "changed": changed,
	})
	return nil
}

// removalRequest is the owner's request to remove the worktree of an ended session. It lives in memory, like a relay:
// a console restart forgets it, and the owner asks again.
type removalRequest struct {
	machineID   string
	laneID      string
	generation  int
	path        string
	force       bool
	requestedAt int64
	// afterRev is the newest event of the log when the request was made: atcd's answer is an event after it.
	afterRev int64
}

// RemoveWorktree asks atcd to remove the worktree of an ended managed session. The request stays in the machine's
// desired state until atcd reports that it removed the worktree or kept it. Force is set only after the owner
// confirms: it skips the checks of terminal.md, "Worktrees", and keeps the branch.
func (m *Module) RemoveWorktree(ctx context.Context, laneID string, force bool) (store.Session, error) {
	st := m.routes.Store()
	s, err := st.GetSession(ctx, laneID)
	if err != nil {
		return s, err
	}
	switch {
	case s.Kind != store.KindManaged:
		return s, protocol.Invalid("the console removes the worktrees of the sessions it launched, not of an observed one")
	case s.State != store.StateEnded:
		return s, protocol.Invalid("the session is still live: stop it first")
	case deref(s.WorktreePath) == "" || !slices.Contains([]string{store.WorktreePresent, store.WorktreeKept}, s.WorktreeState):
		return s, protocol.Invalid("the session has no worktree to remove")
	}
	rev, err := st.LatestEventRev(ctx)
	if err != nil {
		return s, err
	}
	m.mu.Lock()
	m.removals[laneID] = &removalRequest{
		machineID: s.MachineID, laneID: laneID, generation: s.Generation, path: deref(s.WorktreePath), force: force,
		requestedAt: st.Now().UnixMilli(), afterRev: rev,
	}
	m.mu.Unlock()
	if err := m.poke(ctx, s.MachineID); err != nil {
		return s, err
	}
	return s, nil
}

// postWorktreeRemoval is `POST /v1/sessions/{lane_id}/worktree/remove`. The body is {"force": true|false}, and the
// answer is 202: the machine does the work, and the outcome is the event session.worktree_removed or
// session.worktree_kept.
func (m *Module) postWorktreeRemoval(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var req struct {
		Force bool `json:"force"`
	}
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	s, err := m.RemoveWorktree(r.Context(), r.PathValue("lane_id"), req.Force)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusAccepted, map[string]any{"lane_id": s.LaneID, "worktree_state": s.WorktreeState, "force": req.Force})
	return nil
}

// pendingRemovals is the removal requests of a machine that atcd has not answered. A request is answered by a
// worktree_removed or worktree_kept event of the lane after the request; the console drops it then, so that the
// item leaves desired state "on session.worktree_removed or session.worktree_kept" (worker-protocol.md).
func (m *Module) pendingRemovals(ctx context.Context, machineID string) ([]protocol.WorktreeRemoval, error) {
	m.mu.Lock()
	var asked []*removalRequest
	for _, req := range m.removals {
		if req.machineID == machineID {
			asked = append(asked, req)
		}
	}
	m.mu.Unlock()
	var items []protocol.WorktreeRemoval
	for _, req := range asked {
		drop, err := m.answered(ctx, req)
		if err != nil {
			return nil, err
		}
		if !drop {
			// A lane relaunched since the request (or gone) drops it: the relaunch reuses the worktree, which a
			// removal must never reach while it runs (terminal.md, "Worktrees").
			if drop, err = m.relaunchedSince(ctx, req); err != nil {
				return nil, err
			}
		}
		if drop {
			m.mu.Lock()
			if m.removals[req.laneID] == req {
				delete(m.removals, req.laneID)
			}
			m.mu.Unlock()
			continue
		}
		items = append(items, protocol.WorktreeRemoval{
			LaneID: req.laneID, Generation: req.generation, Path: req.path, Force: req.force, RequestedAt: req.requestedAt,
		})
	}
	slices.SortFunc(items, func(a, b protocol.WorktreeRemoval) int { return int(a.RequestedAt - b.RequestedAt) })
	return items, nil
}

// relaunchedSince says whether the lane of a removal request has moved on from the ended generation the owner asked
// about: it is no longer ended, or is at a later generation, or the console no longer knows it.
func (m *Module) relaunchedSince(ctx context.Context, req *removalRequest) (bool, error) {
	s, err := m.routes.Store().GetSession(ctx, req.laneID)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return s.State != store.StateEnded || s.Generation != req.generation, nil
}

func (m *Module) answered(ctx context.Context, req *removalRequest) (bool, error) {
	events, err := m.routes.Store().EventsForSubject(ctx, store.Subject{Kind: store.SubjectSession, ID: req.laneID}, req.afterRev, 100)
	if err != nil {
		return false, err
	}
	for _, e := range events {
		if e.Type == protocol.EventSessionWorktreeRemoved || e.Type == protocol.EventSessionWorktreeKept {
			return true, nil
		}
	}
	return false, nil
}
