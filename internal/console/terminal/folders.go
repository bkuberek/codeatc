package terminal

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// launchFolders are the folders a launch carries (folders.md, "Launches"): the folder it runs in, and the folders it
// adds, the ones named and the attached ones, each with its path on the target machine.
type launchFolders struct {
	folder  *protocol.FolderRef
	folders []protocol.FolderRef
	// push is whether a writer pushes after it commits, by slug (git_push), for the worker's note.
	push map[string]bool
}

func (f launchFolders) empty() bool { return f.folder == nil && len(f.folders) == 0 }

// slugs are the folders' slugs, for session.launch_requested.
func (f launchFolders) slugs() (string, []string) {
	var folder string
	if f.folder != nil {
		folder = f.folder.Slug
	}
	var out []string
	for _, x := range f.folders {
		out = append(out, x.Slug)
	}
	return folder, out
}

// resolveFolders works out a new launch's folders on the machine: the folder named by Folder, the folders named by
// Folders, and every folder with attach always that has a path there. A folder the project lacks is 404, one with no
// path on the machine 400, and more than MaxLaunchFolders 400.
func (m *Module) resolveFolders(ctx context.Context, req LaunchRequest, machine store.Machine, project store.Project) (launchFolders, error) {
	out := launchFolders{push: map[string]bool{}}
	if len(req.Folders) > protocol.MaxLaunchFolders {
		return out, protocol.Invalid("a launch names at most %d folders", protocol.MaxLaunchFolders)
	}
	st := m.routes.Store()
	all, err := st.ListFolders(ctx, project.ID)
	if err != nil || len(all) == 0 && req.Folder == "" && len(req.Folders) == 0 {
		return out, err
	}
	// A session of a folder's manager role may write it (roles.md, "Folders and their manager").
	var roleID string
	if !protocol.BuiltinRole(cmpOr(req.Role, protocol.RoleWorker)) {
		if r, err := st.FindRole(ctx, project.ID, req.Role); err == nil {
			roleID = r.ID
		}
	}
	places, err := st.FolderPlaces(ctx, machine.ID, project.ID)
	if err != nil {
		return out, err
	}
	here := map[string]store.FolderPlace{}
	for _, p := range places {
		here[p.Slug] = p
		out.push[p.Slug] = p.GitPush
	}
	find := func(slug string) (protocol.FolderRef, error) {
		i := slices.IndexFunc(all, func(f store.Folder) bool { return f.Slug == slug || f.ID == slug })
		if i < 0 {
			return protocol.FolderRef{}, protocol.NewError(protocol.CodeNotFound, "the project %s has no folder %s", project.Slug, slug)
		}
		place, ok := here[all[i].Slug]
		if !ok {
			return protocol.FolderRef{}, m.noFolderPath(ctx, all[i], machine)
		}
		return protocol.FolderRef{Slug: place.Slug, Path: place.Path, Write: place.WritableBy(roleID)}, nil
	}
	seen := map[string]bool{}
	if req.Folder != "" {
		f, err := find(req.Folder)
		if err != nil {
			return out, err
		}
		out.folder, seen[f.Slug] = &f, true
	}
	for _, slug := range req.Folders {
		f, err := find(slug)
		if err != nil {
			return out, err
		}
		if seen[f.Slug] {
			continue
		}
		out.folders, seen[f.Slug] = append(out.folders, f), true
	}
	for _, p := range places {
		if p.Attach == protocol.AttachAlways && !seen[p.Slug] {
			out.folders, seen[p.Slug] = append(out.folders, protocol.FolderRef{Slug: p.Slug, Path: p.Path, Write: p.WritableBy(roleID)}), true
		}
	}
	if len(out.folders) > protocol.MaxLaunchFolders {
		return out, protocol.Invalid("the launch would carry %d folders, the named and the attached together, and a launch carries at most %d",
			len(out.folders), protocol.MaxLaunchFolders)
	}
	return out, nil
}

// noFolderPath is the refusal of a folder with no path on the machine, naming where it is.
func (m *Module) noFolderPath(ctx context.Context, f store.Folder, machine store.Machine) error {
	paths, err := m.routes.Store().ListFolderPaths(ctx, []string{f.ID})
	if err != nil {
		return err
	}
	var where []string
	for _, p := range paths {
		if other, err := m.routes.Store().GetMachine(ctx, p.MachineID); err == nil && !other.Revoked() {
			where = append(where, other.Name)
		}
	}
	slices.Sort(where)
	if len(where) == 0 {
		return protocol.Invalid("the folder %s has no path on %s, nor on any machine", f.Slug, machine.Name)
	}
	return protocol.Invalid("the folder %s has no path on %s; it is on %s only", f.Slug, machine.Name, strings.Join(where, ", "))
}

