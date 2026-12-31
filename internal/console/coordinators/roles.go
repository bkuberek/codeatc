package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's routes of a project's roles (roles.md, "Routes"). {role} is a role's ID or its slug within the project.
const (
	PathRoles       = "/v1/projects/{project}/roles"
	PathRole        = "/v1/projects/{project}/roles/{role}"
	PathRoleStart   = "/v1/projects/{project}/roles/{role}/start"
	PathRoleSession = "/v1/projects/{project}/roles/{role}/session"
)

// RoleView is a role as the owner's API answers it: its row, with its home, machine and folders by name, its address,
// and its live sessions.
type RoleView struct {
	ID                  string             `json:"id"`
	ProjectID           string             `json:"project_id"`
	Slug                string             `json:"slug"`
	Name                string             `json:"name"`
	Description         string             `json:"description"`
	Instructions        string             `json:"instructions"`
	Lifecycle           string             `json:"lifecycle"`
	HomeKind            string             `json:"home_kind"`
	HomeID              string             `json:"home_id"`
	Home                string             `json:"home"`
	Mode                string             `json:"mode"`
	MachineID           *string            `json:"machine_id"`
	MachineChoice       string             `json:"machine_choice"`
	Machine             string             `json:"machine"`
	Provider            string             `json:"provider"`
	Model               string             `json:"model"`
	Effort              string             `json:"effort,omitempty"`
	Tier                string             `json:"tier"`
	MaxSessions         int                `json:"max_sessions"`
	CoordinatorMayStart bool               `json:"coordinator_may_start"`
	CoordinatorChooses  bool               `json:"coordinator_chooses"`
	Reviews             bool               `json:"reviews"`
	Folders             []string           `json:"folders"`
	LaneID              *string            `json:"lane_id"`
	Adopted             bool               `json:"adopted"`
	Address             string             `json:"address"`
	State               string             `json:"state,omitempty"`
	LaunchFailure       *LaunchFailureView `json:"launch_failure"`
	Sessions            []RoleSessionView  `json:"sessions"`
	CreatedAt           int64              `json:"created_at"`
	UpdatedAt           int64              `json:"updated_at"`
}

// RoleSessionView is one live session of a role.
type RoleSessionView struct {
	LaneID     string `json:"lane_id"`
	Handle     string `json:"handle"`
	State      string `json:"state"`
	Machine    string `json:"machine"`
	Provider   string `json:"provider"`
	LaunchedBy string `json:"launched_by"`
}

