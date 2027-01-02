package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/checkouts"
	"github.com/bkuberek/codeatc/internal/console/economy"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ProjectView is a project as the owner's API answers it: the row of the data model, with machine names next to
// machine IDs, its repositories with their checkout paths, and the current coordinator session.
type ProjectView struct {
	Summary              *ProjectSummary  `json:"summary,omitempty"`
	ID                   string           `json:"id"`
	Slug                 string           `json:"slug"`
	Name                 string           `json:"name"`
	HomeRepositoryID     *string          `json:"home_repository_id"`
	HomeRepository       string           `json:"home_repository,omitempty"`
	Repositories         []RepositoryView `json:"repositories"`
	Folders              []FolderView     `json:"folders"`
	Roles                []RoleView       `json:"roles"`
	TrackerKind          string           `json:"tracker_kind"`
	MemoryKind           string           `json:"memory_kind"`
	BriefTemplate        string           `json:"brief_template"`
	TrackerRef           *string          `json:"tracker_ref"`
	TrackerConfig        json.RawMessage  `json:"tracker_config"`
	TrackerMachineID     *string          `json:"tracker_machine_id"`
	TrackerMachine       string           `json:"tracker_machine"`
	MemoryRef            *string          `json:"memory_ref"`
	Autonomy             string           `json:"autonomy"`
	Paused               bool             `json:"paused"`
	MergePolicy          string           `json:"merge_policy"`
	ReviewPolicy         string           `json:"review_policy"`
	CoordinatorProvider  *string          `json:"coordinator_provider"`
	CoordinatorModel     *string          `json:"coordinator_model"`
	CoordinatorEffort    *string          `json:"coordinator_effort"`
	CoordinatorMachineID *string          `json:"coordinator_machine_id"`
	CoordinatorMachine   string           `json:"coordinator_machine"`
	CoordinatorBrief     string           `json:"coordinator_brief"`
	CoordinatorPrompt    string           `json:"coordinator_prompt"`
	WorkerPrompt         string           `json:"worker_prompt"`
	CoordinatorLaneID    *string          `json:"coordinator_lane_id"`
	CoordinatorAdopted   bool             `json:"coordinator_adopted"`
	CoordinatorState     string           `json:"coordinator_state,omitempty"`
	// CoordinatorLaunchFailure is why the coordinator the console launched failed to launch, when it ended with
	// end_reason launch_failed; null otherwise.
	CoordinatorLaunchFailure    *LaunchFailureView `json:"coordinator_launch_failure"`
	MaxWorkers                  int                `json:"max_workers"`
	StopIdleWorkersAfterMinutes int                `json:"stop_idle_workers_after_minutes"`
	LaunchesPerHour             int                `json:"launches_per_hour"`
	AllowedMachineIDs           []string           `json:"allowed_machine_ids"`
	AllowedMachines             []string           `json:"allowed_machines"`
	SubscriptionCeilingPct      int                `json:"subscription_ceiling_pct"`
	ClaudePermissionMode        string             `json:"claude_permission_mode"`
	CodexPermissionMode         string             `json:"codex_permission_mode"`
	Color                       *string            `json:"color"` // the web UI's colour, '#rrggbb' in lowercase; null for none
	CreatedAt                   int64              `json:"created_at"`
	UpdatedAt                   int64              `json:"updated_at"`
	ArchivedAt                  *int64             `json:"archived_at"`
	// CoordinatorRestartResume makes the console's restarts of the coordinator resume its conversation.
	CoordinatorRestartResume bool `json:"coordinator_restart_resume"`
	// TrustOwnWorktrees is "Trust the project's own worktrees automatically" (terminal.md, "First-run dialogs").
	TrustOwnWorktrees bool `json:"trust_own_worktrees"`
	// DoneKeepDays and DoneMaxItems are the Work page's archive of done items (work.md, "The Work page").
	DoneKeepDays int `json:"done_keep_days"`
	DoneMaxItems int `json:"done_max_items"`
	// The stream settings (data-model.md, "Workstreams") and the project.s streams in their order.
	StreamsFromTracker   string       `json:"streams_from_tracker"`
	StreamSkip           []string     `json:"stream_skip"`
	LeadsAllowed         bool         `json:"leads_allowed"`
	LeadDepth            int          `json:"lead_depth"`
	MaxLeads             int          `json:"max_leads"`
	MaxLeadsPerStream    int          `json:"max_leads_per_stream"`
	StandingLeadsAllowed bool         `json:"standing_leads_allowed"`
	Streams              []StreamView `json:"streams"`
	// Economy is the economy settings in effect, each key at its value or its default, and EconomyDefaults the
	// defaults beside them (data-model.md, "Projects"; messaging.md, "Digest").
	Economy         store.Economy `json:"economy"`
	EconomyDefaults store.Economy `json:"economy_defaults"`

	// failedLane is the coordinator lane whose launch failure the view still has to read, and failedMachine its
	// machine.
	failedLane    string
	failedMachine string
}

// LaunchFailureView is the cause of a coordinator's failed launch: the code and detail of its session.launch_failed,
// when it occurred (epoch ms), and the machine of the coordinator's lane, by ID and name.
type LaunchFailureView struct {
	Code      string `json:"code"`
	Detail    string `json:"detail"`
	At        int64  `json:"at"`
	MachineID string `json:"machine_id"`
	Machine   string `json:"machine"`
}

