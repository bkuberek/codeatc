package terminal

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// rememberChildren retains identities before their parent can exit and lose its ancestry.
func (h *Handler) rememberChildren(ctx context.Context, e entry) error {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return err
	}
	children := launchDescendants(table, e)
	if len(children) == 0 {
		return nil
	}
	_, err = h.ledger.update(e.LaneID, func(current *entry) {
		if current.LaunchID != e.LaunchID {
			return
		}
		for _, child := range children {
			if !slices.Contains(current.Children, child) {
				current.Children = append(current.Children, child)
			}
		}
	})
	return err
}

func launchDescendants(table *proc.Table, e entry) []protocol.ProcessKey {
	root, ok := table.Get(e.PID)
	if !ok || root.StartedAt() != e.ProcessStartedAt {
		return nil
	}
	var children []protocol.ProcessKey
	for _, pid := range table.Descendants(e.PID) {
		p, _ := table.Get(pid)
		children = append(children, protocol.ProcessKey{PID: pid, ProcessStartedAt: p.StartedAt()})
	}
	return children
}

// ownedChildren joins recorded ancestry with exact inherited launch markers. The
// source checks the process's user and retains only the lane allowlist.
func (h *Handler) ownedChildren(ctx context.Context, e entry) ([]protocol.ProcessKey, error) {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return nil, err
	}
	known := append(slices.Clone(e.Children), launchDescendants(table, e)...)
	reader, canRead := h.cfg.Procs.(proc.LaneEnvironmentSource)
	var owned []protocol.ProcessKey
	for _, p := range table.All() {
		if p.PID <= 1 || p.PID == os.Getpid() || p.StartedAt() < e.ProcessStartedAt {
			continue
		}
		key := protocol.ProcessKey{PID: p.PID, ProcessStartedAt: p.StartedAt()}
		if slices.Contains(known, key) {
			owned = append(owned, key)
			continue
		}
		if canRead {
			lane, err := reader.LaneEnvironment(ctx, p.PID)
			if err == nil && lane.LaneID == e.LaneID && lane.Generation == strconv.Itoa(e.Generation) {
				owned = append(owned, key)
			}
		}
	}
	return owned, ctx.Err()
}

// stopChildren never reports success while a known child or dedicated scope runs.
func (h *Handler) stopChildren(ctx context.Context, e entry, mode string, began time.Time) error {
	children, err := h.ownedChildren(ctx, e)
	if err != nil {
		return err
	}
	if len(children) == 0 && !h.cfg.Scopes.Alive(e.Scope) {
		return nil
	}
	if mode != protocol.StopKill {
		remaining := time.Until(began.Add(h.cfg.Timing.StopGrace))
		if remaining > 0 && !h.sleep(ctx, remaining) {
			return ctx.Err()
		}
	}
	if err := h.cfg.Scopes.Stop(ctx, e.Scope); err != nil {
		return err
	}
	var cleanupErr error
	finished := h.waitFor(ctx, h.cfg.Timing.KillWait, func() bool {
		children, cleanupErr = h.ownedChildren(ctx, e)
		if cleanupErr != nil {
			return false
		}
		for _, child := range children {
			// Recheck after reading markers: that read may race a process exiting and PID reuse.
			if h.childMatches(ctx, child) {
				if err := signalProcess(child.PID, syscall.SIGKILL); err != nil {
					cleanupErr = err
					return false
				}
			}
		}
		return len(children) == 0 && !h.cfg.Scopes.Alive(e.Scope)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	if !finished {
		return fmt.Errorf("launch children did not exit before the cleanup deadline")
	}
	return nil
}

func (h *Handler) childMatches(ctx context.Context, child protocol.ProcessKey) bool {
	table, err := h.cfg.Procs.Table(ctx)
	if err != nil {
		return false
	}
	p, ok := table.Get(child.PID)
	return ok && p.StartedAt() == child.ProcessStartedAt
}
