package store

import (
	"context"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// EffectiveWorktreeRoot resolves the machine override or console default.
func EffectiveWorktreeRoot(m Machine, s Settings) string {
	root := s.DefaultWorktreeRoot
	if m.WorktreeRoot != nil {
		root = *m.WorktreeRoot
	}
	resolved := protocol.WorktreeRoot(m.Home(), root)
	if _, refused := protocol.RefusedPlace(resolved, m.Home(), protocol.FoldsCase(deref(m.OS))); refused {
		return ""
	}
	return resolved
}

// MachineWorktreeRoot resolves the root for new launches.
func (q *Queries) MachineWorktreeRoot(ctx context.Context, m Machine) (string, error) {
	s, err := q.GetSettings(ctx)
	if err != nil {
		return "", err
	}
	return EffectiveWorktreeRoot(m, s), nil
}

// SetWorktreeRoot sets an override and invalidates desired state.
func (q *Queries) SetWorktreeRoot(ctx context.Context, id string, root *string, by string) (Machine, error) {
	if root != nil && protocol.ValidateWorktreeRoot(*root) != nil {
		return Machine{}, invalid("worktree_root is a clean absolute or home-relative directory")
	}
	var out Machine
	err := q.atomic(ctx, func(q *Queries) error {
		m, err := q.lockLiveMachine(ctx, id)
		if err != nil {
			return err
		}
		if root != nil {
			if err := validMachineWorktreeRoot(m, *root); err != nil {
				return err
			}
		}
		if (root == nil && m.WorktreeRoot == nil) || (root != nil && m.WorktreeRoot != nil && *root == *m.WorktreeRoot) {
			out = m
			return nil
		}
		out, err = queryOne[Machine](ctx, q.db, "UPDATE machines SET worktree_root = $2, desired_rev = desired_rev + 1, updated_at = $3 WHERE id = $1 RETURNING "+machineCols, id, root, q.nowMs())
		if err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), protocol.EventMachineWorktreeRootChanged, Subject{SubjectMachine, id}, map[string]any{"worktree_root": root})
	})
	return out, err
}

// PersistedWorktreePaths lists individual lane paths, never parent roots.
func (q *Queries) PersistedWorktreePaths(ctx context.Context, project, machine string) ([]string, error) {
	rows, err := queryAll[struct {
		Path string `db:"path"`
	}](ctx, q.db, "SELECT DISTINCT worktree_path AS path FROM sessions WHERE project_id = $1 AND machine_id = $2 AND worktree_path IS NOT NULL AND worktree_path <> '' AND worktree_state <> 'removed'", project, machine)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Path != "/" && protocol.ValidDirectory(row.Path) == nil {
			paths = append(paths, row.Path)
		}
	}
	return paths, nil
}

func validMachineWorktreeRoot(m Machine, root string) error {
	resolved := protocol.WorktreeRoot(m.Home(), root)
	if why, refused := protocol.RefusedPlace(resolved, m.Home(), protocol.FoldsCase(deref(m.OS))); refused {
		return invalid("worktree_root cannot be %s", why)
	}
	return nil
}

func (q *Queries) checkCheckoutRoot(ctx context.Context, value string) error {
	machines, err := q.ListMachines(ctx, false)
	if err != nil {
		return err
	}
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return err
	}
	for _, machine := range machines {
		root := EffectiveWorktreeRoot(machine, settings)
		checkout, ok := ExpandCheckoutPath(value, machine.Home())
		if ok && root != "" && protocol.Holds(root, checkout) {
			return invalid("checkout path is inside the configured worktree root")
		}
	}
	if strings.HasPrefix(value, "~/") && protocol.Holds(settings.DefaultWorktreeRoot, value) {
		return invalid("checkout path is inside the configured worktree root")
	}
	return nil
}
