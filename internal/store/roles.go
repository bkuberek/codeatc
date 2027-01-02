package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Role is one role of a project: a named kind of session beside coordinator and worker (roles.md, "Data").
type Role struct {
	ID                  string   `db:"id"`
	ProjectID           string   `db:"project_id"`
	Slug                string   `db:"slug"`
	Name                string   `db:"name"`
	Description         string   `db:"description"`
	Instructions        string   `db:"instructions"`
	Lifecycle           string   `db:"lifecycle"`
	HomeKind            string   `db:"home_kind"`
	HomeID              string   `db:"home_id"`
	Mode                string   `db:"mode"`
	MachineID           *string  `db:"machine_id"`
	MachineChoice       string   `db:"machine_choice"`
	Provider            string   `db:"provider"`
	Model               string   `db:"model"`
	Effort              string   `db:"effort"`
	MaxSessions         int      `db:"max_sessions"`
	CoordinatorMayStart bool     `db:"coordinator_may_start"`
	CoordinatorChooses  bool     `db:"coordinator_chooses"`
	Reviews             bool     `db:"reviews"`
	FolderIDs           []string `db:"folder_ids"`
	// Tier binds the role to one of the project's tiers instead of a model and effort of its own (migration 0058;
	// roles.md, "Tiers"); empty, the default, is no tier.
	Tier string `db:"tier"`
	// LaneID is a standing role's current session, and Adopted says the owner adopted it: the console writes them.
	LaneID    *string `db:"lane_id"`
	Adopted   bool    `db:"adopted"`
	CreatedAt int64   `db:"created_at"`
	UpdatedAt int64   `db:"updated_at"`
}

const roleCols = `id, project_id, slug, name, description, instructions, lifecycle, home_kind, home_id, mode, machine_id, machine_choice,
  provider, model, effort, max_sessions, coordinator_may_start, coordinator_chooses, reviews, folder_ids, lane_id, adopted, created_at, updated_at, tier`

// Standing says whether the role keeps one session running, restarted as the coordinator is.
func (r Role) Standing() bool { return r.Lifecycle == protocol.LifecycleStanding }

// NewRole describes a role to add. Empty Mode takes checkout for a repository home and directory for a folder;
// empty Provider takes claude; zero MaxSessions takes 1. CoordinatorMayStart is nil for true.
type NewRole struct {
	ID                  string // generated when empty
	Slug                string
	Name                string
	Description         string
	Instructions        string
	Lifecycle           string
	HomeKind            string
	HomeID              string
	Mode                string
	MachineID           string
	MachineChoice       string
	Provider            string
	Model               string
	Effort              string
	MaxSessions         int
	CoordinatorChooses  bool
	CoordinatorMayStart *bool
	Reviews             bool
	FolderIDs           []string
	Tier                string // one of the launch tiers, or empty
}

// RoleUpdate patches a role. A nil field is left as it is; a field equal to the stored value is no change. The slug
// never changes; MachineID "" clears it; HomeKind and HomeID change together.
type RoleUpdate struct {
	Name                *string
	Description         *string
	Instructions        *string
	Lifecycle           *string
	HomeKind            *string
	HomeID              *string
	Mode                *string
	MachineID           *string
	MachineChoice       *string
	Provider            *string
	Model               *string
	Effort              *string
	MaxSessions         *int
	CoordinatorChooses  *bool
	CoordinatorMayStart *bool
	Reviews             *bool
	FolderIDs           *[]string
	Tier                *string
}

