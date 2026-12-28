package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's routes of a project's folders (folders.md, "Routes"). {folder} is a folder's ID or its slug within the
// project. Check is the work module's, which owns the relays.
const (
	PathFolders    = "/v1/projects/{project}/folders"
	PathFolder     = "/v1/projects/{project}/folders/{folder}"
	PathFolderPath = "/v1/projects/{project}/folders/{folder}/paths/{machine}"
)

// FolderView is a folder as the owner's API answers it: its row, and its paths by machine name.
type FolderView struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"project_id"`
	Slug          string  `json:"slug"`
	Name          string  `json:"name"`
	Purpose       string  `json:"purpose"`
	Description   string  `json:"description"`
	Access        string  `json:"access"`
	ManagerRoleID *string `json:"manager_role_id"`
	// ManagerRole and Manager are the manager role's slug and address, empty without one.
	ManagerRole string           `json:"manager_role"`
	Manager     string           `json:"manager"`
	Attach      string           `json:"attach"`
	GitPush     bool             `json:"git_push"`
	Paths       []FolderPathView `json:"paths"`
	CreatedAt   int64            `json:"created_at"`
	UpdatedAt   int64            `json:"updated_at"`
}

// FolderPathView is a folder's path on one machine.
type FolderPathView struct {
	MachineID string `json:"machine_id"`
	Machine   string `json:"machine"`
	Path      string `json:"path"`
}

// folderViews renders the folders of the projects, read in two queries (the folders, then their paths), by project.
func (m *Module) folderViews(ctx context.Context, projectIDs []string, names map[string]string) (map[string][]FolderView, error) {
	out := make(map[string][]FolderView, len(projectIDs))
	folders, err := m.st.ListFolders(ctx, projectIDs...)
	if err != nil || len(folders) == 0 {
		return out, err
	}
	ids := make([]string, 0, len(folders))
	for _, f := range folders {
		ids = append(ids, f.ID)
	}
	paths, err := m.st.ListFolderPaths(ctx, ids)
	if err != nil {
		return nil, err
	}
	// The managers' slugs and addresses, read only when a folder has one.
	managers := map[string][2]string{}
	if slices.ContainsFunc(folders, func(f store.Folder) bool { return f.ManagerRoleID != nil }) {
		roles, err := m.st.ListRoles(ctx, projectIDs...)
		if err != nil {
			return nil, err
		}
		for _, r := range roles {
			p, err := m.st.GetProject(ctx, r.ProjectID)
			if err != nil {
				return nil, err
			}
			managers[r.ID] = [2]string{r.Slug, protocol.RoleAddress(r.Slug, p.Slug)}
		}
	}
	byFolder := map[string][]FolderPathView{}
	for _, p := range paths {
		byFolder[p.FolderID] = append(byFolder[p.FolderID], FolderPathView{MachineID: p.MachineID, Machine: names[p.MachineID], Path: p.Path})
	}
	for _, f := range folders {
		v := FolderView{
			ID: f.ID, ProjectID: f.ProjectID, Slug: f.Slug, Name: f.Name, Purpose: f.Purpose, Description: f.Description,
			Access: f.Access, ManagerRoleID: f.ManagerRoleID, Attach: f.Attach, GitPush: f.GitPush, Paths: byFolder[f.ID],
			CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt,
		}
		if v.Paths == nil {
			v.Paths = []FolderPathView{}
		}
		if manager, ok := managers[deref(f.ManagerRoleID)]; ok {
			v.ManagerRole, v.Manager = manager[0], manager[1]
		}
		slices.SortFunc(v.Paths, func(a, b FolderPathView) int { return strings.Compare(a.Machine, b.Machine) })
		out[f.ProjectID] = append(out[f.ProjectID], v)
	}
	return out, nil
}

// folderInput is the body of a folder's creation and of its edit. A nil field is left as it is, or takes its
// default at creation.
type folderInput struct {
	Slug          *string           `json:"slug"`
	Name          *string           `json:"name"`
	Purpose       *string           `json:"purpose"`
	Description   *string           `json:"description"`
	Access        *string           `json:"access"`
	Attach        *string           `json:"attach"`
	GitPush       *bool             `json:"git_push"`
	Paths         map[string]string `json:"paths"`
	ManagerRoleID *string           `json:"manager_role_id"`
	// ManagerRole sets the folder's manager role by slug or ID; empty or null clears it (roles.md, "Folders and their
	// manager").
	ManagerRole json.RawMessage `json:"manager_role"`
}

// folder finds a folder of the project by its ID or slug.
func (m *Module) folder(ctx context.Context, p store.Project, idOrSlug string) (store.Folder, error) {
	f, err := m.st.FindFolder(ctx, p.ID, idOrSlug)
	if errors.Is(err, store.ErrNotFound) {
		return f, protocol.NewError(protocol.CodeNotFound, "the project %s has no folder %s", p.Slug, idOrSlug)
	}
	return f, err
}

// folderOf finds the live project and the folder a route names.
func (m *Module) folderOf(r *http.Request) (store.Project, store.Folder, error) {
	p, err := m.liveProject(r.Context(), r.PathValue("project"))
	if err != nil {
		return p, store.Folder{}, err
	}
	f, err := m.folder(r.Context(), p, r.PathValue("folder"))
	return p, f, err
}

// checkFolderPath checks a path the owner saves for a machine: the folder path rules against the machine's home and
// its file system's case (folders.md, "Paths").
func (m *Module) checkFolderPath(ctx context.Context, machine store.Machine, path string) error {
	root, err := m.st.MachineWorktreeRoot(ctx, machine)
	if err != nil {
		return err
	}
	if err := protocol.ValidDirectory(path); err != nil {
		return protocol.Invalid("a folder path is a clean absolute directory")
	}
	if why, refused := protocol.RefusedFolderPlaceAtRoot(path, machine.Home(), protocol.FoldsCase(deref(machine.OS)), root); refused {
		return protocol.NewError(protocol.CodeForbidden, "folder path is %s", why)
	}
	return nil
}

// writeFolder answers {"folder": ...}, read again.
func (m *Module) writeFolder(w http.ResponseWriter, r *http.Request, status int, f store.Folder) error {
	ctx := r.Context()
	names, err := m.machineNames(ctx)
	if err != nil {
		return err
	}
	views, err := m.folderViews(ctx, []string{f.ProjectID}, names)
	if err != nil {
		return err
	}
	for _, v := range views[f.ProjectID] {
		if v.ID == f.ID {
			protocol.WriteJSON(w, status, map[string]any{"folder": v})
			return nil
		}
	}
	return protocol.NewError(protocol.CodeNotFound, "the folder is gone")
}

// listFolders is `GET /v1/projects/{project}/folders`: the project's folders by slug.
func (m *Module) listFolders(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	p, err := m.project(r.Context(), r.PathValue("project"))
	if err != nil {
		return err
	}
	names, err := m.machineNames(r.Context())
	if err != nil {
		return err
	}
	views, err := m.folderViews(r.Context(), []string{p.ID}, names)
	if err != nil {
		return err
	}
	list := views[p.ID]
	if list == nil {
		list = []FolderView{}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"folders": list})
	return nil
}

// getFolder is `GET /v1/projects/{project}/folders/{folder}`.
func (m *Module) getFolder(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	p, err := m.project(r.Context(), r.PathValue("project"))
	if err != nil {
		return err
	}
	f, err := m.folder(r.Context(), p, r.PathValue("folder"))
	if err != nil {
		return err
	}
	return m.writeFolder(w, r, http.StatusOK, f)
}

// createFolder is `POST /v1/projects/{project}/folders`: slug and name are required; paths maps a machine (an ID or
// a name) to the folder's path there.
func (m *Module) createFolder(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in folderInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.Slug == nil || in.Name == nil {
		return protocol.Invalid("a folder needs a slug and a name")
	}
	if in.ManagerRoleID != nil {
		return protocol.Invalid("a folder's manager role comes with roles (release A7)")
	}
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	paths := map[string]string{}
	for name, path := range in.Paths {
		machine, err := m.machine(ctx, name)
		if err != nil {
			return err
		}
		if strings.TrimSpace(path) == "" {
			continue
		}
		if err := m.checkFolderPath(ctx, machine, path); err != nil {
			return err
		}
		paths[machine.ID] = path
	}
	f, err := m.st.CreateFolder(ctx, p.ID, store.NewFolder{
		Slug: strings.TrimSpace(*in.Slug), Name: *in.Name, Purpose: deref(in.Purpose), Description: deref(in.Description),
		Access: deref(in.Access), Attach: deref(in.Attach), GitPush: deref(in.GitPush), Paths: paths,
	}, owner.Login)
	if err != nil {
		return err
	}
	m.hub.Poke()
	return m.writeFolder(w, r, http.StatusCreated, f)
}

// updateFolder is `PATCH /v1/projects/{project}/folders/{folder}`. The slug never changes, and the manager role is
// release A7's.
func (m *Module) updateFolder(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in folderInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	switch {
	case in.Slug != nil:
		return protocol.Invalid("a folder's slug cannot change: launches and the tracker name it")
	case in.ManagerRoleID != nil:
		return protocol.Invalid("set a folder's manager with manager_role, a role's slug")
	case in.Paths != nil:
		return protocol.Invalid("set a folder's paths with PUT %s", PathFolderPath)
	}
	p, f, err := m.folderOf(r)
	if err != nil {
		return err
	}
	u := store.FolderUpdate{
		Name: in.Name, Purpose: in.Purpose, Description: in.Description, Access: in.Access, Attach: in.Attach, GitPush: in.GitPush,
	}
	if len(in.ManagerRole) > 0 {
		var named *string
		if err := json.Unmarshal(in.ManagerRole, &named); err != nil {
			return protocol.Invalid("manager_role is a role's slug, or empty to clear it")
		}
		id := ""
		if named != nil && strings.TrimSpace(*named) != "" {
			role, err := m.role(r.Context(), p, strings.TrimSpace(*named))
			if err != nil {
				return err
			}
			id = role.ID
		}
		u.ManagerRoleID = &id
	}
	f, err = m.st.UpdateFolder(r.Context(), f.ID, u, owner.Login)
	if err != nil {
		return err
	}
	m.hub.Poke()
	return m.writeFolder(w, r, http.StatusOK, f)
}

// removeFolder is `DELETE /v1/projects/{project}/folders/{folder}`. Sessions working in it go on.
func (m *Module) removeFolder(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	_, f, err := m.folderOf(r)
	if err != nil {
		return err
	}
	if err := m.st.DeleteFolder(r.Context(), f.ID, owner.Login); err != nil {
		return err
	}
	m.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]string{"id": f.ID})
	return nil
}

// setFolderPath is `PUT /v1/projects/{project}/folders/{folder}/paths/{machine}` with {"path": "/abs/path"}.
func (m *Module) setFolderPath(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		Path string `json:"path"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	return m.changeFolderPath(w, r, func(ctx context.Context, f store.Folder, machine store.Machine) error {
		if err := m.checkFolderPath(ctx, machine, in.Path); err != nil {
			return err
		}
		return m.st.SetFolderPath(ctx, f.ID, machine.ID, in.Path, owner.Login)
	})
}

// deleteFolderPath is `DELETE /v1/projects/{project}/folders/{folder}/paths/{machine}`.
func (m *Module) deleteFolderPath(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	return m.changeFolderPath(w, r, func(ctx context.Context, f store.Folder, machine store.Machine) error {
		return m.st.DeleteFolderPath(ctx, f.ID, machine.ID, owner.Login)
	})
}

func (m *Module) changeFolderPath(w http.ResponseWriter, r *http.Request, change func(context.Context, store.Folder, store.Machine) error) error {
	_, f, err := m.folderOf(r)
	if err != nil {
		return err
	}
	machine, err := m.machine(r.Context(), r.PathValue("machine"))
	if err != nil {
		return err
	}
	if err := change(r.Context(), f, machine); err != nil {
		return err
	}
	m.hub.Poke()
	return m.writeFolder(w, r, http.StatusOK, f)
}