// RepositoryView is a repository of a project as the owner's API answers it, with its explicit checkout paths.
type RepositoryView struct {
	ID            string         `json:"id"`
	ProjectID     string         `json:"project_id"`
	Slug          string         `json:"slug"`
	Name          string         `json:"name"`
	RepoURL       string         `json:"repo_url"`
	DefaultBranch string         `json:"default_branch"`
	Home          bool           `json:"home"`
	Checkouts     []CheckoutView `json:"checkouts"`
	// CheckoutPath is the owner's path on every machine, ~/... or absolute; nil for the default.
	CheckoutPath *string `json:"checkout_path"`
	// ProjectCheckoutPath is the path every machine without its own takes, and CheckoutPathSource where it came
	// from: owner, coordinator or url (data-model.md, "Checkout paths").
	ProjectCheckoutPath string `json:"project_checkout_path"`
	CheckoutPathSource  string `json:"checkout_path_source"`
	// Machines is the repository on each machine that is not revoked, by name.
	Machines  []MachineCheckoutView `json:"machines"`
	CreatedAt int64                 `json:"created_at"`
	UpdatedAt int64                 `json:"updated_at"`
}

// MachineCheckoutView is a repository on one machine: its resolved path, whether it is the machine's own, and
// what the machine's last report found there.
type MachineCheckoutView struct {
	MachineID string          `json:"machine_id"`
	Machine   string          `json:"machine"`
	Path      string          `json:"path"`
	Own       bool            `json:"own"`
	State     string          `json:"state"`
	CheckedAt *int64          `json:"checked_at"`
	Clone     *checkouts.View `json:"clone"`
}

// CloneSource gives the newest Clone here of a repository on a machine (internal/console/checkouts).
type CloneSource interface {
	Latest(machineID, repositoryID string) *checkouts.View
}

// WithClones lets the repository views show the clones of the checkouts module.
func WithClones(c CloneSource) Option { return func(m *Module) { m.clones = c } }

// checkoutPlaces is what the repository views of one project read once: the machines that are not revoked, by
// name, and the repositories' project paths.
type checkoutPlaces struct {
	machines []store.Machine
	paths    map[string]store.ProjectPath
}

func (m *Module) checkoutPlaces(ctx context.Context, projectID string) (checkoutPlaces, error) {
	machines, err := m.st.ListMachines(ctx, false)
	if err != nil {
		return checkoutPlaces{}, err
	}
	slices.SortFunc(machines, func(a, b store.Machine) int { return strings.Compare(a.Name, b.Name) })
	paths, err := m.st.ProjectCheckoutPaths(ctx, projectID)
	return checkoutPlaces{machines: machines, paths: paths}, err
}

// CheckoutView is a repository's explicit checkout path on one machine.
type CheckoutView struct {
	MachineID string `json:"machine_id"`
	Machine   string `json:"machine"`
	Path      string `json:"path"`
}

// machineNames maps every machine's ID to its name, revoked ones included, so a view can name what it holds.
func (m *Module) machineNames(ctx context.Context) (map[string]string, error) {
	machines, err := m.st.ListMachines(ctx, true)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(machines))
	for _, machine := range machines {
		names[machine.ID] = machine.Name
	}
	return names, nil
}

// projectView is a project as the owner's API answers it.
func (m *Module) projectView(ctx context.Context, p store.Project, names map[string]string) (ProjectView, error) {
	views, err := m.projectViews(ctx, []store.Project{p}, names)
	if err != nil {
		return ProjectView{}, err
	}
	return views[0], nil
}

// projectViews renders projects, and reads in one query the launch failures of the coordinators the console
// launched that failed to launch. A project whose coordinator did not fail that way costs no read of the events.
func (m *Module) projectViews(ctx context.Context, projects []store.Project, names map[string]string) ([]ProjectView, error) {
	// names has every machine, revoked ones included, so the machine of a failed lane is named without a read.
	views := make([]ProjectView, 0, len(projects))
	var lanes []string
	ids := make([]string, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	folders, err := m.folderViews(ctx, ids, names)
	if err != nil {
		return nil, err
	}
	roles, err := m.roleViews(ctx, projects, names)
	if err != nil {
		return nil, err
	}
	streams, err := m.streamViews(ctx, projects)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		v, err := m.baseProjectView(ctx, p, names)
		if err != nil {
			return nil, err
		}
		if v.Folders = folders[p.ID]; v.Folders == nil {
			v.Folders = []FolderView{}
		}
		if v.Roles = roles[p.ID]; v.Roles == nil {
			v.Roles = []RoleView{}
		}
		if list := streams[p.ID]; list != nil {
			v.Streams = list
		}
		if v.failedLane != "" {
			lanes = append(lanes, v.failedLane)
		}
		views = append(views, v)
	}
	if len(lanes) == 0 {
		return views, nil
	}
	failures, err := m.st.LaunchFailures(ctx, lanes)
	if err != nil {
		return nil, err
	}
	for i := range views {
		v := &views[i]
		if f, ok := failures[v.failedLane]; ok && v.failedLane != "" {
			v.CoordinatorLaunchFailure = &LaunchFailureView{
				Code: f.Code, Detail: f.Detail, At: f.OccurredAt, MachineID: v.failedMachine, Machine: names[v.failedMachine],
			}
		}
	}
	return views, nil
}