// roleViews renders the roles of the projects, by project: the roles in one read, the homes and folders in one read
// each, the live sessions in one, and the launch failures of standing sessions the console launched in one, only when
// one ended that way.
func (m *Module) roleViews(ctx context.Context, projects []store.Project, names map[string]string) (map[string][]RoleView, error) {
	out := map[string][]RoleView{}
	ids := make([]string, 0, len(projects))
	slugOf := map[string]string{}
	for _, p := range projects {
		ids = append(ids, p.ID)
		slugOf[p.ID] = p.Slug
	}
	roles, err := m.st.ListRoles(ctx, ids...)
	if err != nil || len(roles) == 0 {
		return out, err
	}
	homes := map[string]string{}
	folders, err := m.st.ListFolders(ctx, ids...)
	if err != nil {
		return nil, err
	}
	for _, f := range folders {
		homes[f.ID] = f.Slug
	}
	for _, id := range ids {
		repos, err := m.st.ListRepositories(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, r := range repos {
			homes[r.ID] = r.Slug
		}
	}
	live, err := m.st.ListSessions(ctx, store.SessionFilter{Live: true, Limit: 1000})
	if err != nil {
		return nil, err
	}
	var failed []string
	ended := map[string]store.Session{}
	for _, r := range roles {
		if r.LaneID == nil || r.Adopted {
			continue
		}
		if s, err := m.st.GetSession(ctx, *r.LaneID); err == nil {
			ended[s.LaneID] = s
			if s.State == store.StateEnded && deref(s.EndReason) == store.EndLaunchFailed {
				failed = append(failed, s.LaneID)
			}
		}
	}
	failures := map[string]store.LaunchFailure{}
	if len(failed) > 0 {
		if failures, err = m.st.LaunchFailures(ctx, failed); err != nil {
			return nil, err
		}
	}
	for _, r := range roles {
		v := RoleView{
			ID: r.ID, ProjectID: r.ProjectID, Slug: r.Slug, Name: r.Name, Description: r.Description, Instructions: r.Instructions,
			Lifecycle: r.Lifecycle, HomeKind: r.HomeKind, HomeID: r.HomeID, Home: homes[r.HomeID], Mode: r.Mode, MachineID: r.MachineID, MachineChoice: r.MachineChoice,
			Provider: r.Provider, Model: r.Model, Effort: r.Effort, Tier: r.Tier, MaxSessions: r.MaxSessions, CoordinatorMayStart: r.CoordinatorMayStart, CoordinatorChooses: r.CoordinatorChooses,
			Reviews: r.Reviews, Folders: []string{}, LaneID: r.LaneID, Adopted: r.Adopted,
			Address: protocol.RoleAddress(r.Slug, slugOf[r.ProjectID]), Sessions: []RoleSessionView{}, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}
		if r.MachineID != nil {
			v.Machine = names[*r.MachineID]
		}
		for _, id := range r.FolderIDs {
			v.Folders = append(v.Folders, homes[id])
		}
		for _, s := range live {
			if deref(s.ProjectID) == r.ProjectID && s.Role == r.Slug {
				v.Sessions = append(v.Sessions, RoleSessionView{
					LaneID: s.LaneID, Handle: s.Handle, State: s.State, Machine: names[s.MachineID], Provider: s.Provider,
					LaunchedBy: launchedBy(s),
				})
			}
			if r.LaneID != nil && s.LaneID == *r.LaneID {
				v.State = s.State
			}
		}
		if s, ok := ended[deref(r.LaneID)]; ok && v.State == "" {
			v.State = s.State
			if f, ok := failures[s.LaneID]; ok {
				v.LaunchFailure = &LaunchFailureView{Code: f.Code, Detail: f.Detail, At: f.OccurredAt, MachineID: s.MachineID, Machine: names[s.MachineID]}
			}
		}
		out[r.ProjectID] = append(out[r.ProjectID], v)
	}
	return out, nil
}

// launchedBy says who launched a session: coordinator, owner, or discovered for one the console did not launch.
func launchedBy(s store.Session) string {
	switch {
	case s.Kind != store.KindManaged:
		return "discovered"
	case s.CoordinatorLaneID != nil:
		return "coordinator"
	}
	return "owner"
}

// roleInput is the body of a role's creation and of its edit. A nil field is left as it is, or takes its default at
// creation.
type roleInput struct {
	Slug                *string         `json:"slug"`
	Name                *string         `json:"name"`
	Description         *string         `json:"description"`
	Instructions        *string         `json:"instructions"`
	Lifecycle           *string         `json:"lifecycle"`
	Home                *string         `json:"home"`
	Mode                *string         `json:"mode"`
	Machine             json.RawMessage `json:"machine"`
	MachineChoice       *string         `json:"machine_choice"`
	Provider            *string         `json:"provider"`
	Model               *string         `json:"model"`
	Effort              *string         `json:"effort,omitempty"`
	Tier                *string         `json:"tier"`
	MaxSessions         *int            `json:"max_sessions"`
	CoordinatorMayStart *bool           `json:"coordinator_may_start"`
	CoordinatorChooses  *bool           `json:"coordinator_chooses"`
	Reviews             *bool           `json:"reviews"`
	Folders             *[]string       `json:"folders"`
	// What the console writes, refused in a body.
	LaneID  *json.RawMessage `json:"lane_id"`
	Adopted *json.RawMessage `json:"adopted"`
}

// home resolves a role's home by slug: a repository of the project, else one of its folders.
func (m *Module) roleHome(ctx context.Context, p store.Project, slug string) (kind, id string, err error) {
	if r, err := m.st.FindRepository(ctx, p.ID, slug); err == nil {
		return protocol.HomeRepository, r.ID, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", "", err
	}
	if f, err := m.st.FindFolder(ctx, p.ID, slug); err == nil {
		return protocol.HomeFolder, f.ID, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", "", err
	}
	return "", "", protocol.NewError(protocol.CodeNotFound, "the project %s has no repository or folder %s for the role's home", p.Slug, slug)
}

// folderIDs resolves folders of the project by slug or ID.
func (m *Module) folderIDs(ctx context.Context, p store.Project, slugs []string) ([]string, error) {
	out := make([]string, 0, len(slugs))
	for _, slug := range slugs {
		f, err := m.folder(ctx, p, slug)
		if err != nil {
			return nil, err
		}
		out = append(out, f.ID)
	}
	return out, nil
}

// optionalMachine reads a machine named in a body: absent is nil; null or empty is "" (none, the coordinator's);
// a name or an ID is the machine's ID.
func (m *Module) optionalMachine(ctx context.Context, raw json.RawMessage) (*string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var name *string
	if err := json.Unmarshal(raw, &name); err != nil {
		return nil, protocol.Invalid("machine is a machine's name or ID, or empty for the coordinator's machine")
	}
	if name == nil || strings.TrimSpace(*name) == "" {
		empty := ""
		return &empty, nil
	}
	machine, err := m.machine(ctx, *name)
	if err != nil {
		return nil, err
	}
	return &machine.ID, nil
}

// roleOf finds the live project and the role a route names.
func (m *Module) roleOf(r *http.Request) (store.Project, store.Role, error) {
	p, err := m.liveProject(r.Context(), r.PathValue("project"))
	if err != nil {
		return p, store.Role{}, err
	}
	role, err := m.role(r.Context(), p, r.PathValue("role"))
	return p, role, err
}

// role finds a role of the project by its ID or slug.
func (m *Module) role(ctx context.Context, p store.Project, idOrSlug string) (store.Role, error) {
	r, err := m.st.FindRole(ctx, p.ID, idOrSlug)
	if errors.Is(err, store.ErrNotFound) {
		return r, protocol.NewError(protocol.CodeNotFound, "the project %s has no role %s", p.Slug, idOrSlug)
	}
	return r, err
}

// writeRole answers {"role": ...}, read again, with more fields beside it.
func (m *Module) writeRole(w http.ResponseWriter, r *http.Request, status int, p store.Project, roleID string, extra map[string]any) error {
	ctx := r.Context()
	names, err := m.machineNames(ctx)
	if err != nil {
		return err
	}
	views, err := m.roleViews(ctx, []store.Project{p}, names)
	if err != nil {
		return err
	}
	for _, v := range views[p.ID] {
		if v.ID == roleID {
			answer := map[string]any{"role": v}
			for k, x := range extra {
				answer[k] = x
			}
			protocol.WriteJSON(w, status, answer)
			return nil
		}
	}
	return protocol.NewError(protocol.CodeNotFound, "the role is gone")
}

// listRoles is `GET /v1/projects/{project}/roles`: the project's roles by slug.
func (m *Module) listRoles(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	names, err := m.machineNames(ctx)
	if err != nil {
		return err
	}
	views, err := m.roleViews(ctx, []store.Project{p}, names)
	if err != nil {
		return err
	}
	list := views[p.ID]
	if list == nil {
		list = []RoleView{}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"roles": list})
	return nil
}

// getRole is `GET /v1/projects/{project}/roles/{role}`.
func (m *Module) getRole(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	p, role, err := m.roleOf(r)
	if err != nil {
		return err
	}
	return m.writeRole(w, r, http.StatusOK, p, role.ID, nil)
}

