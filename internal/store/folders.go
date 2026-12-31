package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	pathpkg "path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Folder is one folder of a project: a directory beside its repositories (folders.md, "Data").
type Folder struct {
	ID          string `db:"id"`
	ProjectID   string `db:"project_id"`
	Slug        string `db:"slug"`
	Name        string `db:"name"`
	Purpose     string `db:"purpose"`
	Description string `db:"description"`
	Access      string `db:"access"`
	// ManagerRoleID is the folder's manager role (release A7); nil in release A6, where nothing sets it.
	ManagerRoleID *string `db:"manager_role_id"`
	Attach        string  `db:"attach"`
	GitPush       bool    `db:"git_push"`
	CreatedAt     int64   `db:"created_at"`
	UpdatedAt     int64   `db:"updated_at"`
}

const folderCols = `id, project_id, slug, name, purpose, description, access, manager_role_id, attach, git_push, created_at, updated_at`

// Writable says whether any session of the project may write the folder: write access and no manager role (folders.md,
// "Who writes").
func (f Folder) Writable() bool { return f.WritableBy("") }

// WritableBy says whether a session of the role (its ID; empty for none) may write the folder: write access, and no
// manager role or that role as its manager (roles.md, "Folders and their manager").
func (f Folder) WritableBy(roleID string) bool {
	return f.Access == protocol.FolderAccessWrite && (f.ManagerRoleID == nil || roleID != "" && *f.ManagerRoleID == roleID)
}

// FolderPath is a folder's path on one machine.
type FolderPath struct {
	FolderID  string `db:"folder_id"`
	MachineID string `db:"machine_id"`
	Path      string `db:"path"`
}

// NewFolder describes a folder to add. Paths maps a machine ID to the folder's path there; each was checked by the
// caller against the machine (protocol.CheckFolderPath). Empty Access and Attach take read and on_request.
type NewFolder struct {
	ID          string // generated when empty
	Slug        string
	Name        string
	Purpose     string
	Description string
	Access      string
	Attach      string
	GitPush     bool
	Paths       map[string]string
}

// FolderUpdate patches a folder. A nil field is left as it is; a field equal to the stored value is no change. The
// slug never changes.
type FolderUpdate struct {
	Name        *string
	Purpose     *string
	Description *string
	Access      *string
	Attach      *string
	GitPush     *bool
	// ManagerRoleID is the folder's manager role, a role of its project; "" clears it (roles.md, "Folders and their
	// manager").
	ManagerRoleID *string
}