// baseProjectView is a project as the owner's API answers it, without the cause of a failed coordinator launch:
// failedLane names the lane whose cause projectViews reads.
func (m *Module) baseProjectView(ctx context.Context, p store.Project, names map[string]string) (ProjectView, error) {
	v := ProjectView{
		ID: p.ID, Slug: p.Slug, Name: p.Name, HomeRepositoryID: p.HomeRepositoryID, Repositories: []RepositoryView{},
		TrackerKind: p.TrackerKind, MemoryKind: p.MemoryKind, BriefTemplate: p.BriefTemplate, TrackerRef: p.TrackerRef, MemoryRef: p.MemoryRef, Autonomy: p.Autonomy, Paused: p.Paused,
		TrackerConfig: orObject(p.TrackerConfig), TrackerMachineID: p.TrackerMachineID,
		MergePolicy: p.MergePolicy, ReviewPolicy: p.ReviewPolicy, CoordinatorProvider: p.CoordinatorProvider, CoordinatorModel: p.CoordinatorModel, CoordinatorEffort: p.CoordinatorEffort,
		CoordinatorMachineID: p.CoordinatorMachineID, CoordinatorBrief: p.CoordinatorBrief,
		CoordinatorPrompt: p.CoordinatorPrompt, WorkerPrompt: p.WorkerPrompt,
		CoordinatorLaneID: p.CoordinatorLaneID, CoordinatorAdopted: p.CoordinatorAdopted, MaxWorkers: p.MaxWorkers, LaunchesPerHour: p.LaunchesPerHour, StopIdleWorkersAfterMinutes: p.StopIdleWorkersAfterMinutes, AllowedMachineIDs: p.AllowedMachineIDs,
		AllowedMachines: []string{}, SubscriptionCeilingPct: p.SubscriptionCeilingPct,
		ClaudePermissionMode: p.ClaudePermissionMode, CodexPermissionMode: p.CodexPermissionMode, Color: p.Color,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, ArchivedAt: p.ArchivedAt, CoordinatorRestartResume: p.CoordinatorRestartResume,
		TrustOwnWorktrees:  p.TrustOwnWorktrees,
		StreamsFromTracker: p.StreamsFromTracker, StreamSkip: nonNilStrings(p.StreamSkip), LeadsAllowed: p.LeadsAllowed, LeadDepth: p.LeadDepth,
		MaxLeads: p.MaxLeads, MaxLeadsPerStream: p.MaxLeadsPerStream, StandingLeadsAllowed: p.StandingLeadsAllowed, Streams: []StreamView{},
		DoneKeepDays: p.DoneKeepDays, DoneMaxItems: p.DoneMaxItems,
		Economy: p.EconomySettings(), EconomyDefaults: store.ParseEconomy(nil),
	}
	if p.CoordinatorMachineID != nil {
		v.CoordinatorMachine = names[*p.CoordinatorMachineID]
	}
	if p.TrackerMachineID != nil {
		v.TrackerMachine = names[*p.TrackerMachineID]
	}
	for _, id := range p.AllowedMachineIDs {
		v.AllowedMachines = append(v.AllowedMachines, names[id])
	}
	repos, err := m.st.ListRepositories(ctx, p.ID)
	if err != nil {
		return v, err
	}
	places, err := m.checkoutPlaces(ctx, p.ID)
	if err != nil {
		return v, err
	}
	for _, r := range repos {
		rv, err := m.repositoryView(ctx, p, r, names, places)
		if err != nil {
			return v, err
		}
		if rv.Home {
			v.HomeRepository = r.Slug
		}
		v.Repositories = append(v.Repositories, rv)
	}
	if p.CoordinatorLaneID != nil {
		s, err := m.st.GetSession(ctx, *p.CoordinatorLaneID)
		switch {
		case err == nil:
			v.CoordinatorState = s.State
			if !p.CoordinatorAdopted && s.State == store.StateEnded && deref(s.EndReason) == store.EndLaunchFailed {
				v.failedLane, v.failedMachine = s.LaneID, s.MachineID
			}
		case !errors.Is(err, store.ErrNotFound):
			return v, err
		}
	}
	return v, nil
}

func (m *Module) repositoryView(ctx context.Context, p store.Project, r store.Repository, names map[string]string, places checkoutPlaces) (RepositoryView, error) {
	projectPath := places.paths[r.ID]
	v := RepositoryView{
		ID: r.ID, ProjectID: r.ProjectID, Slug: r.Slug, Name: r.Name, RepoURL: r.RepoURL, DefaultBranch: r.DefaultBranch,
		Home: p.HomeRepositoryID != nil && *p.HomeRepositoryID == r.ID, Checkouts: []CheckoutView{},
		CheckoutPath: r.CheckoutPath, ProjectCheckoutPath: projectPath.Path, CheckoutPathSource: projectPath.Source,
		Machines: []MachineCheckoutView{}, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	rows, err := m.st.ListRepositoryCheckouts(ctx, r.ID)
	if err != nil {
		return v, err
	}
	own := make(map[string]string, len(rows))
	for _, c := range rows {
		v.Checkouts = append(v.Checkouts, CheckoutView{MachineID: c.MachineID, Machine: names[c.MachineID], Path: c.Path})
		own[c.MachineID] = c.Path
	}
	for _, machine := range places.machines {
		mv := MachineCheckoutView{MachineID: machine.ID, Machine: machine.Name, State: protocol.CheckoutUnknown}
		if path, ok := own[machine.ID]; ok {
			mv.Path, mv.Own = path, true
		} else if path, ok := store.ExpandCheckoutPath(projectPath.Path, machine.Home()); ok {
			mv.Path = path
		}
		if mv.Path != "" {
			reported := machine.CheckoutState(r.ID, mv.Path)
			mv.State, mv.CheckedAt = reported.State, reported.CheckedAt
		}
		if m.clones != nil {
			mv.Clone = m.clones.Latest(machine.ID, r.ID)
		}
		v.Machines = append(v.Machines, mv)
	}
	return v, nil
}

// project finds a project by ID or slug. An archived project is found too; the caller decides what it may do.
func (m *Module) project(ctx context.Context, idOrSlug string) (store.Project, error) {
	p, err := m.st.GetProject(ctx, idOrSlug)
	if errors.Is(err, store.ErrNotFound) {
		p, err = m.st.GetProjectBySlug(ctx, idOrSlug)
	}
	if errors.Is(err, store.ErrNotFound) {
		return p, protocol.NewError(protocol.CodeNotFound, "no such project")
	}
	return p, err
}

// liveProject finds a project that is not archived.
func (m *Module) liveProject(ctx context.Context, idOrSlug string) (store.Project, error) {
	p, err := m.project(ctx, idOrSlug)
	if err == nil && p.ArchivedAt != nil {
		return p, protocol.NewError(protocol.CodeNotFound, "the project %s was removed", p.Slug)
	}
	return p, err
}

// machine finds a live machine by ID or name.
func (m *Module) machine(ctx context.Context, idOrName string) (store.Machine, error) {
	machine, err := m.st.GetMachine(ctx, idOrName)
	if errors.Is(err, store.ErrNotFound) {
		machine, err = m.st.GetLiveMachineByName(ctx, idOrName)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && machine.Revoked()) {
		return machine, protocol.NewError(protocol.CodeNotFound, "no such machine: %s", idOrName)
	}
	return machine, err
}

// machineIDs turns machine names or IDs into IDs.
func (m *Module) machineIDs(ctx context.Context, names []string) ([]string, error) {
	ids := make([]string, 0, len(names))
	for _, name := range names {
		machine, err := m.machine(ctx, name)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, machine.ID) {
			ids = append(ids, machine.ID)
		}
	}
	return ids, nil
}