// createRole is `POST /v1/projects/{project}/roles`, the browser's only.
func (m *Module) createRole(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in roleInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	switch {
	case in.LaneID != nil || in.Adopted != nil:
		return protocol.Invalid("a role's session is started or adopted, not written")
	case in.Slug == nil || in.Name == nil || in.Lifecycle == nil || in.Home == nil:
		return protocol.Invalid("a role names its slug, name, lifecycle and home")
	}
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	n := store.NewRole{
		Slug: *in.Slug, Name: *in.Name, Description: deref(in.Description), Instructions: deref(in.Instructions),
		Lifecycle: *in.Lifecycle, Mode: deref(in.Mode), Provider: deref(in.Provider), Model: deref(in.Model), Effort: deref(in.Effort),
		Tier:        deref(in.Tier),
		MaxSessions: deref(in.MaxSessions), CoordinatorMayStart: in.CoordinatorMayStart, CoordinatorChooses: deref(in.CoordinatorChooses), Reviews: deref(in.Reviews),
	}
	if n.HomeKind, n.HomeID, err = m.roleHome(ctx, p, *in.Home); err != nil {
		return err
	}
	machine, err := m.optionalMachine(ctx, in.Machine)
	if err != nil {
		return err
	}
	n.MachineID = deref(machine)
	n.MachineChoice = deref(in.MachineChoice)
	if in.Folders != nil {
		if n.FolderIDs, err = m.folderIDs(ctx, p, *in.Folders); err != nil {
			return err
		}
	}
	created, err := m.st.CreateRole(ctx, p.ID, n, owner.Login)
	if err != nil {
		return err
	}
	m.hub.Poke()
	return m.writeRole(w, r, http.StatusCreated, p, created.ID, nil)
}

// updateRole is `PATCH /v1/projects/{project}/roles/{role}`, the browser's only.
func (m *Module) updateRole(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in roleInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	switch {
	case in.Slug != nil:
		return protocol.Invalid("a role's slug cannot change: addresses and sessions name it")
	case in.LaneID != nil || in.Adopted != nil:
		return protocol.Invalid("a role's session is started, adopted or released, not written")
	}
	ctx := r.Context()
	p, role, err := m.roleOf(r)
	if err != nil {
		return err
	}
	u := store.RoleUpdate{
		MachineChoice: in.MachineChoice,
		Name:          in.Name, Description: in.Description, Instructions: in.Instructions, Lifecycle: in.Lifecycle, Mode: in.Mode,
		Provider: in.Provider, Model: in.Model, Effort: in.Effort, Tier: in.Tier, MaxSessions: in.MaxSessions, CoordinatorMayStart: in.CoordinatorMayStart, CoordinatorChooses: in.CoordinatorChooses, Reviews: in.Reviews,
	}
	if in.Home != nil {
		kind, id, err := m.roleHome(ctx, p, *in.Home)
		if err != nil {
			return err
		}
		u.HomeKind, u.HomeID = &kind, &id
		if in.Mode == nil && kind != role.HomeKind {
			// A home of the other kind takes that kind's default mode.
			mode := protocol.ModeCheckout
			if kind == protocol.HomeFolder {
				mode = protocol.ModeDirectory
			}
			u.Mode = &mode
		}
	}
	if u.MachineID, err = m.optionalMachine(ctx, in.Machine); err != nil {
		return err
	}
	if in.Folders != nil {
		ids, err := m.folderIDs(ctx, p, *in.Folders)
		if err != nil {
			return err
		}
		u.FolderIDs = &ids
	}
	if _, err := m.st.UpdateRole(ctx, role.ID, u, owner.Login); err != nil {
		return err
	}
	m.hub.Poke()
	m.kick()
	return m.writeRole(w, r, http.StatusOK, p, role.ID, nil)
}

// removeRole is `DELETE /v1/projects/{project}/roles/{role}`. A role with a live session is role_in_use.
func (m *Module) removeRole(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	_, role, err := m.roleOf(r)
	if err != nil {
		return err
	}
	if err := m.st.DeleteRole(r.Context(), role.ID, owner.Login); err != nil {
		return err
	}
	m.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]string{"id": role.ID})
	return nil
}

// roleStart is what a launch of a role session names beyond the role: the owner's start, a coordinator's atc_launch
// {role}, or the console's own restart (all empty).
type roleStart struct {
	Queue            bool   `json:"queue,omitempty"`
	TTL              string `json:"ttl,omitempty"`
	resolvedProvider bool   // approved provider was resolved before the approval was requested
	// approved is the owner's approval of a supervised launch, whose model and effort are the ones resolved when it was
	// requested: tier_choice fixed was checked then (checkFixedOptions), and the owner approves what it runs.
	approved bool
	// Prompt is the opening prompt: nil is the role brief (a restart repeats its last one), empty sends nothing.
	Prompt *string `json:"prompt"`
	// Task is a coordinator's prompt: it follows the role brief as the session's task.
	Task string `json:"-"`
	Name string `json:"name"`
	// ForLane is the session (lane ID or handle) whose work the launch serves; it resolves the provider other.
	ForLane string `json:"for_lane"`
	// Stream is the stream of the project the session works for; with ForLane, the served lane's.
	Stream string `json:"-"`
	// Machine, Provider and Model name others than the role's.
	Machine  string `json:"machine"`
	Provider string `json:"-"`
	Model    string `json:"-"`
	Effort   string `json:"effort"`
	// Tier is the tier the launch names (roles.md, "Tiers"), and TierReason the coordinator's reason for it.
	Tier       string `json:"tier"`
	TierReason string `json:"-"`
	// Folders add folders to the role's own; Folder is refused beside a role's home.
	Folders     []string             `json:"-"`
	AddDirs     []string             `json:"-"`
	CodexConfig protocol.CodexConfig `json:"-"`
	LaunchID    string               `json:"-"`
	// Override starts it over the machine's safeties: the owner's browser only.
	Override bool `json:"override"`

	coordinatorLane string
	safety          terminal.Safety
	// still, set by the supervisor's own restart, checks in the transaction that stores the restart that it still
	// applies (stillRestarts); nil checks nothing.
	still func(context.Context, *store.Queries) error
}