// CheckRoleFields refuses a name, description, instructions or model roles.md, "Data" does not take (400 invalid).
// Each value is the trimmed one the store keeps.
func CheckRoleFields(name, description, instructions, model *string) error {
	if name != nil && (*name == "" || len(*name) > protocol.MaxRoleName || strings.ContainsFunc(*name, unicode.IsControl)) {
		return protocol.Invalid("a role's name is 1 to %d bytes on one line", protocol.MaxRoleName)
	}
	if description != nil && (len(*description) > protocol.MaxRoleDescription || strings.ContainsFunc(*description, unicode.IsControl)) {
		return protocol.Invalid("a role's description is at most %d bytes on one line", protocol.MaxRoleDescription)
	}
	if instructions != nil && (len(*instructions) > protocol.MaxRoleInstruction ||
		strings.ContainsFunc(*instructions, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' })) {
		return protocol.Invalid("a role's instructions are at most %d bytes of text", protocol.MaxRoleInstruction)
	}
	if model != nil && (len(*model) > 200 || strings.ContainsFunc(*model, unicode.IsSpace) || strings.HasPrefix(*model, "-")) {
		return protocol.Invalid("a role's model is a model name")
	}
	return nil
}

// checkRoleShape refuses a role whose lifecycle, home, mode, provider or limit roles.md, "Data" does not take.
func checkRoleShape(r Role) error {
	if r.MachineChoice != "configured" && r.MachineChoice != "choose" {
		return protocol.Invalid("machine_choice is configured or choose")
	}
	if r.MachineChoice == "choose" && r.MachineID != nil {
		return protocol.Invalid("Coordinator chooses requires an empty machine")
	}
	if err := protocol.ValidateEffort(r.Provider, r.Effort); err != nil {
		return protocol.Invalid("%s", err)
	}
	switch {
	case !protocol.ValidLifecycle(r.Lifecycle):
		return protocol.Invalid("a role's lifecycle is standing or on_demand")
	case r.HomeKind != protocol.HomeRepository && r.HomeKind != protocol.HomeFolder:
		return protocol.Invalid("a role's home is one of the project's repositories or folders")
	case r.HomeKind == protocol.HomeRepository && r.Mode != protocol.ModeCheckout && r.Mode != protocol.ModeWorktree:
		return protocol.Invalid("a role whose home is a repository runs in its checkout or in a worktree (mode checkout or worktree)")
	case r.HomeKind == protocol.HomeFolder && r.Mode != protocol.ModeDirectory:
		return protocol.Invalid("a role whose home is a folder runs in the folder (mode directory)")
	case !protocol.ValidRoleProvider(r.Provider):
		return protocol.Invalid("a role's provider is claude, codex, other or random")
	case r.Tier != "" && !protocol.ValidLaunchTier(r.Tier):
		return protocol.Invalid("a role's tier is light, standard, deep or empty")
	case r.Standing() && r.CoordinatorChooses:
		return protocol.Invalid("coordinator_chooses is only valid for on-demand roles; clear it before changing to standing")
	case r.MaxSessions < 1 || r.MaxSessions > protocol.MaxRoleSessions:
		return protocol.Invalid("a role's max_sessions is from 1 to %d", protocol.MaxRoleSessions)
	case len(r.FolderIDs) > protocol.MaxLaunchFolders:
		return protocol.Invalid("a role names at most %d folders", protocol.MaxLaunchFolders)
	}
	seen := map[string]bool{}
	for _, id := range r.FolderIDs {
		if seen[id] {
			return protocol.Invalid("a role names each folder once")
		}
		seen[id] = true
	}
	return nil
}

// checkRoleRefs refuses a home, machine or folders the project lacks, and a second reviewer of the project. The caller
// holds the project's row.
func (q *Queries) checkRoleRefs(ctx context.Context, p Project, r Role) error {
	table := "repositories"
	if r.HomeKind == protocol.HomeFolder {
		table = "folders"
	}
	var n int
	if err := q.db.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE project_id = $1 AND id = $2", p.ID, r.HomeID).Scan(&n); err != nil {
		return fmt.Errorf("store: check role home: %w", mapErr(err))
	}
	if n == 0 {
		return protocol.NewError(protocol.CodeNotFound, "the project %s has no %s %s for the role's home", p.Slug, r.HomeKind, r.HomeID)
	}
	if len(r.FolderIDs) > 0 {
		if err := q.db.QueryRow(ctx, "SELECT count(*) FROM folders WHERE project_id = $1 AND id = ANY($2)", p.ID, r.FolderIDs).Scan(&n); err != nil {
			return fmt.Errorf("store: check role folders: %w", mapErr(err))
		}
		if n != len(r.FolderIDs) {
			return protocol.NewError(protocol.CodeNotFound, "a folder of the role is not one of %s's folders", p.Slug)
		}
	}
	if r.MachineID != nil {
		m, err := q.GetMachine(ctx, *r.MachineID)
		if errors.Is(err, ErrNotFound) || err == nil && m.Revoked() {
			return protocol.NewError(protocol.CodeNotFound, "no such machine for the role")
		}
		if err != nil {
			return err
		}
	}
	if r.Reviews {
		var other string
		err := q.db.QueryRow(ctx, "SELECT slug FROM project_roles WHERE project_id = $1 AND reviews AND id <> $2", p.ID, r.ID).Scan(&other)
		switch {
		case err == nil:
			return protocol.Invalid("the role %s reviews for %s already: a project has one reviewer", other, p.Slug)
		case !errors.Is(mapErr(err), ErrNotFound):
			return fmt.Errorf("store: check reviewer: %w", mapErr(err))
		}
	}
	return nil
}