// listProjects is `GET /v1/projects`: the projects by slug, archived ones with include_archived=1.
func (m *Module) listProjects(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	projects, err := m.st.ListProjects(r.Context(), r.URL.Query().Get("include_archived") == "1")
	if err != nil {
		return err
	}
	names, err := m.machineNames(r.Context())
	if err != nil {
		return err
	}
	views, err := m.projectViews(r.Context(), projects, names)
	if err != nil {
		return err
	}
	if r.URL.Query().Get("with") == "summary" {
		summaries, err := m.projectSummaries(r.Context(), projects)
		if err != nil {
			return err
		}
		for i := range views {
			views[i].Summary = summaries[views[i].ID]
		}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"projects": views})
	return nil
}

// projectInput is the body of a project's creation and of its edit. A nil field is left as it is (or takes the
// default at creation); an empty string or null clears a setting that may be empty. A machine is named by its name
// or its ID, under either key: coordinator_machine or coordinator_machine_id, allowed_machines or
// allowed_machine_ids. repositories is for the creation only; home_repository (or home_repository_id), a slug or
// an ID, is for the edit only.
type projectInput struct {
	Slug                        *string            `json:"slug"`
	Name                        *string            `json:"name"`
	Repositories                *[]repositoryInput `json:"repositories"`
	HomeRepository              *string            `json:"home_repository"`
	HomeRepositoryID            *string            `json:"home_repository_id"`
	TrackerKind                 *string            `json:"tracker_kind"`
	MemoryKind                  *string            `json:"memory_kind"`
	BriefTemplate               *string            `json:"brief_template"`
	TrackerRef                  *string            `json:"tracker_ref"`
	TrackerConfig               *json.RawMessage   `json:"tracker_config"`
	TrackerMachine              *string            `json:"tracker_machine"`
	TrackerMachineID            *string            `json:"tracker_machine_id"`
	MemoryRef                   *string            `json:"memory_ref"`
	Autonomy                    *string            `json:"autonomy"`
	MergePolicy                 *string            `json:"merge_policy"`
	ReviewPolicy                *string            `json:"review_policy"`
	CoordinatorProvider         *string            `json:"coordinator_provider"`
	CoordinatorModel            *string            `json:"coordinator_model"`
	CoordinatorEffort           *string            `json:"coordinator_effort"`
	CoordinatorMachine          *string            `json:"coordinator_machine"`
	CoordinatorMachineID        *string            `json:"coordinator_machine_id"`
	CoordinatorBrief            *string            `json:"coordinator_brief"`
	CoordinatorPrompt           *string            `json:"coordinator_prompt"`
	WorkerPrompt                *string            `json:"worker_prompt"`
	MaxWorkers                  *int               `json:"max_workers"`
	StopIdleWorkersAfterMinutes *int               `json:"stop_idle_workers_after_minutes"`
	LaunchesPerHour             *int               `json:"launches_per_hour"`
	AllowedMachines             *[]string          `json:"allowed_machines"`
	AllowedMachineIDs           *[]string          `json:"allowed_machine_ids"`
	SubscriptionCeilingPct      *int               `json:"subscription_ceiling_pct"`
	ClaudePermissionMode        *string            `json:"claude_permission_mode"`
	CodexPermissionMode         *string            `json:"codex_permission_mode"`
	Color                       *string            `json:"color"`
	// CoordinatorRestartResume is "Resume the coordinator's conversation when the console restarts it".
	CoordinatorRestartResume *bool `json:"coordinator_restart_resume"`
	// TrustOwnWorktrees is "Trust the project's own worktrees automatically".
	TrustOwnWorktrees *bool `json:"trust_own_worktrees"`
	// DoneKeepDays is "Keep done items on the board for N days", and DoneMaxItems "Show at most M done items".
	DoneKeepDays *int `json:"done_keep_days"`
	DoneMaxItems *int `json:"done_max_items"`
	// The stream settings (data-model.md, "Workstreams").
	StreamsFromTracker   *string   `json:"streams_from_tracker"`
	StreamSkip           *[]string `json:"stream_skip"`
	LeadsAllowed         *bool     `json:"leads_allowed"`
	LeadDepth            *int      `json:"lead_depth"`
	MaxLeads             *int      `json:"max_leads"`
	MaxLeadsPerStream    *int      `json:"max_leads_per_stream"`
	StandingLeadsAllowed *bool     `json:"standing_leads_allowed"`
	// Economy is a merge patch of the economy settings: a key replaces its value, and null returns it to its default.
	Economy *json.RawMessage `json:"economy"`
}

// clearable are the settings that null clears, as an empty string does.
var clearable = []string{"coordinator_prompt", "worker_prompt", "brief_template", "tracker_ref", "memory_ref", "coordinator_provider", "coordinator_model", "coordinator_effort", "coordinator_machine", "coordinator_machine_id", "color", "tracker_machine", "tracker_machine_id", "tracker_config"}