// forLane resolves the session a role launch serves: a session of the project, live or ended.
func (m *Module) forLane(ctx context.Context, p store.Project, value string) (*store.Session, error) {
	if value == "" {
		return nil, nil
	}
	lane, err := console.ResolveLane(ctx, m.st, value)
	if err != nil {
		return nil, err
	}
	s, err := m.st.GetSession(ctx, lane)
	if err != nil {
		return nil, err
	}
	if deref(s.ProjectID) != p.ID {
		return nil, protocol.NewError(protocol.CodeNotFound, "for_lane: %s is not a session of %s", value, p.Slug)
	}
	return &s, nil
}

// roleProvider is the provider a launch of the role runs: the one named, else the role's, with other resolved
// against the session the launch serves (Claude Code when it serves none), and random picked uniformly, unless the
// budget guard picked one by headroom (providerByHeadroom).
func (m *Module) roleProvider(r store.Role, named string, served *store.Session, headroom string) string {
	provider := cmpOr(named, r.Provider)
	if provider == protocol.ProviderRandom {
		if headroom != "" {
			return headroom
		}
		pick := rand.IntN
		if m.randomIntN != nil {
			pick = m.randomIntN
		}
		if pick(2) == 0 {
			return protocol.ProviderClaude
		}
		return protocol.ProviderCodex
	}
	if provider != protocol.ProviderOther {
		return provider
	}
	if served == nil {
		return protocol.ProviderClaude
	}
	return protocol.OtherProvider(served.Provider)
}

// roleMachine is where a launch of the role runs: the machine named, else the role's, else the coordinator's.
func (m *Module) roleMachine(ctx context.Context, p store.Project, r store.Role, named string) (store.Machine, error) {
	if named != "" {
		return m.machine(ctx, named)
	}
	if r.MachineID != nil {
		if machine, err := m.st.GetMachine(ctx, *r.MachineID); err == nil && !machine.Revoked() {
			return machine, nil
		}
	}
	return coordinatorMachine(ctx, m.st.Queries, p)
}

// roleRequest is the terminal's launch of a new session of the role (roles.md, "Role launches"): its home and mode,
// its folders, its provider and model, and its brief as the opening prompt unless the start names one.
func (m *Module) roleRequest(ctx context.Context, p store.Project, r store.Role, in roleStart) (terminal.LaunchRequest, store.Machine, error) {
	var machine store.Machine
	served, err := m.forLane(ctx, p, in.ForLane)
	if err != nil {
		return terminal.LaunchRequest{}, machine, err
	}
	headroom := ""
	if r.Provider == protocol.ProviderRandom && !in.resolvedProvider {
		if headroom, err = m.providerByHeadroom(ctx, p); err != nil {
			return terminal.LaunchRequest{}, machine, err
		}
	}
	// Review sizing comes first (coordinators.md, "Review sizing"): a role bound to a tier is checked against the
	// work's tier, so an approval that holds the sized model and effort passes its own check again.
	tier := in.Tier
	sized, isSized := reviewSizedTier(p, r, served, in.Tier, in.Model)
	if isSized {
		if r.CoordinatorChooses {
			tier = sized
		} else {
			// A role bound to a tier runs at the work's in place of its own, as its binding.
			r.Tier, tier = sized, ""
		}
	}
	provider := ""
	if in.coordinatorLane != "" {
		if in.Provider != "" && !protocol.ValidProvider(in.Provider) {
			return terminal.LaunchRequest{}, machine, protocol.Invalid("a coordinator's role launch provider must be claude or codex")
		}
		if !r.CoordinatorChooses {
			if r.Provider == protocol.ProviderRandom && in.Provider != "" && !in.resolvedProvider {
				return terminal.LaunchRequest{}, machine, protocol.Invalid("role %s picks its provider at random; omit provider when coordinator_chooses is false", r.Slug)
			}
			if in.resolvedProvider && r.Provider == protocol.ProviderRandom && protocol.ValidProvider(in.Provider) {
				provider = in.Provider
			} else {
				provider = m.roleProvider(r, "", served, headroom)
			}
			if in.Provider != "" && in.Provider != provider {
				return terminal.LaunchRequest{}, machine, protocol.Invalid("role %s binds provider to %s; coordinator_chooses is false", r.Slug, provider)
			}
			bound := roleBinding(p, r, provider)
			if in.Effort != "" && in.Effort != bound.Effort {
				return terminal.LaunchRequest{}, machine, protocol.Invalid("role %s binds effort to %q; coordinator_chooses is false", r.Slug, bound.Effort)
			}
			if in.Model != "" && in.Model != bound.Model {
				return terminal.LaunchRequest{}, machine, protocol.Invalid("role %s binds model to %q; coordinator_chooses is false", r.Slug, bound.Model)
			}
			if err := checkRoleTier(p, r, provider, in.Tier); err != nil {
				return terminal.LaunchRequest{}, machine, err
			}
		}
	}
	if provider == "" {
		provider = m.roleProvider(r, in.Provider, served, headroom)
	}
	if in.coordinatorLane != "" && r.CoordinatorChooses && !in.approved {
		if err := checkFixedOptions(p, provider, in.Model, in.Effort); err != nil {
			return terminal.LaunchRequest{}, machine, err
		}
	}
	if r.MachineChoice == "choose" && in.Machine == "" {
		machine, err = m.chooseRoleMachine(ctx, p, r, in, provider, "")
		in.safety = terminal.SafetyChecked
	} else {
		machine, err = m.roleMachine(ctx, p, r, in.Machine)
	}
	if err != nil {
		return terminal.LaunchRequest{}, machine, err
	}
	req := terminal.LaunchRequest{
		LaunchID: cmpOr(in.LaunchID, protocol.NewULID()), Machine: machine.ID, Project: p.ID, Provider: provider,
		Role: r.Slug, Name: in.Name, CoordinatorLaneID: in.coordinatorLane, TierReason: in.TierReason,
		AddDirs: in.AddDirs, CodexConfig: in.CodexConfig, CoordinatorScope: in.coordinatorLane != "", Safety: in.safety,
		Stream: in.Stream,
	}
	if isSized {
		if req.TierReason == "" {
			req.TierReason = "review sizing: the tier of " + served.Handle
		}
	}
	resolved := resolveRoleTier(p, r, machine, provider, tier, in.Model, in.Effort)
	req.Tier, req.Model, req.Effort, req.TierOverride, req.TierEffortDropped = resolved.tier, resolved.model, resolved.effort, resolved.override, resolved.dropped
	all, err := m.st.ListFolders(ctx, p.ID)
	if err != nil {
		return req, machine, err
	}
	slugOf := map[string]string{}
	for _, f := range all {
		slugOf[f.ID] = f.Slug
	}
	switch r.HomeKind {
	case protocol.HomeFolder:
		req.Folder = slugOf[r.HomeID]
	default:
		req.Repository, req.Mode = r.HomeID, r.Mode
	}
	for _, id := range r.FolderIDs {
		if slug := slugOf[id]; slug != "" && slug != req.Folder {
			req.Folders = append(req.Folders, slug)
		}
	}
	for _, slug := range in.Folders {
		if !slices.Contains(req.Folders, slug) && slug != req.Folder {
			req.Folders = append(req.Folders, slug)
		}
	}
	if in.Prompt != nil {
		req.Prompt = *in.Prompt
	} else if req.Prompt, err = m.roleBrief(ctx, m.st.Queries, p, r, machine, 1); err != nil {
		return req, machine, err
	}
	if task := strings.TrimSpace(in.Task); task != "" {
		req.Prompt = strings.TrimSpace(req.Prompt + "\n\n## Your task\n\n" + task)
	}
	if served != nil {
		req.ServedLaneID = served.LaneID
		if served.StreamID != nil {
			// The session works for the served lane's stream, carried by ID so a queued launch keeps it.
			if in.Stream != "" && in.Stream != *served.StreamID {
				if named, err := m.st.FindStream(ctx, p.ID, in.Stream); err != nil || named.ID != *served.StreamID {
					return req, machine, protocol.Invalid("a role session that serves a lane works for that lane's stream: name no other stream")
				}
			}
			req.Stream = *served.StreamID
		}
		serves := fmt.Sprintf("This session serves %s (lane:%s), a %s session of %s.", served.Handle, served.LaneID, providerName(served.Provider), p.Slug)
		req.Prompt = strings.TrimSpace(req.Prompt + "\n\n" + serves)
	}
	return req, machine, nil
}