// CreateRole adds a role to a project and writes role.created. The slug must be a role slug that is not reserved,
// free in the project; the project has at most protocol.MaxRoles roles.
func (q *Queries) CreateRole(ctx context.Context, projectID string, n NewRole, by string) (Role, error) {
	r := Role{
		ID: n.ID, ProjectID: projectID, Slug: n.Slug, Name: strings.TrimSpace(n.Name), Description: strings.TrimSpace(n.Description),
		Instructions: strings.TrimSpace(n.Instructions), Lifecycle: n.Lifecycle, HomeKind: n.HomeKind, HomeID: n.HomeID, Mode: n.Mode,
		MachineID: nullString(n.MachineID), MachineChoice: n.MachineChoice, Provider: n.Provider, Model: strings.TrimSpace(n.Model), Effort: n.Effort, MaxSessions: n.MaxSessions,
		CoordinatorMayStart: n.CoordinatorMayStart == nil || *n.CoordinatorMayStart, CoordinatorChooses: n.CoordinatorChooses, Reviews: n.Reviews, FolderIDs: nonNil(n.FolderIDs),
		Tier: n.Tier,
	}
	if r.MachineChoice == "" {
		r.MachineChoice = "configured"
	}
	if r.Mode == "" {
		r.Mode = protocol.ModeCheckout
		if r.HomeKind == protocol.HomeFolder {
			r.Mode = protocol.ModeDirectory
		}
	}
	if r.Provider == "" {
		r.Provider = protocol.ProviderClaude
	}
	if r.MaxSessions == 0 {
		r.MaxSessions = 1
	}
	if !protocol.ValidRoleSlug(r.Slug) {
		return Role{}, protocol.Invalid("a role's slug is a lowercase letter, then letters, digits and hyphens, up to 32 characters, and not one of %s",
			strings.Join(protocol.ReservedRoleSlugs, ", "))
	}
	if err := CheckRoleFields(&r.Name, &r.Description, &r.Instructions, &r.Model); err != nil {
		return Role{}, err
	}
	if err := checkRoleShape(r); err != nil {
		return Role{}, err
	}
	var out Role
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		p, err := q.lockProject(ctx, projectID)
		if err != nil {
			return err
		}
		var count int
		var taken bool
		if err := q.db.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE slug = $2) > 0 FROM project_roles WHERE project_id = $1",
			projectID, r.Slug).Scan(&count, &taken); err != nil {
			return fmt.Errorf("store: count roles: %w", mapErr(err))
		}
		switch {
		case taken:
			return protocol.Invalid("the project %s has a role with the slug %s", p.Slug, r.Slug)
		case count >= protocol.MaxRoles:
			return protocol.Invalid("the project %s has %d roles, the most it may have", p.Slug, protocol.MaxRoles)
		}
		if r.ID == "" {
			r.ID = q.newID()
		}
		if err := q.checkRoleRefs(ctx, p, r); err != nil {
			return err
		}
		now := q.nowMs()
		out, err = queryOne[Role](ctx, q.db, `
INSERT INTO project_roles (id, project_id, slug, name, description, instructions, lifecycle, home_kind, home_id, mode,
  machine_id, provider, model, max_sessions, coordinator_may_start, coordinator_chooses, reviews, folder_ids, created_at, updated_at, effort, machine_choice, tier)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $19, $20, $21, $22)
RETURNING `+roleCols, r.ID, projectID, r.Slug, r.Name, r.Description, r.Instructions, r.Lifecycle, r.HomeKind, r.HomeID, r.Mode,
			r.MachineID, r.Provider, r.Model, r.MaxSessions, r.CoordinatorMayStart, r.CoordinatorChooses, r.Reviews, r.FolderIDs, now, r.Effort, r.MachineChoice, r.Tier)
		if err != nil {
			return fmt.Errorf("store: create role: %w", mapErr(err))
		}
		data := map[string]any{
			"role_id": out.ID, "slug": out.Slug, "name": out.Name, "lifecycle": out.Lifecycle, "home_kind": out.HomeKind,
			"home_id": out.HomeID, "mode": out.Mode, "provider": out.Provider, "machine_id": out.MachineID, "machine_choice": out.MachineChoice, "model": out.Model, "effort": out.Effort, "tier": out.Tier,
			"max_sessions": out.MaxSessions, "coordinator_may_start": out.CoordinatorMayStart, "coordinator_chooses": out.CoordinatorChooses, "reviews": out.Reviews,
			"folder_ids": out.FolderIDs, "description_bytes": len(out.Description), "instructions_bytes": len(out.Instructions),
		}
		return q.emit(ctx, OwnerActor(by), protocol.EventRoleCreated, Subject{SubjectProject, projectID}, data)
	})
	return out, err
}