// decodeProjectInput reads a project body. JSON null leaves a pointer nil, which means "unchanged", so a key that is
// present with null is turned into the empty string that clears it.
func decodeProjectInput(w http.ResponseWriter, r *http.Request) (projectInput, error) {
	var raw json.RawMessage
	if err := protocol.DecodeBody(w, r, &raw); err != nil {
		return projectInput{}, err
	}
	var in projectInput
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil || json.Unmarshal(raw, &keys) != nil {
		return in, protocol.Invalid("the body is a JSON object of a project's fields")
	}
	for old, fields := range map[string]string{"beads_database": "tracker_kind and tracker_ref", "engram_project": "memory_kind and memory_ref"} {
		if _, ok := keys[old]; ok {
			return in, protocol.Invalid("%s was replaced by %s", old, fields)
		}
	}
	for _, key := range []string{"tracker_kind", "memory_kind"} {
		if string(keys[key]) == "null" {
			return in, protocol.Invalid("%s cannot be null", key)
		}
	}
	empty := func() *string { s := ""; return &s }
	for _, key := range clearable {
		if value, ok := keys[key]; !ok || string(value) != "null" {
			continue
		}
		switch key {
		case "brief_template":
			in.BriefTemplate = empty()
		case "tracker_ref":
			in.TrackerRef = empty()
		case "memory_ref":
			in.MemoryRef = empty()
		case "coordinator_provider":
			in.CoordinatorProvider = empty()
		case "coordinator_effort":
			in.CoordinatorEffort = empty()
		case "coordinator_model":
			in.CoordinatorModel = empty()
		case "coordinator_prompt":
			in.CoordinatorPrompt = empty()
		case "worker_prompt":
			in.WorkerPrompt = empty()
		case "color":
			in.Color = empty()
		case "tracker_machine", "tracker_machine_id":
			in.TrackerMachine = empty()
		case "tracker_config":
			obj := json.RawMessage(`{}`)
			in.TrackerConfig = &obj
		default:
			in.CoordinatorMachine = empty()
		}
	}
	if in.CoordinatorMachine == nil {
		in.CoordinatorMachine = in.CoordinatorMachineID
	}
	if in.TrackerMachine == nil {
		in.TrackerMachine = in.TrackerMachineID
	}
	if in.AllowedMachines == nil {
		in.AllowedMachines = in.AllowedMachineIDs
	}
	if in.HomeRepository == nil {
		in.HomeRepository = in.HomeRepositoryID
	}
	for _, key := range []string{"repo_url", "default_branch"} {
		if _, ok := keys[key]; ok {
			return in, protocol.Invalid("%s belongs to a repository of the project: set it in repositories, or under /v1/projects/{project}/repositories", key)
		}
	}
	return in, nil
}

// check refuses values the table would refuse, with a message the owner can act on.
func (in projectInput) check() error {
	if in.CoordinatorEffort != nil {
		if err := protocol.ValidateEffort(deref(in.CoordinatorProvider), *in.CoordinatorEffort); err != nil {
			return protocol.Invalid("%s", err)
		}
	}
	for name, prompt := range map[string]*string{"coordinator_brief": in.CoordinatorBrief, "coordinator_prompt": in.CoordinatorPrompt, "worker_prompt": in.WorkerPrompt, "brief_template": in.BriefTemplate} {
		switch {
		case prompt == nil:
		case len(*prompt) > MaxProjectPromptBytes:
			return protocol.Invalid("%s is longer than %d bytes", name, MaxProjectPromptBytes)
		case strings.ContainsRune(*prompt, 0):
			return protocol.Invalid("%s holds a null character", name)
		}
	}
	switch {
	case in.Slug != nil && !store.ValidSlug(*in.Slug):
		return protocol.Invalid("slug is lowercase letters, digits and hyphens, up to 63 characters")
	case in.Name != nil && strings.TrimSpace(*in.Name) == "":
		return protocol.Invalid("name is not empty")
	case in.HomeRepository != nil && strings.TrimSpace(*in.HomeRepository) == "":
		return protocol.Invalid("home_repository names a repository of the project")
	case in.Color != nil && !validColor(*in.Color):
		return protocol.Invalid("color is #rrggbb (six hex digits), or empty or null for none")
	}
	if in.Repositories != nil {
		for _, r := range *in.Repositories {
			if r.RepoURL == nil {
				return protocol.Invalid("a repository needs a repo_url")
			}
			if err := r.check(); err != nil {
				return err
			}
		}
	}
	switch {
	case in.Autonomy != nil && !slices.Contains([]string{store.AutonomyManual, store.AutonomySupervised, store.AutonomyAutonomous}, *in.Autonomy):
		return protocol.Invalid("autonomy is manual, supervised or autonomous")
	case in.MergePolicy != nil && *in.MergePolicy != store.MergeOwner && *in.MergePolicy != store.MergeCoordinatorAfterReview:
		return protocol.Invalid("merge_policy is owner or coordinator_after_review")
	case in.ReviewPolicy != nil && !slices.Contains([]string{store.ReviewReviewerRole, store.ReviewCoordinatorChooses, store.ReviewOtherProvider}, *in.ReviewPolicy):
		return protocol.Invalid("review_policy is reviewer_role, coordinator_chooses or other_provider")
	case in.CoordinatorProvider != nil && *in.CoordinatorProvider != "" && !protocol.ValidProvider(*in.CoordinatorProvider):
		return protocol.Invalid("coordinator_provider is claude, codex, or empty for no coordinator")
	case in.MaxWorkers != nil && *in.MaxWorkers < 0:
		// The ceiling, the project_worker_cap_max setting, is the store's check: it knows the stored cap, which a lower
		// ceiling leaves as it is (data-model.md, "Projects").
		return protocol.Invalid("max_workers is a whole number from 0 to the %s setting", store.SettingProjectWorkerCapMax)
	case in.StopIdleWorkersAfterMinutes != nil && (*in.StopIdleWorkersAfterMinutes < 0 || *in.StopIdleWorkersAfterMinutes > 10080):
		return protocol.Invalid("stop_idle_workers_after_minutes is from 0 (off) to 10080")
	case in.DoneKeepDays != nil && (*in.DoneKeepDays < 0 || *in.DoneKeepDays > 3650):
		return protocol.Invalid("done_keep_days is from 0 (archive every done item) to 3650")
	case in.DoneMaxItems != nil && (*in.DoneMaxItems < 0 || *in.DoneMaxItems > 1000):
		return protocol.Invalid("done_max_items is from 0 to 1000")
	case in.LaunchesPerHour != nil && (*in.LaunchesPerHour < 0 || *in.LaunchesPerHour > 1000):
		return protocol.Invalid("launches_per_hour is from 0 (no limit) to 1000")
	case in.SubscriptionCeilingPct != nil && (*in.SubscriptionCeilingPct < 1 || *in.SubscriptionCeilingPct > 100):
		return protocol.Invalid("subscription_ceiling_pct is from 1 to 100")
	case in.ClaudePermissionMode != nil && !protocol.ValidPermissionMode(protocol.ProviderClaude, *in.ClaudePermissionMode):
		return protocol.Invalid("claude_permission_mode is default, acceptEdits, auto, manual, dontAsk, plan or bypassPermissions")
	case in.CodexPermissionMode != nil && !protocol.ValidPermissionMode(protocol.ProviderCodex, *in.CodexPermissionMode):
		return protocol.Invalid("codex_permission_mode is default, full_auto, bypass, approve_for_me or sandbox:approval (read-only/workspace-write/danger-full-access and on-request/never)")
	}
	return nil
}