// providerName names a provider for a sentence.
func providerName(p string) string {
	if p == protocol.ProviderCodex {
		return "Codex"
	}
	return "Claude Code"
}

// liveRoleSessions counts the role's live sessions.
func (m *Module) liveRoleSessions(ctx context.Context, q *store.Queries, p store.Project, r store.Role) (int, error) {
	return q.CountSessions(ctx, store.SessionFilter{ProjectID: p.ID, Role: r.Slug, Live: true})
}

// StartRole starts a session of a role (roles.md, "Standing and on demand", Start): for a standing role a new lane,
// or the next generation of the ended lane the console launched when the role still names its provider and machine,
// recorded as the role's session; for an on-demand role one more session, up to max_sessions.
func (m *Module) StartRole(ctx context.Context, p store.Project, r store.Role, in roleStart, by store.Actor) (store.Session, error) {
	if in.Prompt != nil {
		if err := checkStartPrompt(*in.Prompt); err != nil {
			return store.Session{}, err
		}
	}
	if err := checkStartPrompt(in.Task); err != nil {
		return store.Session{}, err
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name != "" {
		if err := protocol.ValidSessionName(in.Name); err != nil {
			return store.Session{}, protocol.Invalid("%s", err)
		}
	}
	if !r.Standing() {
		req, _, err := m.roleRequest(ctx, p, r, in)
		if err != nil {
			return store.Session{}, err
		}
		launched, err := m.term.Launch(ctx, req, by)
		return launched.Session, err
	}
	if in.ForLane != "" {
		return store.Session{}, protocol.Invalid("for_lane is an on-demand role's: a standing role serves the project")
	}
	current, err := m.sessionOf(ctx, r.LaneID)
	if err != nil {
		return store.Session{}, err
	}
	if current != nil && current.Live() {
		return store.Session{}, protocol.Invalid("the %s role of %s runs (lane:%s): release or stop it first", r.Slug, p.Slug, current.LaneID)
	}
	if current != nil && r.Adopted {
		// An adopted session that ended is the console's to let go, never to restart.
		if err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRoleLane(ctx, r.ID, "", false, by); err != nil {
				return err
			}
			return m.restoreRoleFrom(ctx, tx, p, current.LaneID, r.Slug, by)
		}); err != nil {
			return store.Session{}, err
		}
		current = nil
	}
	var s store.Session
	if current != nil && current.Kind == store.KindManaged && in.Machine == "" && r.MachineChoice == "choose" {
		return m.restartChosenRole(ctx, p, r, *current, in, by)
	}
	if current != nil && current.Kind == store.KindManaged && in.Machine == "" {
		machine, err := m.roleMachine(ctx, p, r, "")
		if err != nil {
			return store.Session{}, err
		}
		if (r.Provider == protocol.ProviderRandom || current.Provider == m.roleProvider(r, "", nil, "")) && current.MachineID == machine.ID {
			s, err = m.relaunchRole(ctx, p, r, *current, in, by)
			if err == nil {
				m.forgetGaveUp(s.LaneID)
			}
			return s, err
		}
	}
	req, _, err := m.roleRequest(ctx, p, r, in)
	if err != nil {
		return store.Session{}, err
	}
	prepared, err := m.term.Prepare(ctx, req, by)
	if err != nil {
		return store.Session{}, err
	}
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		if s, _, err = tx.CreateLaunch(ctx, prepared); err != nil {
			return err
		}
		return tx.SetRoleLane(ctx, r.ID, s.LaneID, false, by)
	})
	if err != nil {
		return s, err
	}
	m.hub.Poke()
	m.log.Info("standing role launched", "project", p.Slug, "role", r.Slug, "lane", s.LaneID)
	return s, nil
}

