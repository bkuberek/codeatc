package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// EffectiveWorktreeRoot resolves the machine override or console default against the machine's home, "" when it
// cannot be resolved yet or is a refused place there (RefusedPlace, or the home or a directory that holds it). It
// reads no database: MachineWorktreeRoot also refuses a root that overlaps the machine's checkouts and folders.
func EffectiveWorktreeRoot(m Machine, s Settings) string {
	resolved := protocol.WorktreeRoot(m.Home(), configuredWorktreeRoot(m, s))
	if resolved == "" {
		return ""
	}
	if _, refused := refusedRootPlace(m, resolved); refused {
		return ""
	}
	return resolved
}

// configuredWorktreeRoot is the machine's override, else the console default, as the owner wrote it.
func configuredWorktreeRoot(m Machine, s Settings) string {
	if m.WorktreeRoot != nil {
		return *m.WorktreeRoot
	}
	return s.DefaultWorktreeRoot
}

// MachineWorktreeRoot is the machine's worktree root for new launches, desired state and the scope of its projects
// (terminal.md, "Worktrees"): EffectiveWorktreeRoot, and "" while that root is refused on the machine. It is
// checked again at every use, so a root that a later home, checkout or folder makes refused stops applying.
func (q *Queries) MachineWorktreeRoot(ctx context.Context, m Machine) (string, error) {
	root, _, err := q.ResolveWorktreeRoot(ctx, m)
	return root, err
}

// MachineWorktreeRoots validates roots for a list using shared checkout and folder reads. The number of reads
// does not depend on machine homes, reports or health samples, and no query runs inside the machine loop.
func (q *Queries) MachineWorktreeRoots(ctx context.Context, machines []Machine, settings Settings) (map[string]string, error) {
	projects, err := q.ListProjects(ctx, false)
	if err != nil {
		return nil, err
	}
	projectIDs := make([]string, 0, len(projects))
	machineIDs := make([]string, 0, len(machines))
	for _, p := range projects {
		projectIDs = append(projectIDs, p.ID)
	}
	for _, m := range machines {
		machineIDs = append(machineIDs, m.ID)
	}
	places, err := q.RepositoryPlaces(ctx, projectIDs, machineIDs)
	if err != nil {
		return nil, err
	}
	type folderPath struct {
		MachineID string `db:"machine_id"`
		Path      string `db:"path"`
	}
	folders, err := queryAll[folderPath](ctx, q.db, `
SELECT fp.machine_id, fp.path FROM folder_paths fp
JOIN folders f ON f.id = fp.folder_id JOIN projects p ON p.id = f.project_id
WHERE p.archived_at IS NULL AND fp.machine_id = ANY($1)`, machineIDs)
	if err != nil {
		return nil, err
	}
	roots := make(map[string]string, len(machines))
	for _, m := range machines {
		root := EffectiveWorktreeRoot(m, settings)
		fold := protocol.FoldsCase(deref(m.OS))
		own := map[string]string{}
		for _, p := range places {
			if p.MachineID != nil && *p.MachineID == m.ID && p.Path != nil {
				own[p.RepositoryID] = *p.Path
			}
		}
		for _, p := range places {
			checkout := own[p.RepositoryID]
			if checkout == "" {
				checkout, _ = ExpandCheckoutPath(p.ProjectPath, m.Home())
			}
			if root != "" && checkout != "" && overlaps(root, checkout, fold) {
				root = ""
			}
		}
		for _, f := range folders {
			if root != "" && f.MachineID == m.ID && overlaps(root, f.Path, fold) {
				root = ""
			}
		}
		roots[m.ID] = root
	}
	return roots, nil
}

// ResolveWorktreeRoot is MachineWorktreeRoot with the reason it is "": the rule the resolved root breaks, or that a
// home-relative root waits for the machine's home.
func (q *Queries) ResolveWorktreeRoot(ctx context.Context, m Machine) (string, string, error) {
	s, err := q.GetSettings(ctx)
	if err != nil {
		return "", "", err
	}
	configured := configuredWorktreeRoot(m, s)
	resolved := protocol.WorktreeRoot(m.Home(), configured)
	if resolved == "" {
		return "", "the root " + configured + " waits for the machine to report its home directory", nil
	}
	why, err := q.worktreeRootRefusal(ctx, m, resolved)
	if err != nil || why != "" {
		return "", why, err
	}
	return resolved, "", nil
}

// SetWorktreeRoot sets a machine's override, or with nil makes it inherit the console default, and invalidates
// desired state. The root the machine then takes must not be a refused place there.
func (q *Queries) SetWorktreeRoot(ctx context.Context, id string, root *string, by string) (Machine, error) {
	if root != nil && protocol.ValidateWorktreeRoot(*root) != nil {
		return Machine{}, invalid("worktree_root is a clean absolute or home-relative directory")
	}
	var out Machine
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		m, err := q.lockLiveMachine(ctx, id)
		if err != nil {
			return err
		}
		if root != nil {
			if err := q.validMachineWorktreeRoot(ctx, m, *root, "worktree_root"); err != nil {
				return err
			}
		} else if m.WorktreeRoot != nil {
			s, err := q.GetSettings(ctx)
			if err != nil {
				return err
			}
			if err := q.validMachineWorktreeRoot(ctx, m, s.DefaultWorktreeRoot, SettingDefaultWorktreeRoot); err != nil {
				return err
			}
		}
		if (root == nil && m.WorktreeRoot == nil) || (root != nil && m.WorktreeRoot != nil && *root == *m.WorktreeRoot) {
			out = m
			return nil
		}
		out, err = queryOne[Machine](ctx, q.db, "UPDATE machines SET worktree_root = $2, desired_rev = nextval('desired_rev_seq'), updated_at = $3 WHERE id = $1 RETURNING "+machineCols, id, root, q.nowMs())
		if err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), protocol.EventMachineWorktreeRootChanged, Subject{SubjectMachine, id}, map[string]any{"worktree_root": root})
	})
	return out, err
}

