package protocol

import (
	"regexp"
	"slices"
	"strings"
)

// Role lifecycles, home kinds and providers (roles.md, "Data").
const (
	LifecycleStanding = "standing"
	LifecycleOnDemand = "on_demand"
	HomeRepository    = "repository"
	HomeFolder        = "folder"
	// ProviderOther is a role's provider: the one that did not write the work the session serves, resolved at launch.
	ProviderOther  = "other"
	ProviderRandom = "random"

	// MaxRoles is how many roles a project has at most, and MaxRoleSessions the most a role's max_sessions says.
	MaxRoles           = 8
	MaxRoleSessions    = 5
	MaxRoleName        = 200
	MaxRoleDescription = 500
	MaxRoleInstruction = 64 << 10
)

// Error codes of roles (roles.md).
const (
	// CodeRoleInUse refuses deleting a role with a live session, a lifecycle change while it has one, and deleting a
	// role's home.
	CodeRoleInUse = "role_in_use"
	// CodeRolesUnsupported refuses a role launch to a machine whose atcd does not name the roles feature.
	CodeRolesUnsupported = "roles_unsupported"
)

// roleSlug is the shape of a role's slug.
var roleSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ReservedRoleSlugs are the words a role's slug may not be: the built-in roles and the address prefixes.
var ReservedRoleSlugs = []string{RoleCoordinator, RoleWorker, RoleDriven, "owner", "lane", "name", "handle", "project", "role"}

// ValidRoleSlug says whether s has the shape of a role's slug and is not reserved.
func ValidRoleSlug(s string) bool {
	return roleSlug.MatchString(s) && !slices.Contains(ReservedRoleSlugs, s)
}

// BuiltinRole says whether a role is coordinator, worker or driven.
func BuiltinRole(role string) bool { return oneOf(role, RoleWorker, RoleCoordinator, RoleDriven) }

// ValidSessionRole says whether a session's role has a shape the console writes: a built-in, or a role's slug.
func ValidSessionRole(role string) bool { return BuiltinRole(role) || ValidRoleSlug(role) }

// ValidLifecycle checks a role's lifecycle.
func ValidLifecycle(s string) bool { return s == LifecycleStanding || s == LifecycleOnDemand }

// ValidRoleProvider checks a role's provider: claude, codex, other or random.
func ValidRoleProvider(s string) bool {
	return ValidProvider(s) || s == ProviderOther || s == ProviderRandom
}

// OtherProvider is the provider that is not p: codex for claude, and claude for anything else.
func OtherProvider(p string) string {
	if p == ProviderClaude {
		return ProviderCodex
	}
	return ProviderClaude
}

// RoleAddress is a role's address, <role>:<project>.
func RoleAddress(role, project string) string { return role + ":" + project }

// SplitRoleAddress reads <role>:<project> (roles.md, "Addresses"): a prefix that is none of the address kinds and
// has a role slug's shape. ok is false for any other address.
func SplitRoleAddress(address string) (role, project string, ok bool) {
	role, project, found := strings.Cut(address, ":")
	if !found || project == "" || !ValidRoleSlug(role) {
		return "", "", false
	}
	return role, project, true
}