// relaunchRole starts the next generation of a standing role's ended lane, in its home repository as it is now, with
// the prompt given, or its last one.
func (m *Module) relaunchRole(ctx context.Context, p store.Project, r store.Role, current store.Session, in roleStart, by store.Actor) (store.Session, error) {
	req := terminal.RelaunchRequest{Prompt: in.Prompt, Name: in.Name, Safety: in.safety, Guard: in.still}
	if in.Effort != "" {
		req.Effort = &in.Effort
	}
	if r.HomeKind == protocol.HomeRepository {
		req.Repository = r.HomeID
	}
	s, err := m.term.Relaunch(ctx, current.LaneID, req, by)
	if err != nil {
		return s, err
	}
	m.log.Info("standing role restarted", "project", p.Slug, "role", r.Slug, "lane", s.LaneID, "generation", s.Generation)
	return s, nil
}

// forgetGaveUp lets the supervisor tell the owner again about a lane it gave up on, after the owner restarted it.
func (m *Module) forgetGaveUp(lane string) {
	m.mu.Lock()
	delete(m.gaveUp, lane)
	m.mu.Unlock()
}

// startRole is `POST /v1/projects/{project}/roles/{role}/start`: the owner's start of a role session. The machine's
// safeties are checked first, and override goes over them.
func (m *Module) startRole(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in roleStart
	if r.ContentLength != 0 {
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			return err
		}
	}
	p, role, err := m.roleOf(r)
	if err != nil {
		return err
	}
	if _, err := protocol.QueueTTL(in.Queue, in.TTL); err != nil {
		return protocol.Invalid("%s", err)
	}
	if in.Queue {
		if role.Standing() || in.Override {
			return protocol.Invalid("queue requires an on-demand role and no override")
		}
		m.queueMu.Lock()
		defer m.queueMu.Unlock()
		req, _, err := m.roleRequest(r.Context(), p, role, in)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		reply, err := m.submitQueue(r.Context(), newQueueRequest(req, raw, in.TTL), store.OwnerActor(owner.Login), nil, "", "")
		if err != nil {
			return err
		}
		status := http.StatusCreated
		if reply.Queued {
			status = http.StatusAccepted
		}
		protocol.WriteJSON(w, status, reply)
		return nil
	}
	in.safety = terminal.OwnerSafety(in.Override)
	s, err := m.StartRole(r.Context(), p, role, in, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	answer := laneAnswer(s)
	answer["handle"] = s.Handle
	protocol.WriteJSON(w, http.StatusCreated, answer)
	return nil
}