// CheckFolderFields refuses a name, purpose or description folders.md, "Data" does not take, with a message the
// owner can act on (400 invalid). Each value is the trimmed one the store keeps.
func CheckFolderFields(name, purpose, description *string) error {
	if name != nil && (*name == "" || len(*name) > protocol.MaxFolderName || strings.ContainsFunc(*name, unicode.IsControl)) {
		return protocol.Invalid("a folder's name is 1 to %d bytes on one line", protocol.MaxFolderName)
	}
	if purpose != nil && (len(*purpose) > protocol.MaxFolderPurpose || strings.ContainsFunc(*purpose, unicode.IsControl)) {
		return protocol.Invalid("a folder's purpose is a label of at most %d bytes on one line", protocol.MaxFolderPurpose)
	}
	if description != nil && (len(*description) > protocol.MaxFolderDescription ||
		strings.ContainsFunc(*description, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' })) {
		return protocol.Invalid("a folder's description is at most %d bytes of text", protocol.MaxFolderDescription)
	}
	return nil
}

func trimmed(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	return &v
}

// CreateFolder adds a folder to a project with its paths, writes folder.created, and moves the machines where it has
// a path to a new desired revision: their registries list it. The slug must be free across the project's repositories
// and folders, and a write folder's path must not be another project's write folder's on the same machine.
func (q *Queries) CreateFolder(ctx context.Context, projectID string, f NewFolder, by string) (Folder, error) {
	f.Name, f.Purpose, f.Description = strings.TrimSpace(f.Name), strings.TrimSpace(f.Purpose), strings.TrimSpace(f.Description)
	if f.Access == "" {
		f.Access = protocol.FolderAccessRead
	}
	if f.Attach == "" {
		f.Attach = protocol.AttachOnRequest
	}
	switch {
	case !protocol.ValidRootSlug(f.Slug):
		return Folder{}, protocol.Invalid("a folder's slug is lowercase letters, digits and hyphens, up to 63 characters")
	case !protocol.ValidFolderAccess(f.Access):
		return Folder{}, protocol.Invalid("a folder's access is read or write")
	case !protocol.ValidFolderAttach(f.Attach):
		return Folder{}, protocol.Invalid("a folder's attach is always or on_request")
	}
	if err := CheckFolderFields(&f.Name, &f.Purpose, &f.Description); err != nil {
		return Folder{}, err
	}
	var out Folder
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		p, err := q.lockProject(ctx, projectID)
		if err != nil {
			return err
		}
		if err := q.slugFree(ctx, p, f.Slug); err != nil {
			return err
		}
		id := f.ID
		if id == "" {
			id = q.newID()
		}
		now := q.nowMs()
		out, err = queryOne[Folder](ctx, q.db, `
INSERT INTO folders (id, project_id, slug, name, purpose, description, access, attach, git_push, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
RETURNING `+folderCols, id, projectID, f.Slug, f.Name, f.Purpose, f.Description, f.Access, f.Attach, f.GitPush, now)
		if err != nil {
			return fmt.Errorf("store: create folder: %w", mapErr(err))
		}
		machines := slices.Sorted(maps.Keys(f.Paths))
		for _, machineID := range machines {
			if err := q.putFolderPath(ctx, out, machineID, f.Paths[machineID]); err != nil {
				return err
			}
		}
		data := map[string]any{
			"folder_id": out.ID, "slug": out.Slug, "name": out.Name, "purpose": out.Purpose, "access": out.Access,
			"attach": out.Attach, "git_push": out.GitPush, "description_bytes": len(out.Description), "paths": f.Paths,
		}
		if err := q.emit(ctx, OwnerActor(by), protocol.EventFolderCreated, Subject{SubjectProject, projectID}, data); err != nil {
			return err
		}
		return q.bumpMachines(ctx, machines)
	})
	return out, err
}

// lockProject reads a live project FOR UPDATE, which serializes the slug checks of its repositories and folders.
func (q *Queries) lockProject(ctx context.Context, projectID string) (Project, error) {
	p, err := queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1 FOR UPDATE", projectID)
	if err != nil {
		return p, fmt.Errorf("store: lock project: %w", err)
	}
	return p, nil
}

// slugFree refuses a slug the project already has as a repository or a folder (folders.md, "Data"): a slug names one
// root of the project. The caller holds the project's row.
func (q *Queries) slugFree(ctx context.Context, p Project, slug string) error {
	var kind string
	err := q.db.QueryRow(ctx, `
SELECT 'repository' FROM repositories WHERE project_id = $1 AND slug = $2
UNION ALL SELECT 'folder' FROM folders WHERE project_id = $1 AND slug = $2 LIMIT 1`, p.ID, slug).Scan(&kind)
	switch {
	case err == nil:
		return protocol.Invalid("the project %s has a %s with the slug %s", p.Slug, kind, slug)
	case errors.Is(mapErr(err), ErrNotFound):
		return nil
	}
	return fmt.Errorf("store: check slug: %w", mapErr(err))
}

// putFolderPath writes a folder's path on a machine after the write check.
func (q *Queries) putFolderPath(ctx context.Context, f Folder, machineID, path string) error {
	if f.Access == protocol.FolderAccessWrite {
		if err := q.writeFree(ctx, f.ProjectID, machineID, path); err != nil {
			return err
		}
	}
	_, err := q.exec(ctx, `
INSERT INTO folder_paths (folder_id, machine_id, path) VALUES ($1, $2, $3)
ON CONFLICT (folder_id, machine_id) DO UPDATE SET path = EXCLUDED.path`, f.ID, machineID, path)
	if err != nil {
		return fmt.Errorf("store: set folder path: %w", mapErr(err))
	}
	return nil
}