// lockRole reads a role FOR UPDATE.
func (q *Queries) lockRole(ctx context.Context, id string) (Role, error) {
	r, err := queryOne[Role](ctx, q.db, "SELECT "+roleCols+" FROM project_roles WHERE id = $1 FOR UPDATE", id)
	if err != nil {
		return r, fmt.Errorf("store: lock role: %w", err)
	}
	return r, nil
}

// LockRole reads a role FOR UPDATE in the caller's transaction: a change of its session waits until the transaction
// ends. Take it before the role's project, as UpdateRole does.
func (q *Queries) LockRole(ctx context.Context, id string) (Role, error) {
	return q.lockRole(ctx, id)
}

// liveRoleSession is the oldest live session of a project with the role's slug, if any: what makes deleting a role,
// or changing its lifecycle, role_in_use.
func (q *Queries) liveRoleSession(ctx context.Context, r Role) (Session, bool, error) {
	s, err := queryOne[Session](ctx, q.db, "SELECT "+sessionCols+` FROM sessions
		WHERE project_id = $1 AND role = $2 AND state <> 'ended' ORDER BY created_at, lane_id LIMIT 1`, r.ProjectID, r.Slug)
	if errors.Is(err, ErrNotFound) {
		return Session{}, false, nil
	}
	return s, err == nil, err
}