// toolChange resolves a partial edit against the current project. A nil reference
// leaves it alone, while an empty string clears the nullable column.
func toolChange(name, supported, current, slug string, kind, ref *string) (*string, error) {
	if kind == nil && ref == nil {
		return nil, nil
	}
	if kind != nil {
		current = *kind
	}
	value := strings.TrimSpace(deref(ref))
	switch current {
	case "none":
		if kind == nil {
			return nil, protocol.Invalid("%s_ref needs a %s_kind other than none", name, name)
		}
		value = ""
	case supported:
		if value == "" {
			if supported == "beads" {
				return nil, protocol.Invalid("beads needs a tracker_ref")
			}
			value = slug
		}
	default:
		return nil, protocol.Invalid("%s_kind is none or %s", name, supported)
	}
	return &value, nil
}

func (in *projectInput) resolveTools(p store.Project) error {
	if err := in.resolveTracker(p); err != nil {
		return err
	}
	var err error
	in.MemoryRef, err = toolChange("memory", "engram", p.MemoryKind, p.Slug, in.MemoryKind, in.MemoryRef)
	return err
}

// createProject is `POST /v1/projects`. slug and name are required; repositories adds the project's repositories, the
// first of which is its home; allowed_machines defaults to the live machines marked for workers.
func (m *Module) createProject(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	in, err := decodeProjectInput(w, r)
	if err != nil {
		return err
	}
	if in.Slug == nil || in.Name == nil {
		return protocol.Invalid("a project needs a slug and a name")
	}
	if in.HomeRepository != nil {
		return protocol.Invalid("a new project's home repository is the first of its repositories")
	}
	if err := in.check(); err != nil {
		return err
	}
	ctx := r.Context()
	if err := in.resolveTools(store.Project{Slug: *in.Slug, TrackerKind: "none", MemoryKind: "none"}); err != nil {
		return err
	}
	var slugs []string
	if in.Repositories != nil {
		for _, r := range *in.Repositories {
			slug := deref(r.Slug)
			if slug == "" {
				slug = store.SlugFromURL(deref(r.RepoURL))
			}
			slugs = append(slugs, slug)
		}
	}
	if err := checkTrackerRoot(in, slugs); err != nil {
		return err
	}
	p := store.NewProject{
		TrackerKind: deref(in.TrackerKind), MemoryKind: deref(in.MemoryKind), BriefTemplate: deref(trimmed(in.BriefTemplate)),
		CoordinatorPrompt: deref(trimmed(in.CoordinatorPrompt)), WorkerPrompt: deref(trimmed(in.WorkerPrompt)),
		Slug: *in.Slug, Name: *in.Name, TrackerRef: deref(in.TrackerRef), MemoryRef: deref(in.MemoryRef), Autonomy: deref(in.Autonomy),
		MergePolicy: deref(in.MergePolicy), ReviewPolicy: deref(in.ReviewPolicy), CoordinatorProvider: deref(in.CoordinatorProvider),
		CoordinatorModel: deref(in.CoordinatorModel), CoordinatorEffort: deref(in.CoordinatorEffort), CoordinatorBrief: deref(in.CoordinatorBrief), MaxWorkers: in.MaxWorkers, LaunchesPerHour: in.LaunchesPerHour, StopIdleWorkersAfterMinutes: in.StopIdleWorkersAfterMinutes,
		SubscriptionCeilingPct: deref(in.SubscriptionCeilingPct), ClaudePermissionMode: deref(in.ClaudePermissionMode),
		CodexPermissionMode: deref(in.CodexPermissionMode), Color: deref(in.Color), TrackerConfig: deref(in.TrackerConfig),
	}
	if err := m.newProjectDefaults(ctx, &p, in.Economy); err != nil {
		return err
	}
	trackerMachine, err := m.trackerMachineID(ctx, in)
	if err != nil {
		return err
	}
	p.TrackerMachineID = deref(trackerMachine)
	if in.Repositories != nil {
		for _, r := range *in.Repositories {
			p.Repositories = append(p.Repositories, r.newRepository())
		}
	}
	if in.CoordinatorMachine != nil && *in.CoordinatorMachine != "" {
		machine, err := m.machine(ctx, *in.CoordinatorMachine)
		if err != nil {
			return err
		}
		p.CoordinatorMachineID = machine.ID
	}
	if in.AllowedMachines != nil {
		ids, err := m.machineIDs(ctx, *in.AllowedMachines)
		if err != nil {
			return err
		}
		p.AllowedMachineIDs = ids
	}
	if _, err := m.st.GetProjectBySlug(ctx, p.Slug); err == nil {
		return protocol.NewError(protocol.CodeInvalid, "a project with the slug %s exists", p.Slug)
	}
	var created store.Project
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		var e error
		created, e = tx.CreateProject(ctx, p, owner.Login)
		if e != nil {
			return e
		}
		return m.validateBrief(ctx, tx, created)
	})
	if err != nil {
		return err
	}
	m.hub.Poke()
	m.kick()
	return m.writeProject(w, r, http.StatusCreated, created)
}