// checkRoleLaunch refuses a launch whose role is neither a built-in nor a role of the project (404), and a role launch
// to a machine whose atcd does not take a role's slug (409 roles_unsupported): it would refuse the item.
func (m *Module) checkRoleLaunch(ctx context.Context, role string, machine store.Machine, project store.Project, storeOnly bool) error {
	if !protocol.ValidRoleSlug(role) {
		return protocol.Invalid("role is worker, coordinator or a role of the project")
	}
	if _, err := m.routes.Store().FindRole(ctx, project.ID, role); errors.Is(err, store.ErrNotFound) {
		return protocol.NewError(protocol.CodeNotFound, "the project %s has no role %s", project.Slug, role)
	} else if err != nil {
		return err
	}
	if storeOnly || protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureRoles) {
		return nil
	}
	return protocol.NewError(protocol.CodeRolesUnsupported, "the atcd of %s cannot launch a session of the role %s: upgrade it", machine.Name, role)
}

// requireFolders refuses a launch with folders to a machine whose atcd does not apply them: it would ignore the
// fields and start the CLI without them.
func requireFolders(machine store.Machine) error {
	if protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureFolders) {
		return nil
	}
	return protocol.NewError(protocol.CodeFoldersUnsupported,
		"the atcd of %s cannot give a session folders: upgrade it, or launch without folders (a folder attached always counts)", machine.Name)
}

// FolderNote is what a worker's opening prompt says about its folders (folders.md, "The brief"), "" for none: the
// one it runs in and the ones it was given, each with its path and whether it may write it.
func FolderNote(f launchFolders) string {
	if f.empty() {
		return ""
	}
	var b strings.Builder
	b.WriteString("Folders on this machine (read them; write only those marked writable):")
	line := func(x protocol.FolderRef, suffix string) {
		b.WriteString("\n- " + x.Slug + ": " + x.Path + suffix + ", " + FolderRule(x.Write, f.push[x.Slug]))
	}
	if f.folder != nil {
		line(*f.folder, " (you run in it)")
	}
	for _, x := range f.folders {
		line(x, "")
	}
	return b.String()
}

// FolderRule is the brief's rule for a folder a session may write or may not: one change at a time, and in a Git
// checkout pull first, commit on its branch, push only when git_push is on, never force-push.
func FolderRule(writable, push bool) string {
	if !writable {
		return "read only: read it, never write it."
	}
	pushing := "do not push"
	if push {
		pushing = "push after you commit"
	}
	return "writable: one change at a time; in a Git checkout, pull with --rebase first, commit on its current branch with a Conventional Commit, " +
		pushing + ", never force-push."
}

// itemFolders settles a launch's folders before its item is built. A relaunch repeats its last launch's folders, and
// its prompt is the last one's. A new launch resolves them: a launch in a folder becomes a directory launch in its
// path, and the opening prompt becomes the project's worker prompt, then a worker's folder note, then the launch's own
// prompt.
func (m *Module) itemFolders(ctx context.Context, req *LaunchRequest, machine store.Machine, project store.Project) (launchFolders, error) {
	if req.repeat != nil {
		out := *req.repeat
		if out.folder != nil && (req.Mode != protocol.ModeDirectory || req.Directory != out.folder.Path) {
			// The relaunch moved the session out of the folder.
			out.folder = nil
		}
		return out, nil
	}
	if req.Folder != "" && (req.Directory != "" || req.Branch != "" || req.Mode != "" && req.Mode != protocol.ModeDirectory) {
		return launchFolders{}, protocol.Invalid("a launch in a folder runs in the folder's path: name no directory, branch or other mode")
	}
	folders, err := m.resolveFolders(ctx, *req, machine, project)
	if err != nil {
		return folders, err
	}
	if folders.folder != nil {
		req.Mode, req.Directory = protocol.ModeDirectory, folders.folder.Path
	}
	if !folders.empty() && !req.storeOnly {
		if err := requireFolders(machine); err != nil {
			return folders, err
		}
	}
	prompt := req.Prompt
	if cmpOr(req.Role, protocol.RoleWorker) == protocol.RoleWorker && req.resumedFrom == "" {
		if note := FolderNote(folders); note != "" {
			if strings.TrimSpace(prompt) == "" {
				prompt = note
			} else {
				prompt = note + "\n\n" + prompt
			}
		}
	}
	if req.Lead > 0 {
		req.Prompt = joinBlock(req.leadBlock, prompt)
		return folders, nil
	}
	req.Prompt = workerPrompt(project, req.Role, req.stream, prompt)
	return folders, nil
}