// UpdateRole applies the fields that differ from the stored ones and writes role.updated with their names; the
// description and the instructions are recorded by size. A patch that changes nothing writes nothing. A lifecycle
// change while the role has a live session is role_in_use.
func (q *Queries) UpdateRole(ctx context.Context, id string, u RoleUpdate, by string) (Role, error) {
	u.Name, u.Description, u.Instructions, u.Model = trimmed(u.Name), trimmed(u.Description), trimmed(u.Instructions), trimmed(u.Model)
	if err := CheckRoleFields(u.Name, u.Description, u.Instructions, u.Model); err != nil {
		return Role{}, err
	}
	if (u.HomeKind == nil) != (u.HomeID == nil) {
		return Role{}, protocol.Invalid("a role's home changes as its kind and its ID together")
	}
	var out Role
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.lockRole(ctx, id)
		if err != nil {
			return err
		}
		p, err := q.lockProject(ctx, cur.ProjectID)
		if err != nil {
			return err
		}
		out = cur
		next := cur
		var cols, fields []string
		args := []any{id}
		data := map[string]any{"role_id": id, "slug": cur.Slug}
		set := func(col string, changed bool, value, recorded any) {
			if !changed {
				return
			}
			args = append(args, value)
			cols = append(cols, col+" = $"+strconv.Itoa(len(args)))
			fields = append(fields, col)
			switch col {
			case "description", "instructions":
				data[col+"_bytes"] = recorded
			default:
				data[col] = recorded
			}
		}
		str := func(col string, stored *string, next *string, sized bool) {
			if next == nil || *next == *stored {
				return
			}
			*stored = *next
			var recorded any = *next
			if sized {
				recorded = len(*next)
			}
			set(col, true, *next, recorded)
		}
		str("name", &next.Name, u.Name, false)
		str("description", &next.Description, u.Description, true)
		str("instructions", &next.Instructions, u.Instructions, true)
		str("lifecycle", &next.Lifecycle, u.Lifecycle, false)
		str("home_kind", &next.HomeKind, u.HomeKind, false)
		str("home_id", &next.HomeID, u.HomeID, false)
		str("mode", &next.Mode, u.Mode, false)
		str("provider", &next.Provider, u.Provider, false)
		str("model", &next.Model, u.Model, false)
		str("effort", &next.Effort, u.Effort, false)
		str("tier", &next.Tier, u.Tier, false)
		str("machine_choice", &next.MachineChoice, u.MachineChoice, false)
		if u.MachineID != nil && deref(cur.MachineID) != *u.MachineID {
			next.MachineID = nullString(*u.MachineID)
			set("machine_id", true, next.MachineID, next.MachineID)
		}
		if u.MaxSessions != nil && *u.MaxSessions != cur.MaxSessions {
			next.MaxSessions = *u.MaxSessions
			set("max_sessions", true, next.MaxSessions, next.MaxSessions)
		}
		if u.CoordinatorMayStart != nil && *u.CoordinatorMayStart != cur.CoordinatorMayStart {
			next.CoordinatorMayStart = *u.CoordinatorMayStart
			set("coordinator_may_start", true, next.CoordinatorMayStart, next.CoordinatorMayStart)
		}
		if u.CoordinatorChooses != nil && *u.CoordinatorChooses != cur.CoordinatorChooses {
			next.CoordinatorChooses = *u.CoordinatorChooses
			set("coordinator_chooses", true, next.CoordinatorChooses, next.CoordinatorChooses)
		}
		if u.Reviews != nil && *u.Reviews != cur.Reviews {
			next.Reviews = *u.Reviews
			set("reviews", true, next.Reviews, next.Reviews)
		}
		if u.FolderIDs != nil && !slices.Equal(nonNil(*u.FolderIDs), nonNil(cur.FolderIDs)) {
			next.FolderIDs = nonNil(*u.FolderIDs)
			set("folder_ids", true, next.FolderIDs, next.FolderIDs)
		}
		if len(cols) == 0 {
			return nil
		}
		if err := checkRoleShape(next); err != nil {
			return err
		}
		if err := q.checkRoleRefs(ctx, p, next); err != nil {
			return err
		}
		if next.Lifecycle != cur.Lifecycle {
			if s, live, err := q.liveRoleSession(ctx, cur); err != nil {
				return err
			} else if live {
				return protocol.NewError(protocol.CodeRoleInUse, "the role %s has a live session, %s: stop or release it before changing its lifecycle", cur.Slug, s.Handle)
			}
			if cur.LaneID != nil {
				// An on-demand role keeps no session of its own.
				set("lane_id", true, nil, nil)
				args = append(args, false)
				cols = append(cols, "adopted = $"+strconv.Itoa(len(args)))
			}
		}
		args = append(args, q.nowMs())
		out, err = queryOne[Role](ctx, q.db, "UPDATE project_roles SET "+strings.Join(cols, ", ")+
			", updated_at = $"+strconv.Itoa(len(args))+" WHERE id = $1 RETURNING "+roleCols, args...)
		if err != nil {
			return fmt.Errorf("store: update role: %w", mapErr(err))
		}
		data["fields"] = fields
		return q.emit(ctx, OwnerActor(by), protocol.EventRoleUpdated, Subject{SubjectProject, cur.ProjectID}, data)
	})
	return out, err
}

// DeleteRole removes a role and writes role.deleted; a folder it manages loses its manager (the foreign key). A role
// with a live session is role_in_use. Ended sessions keep its slug, as history.
func (q *Queries) DeleteRole(ctx context.Context, id, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		r, err := q.lockRole(ctx, id)
		if err != nil {
			return err
		}
		if s, live, err := q.liveRoleSession(ctx, r); err != nil {
			return err
		} else if live {
			return protocol.NewError(protocol.CodeRoleInUse, "the role %s has a live session, %s: stop or release it first", r.Slug, s.Handle)
		}
		if _, err := q.db.Exec(ctx, "DELETE FROM project_roles WHERE id = $1", id); err != nil {
			return fmt.Errorf("store: delete role: %w", mapErr(err))
		}
		return q.emit(ctx, OwnerActor(by), protocol.EventRoleDeleted, Subject{SubjectProject, r.ProjectID},
			map[string]any{"role_id": id, "slug": r.Slug})
	})
}