func (m *Module) writeProject(w http.ResponseWriter, r *http.Request, status int, p store.Project) error {
	names, err := m.machineNames(r.Context())
	if err != nil {
		return err
	}
	v, err := m.projectView(r.Context(), p, names)
	if err != nil {
		return err
	}
	// The presets of the Models and tiers panel and the ceiling the settings page checks a worker cap against ride along,
	// so the settings page needs no request of its own for them (console-api.md, "Project settings page").
	presets, err := economy.Default()
	if err != nil {
		return err
	}
	settings, err := m.st.GetSettings(r.Context())
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, status, map[string]any{"project": v, "economy_presets": presets, "project_worker_cap_max": settings.ProjectWorkerCapMax})
	return nil
}

// getProject is `GET /v1/projects/{project}`.
func (m *Module) getProject(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	p, err := m.project(r.Context(), r.PathValue("project"))
	if err != nil {
		return err
	}
	return m.writeProject(w, r, http.StatusOK, p)
}

// updateProject is `PATCH /v1/projects/{project}`. A change of autonomy writes project.autonomy_changed; the other
// fields one project.updated. Pausing is a switch of its own.
func (m *Module) updateProject(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	in, err := decodeProjectInput(w, r)
	if err != nil {
		return err
	}
	if in.Slug != nil {
		return protocol.Invalid("a project's slug cannot change: it is in its addresses and its labels")
	}
	if in.Repositories != nil {
		return protocol.Invalid("a project's repositories are changed under /v1/projects/{project}/repositories")
	}
	if err := in.check(); err != nil {
		return err
	}
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	provider, effort := deref(p.CoordinatorProvider), deref(p.CoordinatorEffort)
	if in.CoordinatorProvider != nil {
		provider = *in.CoordinatorProvider
	}
	if in.CoordinatorEffort != nil {
		effort = *in.CoordinatorEffort
	}
	if err := protocol.ValidateEffort(provider, effort); err != nil {
		return protocol.Invalid("%s", err)
	}
	var home store.Repository
	if in.HomeRepository != nil {
		if home, err = m.repository(ctx, p, *in.HomeRepository); err != nil {
			return err
		}
	}
	if err := in.resolveTools(p); err != nil {
		return err
	}
	if in.TrackerConfig != nil {
		slugs, err := m.rootSlugs(ctx, p)
		if err != nil {
			return err
		}
		if err := checkTrackerRoot(in, slugs); err != nil {
			return err
		}
	}
	u := store.ProjectUpdate{
		TrackerKind: in.TrackerKind, MemoryKind: in.MemoryKind, BriefTemplate: trimmed(in.BriefTemplate),
		Name: in.Name, TrackerRef: in.TrackerRef,
		MemoryRef: in.MemoryRef, MergePolicy: in.MergePolicy, ReviewPolicy: in.ReviewPolicy, CoordinatorProvider: in.CoordinatorProvider,
		CoordinatorModel: in.CoordinatorModel, CoordinatorEffort: in.CoordinatorEffort, CoordinatorBrief: in.CoordinatorBrief, MaxWorkers: in.MaxWorkers, LaunchesPerHour: in.LaunchesPerHour, StopIdleWorkersAfterMinutes: in.StopIdleWorkersAfterMinutes,
		CoordinatorPrompt: trimmed(in.CoordinatorPrompt), WorkerPrompt: trimmed(in.WorkerPrompt),
		SubscriptionCeilingPct: in.SubscriptionCeilingPct, ClaudePermissionMode: in.ClaudePermissionMode,
		CodexPermissionMode: in.CodexPermissionMode, Color: in.Color, CoordinatorRestartResume: in.CoordinatorRestartResume,
		TrustOwnWorktrees:  in.TrustOwnWorktrees,
		StreamsFromTracker: in.StreamsFromTracker, StreamSkip: in.StreamSkip, LeadsAllowed: in.LeadsAllowed, LeadDepth: in.LeadDepth,
		MaxLeads: in.MaxLeads, MaxLeadsPerStream: in.MaxLeadsPerStream, StandingLeadsAllowed: in.StandingLeadsAllowed,
		DoneKeepDays: in.DoneKeepDays, DoneMaxItems: in.DoneMaxItems,
		TrackerConfig: in.TrackerConfig,
		Economy:       in.Economy,
	}
	if u.TrackerMachineID, err = m.trackerMachineID(ctx, in); err != nil {
		return err
	}
	if in.CoordinatorMachine != nil {
		id := ""
		if *in.CoordinatorMachine != "" {
			machine, err := m.machine(ctx, *in.CoordinatorMachine)
			if err != nil {
				return err
			}
			id = machine.ID
		}
		u.CoordinatorMachineID = &id
	}
	if in.AllowedMachines != nil {
		ids, err := m.machineIDs(ctx, *in.AllowedMachines)
		if err != nil {
			return err
		}
		u.AllowedMachineIDs = &ids
	}
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		if p, err = tx.UpdateProject(ctx, p.ID, u, owner.Login); err != nil {
			return err
		}
		if in.HomeRepository != nil {
			if p, err = tx.SetHomeRepository(ctx, p.ID, home.ID, owner.Login); err != nil {
				return err
			}
		}
		if in.Autonomy != nil {
			if p, err = tx.SetAutonomy(ctx, p.ID, *in.Autonomy, owner.Login); err != nil {
				return err
			}
		}
		if in.BriefTemplate != nil {
			return m.validateBrief(ctx, tx, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if in.Autonomy != nil {
		m.settleNotices(ctx)
	}
	m.hub.Poke()
	m.kick()
	return m.writeProject(w, r, http.StatusOK, p)
}

// removeProject is `DELETE /v1/projects/{project}`. A project is archived, not deleted, because its sessions name
// it: it leaves the registry and a coordinator the console launched stops, while one the owner adopted is let go and
// keeps running; its workers run on until they finish or the owner stops them.
func (m *Module) removeProject(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	p, err := m.project(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	if err := m.st.ArchiveProject(ctx, p.ID, owner.Login); err != nil {
		return err
	}
	if p.CoordinatorAdopted {
		if _, err := m.release(ctx, p, store.OwnerActor(owner.Login), fmt.Sprintf(releasedRemovedNotice, p.Slug)); err != nil {
			return err
		}
	} else if err := m.stopCoordinator(ctx, p, store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	if err := m.endStreamCoordinators(ctx, p, store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	m.settleNotices(ctx)
	m.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]string{"id": p.ID})
	return nil
}

// getBrief is `GET /v1/projects/{project}/brief`: the brief the project's coordinator gets at its next launch, or,
// with lane=<lane_id>, the brief that making that session the coordinator would send it.
func (m *Module) getBrief(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	if r.URL.Query().Get("template") == "1" {
		protocol.WriteJSON(w, http.StatusOK, map[string]string{"project_id": p.ID, "template": coreTemplate})
		return nil
	}
	var brief string
	if lane := r.URL.Query().Get("lane"); lane != "" {
		s, err := m.st.GetSession(ctx, lane)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "no session lane:%s", lane)
		}
		if err != nil {
			return err
		}
		if brief, err = m.adoptedBrief(ctx, p, s); err != nil {
			return err
		}
		writeBrief(w, p, brief)
		return nil
	}
	generation := briefGeneration(ctx, m.st.Queries, p)
	brief, err = m.brief(ctx, p, generation)
	if err != nil {
		return err
	}
	writeBrief(w, p, brief)
	return nil
}

// writeBrief answers the console's brief, and the prompt a coordinator would get: the owner's coordinator prompt
// when the project has one (custom), or else the brief.
func writeBrief(w http.ResponseWriter, p store.Project, brief string) {
	prompt, custom := strings.TrimSpace(p.CoordinatorPrompt), true
	if prompt == "" {
		prompt, custom = brief, false
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"project_id": p.ID, "brief": brief, "prompt": prompt, "custom": custom, "template_custom": p.BriefTemplate != ""})
}

