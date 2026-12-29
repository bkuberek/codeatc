package terminal

import (
	"context"
	"path"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// CheckOptions is the console's check of a launch's options (terminal.md, "Launch options"), at every entry point
// that launches: the shapes and the allowlist for the provider (400 invalid), the places no path may name on the
// machine (403 forbidden), for a coordinator's launch the scope of its project's checkouts and worktrees on the
// machine (403 forbidden), and an atcd that applies options (409 launch_options_unsupported). Options that are empty
// pass whatever the machine.
func (m *Module) CheckOptions(ctx context.Context, opts protocol.LaunchOptions, provider string, machine store.Machine, project store.Project, coordinator bool) error {
	if err := protocol.ValidateLaunchOptions(opts, provider); err != nil {
		return protocol.Invalid("%s", err)
	}
	home, fold := machine.Home(), protocol.FoldsCase(deref(machine.OS))
	for _, dir := range opts.AddDirs {
		if err := protocol.RefusedLaunchPath(dir, home, fold); err != nil {
			return err
		}
	}
	if coordinator {
		if err := m.checkCoordinatorScope(ctx, opts.AddDirs, machine, project); err != nil {
			return err
		}
	}
	if opts.Effort != "" && !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureLaunchEffort) {
		return protocol.NewError(protocol.CodeLaunchEffortUnsupported, "machine %s does not support launch effort: upgrade atcd", machine.Name)
	}
	if len(opts.AddDirs) == 0 && len(opts.CodexConfig) == 0 {
		return nil
	}
	return requireLaunchOptions(machine)
}

// requireLaunchOptions refuses a machine whose current atcd did not name the launch_options feature at session open.
func requireLaunchOptions(machine store.Machine) error {
	if protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureLaunchOptions) {
		return nil
	}
	return protocol.NewError(protocol.CodeLaunchOptionsUnsupported,
		"the atcd of %s cannot apply launch options: upgrade it, or launch without add_dirs and codex_config", machine.Name)
}

// checkCoordinatorScope holds a coordinator's add_dirs to its own project on the machine: each path must be held by
// the checkout of one of the project's repositories there or by a path of one of its folders, or lie in the project's
// directory below the machine's worktree root or in a persisted worktree of one of the project's lanes there
// (terminal.md, "Launch options", Where the paths may point).
func (m *Module) checkCoordinatorScope(ctx context.Context, dirs []string, machine store.Machine, project store.Project) error {
	if len(dirs) == 0 {
		return nil
	}
	roots, err := m.coordinatorRoots(ctx, machine, project)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		held := false
		for _, root := range roots {
			if protocol.Holds(root, dir) {
				held = true
				break
			}
		}
		if !held {
			return protocol.NewError(protocol.CodeForbidden,
				"add_dirs: %s is outside the checkouts, worktrees and folders of %s on %s, which are all a coordinator may name; ask the owner for another directory",
				dir, project.Slug, machine.Name)
		}
	}
	return nil
}

func (m *Module) coordinatorRoots(ctx context.Context, machine store.Machine, project store.Project) ([]string, error) {
	st := m.routes.Store()
	repos, err := st.ListRepositories(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	home := machine.Home()
	var roots []string
	for _, r := range repos {
		checkout, ok, err := st.RepositoryCheckoutPath(ctx, r, machine.ID, home)
		if err != nil {
			return nil, err
		}
		if ok {
			roots = append(roots, checkout)
		}
	}
	root, err := st.MachineWorktreeRoot(ctx, machine)
	if err != nil {
		return nil, err
	}
	if root != "" {
		roots = append(roots, path.Join(root, project.Slug))
	}
	old, err := st.PersistedWorktreePaths(ctx, project.ID, machine.ID)
	if err != nil {
		return nil, err
	}
	roots = append(roots, old...)
	folders, err := st.FolderPlaces(ctx, machine.ID, project.ID)
	if err != nil {
		return nil, err
	}
	for _, f := range folders {
		roots = append(roots, f.Path)
	}
	return roots, nil
}

// ProjectWorktreeRoot is the project's directory below the default worktree root of a machine:
// <home>/development/.worktrees/<project slug>. A coordinator's scope takes it below the machine's own root
// (store.MachineWorktreeRoot).
func ProjectWorktreeRoot(home, projectSlug string) string {
	return path.Join(protocol.WorktreeRoot(home), projectSlug)
}

// recordedOptions are what session.launch_requested records of an item's options.
func recordedOptions(item protocol.LaunchItem) ([]string, map[string]any) {
	return item.AddDirs, protocol.RecordedCodexConfig(item.CodexConfig)
}