// writeFree refuses write access to a path on a machine when another live project's write folder there is the same
// path, lies inside it, or holds it (folders.md, "Paths": one project writes a directory), compared on cleaned
// absolute paths. An advisory lock on the machine serializes two projects that ask at once, whatever their paths.
func (q *Queries) writeFree(ctx context.Context, projectID, machineID, path string) error {
	if err := q.lockXact(ctx, "folder-writers:"+machineID, 4); err != nil {
		return fmt.Errorf("store: lock folder writers: %w", mapErr(err))
	}
	clean := pathpkg.Clean(path)
	var holder, held string
	err := q.db.QueryRow(ctx, `
SELECT p.slug, fp.path FROM folder_paths fp
JOIN folders f ON f.id = fp.folder_id
JOIN projects p ON p.id = f.project_id
WHERE fp.machine_id = $1 AND f.access = 'write' AND f.project_id <> $3 AND p.archived_at IS NULL
  AND (fp.path = $2 OR substr(fp.path, 1, length($2) + 1) = $2 || '/' OR substr($2, 1, length(fp.path) + 1) = fp.path || '/')
ORDER BY fp.path LIMIT 1`, machineID, clean, projectID).Scan(&holder, &held)
	switch {
	case err == nil:
		return protocol.NewError(protocol.CodeFolderWriteTaken,
			"the project %s writes %s on this machine, which is, holds or lies inside %s; one project at most writes a directory, so make this folder read",
			holder, held, clean)
	case errors.Is(mapErr(err), ErrNotFound):
		return nil
	}
	return fmt.Errorf("store: check folder writer: %w", mapErr(err))
}

// bumpMachines moves each machine to a new desired revision.
func (q *Queries) bumpMachines(ctx context.Context, machineIDs []string) error {
	for _, id := range machineIDs {
		if _, err := q.bumpDesiredRev(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// lockFolder reads a folder FOR UPDATE.
func (q *Queries) lockFolder(ctx context.Context, id string) (Folder, error) {
	f, err := queryOne[Folder](ctx, q.db, "SELECT "+folderCols+" FROM folders WHERE id = $1 FOR UPDATE", id)
	if err != nil {
		return f, fmt.Errorf("store: lock folder: %w", err)
	}
	return f, nil
}

// folderMachines lists the machines where a folder has a path.
func (q *Queries) folderMachines(ctx context.Context, folderID string) ([]string, error) {
	paths, err := q.ListFolderPaths(ctx, []string{folderID})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(paths))
	for _, p := range paths {
		ids = append(ids, p.MachineID)
	}
	return ids, nil
}

// UpdateFolder applies the fields that differ from the stored ones, writes folder.updated with their names, and moves
// the machines where the folder has a path only when its access changed (their registries carry it). A patch that
// changes nothing writes nothing. A change to write access checks each of the folder's paths.
func (q *Queries) UpdateFolder(ctx context.Context, id string, u FolderUpdate, by string) (Folder, error) {
	u.Name, u.Purpose, u.Description = trimmed(u.Name), trimmed(u.Purpose), trimmed(u.Description)
	if err := CheckFolderFields(u.Name, u.Purpose, u.Description); err != nil {
		return Folder{}, err
	}
	switch {
	case u.Access != nil && !protocol.ValidFolderAccess(*u.Access):
		return Folder{}, protocol.Invalid("a folder's access is read or write")
	case u.Attach != nil && !protocol.ValidFolderAttach(*u.Attach):
		return Folder{}, protocol.Invalid("a folder's attach is always or on_request")
	}
	var out Folder
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.lockFolder(ctx, id)
		if err != nil {
			return err
		}
		out = cur
		var cols, fields []string
		args := []any{id}
		data := map[string]any{"folder_id": id, "slug": cur.Slug}
		set := func(col string, stored, next any, recorded any) {
			if next == stored {
				return
			}
			args = append(args, next)
			cols = append(cols, col+" = $"+strconv.Itoa(len(args)))
			fields = append(fields, col)
			if col == "description" {
				data["description_bytes"] = recorded
			} else {
				data[col] = recorded
			}
		}
		if u.Name != nil {
			set("name", cur.Name, *u.Name, *u.Name)
		}
		if u.Purpose != nil {
			set("purpose", cur.Purpose, *u.Purpose, *u.Purpose)
		}
		if u.Description != nil {
			set("description", cur.Description, *u.Description, len(*u.Description))
		}
		if u.Access != nil {
			set("access", cur.Access, *u.Access, *u.Access)
		}
		if u.Attach != nil {
			set("attach", cur.Attach, *u.Attach, *u.Attach)
		}
		if u.GitPush != nil {
			set("git_push", cur.GitPush, *u.GitPush, *u.GitPush)
		}
		if u.ManagerRoleID != nil && *u.ManagerRoleID != deref(cur.ManagerRoleID) {
			if *u.ManagerRoleID != "" {
				var n int
				if err := q.db.QueryRow(ctx, "SELECT count(*) FROM project_roles WHERE id = $1 AND project_id = $2",
					*u.ManagerRoleID, cur.ProjectID).Scan(&n); err != nil {
					return fmt.Errorf("store: check manager role: %w", mapErr(err))
				}
				if n == 0 {
					return protocol.NewError(protocol.CodeNotFound, "the folder's project has no such role to manage it")
				}
			}
			set("manager_role_id", deref(cur.ManagerRoleID), *u.ManagerRoleID, nullString(*u.ManagerRoleID))
			args[len(args)-1] = nullString(*u.ManagerRoleID)
		}
		if len(cols) == 0 {
			return nil
		}
		accessChanged := slices.Contains(fields, "access")
		var machines []string
		if accessChanged {
			paths, err := q.ListFolderPaths(ctx, []string{id})
			if err != nil {
				return err
			}
			for _, p := range paths {
				if *u.Access == protocol.FolderAccessWrite {
					if err := q.writeFree(ctx, cur.ProjectID, p.MachineID, p.Path); err != nil {
						return err
					}
				}
				machines = append(machines, p.MachineID)
			}
		}
		args = append(args, q.nowMs())
		out, err = queryOne[Folder](ctx, q.db, "UPDATE folders SET "+strings.Join(cols, ", ")+
			", updated_at = $"+strconv.Itoa(len(args))+" WHERE id = $1 RETURNING "+folderCols, args...)
		if err != nil {
			return fmt.Errorf("store: update folder: %w", mapErr(err))
		}
		data["fields"] = fields
		if err := q.emit(ctx, OwnerActor(by), protocol.EventFolderUpdated, Subject{SubjectProject, cur.ProjectID}, data); err != nil {
			return err
		}
		return q.bumpMachines(ctx, machines)
	})
	return out, err
}