// postAllowWorkers is `POST /v1/machines/{id}/allow-workers` with {"allow_workers": true|false}: whether
// coordinators may launch workers on the machine. Laptops stay unmarked until the owner marks them.
func (m *Module) postAllowWorkers(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		AllowWorkers *bool `json:"allow_workers"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.AllowWorkers == nil {
		return protocol.Invalid("allow_workers is true or false")
	}
	machine, err := m.machine(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := m.st.SetAllowWorkers(r.Context(), machine.ID, *in.AllowWorkers, owner.Login); err != nil {
		return err
	}
	m.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"id": machine.ID, "allow_workers": *in.AllowWorkers})
	return nil
}

// validColor says whether a body's color is one a project may take: '#rrggbb' in either case, or empty for none.
func validColor(c string) bool {
	_, ok := store.NormalizeColor(c)
	return ok
}

// MaxProjectPromptBytes bounds a project's goal, opening prompts and brief template.
const MaxProjectPromptBytes = 64 << 10

// trimmed is a prompt without the blank space around it, or nil when it is not given.
func trimmed(p *string) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	return &t
}

// Validate against the exact project and repositories being committed.
func (m *Module) validateBrief(ctx context.Context, tx *store.Tx, p store.Project) error {
	if p.BriefTemplate == "" {
		return nil
	}
	_, err := m.renderBrief(ctx, tx.Queries, p, briefPlace{generation: briefGeneration(ctx, tx.Queries, p)})
	return err
}

func briefGeneration(ctx context.Context, q *store.Queries, p store.Project) int {
	generation := 1
	if p.CoordinatorLaneID != nil && !p.CoordinatorAdopted {
		if s, err := q.GetSession(ctx, *p.CoordinatorLaneID); err == nil {
			generation = s.Generation + 1
		}
	}
	return generation
}

// newProjectDefaults gives a new project the console's defaults for new projects (console-api.md, "Settings"): its
// economy settings start as new_project_economy, with the request's economy patch on top, and its idle stop, when the
// request names none, is new_project_stop_idle_workers_after_minutes.
func (m *Module) newProjectDefaults(ctx context.Context, p *store.NewProject, patch *json.RawMessage) error {
	settings, err := m.st.GetSettings(ctx)
	if err != nil {
		return err
	}
	var changes json.RawMessage
	if patch != nil {
		changes = *patch
	}
	economy, err := store.MergeEconomy(json.RawMessage(settings.NewProjectEconomy), changes)
	if err != nil {
		return err
	}
	p.Economy = economy
	if p.StopIdleWorkersAfterMinutes == nil {
		idle := settings.NewProjectStopIdleMinutes
		p.StopIdleWorkersAfterMinutes = &idle
	}
	return nil
}

// economyPresets is `GET /v1/economy/presets`: the embedded presets file of the Models and tiers panel.
func (m *Module) economyPresets(w http.ResponseWriter, _ *http.Request, _ console.Owner) error {
	f, err := economy.Default()
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, f)
	return nil
}