// PersistedWorktreePaths lists the worktree paths of a project's lanes on a machine that are not removed, never a
// parent root. A lane belongs to the project its launch item names (launch_spec.project.id), which the console placed
// the worktree for, and its path is the item's worktree.path once atcd has reported it: sessions.project_id, which
// discovery may change, chooses nothing.
func (q *Queries) PersistedWorktreePaths(ctx context.Context, project, machine string) ([]string, error) {
	rows, err := queryAll[struct {
		Path string `db:"path"`
	}](ctx, q.db, `
SELECT DISTINCT worktree_path AS path FROM sessions
WHERE machine_id = $2 AND launch_spec->'project'->>'id' = $1 AND launch_spec->'worktree'->>'path' = worktree_path
  AND worktree_path <> '' AND worktree_state <> 'removed'
ORDER BY 1`, project, machine)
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

// validMachineWorktreeRoot refuses a root the owner sets, written as key, that resolves to a refused place on the
// machine. A home-relative root on a machine whose home is not known yet is checked when it resolves.
func (q *Queries) validMachineWorktreeRoot(ctx context.Context, m Machine, root, key string) error {
	resolved := protocol.WorktreeRoot(m.Home(), root)
	if resolved == "" {
		return nil
	}
	why, err := q.worktreeRootRefusal(ctx, m, resolved)
	if err != nil {
		return err
	}
	if why != "" {
		return invalid("%s %s on %s is %s, which a worktree root may not be", key, resolved, m.Name, why)
	}
	return nil
}

// refusedRootPlace is the part of a root's refusal that needs no database: a place no launch may name, or the home
// or a directory that holds it.
func refusedRootPlace(m Machine, root string) (string, bool) {
	home, fold := m.Home(), protocol.FoldsCase(deref(m.OS))
	if why, refused := protocol.RefusedPlace(root, home, fold); refused {
		return why, true
	}
	if home != "" && holdsFolded(root, home, fold) {
		return "the home directory or a directory that holds it", true
	}
	return "", false
}

// worktreeRootRefusal is why a resolved root is refused on the machine, "" when it is not (terminal.md,
// "Worktrees"): refusedRootPlace, or a root that is, holds or lies inside the checkout of a repository of a live
// project there (its own path, else the project path below the home) or a folder path there.
func (q *Queries) worktreeRootRefusal(ctx context.Context, m Machine, root string) (string, error) {
	if why, refused := refusedRootPlace(m, root); refused {
		return why, nil
	}
	fold := protocol.FoldsCase(deref(m.OS))
	projects, err := q.ListProjects(ctx, false)
	if err != nil {
		return "", err
	}
	own, err := q.MachineCheckoutRows(ctx, m.ID)
	if err != nil {
		return "", err
	}
	slugs := make(map[string]string, len(projects))
	for _, p := range projects {
		slugs[p.ID] = p.Slug
		repos, err := q.ListRepositories(ctx, p.ID)
		if err != nil {
			return "", err
		}
		var paths map[string]ProjectPath
		for _, r := range repos {
			checkout := own[r.ID]
			if checkout == "" {
				if paths == nil {
					if paths, err = q.ProjectCheckoutPaths(ctx, p.ID); err != nil {
						return "", err
					}
				}
				var ok bool
				if checkout, ok = ExpandCheckoutPath(paths[r.ID].Path, m.Home()); !ok {
					continue
				}
			}
			if overlaps(root, checkout, fold) {
				return fmt.Sprintf("the checkout %s of %s/%s, or holds or lies inside it", checkout, p.Slug, r.Slug), nil
			}
		}
	}
	folders, err := q.FolderPlaces(ctx, m.ID)
	if err != nil {
		return "", err
	}
	for _, f := range folders {
		if overlaps(root, f.Path, fold) {
			return fmt.Sprintf("the folder path %s of %s/%s, or holds or lies inside it", f.Path, slugs[f.ProjectID], f.Slug), nil
		}
	}
	return "", nil
}

// overlaps says whether one of two clean absolute paths is the other or lies inside it, ignoring case with fold.
func overlaps(a, b string, fold bool) bool {
	return holdsFolded(a, b, fold) || holdsFolded(b, a, fold)
}

func holdsFolded(root, dir string, fold bool) bool {
	if fold {
		root, dir = protocol.FoldCase(root), protocol.FoldCase(dir)
	}
	return protocol.Holds(root, dir)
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