// DeleteFolder removes a folder with its paths, writes folder.deleted, and moves the machines where it had a path.
// Sessions working in it go on.
func (q *Queries) DeleteFolder(ctx context.Context, id, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		f, err := q.lockFolder(ctx, id)
		if err != nil {
			return err
		}
		machines, err := q.folderMachines(ctx, id)
		if err != nil {
			return err
		}
		if err := q.rolesHomedIn(ctx, protocol.HomeFolder, id); err != nil {
			return err
		}
		// The roles that add it to their launches drop it.
		if _, err := q.db.Exec(ctx, "UPDATE project_roles SET folder_ids = array_remove(folder_ids, $1), updated_at = $2 WHERE $1 = ANY(folder_ids)",
			id, q.nowMs()); err != nil {
			return fmt.Errorf("store: drop a deleted folder from its roles: %w", mapErr(err))
		}
		if _, err := q.db.Exec(ctx, "DELETE FROM folders WHERE id = $1", id); err != nil {
			return fmt.Errorf("store: delete folder: %w", mapErr(err))
		}
		data := map[string]any{"folder_id": id, "slug": f.Slug}
		if err := q.emit(ctx, OwnerActor(by), protocol.EventFolderDeleted, Subject{SubjectProject, f.ProjectID}, data); err != nil {
			return err
		}
		return q.bumpMachines(ctx, machines)
	})
}