// adoptableIntoRole refuses a session the owner may not make a standing role's session: as for the coordinator, one
// that has ended or not started, one of another project, one that cannot take messages, and one that is a
// coordinator or another role's session; and any while the role has a session that runs.
func adoptableIntoRole(ctx context.Context, q *store.Queries, p store.Project, r store.Role, s store.Session) error {
	switch {
	case s.State == store.StateEnded:
		return protocol.NewError(protocol.CodeLaneEnded, "lane:%s has ended", s.LaneID)
	case s.State == store.StatePending:
		return protocol.Invalid("lane:%s has not started yet", s.LaneID)
	case s.ProjectID == nil || *s.ProjectID != p.ID:
		return protocol.Invalid("lane:%s is not a session of %s: only a session of the project can take its role", s.LaneID, p.Slug)
	case s.Role != store.RoleWorker && s.Role != store.RoleDriven:
		return protocol.Invalid("lane:%s is the %s of %s: release it first", s.LaneID, s.Role, p.Slug)
	}
	if r.LaneID != nil && *r.LaneID != s.LaneID {
		current, err := q.GetSession(ctx, *r.LaneID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil && current.Live() {
			return protocol.Invalid("the %s role of %s runs (lane:%s): release or stop it first", r.Slug, p.Slug, current.LaneID)
		}
	}
	if ok, why := messaging.CanReceive(s); !ok {
		return protocol.NewError(protocol.CodeUndeliverable, "lane:%s cannot take messages, which is how a role gets its work: %s", s.LaneID, why)
	}
	return nil
}

// adoptRole is `PUT /v1/projects/{project}/roles/{role}/session` with {"lane_id", "brief"}: the owner makes a live
// session of the project the standing role's session, as adoptCoordinator does for the coordinator.
func (m *Module) adoptRole(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		LaneID string `json:"lane_id"`
		Brief  string `json:"brief"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.LaneID == "" {
		return protocol.Invalid("lane_id names the session to adopt")
	}
	brief := strings.TrimSpace(in.Brief)
	if len(brief) > maxAdoptBriefBytes {
		return protocol.Invalid("the brief is %d bytes; at most %d", len(brief), maxAdoptBriefBytes)
	}
	ctx := r.Context()
	p, role, err := m.roleOf(r)
	if err != nil {
		return err
	}
	if !role.Standing() {
		return protocol.Invalid("the role %s is on demand: launch its sessions, a standing role takes an adoption", role.Slug)
	}
	lane, err := console.ResolveLane(ctx, m.st, in.LaneID)
	if err != nil {
		return err
	}
	s, err := m.st.GetSession(ctx, lane)
	if err != nil {
		return err
	}
	if deref(role.LaneID) == s.LaneID && s.Live() {
		return m.writeRole(w, r, http.StatusOK, p, role.ID, map[string]any{"message_ids": []string{}})
	}
	by := store.OwnerActor(owner.Login)
	sent := []string{}
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.GetRole(ctx, role.ID)
		if err != nil {
			return err
		}
		session, err := tx.GetSession(ctx, s.LaneID)
		if err != nil {
			return err
		}
		if err := adoptableIntoRole(ctx, tx.Queries, p, cur, session); err != nil {
			return err
		}
		if cur.Adopted && cur.LaneID != nil {
			if err := m.restoreRoleFrom(ctx, tx, p, *cur.LaneID, cur.Slug, by); err != nil {
				return err
			}
		}
		if err := tx.SetRoleLane(ctx, cur.ID, session.LaneID, true, by); err != nil {
			return err
		}
		if _, err := tx.SetSessionRole(ctx, session.LaneID, cur.Slug, p.ID, by); err != nil {
			return err
		}
		if brief == "" {
			return nil
		}
		sent, err = sendBrief(ctx, tx, session, brief, owner.Login)
		return err
	})
	if err != nil {
		return err
	}
	m.forgetGaveUp(s.LaneID)
	m.hub.Poke()
	m.log.Info("session adopted into a role", "project", p.Slug, "role", role.Slug, "lane", s.LaneID)
	return m.writeRole(w, r, http.StatusOK, p, role.ID, map[string]any{"message_ids": sent})
}

// releasedRoleNotice tells a session it no longer holds a standing role.
const releasedRoleNotice = "The owner released you from the %s role of %s: %s:%s no longer reaches you. Keep running as before."

// releaseRole is `DELETE /v1/projects/{project}/roles/{role}/session`: the owner lets the standing role's session go
// without stopping it. It goes back to its earlier role and is told.
func (m *Module) releaseRole(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	p, role, err := m.roleOf(r)
	if err != nil {
		return err
	}
	by := store.OwnerActor(owner.Login)
	var released *store.Session
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.GetRole(ctx, role.ID)
		if err != nil || cur.LaneID == nil {
			return err
		}
		if err := tx.SetRoleLane(ctx, cur.ID, "", false, by); err != nil {
			return err
		}
		s, err := tx.GetSession(ctx, *cur.LaneID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := m.restoreRoleFrom(ctx, tx, p, s.LaneID, cur.Slug, by); err != nil {
			return err
		}
		released = &s
		return nil
	})
	if err != nil {
		return err
	}
	m.hub.Poke()
	if released != nil && released.Live() && released.State != store.StatePending {
		m.notifyLaneAs(ctx, *released, store.DigestConfirmation, fmt.Sprintf(releasedRoleNotice, role.Slug, p.Slug, role.Slug, p.Slug))
	}
	return m.writeRole(w, r, http.StatusOK, p, role.ID, nil)
}

// launchedRoleSession says the target is a session of one of the project's on-demand roles that this coordinator
// launched: the coordinator stops, commands, reads and answers it as its worker (roles.md, "Who may do what"). A
// standing role's session, and one the owner or another coordinator lane launched, is not.
func (m *Module) launchedRoleSession(ctx context.Context, coordinator store.Session, p store.Project, target store.Session) (bool, error) {
	if protocol.BuiltinRole(target.Role) || deref(target.ProjectID) != p.ID || deref(target.CoordinatorLaneID) != coordinator.LaneID {
		return false, nil
	}
	r, err := m.st.FindRole(ctx, p.ID, target.Role)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && !r.Standing(), err
}

// roleForLaunch finds the on-demand role an atc_launch names, which the caller may launch: a role the project lacks is
// not_found, a standing one invalid (the owner starts it), and one with coordinator_may_start false forbidden to a
// coordinator.
func (m *Module) roleForLaunch(ctx context.Context, p store.Project, slug string, coordinator bool) (store.Role, error) {
	r, err := m.role(ctx, p, slug)
	switch {
	case err != nil:
		return r, err
	case r.Standing():
		return r, protocol.Invalid("the role %s is standing: the owner starts it from the project page; send it a message at %s", r.Slug, protocol.RoleAddress(r.Slug, p.Slug))
	case coordinator && !r.CoordinatorMayStart:
		return r, protocol.NewError(protocol.CodeForbidden, "the owner launches the role %s: its coordinator_may_start is off", r.Slug)
	}
	return r, nil
}

// labRoleStart is what an atc_launch {role} names of a role launch.
func labRoleStart(in protocol.LabLaunch) roleStart {
	s := roleStart{
		Name: in.Name, ForLane: in.ForLane, Machine: in.Machine, Provider: in.Provider, Model: in.Model, Effort: in.Effort, Folders: in.Folders,
		Tier: in.Tier, TierReason: in.TierReason,
		AddDirs: in.AddDirs, CodexConfig: in.CodexConfig, LaunchID: in.LaunchID, Stream: in.Stream,
	}
	// The coordinator's prompt is the session's task, after the role's brief.
	s.Task = in.Prompt
	return s
}

// ownerRoleLaunch is `atc launch --role` at the owner's shell: a session of an on-demand role, as the role's start
// route makes it, bound by max_sessions and nothing else. A standing role is started from the browser only.
func (m *Module) ownerRoleLaunch(ctx context.Context, in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
	if in.Folder != "" {
		return protocol.LabLaunchReply{}, protocol.Invalid("a role's session runs in the role's home: name no folder with role")
	}
	p, err := m.liveProject(ctx, in.Project)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	r, err := m.roleForLaunch(ctx, p, in.Role, false)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if s, err := m.st.GetSessionByLaunchID(ctx, in.LaunchID); err == nil {
		return m.launchedReply(ctx, s, false)
	}
	s, err := m.StartRole(ctx, p, r, labRoleStart(in), store.OwnerActor(m.owner))
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	return m.launchedReply(ctx, s, true)
}

// coordinatorRoleLaunch is a coordinator's atc_launch {role} (roles.md, "atc_launch {role}"), after its autonomy
// level and switches: the role, the machine and its atcd, the options, the limits, then a launch (autonomous) or an
// approval (supervised).
func (m *Module) coordinatorRoleLaunch(ctx context.Context, c caller, p store.Project, in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
	if in.Folder != "" {
		return protocol.LabLaunchReply{}, protocol.Invalid("a role's session runs in the role's home: name no folder with role")
	}
	// A stream's coordinator serves only a lane in its reach (coordinators.md, "Streams"), before the role and the limits.
	served, err := m.forLane(ctx, p, in.ForLane)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if served != nil {
		if err := inReach(c.session, p, *served, "launches a role session to serve"); err != nil {
			return protocol.LabLaunchReply{}, err
		}
	}
	r, err := m.roleForLaunch(ctx, p, in.Role, true)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	start := labRoleStart(in)
	start.coordinatorLane = c.session.LaneID
	req, target, err := m.roleRequest(ctx, p, r, start)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if !protocol.HasFeature(protocol.ManifestFeatures(target.Manifest), protocol.FeatureRoles) {
		return protocol.LabLaunchReply{}, protocol.NewError(protocol.CodeRolesUnsupported,
			"the atcd of %s cannot launch a session of the role %s: upgrade it, or choose another machine", target.Name, r.Slug)
	}
	permission, err := m.term.CheckPermission(ctx, req, target, p)
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if err := m.term.CheckOptions(ctx, req.Options(), req.Provider, target, p, true); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if err := terminal.RequirePermission(req.Provider, permission, target); err != nil {
		return protocol.LabLaunchReply{}, err
	}
	if p.Autonomy == store.AutonomySupervised {
		if err := m.checkLimitsOf(ctx, p, &r, target, req.Provider, guardLaunch{}); err != nil {
			return protocol.LabLaunchReply{}, err
		}
		in.Machine, in.Provider, in.Model, in.Effort = target.Name, req.Provider, req.Model, req.Effort
		if req.ServedLaneID != "" && in.Tier == "" && req.Tier != r.Tier {
			// A sized review (coordinators.md, "Review sizing"): the approval holds the work's tier beside the sized
			// model and effort, so approving it sizes it the same way.
			in.Tier = req.Tier
		}
		return m.requestApproval(ctx, p, target, c.session, in)
	}
	launched, err := m.term.Launch(ctx, req, c.actor(m.owner))
	if err != nil {
		return protocol.LabLaunchReply{}, err
	}
	return m.launchedReply(ctx, launched.Session, launched.Created)
}

// roleBinding is the model and effort a role binds for the provider (roles.md, "Tiers"): its own, field by field,
// then its tier's entry when it is bound to a tier.
func roleBinding(p store.Project, r store.Role, provider string) store.TierEntry {
	var entry store.TierEntry
	if r.Tier != "" {
		entry = p.EconomySettings().Entry(r.Tier, provider)
	}
	return store.TierEntry{Model: cmpOr(r.Model, entry.Model), Effort: cmpOr(r.Effort, entry.Effort)}
}

// checkRoleTier refuses a coordinator's launch of a bound role (coordinator_chooses false) that names a tier whose
// entry differs from the role's binding (400 invalid); its own tier, or one that matches, is accepted.
func checkRoleTier(p store.Project, r store.Role, provider, tier string) error {
	if tier == "" || tier == r.Tier {
		return nil
	}
	bound, entry := roleBinding(p, r, provider), p.EconomySettings().Entry(tier, provider)
	if entry.Model == bound.Model && entry.Effort == bound.Effort {
		return nil
	}
	return protocol.Invalid("role %s binds %s to model %s and effort %s; tier %s is model %s and effort %s; coordinator_chooses is false",
		r.Slug, provider, orCLIDefault(bound.Model), orCLIDefault(bound.Effort), tier, orCLIDefault(entry.Model), orCLIDefault(entry.Effort))
}

// resolveRoleTier is a role launch's tier, model and effort: what the launch names, field by field, then the tier it
// names, then the role's binding. The tier recorded is the one named, else the role's. A model or effort the launch
// names that differs from the tier's entry (the named tier's, else the role's binding) is recorded as an override. A
// tier's effort is dropped on a machine whose atcd cannot apply one (terminal.TierEffort), and that is recorded too.
func resolveRoleTier(p store.Project, r store.Role, machine store.Machine, provider, tier, model, effort string) resolvedTier {
	bound := roleBinding(p, r, provider)
	var dropped bool
	if r.Effort == "" {
		bound.Effort, dropped = terminal.TierEffort(machine, bound.Effort, effort) // the role's tier gives it, a default
	}
	out := resolvedTier{tier: cmpOr(tier, r.Tier)}
	switch {
	case tier != "":
		entry := p.EconomySettings().Entry(tier, provider)
		entry.Effort, dropped = terminal.TierEffort(machine, entry.Effort, effort)
		model, effort, out.override = terminal.ResolveTier(entry, model, effort)
	case r.Tier != "":
		// A coordinator_chooses role launched with no tier runs at its own: what the launch names over it is recorded.
		out.override = terminal.TierOverride(bound, model, effort)
	}
	out.model, out.effort = cmpOr(model, bound.Model), cmpOr(effort, bound.Effort)
	out.dropped = dropped && out.effort == ""
	return out
}

// resolvedTier is a role launch's resolved tier, model and effort, the fields it set over the tier, and whether the
// tier's effort was dropped.
type resolvedTier struct {
	tier, model, effort string
	override            []string
	dropped             bool
}

// reviewSizedTier is the tier a launch of the reviewer role takes from the work it reviews, with review_sizing on
// (coordinators.md, "Review sizing"): the for_lane session's tier, when the role runs at a tier at all and the launch
// names neither another tier nor, without a tier, a model (a named model wins). A launch that names the work's own
// tier is sized as well: that is how an approval holds a sized launch. A role bound to its own model and effort keeps
// them, so it takes none.
func reviewSizedTier(p store.Project, r store.Role, served *store.Session, tier, model string) (string, bool) {
	if served == nil || !r.Reviews || !p.EconomySettings().ReviewSizing {
		return "", false
	}
	if !slices.Contains(protocol.LaunchTiers, served.Tier) || (!r.CoordinatorChooses && r.Tier == "") {
		return "", false
	}
	if (tier != "" && tier != served.Tier) || (tier == "" && model != "") {
		return "", false
	}
	return served.Tier, true
}

func orCLIDefault(s string) string { return cmpOr(s, "(the CLI's default)") }
