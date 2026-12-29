package terminal

import (
	"context"
	"encoding/json"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// permissionOf is the permission mode a launch runs with: the request's, else the project's for the provider.
func permissionOf(req LaunchRequest, project store.Project) string {
	if req.PermissionMode != "" {
		return req.PermissionMode
	}
	if req.Provider == protocol.ProviderCodex {
		return project.CodexPermissionMode
	}
	return project.ClaudePermissionMode
}

// allowedPermission is the permission mode a launch runs with, if it may (terminal.md, "Launch command"): one the
// provider takes (400 invalid), and for a coordinator's launch one that allows no more than the project's, both as
// atcd runs them in the folder the launch runs in (403 forbidden, naming both; terminal.md, "Permission order").
// folder is the folder the launch runs in, nil for none.
func allowedPermission(req LaunchRequest, folder *protocol.FolderRef, project store.Project) (string, error) {
	permission := permissionOf(req, project)
	if !protocol.ValidPermissionMode(req.Provider, permission) {
		return "", protocol.Invalid("permission_mode %q is not one %s takes", permission, req.Provider)
	}
	if !req.CoordinatorScope {
		return permission, nil
	}
	projectMode := permissionOf(LaunchRequest{Provider: req.Provider}, project)
	readFolder := folder != nil && !folder.Write
	if protocol.PermissionModeWithin(req.Provider, permission, projectMode, readFolder) {
		return permission, nil
	}
	where := ""
	if readFolder {
		where = " in the read folder " + folder.Slug
	}
	return "", protocol.NewError(protocol.CodeForbidden,
		"permission_mode %s allows more than the %s permission mode of %s, %s%s: a coordinator launches with the project's mode or a narrower one",
		permission, req.Provider, project.Slug, projectMode, where)
}

// RequirePermission refuses a permission mode the machine's current atcd does not take: one that needs the
// all_permission_modes feature, to an atcd that did not name it at session open (409 permission_mode_unsupported). It
// runs after the other checks of a launch, so an older atcd hides no refusal behind it.
func RequirePermission(provider, permission string, machine store.Machine) error {
	if !protocol.PermissionModeNeedsFeature(provider, permission) ||
		protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureAllPermissionModes) {
		return nil
	}
	return protocol.NewError(protocol.CodePermissionModeUnsupported,
		"the atcd of %s cannot launch with the permission mode %s: upgrade it, or use Claude's default, acceptEdits, plan or bypassPermissions or Codex's default, full_auto or bypass",
		machine.Name, permission)
}

// CheckPermission is allowedPermission before the launch is built, which the coordinators feature runs before the
// launch's options, its limits and an approval, and then RequirePermission with the mode it answers. The folder a
// coordinator's Codex launch names with a mode of its own is looked up on the machine, since the mode is compared as
// it runs there.
func (m *Module) CheckPermission(ctx context.Context, req LaunchRequest, machine store.Machine, project store.Project) (string, error) {
	var folder *protocol.FolderRef
	if req.Folder != "" && req.CoordinatorScope && req.Provider == protocol.ProviderCodex && req.PermissionMode != "" {
		folders, err := m.resolveFolders(ctx, LaunchRequest{Folder: req.Folder, Role: req.Role}, machine, project)
		if err != nil {
			return "", err
		}
		folder = folders.folder
	}
	return allowedPermission(req, folder, project)
}

// CheckRelaunchPermission is CheckPermission for a coordinator's relaunch of a lane: the permission mode and the
// folder of the lane's last launch, against the project's mode as it is now.
func CheckRelaunchPermission(lane store.Session, project store.Project) (string, error) {
	var last protocol.LaunchItem
	if err := json.Unmarshal(lane.LaunchSpec, &last); err != nil {
		return "", protocol.Invalid("the session's last launch cannot be read, so it cannot be repeated")
	}
	return allowedPermission(LaunchRequest{Provider: lane.Provider, PermissionMode: last.PermissionMode, CoordinatorScope: true}, last.Folder, project)
}