// SetFolderPath sets a folder's path on a machine, which the caller checked against the machine. The same path
// writes nothing; another writes folder.updated with the path and moves that machine.
func (q *Queries) SetFolderPath(ctx context.Context, folderID, machineID, path, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		f, err := q.lockFolder(ctx, folderID)
		if err != nil {
			return err
		}
		var stored string
		err = q.db.QueryRow(ctx, "SELECT path FROM folder_paths WHERE folder_id = $1 AND machine_id = $2", folderID, machineID).Scan(&stored)
		switch {
		case err == nil && stored == path:
			return nil
		case err != nil && !errors.Is(mapErr(err), ErrNotFound):
			return fmt.Errorf("store: set folder path: %w", mapErr(err))
		}
		if err := q.putFolderPath(ctx, f, machineID, path); err != nil {
			return err
		}
		return q.folderPathChanged(ctx, f, machineID, &path, by)
	})
}

// DeleteFolderPath removes a folder's path on a machine; a path that is not there writes nothing.
func (q *Queries) DeleteFolderPath(ctx context.Context, folderID, machineID, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		f, err := q.lockFolder(ctx, folderID)
		if err != nil {
			return err
		}
		tag, err := q.db.Exec(ctx, "DELETE FROM folder_paths WHERE folder_id = $1 AND machine_id = $2", folderID, machineID)
		if err != nil {
			return fmt.Errorf("store: delete folder path: %w", mapErr(err))
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return q.folderPathChanged(ctx, f, machineID, nil, by)
	})
}

func (q *Queries) folderPathChanged(ctx context.Context, f Folder, machineID string, path *string, by string) error {
	if _, err := q.exec(ctx, "UPDATE folders SET updated_at = $2 WHERE id = $1", f.ID, q.nowMs()); err != nil {
		return fmt.Errorf("store: folder path: %w", mapErr(err))
	}
	data := map[string]any{"folder_id": f.ID, "slug": f.Slug, "fields": []string{"path"},
		"path": map[string]any{"machine_id": machineID, "path": path}}
	if err := q.emit(ctx, OwnerActor(by), protocol.EventFolderUpdated, Subject{SubjectProject, f.ProjectID}, data); err != nil {
		return err
	}
	_, err := q.bumpDesiredRev(ctx, machineID)
	return err
}

// GetFolder returns one folder by ID.
func (q *Queries) GetFolder(ctx context.Context, id string) (Folder, error) {
	return queryOne[Folder](ctx, q.db, "SELECT "+folderCols+" FROM folders WHERE id = $1", id)
}

// FindFolder returns a project's folder by its ID or its slug.
func (q *Queries) FindFolder(ctx context.Context, projectID, idOrSlug string) (Folder, error) {
	return queryOne[Folder](ctx, q.db,
		"SELECT "+folderCols+" FROM folders WHERE project_id = $1 AND (id = $2 OR slug = $2)", projectID, idOrSlug)
}

// ListFolders returns the folders of the projects, by project and slug, in one query.
func (q *Queries) ListFolders(ctx context.Context, projectIDs ...string) ([]Folder, error) {
	return queryAll[Folder](ctx, q.db,
		"SELECT "+folderCols+" FROM folders WHERE project_id = ANY($1) ORDER BY project_id, slug", projectIDs)
}

// ListFolderPaths returns the paths of the folders, in one query.
func (q *Queries) ListFolderPaths(ctx context.Context, folderIDs []string) ([]FolderPath, error) {
	return queryAll[FolderPath](ctx, q.db,
		"SELECT folder_id, machine_id, path FROM folder_paths WHERE folder_id = ANY($1) ORDER BY folder_id, machine_id", folderIDs)
}

// FolderPlace is a folder with its path on one machine, as the registry and launches read it.
type FolderPlace struct {
	Folder
	Path string `db:"path"`
}

// FolderPlaces lists, in one query, the folders of the live projects (or of the projects named, when any) with a
// path on the machine, by project and slug.
func (q *Queries) FolderPlaces(ctx context.Context, machineID string, projectIDs ...string) ([]FolderPlace, error) {
	if projectIDs == nil {
		projectIDs = []string{}
	}
	return queryAll[FolderPlace](ctx, q.db, `
SELECT `+prefixed("f", folderCols)+`, fp.path
FROM folders f
JOIN folder_paths fp ON fp.folder_id = f.id AND fp.machine_id = $1
JOIN projects p ON p.id = f.project_id
WHERE p.archived_at IS NULL AND (cardinality($2::text[]) = 0 OR f.project_id = ANY($2))
ORDER BY f.project_id, f.slug`, machineID, projectIDs)
}