// SetRoleLane names a standing role's session, and whether the owner adopted it, and writes role.updated with both;
// an empty lane clears them. Naming what the role names already writes nothing.
func (q *Queries) SetRoleLane(ctx context.Context, roleID, laneID string, adopted bool, by Actor) error {
	adopted = adopted && laneID != ""
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.lockRole(ctx, roleID)
		if err != nil {
			return err
		}
		if deref(cur.LaneID) == laneID && cur.Adopted == adopted {
			return nil
		}
		if _, err := q.db.Exec(ctx, "UPDATE project_roles SET lane_id = $2, adopted = $3, updated_at = $4 WHERE id = $1",
			roleID, nullString(laneID), adopted, q.nowMs()); err != nil {
			return fmt.Errorf("store: set role lane: %w", mapErr(err))
		}
		return q.emit(ctx, by, protocol.EventRoleUpdated, Subject{SubjectProject, cur.ProjectID}, map[string]any{
			"role_id": roleID, "slug": cur.Slug, "fields": []string{"lane_id", "adopted"}, "lane_id": nullString(laneID), "adopted": adopted,
		})
	})
}

// GetRole returns one role by ID.
func (q *Queries) GetRole(ctx context.Context, id string) (Role, error) {
	return queryOne[Role](ctx, q.db, "SELECT "+roleCols+" FROM project_roles WHERE id = $1", id)
}

// FindRole returns a project's role by its ID or its slug.
func (q *Queries) FindRole(ctx context.Context, projectID, idOrSlug string) (Role, error) {
	return queryOne[Role](ctx, q.db,
		"SELECT "+roleCols+" FROM project_roles WHERE project_id = $1 AND (id = $2 OR slug = $2)", projectID, idOrSlug)
}

// ListRoles returns the roles of the projects, by project and slug, in one query.
func (q *Queries) ListRoles(ctx context.Context, projectIDs ...string) ([]Role, error) {
	if projectIDs == nil {
		projectIDs = []string{}
	}
	return queryAll[Role](ctx, q.db,
		"SELECT "+roleCols+" FROM project_roles WHERE project_id = ANY($1) ORDER BY project_id, slug", projectIDs)
}

// ListLiveRoles returns the roles of every live project, by project and slug, in one query: the directory's, the
// supervisor's and the routing of <role>:<project>.
func (q *Queries) ListLiveRoles(ctx context.Context) ([]Role, error) {
	return queryAll[Role](ctx, q.db, "SELECT "+prefixed("r", roleCols)+
		" FROM project_roles r JOIN projects p ON p.id = r.project_id WHERE p.archived_at IS NULL ORDER BY r.project_id, r.slug")
}

// checkSessionRole refuses a role that is neither a built-in nor a slug of the project's roles (roles.md, "Data":
// the role of a session).
func (q *Queries) checkSessionRole(ctx context.Context, role, projectID string) error {
	if protocol.BuiltinRole(role) {
		return nil
	}
	if projectID == "" || !protocol.ValidRoleSlug(role) {
		return invalid("a session's role is worker, coordinator, driven or a role of its project, not %q", role)
	}
	var n int
	if err := q.db.QueryRow(ctx, "SELECT count(*) FROM project_roles WHERE project_id = $1 AND slug = $2", projectID, role).Scan(&n); err != nil {
		return fmt.Errorf("store: check role: %w", mapErr(err))
	}
	if n == 0 {
		return invalid("the project has no role %q", role)
	}
	return nil
}

// rolesHomedIn names the roles whose home is the repository or folder, which keeps it from being deleted.
func (q *Queries) rolesHomedIn(ctx context.Context, kind, id string) error {
	var slugs []string
	rows, err := queryAll[idRef](ctx, q.db, "SELECT slug AS id FROM project_roles WHERE home_kind = $1 AND home_id = $2 ORDER BY slug", kind, id)
	if err != nil {
		return fmt.Errorf("store: roles of a home: %w", err)
	}
	for _, r := range rows {
		slugs = append(slugs, r.ID)
	}
	if len(slugs) > 0 {
		return protocol.NewError(protocol.CodeRoleInUse, "the role %s has it as its home: give the role another home or delete it first", strings.Join(slugs, ", "))
	}
	return nil
}
