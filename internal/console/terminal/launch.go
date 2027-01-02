package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Limits on what a launch request may carry.
const (
	// MaxPromptBytes is the longest opening prompt. atcd passes up to 8 KiB as an argument and the rest in a file.
	MaxPromptBytes = 256 << 10
	maxTextField   = 200
)

var (
	// branchPattern is the shape of a branch name the console passes on; atcd checks it with git too.
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/+@-]{0,199}$`)
)

// Each tracker owns the shape of its issue and the default worktree branch.
var trackers = map[string]struct {
	pattern *regexp.Regexp
	branch  func(string) string
}{
	protocol.TrackerNone:     {protocol.ItemPattern, labBranch},
	protocol.TrackerBeads:    {protocol.ItemPattern, labBranch},
	protocol.TrackerFiles:    {protocol.ItemPattern, labBranch},
	protocol.TrackerLinear:   {protocol.LinearIssuePattern, func(id string) string { return "lab/" + strings.ToLower(id) }},
	protocol.TrackerGitHub:   {protocol.GitHubIssuePattern, githubBranch},
	protocol.TrackerGitLab:   {protocol.GitLabIssuePattern, githubBranch},
	protocol.TrackerYouTrack: {protocol.YouTrackIssuePattern, func(issue string) string { return "lab/" + strings.ToLower(issue) }},
	protocol.TrackerJira:     {protocol.JiraIssuePattern, func(issue string) string { return "lab/" + strings.ToLower(issue) }},
}

func githubBranch(issue string) string {
	_, number, _ := strings.Cut(issue, "#")
	return "lab/issue-" + number
}

func labBranch(issue string) string { return "lab/" + issue }

// ValidateIssue checks the tracker before launching or requesting approval.
func ValidateIssue(kind, issue string) error {
	t, ok := trackers[kind]
	if issue != "" && (!ok || !t.pattern.MatchString(issue)) {
		return protocol.Invalid("invalid issue_ref for tracker %s", kind)
	}
	return nil
}

// LaunchRequest is what the owner, or a coordinator on the owner's behalf, asks for to start a managed session
// (requirement R5). Only Machine, Project and Provider are required.
type LaunchRequest struct {
	Queue bool   `json:"queue,omitempty"`
	TTL   string `json:"ttl,omitempty"`
	// LaunchID makes the request idempotent: a retry with the same ID and the same request answers with the
	// session it made, and with another request it is refused (terminal.md, "Failure cases"). It is generated when absent.
	LaunchID string `json:"launch_id,omitempty"`
	// Machine and Project are named by ID or by their short name and slug.
	Machine  string `json:"machine"`
	Project  string `json:"project"`
	Provider string `json:"provider"`
	// Repository is one of the project's repositories, by ID or slug: the one the session runs in. The project's
	// home repository when empty.
	Repository string `json:"repository,omitempty"`
	// Role is worker (the default) or coordinator, or a role of the project by slug (roles.md, "Role launches"), which
	// the coordinators feature launches.
	Role string `json:"role,omitempty"`
	// Name is the session's name: Claude Code shows it and Remote Control uses it. It defaults to the session's
	// handle, which is derived from it when it is given (terminal.md, "Session handles"). Codex has no name.
	Name string `json:"name,omitempty"`
	// Mode is worktree (the default), checkout, or directory: the session runs in Directory as it is, with no clone
	// and no worktree. Naming Directory implies the mode directory.
	Mode string `json:"mode,omitempty"`
	// Directory is the working directory of a directory launch: an absolute path on the machine.
	Directory string `json:"directory,omitempty"`
	// Branch names the worktree's branch. It defaults to lab/<issue>, or to lab/<lane id in lowercase>.
	Branch                  string `json:"branch,omitempty"`
	IssueRef                string `json:"issue_ref,omitempty"`
	BeadsIssue              string `json:"beads_issue,omitempty"`
	Prompt                  string `json:"prompt,omitempty"`
	Model                   string `json:"model,omitempty"`
	Effort                  string `json:"effort,omitempty"`
	PermissionMode          string `json:"permission_mode,omitempty"`
	ResumeProviderSessionID string `json:"resume_provider_session_id,omitempty"`
	CoordinatorLaneID       string `json:"coordinator_lane_id,omitempty"`
	// ExpiresInMs is how long the launch may wait for the machine: 10 minutes by default, at most 24 hours.
	ExpiresInMs int64 `json:"expires_in_ms,omitempty"`
	// ApprovalID names the approval a supervised project's launch was made under.
	ApprovalID string `json:"approval_id,omitempty"`
	// AddDirs and CodexConfig are the typed launch options (terminal.md, "Launch options").
	AddDirs     []string             `json:"add_dirs,omitempty"`
	CodexConfig protocol.CodexConfig `json:"codex_config,omitempty"`
	// Folder is a folder of the project, by slug: a directory launch in its path on the machine. Folders adds folders
	// of the project to the launch (folders.md, "Launches"); the ones with attach always are added unnamed.
	Folder  string   `json:"folder,omitempty"`
	Folders []string `json:"folders,omitempty"`
	// Stream is a stream of the project, by ID or slug, that the session works for (data-model.md, "Workstreams"). A role
	// session that serves a lane takes that lane's.
	Stream string `json:"stream,omitempty"`
	// stream is the stream the launch settled (launchStream).
	stream *store.Stream
	// repeat is the folders of the launch a relaunch repeats, as they were: a relaunch resolves no folder again, and
	// its prompt holds the note already.
	repeat *launchFolders

	// CoordinatorScope holds the add_dirs to the project's checkouts and worktrees on the machine: the launch is a
	// coordinator's. No body sets it.
	CoordinatorScope bool `json:"-"`
	// ServedLaneID is resolved by the role launcher and stays in console-only metadata.
	ServedLaneID string `json:"-"`
	// Lead is set by the coordinators feature for an on-demand lead (1) or a sub-lead (2), whose Role is coordinator
	// (coordinators.md, "Leads"); no body sets it.
	Lead int `json:"-"`
	// resumedFrom is the ended observed lane a Resume here launch continues: the new lane is driven, and its
	// generation 1 starts with the reason resume.
	resumedFrom string
	// openingPrompt is the task a relaunch carries from the lane's earlier launches, kept in the stored spec when this
	// launch brings no prompt of its own (storedSpec).
	openingPrompt string
	// streamBlock is the stream block the prompt holds, kept in the stored spec so that a relaunch can swap it for the
	// stream's as it is then (restream).
	streamBlock string
	// leadBlock is the lead block a new lead's prompt starts with (LeadBlock), which the stored spec keeps as its stream block.
	leadBlock string
	// promptIsNotice says the prompt is the console's resume notice, not a task: the opening prompt is kept.
	promptIsNotice bool
	// storeOnly checks a launch a schedule stores, to run later: what the machine's atcd can apply is checked when
	// it runs, since the atcd may change in between.
	storeOnly bool
	// Safety is whether the machine's safeties are checked first, and whether the launch may go over them. Only the
	// owner's browser routes set it, from their override field; it is never read from a body.
	Safety Safety `json:"-"`
	// Tier is the tier the launch takes its model and effort from (coordinators.md, "Tiers"): light, standard or deep.
	// A worker launch that names none takes the project's default_tier; a role's and the coordinator's launch are
	// resolved by the coordinators feature, which names the tier it resolved. TierReason is the coordinator's one line on
	// why. TierOverride names the fields the launch set over its tier, for the record.
	Tier         string   `json:"tier,omitempty"`
	TierReason   string   `json:"tier_reason,omitempty"`
	TierOverride []string `json:"-"`
	// TierEffortDropped says the tier's effort was dropped on a machine whose atcd cannot apply one, for the record.
	TierEffortDropped bool `json:"-"`
	// Escalates names the lane of a failed attempt the launch escalates to a higher tier, and Findings what it tried and
	// what failed (coordinators.md, "Escalation"); escalatedFrom is that lane once checked, for the store.
	Escalates     string `json:"escalates,omitempty"`
	Findings      string `json:"findings,omitempty"`
	escalatedFrom string
	// keepTier is a relaunch: the lane keeps the tier, model and effort of its last generation.
	keepTier bool
}

// storedSpec is what the console stores as a session's launch_spec: the launch item atcd reads from desired state,
// and the opening prompt, the last non-empty prompt a launch or relaunch of the lane brought (terminal.md, "Resuming
// a conversation"). A resume that sends no prompt keeps it, so a later plain relaunch sends the task again. Desired
// state decodes the spec into a protocol.LaunchItem, so atcd never reads opening_prompt or for_lane.
type storedSpec struct {
	protocol.LaunchItem
	OpeningPrompt string `json:"opening_prompt,omitempty"`
	ForLane       string `json:"for_lane,omitempty"`
	// StreamBlock is the stream block the opening prompt holds (LaunchRequest.streamBlock).
	StreamBlock string `json:"stream_block,omitempty"`
}

// Options are the launch options the request names.
func (r LaunchRequest) Options() protocol.LaunchOptions {
	return protocol.LaunchOptions{AddDirs: r.AddDirs, CodexConfig: r.CodexConfig, Effort: r.Effort}
}

// Launched is the answer to a launch request.
type Launched struct {
	Session store.Session
	// Created is false when the request repeated one that was accepted before.
	Created bool
}

// Launch accepts a managed launch: it checks the request, works out the directory, branch and base the launch
// uses, stores the pending session with the item atcd will read from desired state, and wakes the machine. It is
// idempotent on LaunchID. The final limits run inside CreateLaunch's transaction.
func (m *Module) Launch(ctx context.Context, req LaunchRequest, by store.Actor) (Launched, error) {
	st := m.routes.Store()
	machine, project, err := m.resolve(ctx, req)
	if err != nil {
		return Launched{}, err
	}
	if err := m.launchStream(ctx, &req, project); err != nil {
		return Launched{}, err
	}
	if req, err = withTier(req, machine, project); err != nil {
		return Launched{}, err
	}
	if req, err = m.withEscalation(ctx, req, project); err != nil {
		return Launched{}, err
	}
	if req.LaunchID == "" {
		req.LaunchID = protocol.NewULID()
	} else if !protocol.ValidULID(req.LaunchID) {
		return Launched{}, protocol.Invalid("launch_id is a ULID")
	}

	// A retry names the lane the launch made, so that what the console works out (the worktree path) is the same.
	laneID := protocol.NewULID()
	existing, found, err := m.existingLaunch(ctx, req.LaunchID)
	if err != nil {
		return Launched{}, err
	}
	if found {
		laneID = existing.LaneID
	}
	item, err := m.itemFor(ctx, req, laneID, machine, project)
	if err != nil {
		return Launched{}, err
	}
	if found {
		return Launched{Session: existing}, m.sameLaunch(existing, machine, item)
	}
	overridden, err := m.guard(ctx, req.Safety, machine, project, item.Role)
	if err != nil {
		return Launched{}, err
	}

	stored, err := m.storeRequest(req, item, machine, project, by, overridden)
	if err != nil {
		return Launched{}, err
	}
	stored.Check = m.launchCheck(req.Safety, req.CoordinatorScope)
	session, created, err := st.CreateLaunch(ctx, stored)
	if err != nil {
		return Launched{}, err
	}
	if !created {
		// Another request with this launch ID won between the lookup and the insert.
		return Launched{Session: session}, m.sameLaunch(session, machine, item)
	}
	m.routes.Hub().Poke()
	return Launched{Session: session, Created: true}, nil
}

// Prepare works out a new launch as Launch does, without storing it, and returns the store's form of it, which the
// caller stores in a transaction of its own: the coordinators feature stores an approved launch together with its
// approval (data-model.md, "Approvals"). The request names its LaunchID. The caller pokes the hub after it stored it.
func (m *Module) Prepare(ctx context.Context, req LaunchRequest, by store.Actor) (store.LaunchRequest, error) {
	machine, project, err := m.resolve(ctx, req)
	if err != nil {
		return store.LaunchRequest{}, err
	}
	if err := m.launchStream(ctx, &req, project); err != nil {
		return store.LaunchRequest{}, err
	}
	if req, err = withTier(req, machine, project); err != nil {
		return store.LaunchRequest{}, err
	}
	if req, err = m.withEscalation(ctx, req, project); err != nil {
		return store.LaunchRequest{}, err
	}
	if !protocol.ValidULID(req.LaunchID) {
		return store.LaunchRequest{}, protocol.Invalid("launch_id is a ULID")
	}
	item, err := m.itemFor(ctx, req, protocol.NewULID(), machine, project)
	if err != nil {
		return store.LaunchRequest{}, err
	}
	overridden, err := m.guard(ctx, req.Safety, machine, project, item.Role)
	if err != nil {
		return store.LaunchRequest{}, err
	}
	stored, err := m.storeRequest(req, item, machine, project, by, overridden)
	stored.Check = m.launchCheck(req.Safety, req.CoordinatorScope)
	return stored, err
}

// storeRequest is the store's form of a launch whose item is built: the pending session's row with the item as its
// spec, and the expiry the request asked for. A launch over the machine's safeties (overridden names them) carries
// owner_override in its item, which atcd takes while the machine reports no capacity, and in its event.
func (m *Module) storeRequest(req LaunchRequest, item protocol.LaunchItem, machine store.Machine, project store.Project, by store.Actor, overridden []protocol.LaunchBlock) (store.LaunchRequest, error) {
	item.OwnerOverride = len(overridden) > 0
	var expires int64
	if req.ExpiresInMs != 0 {
		if req.ExpiresInMs < 0 {
			return store.LaunchRequest{}, protocol.Invalid("expires_in_ms is a positive number of milliseconds")
		}
		expires = m.routes.Store().Now().UnixMilli() + req.ExpiresInMs
		item.ExpiresAt = expires
	}
	opening := req.openingPrompt
	if item.Prompt != "" && !req.promptIsNotice {
		opening = item.Prompt
	}
	// A new worker's prompt holds its stream's block (workerPrompt); a relaunch's holds the one restream left.
	block := req.streamBlock
	switch {
	case req.repeat == nil && req.Lead > 0:
		block = req.leadBlock
	case req.repeat == nil && cmpOr(req.Role, protocol.RoleWorker) == protocol.RoleWorker:
		block = StreamBlock(project, req.stream)
	}
	spec, err := json.Marshal(storedSpec{LaunchItem: item, OpeningPrompt: opening, ForLane: req.ServedLaneID, StreamBlock: block})
	if err != nil {
		return store.LaunchRequest{}, err
	}
	addDirs, codexConfig := recordedOptions(item)
	folder, folders := launchFolders{folder: item.Folder, folders: item.Folders}.slugs()
	stream := ""
	if req.stream != nil {
		stream = req.stream.ID
	}
	startReason := store.StartInitial
	if req.resumedFrom != "" {
		startReason = store.StartResume
	}
	return store.LaunchRequest{
		StartReason: startReason, ResumedFromLaneID: req.resumedFrom, AddDirs: addDirs, CodexConfig: codexConfig, Folder: folder, Folders: folders,
		LaneID: item.LaneID, LaunchID: req.LaunchID, MachineID: machine.ID, ProjectID: project.ID, Provider: req.Provider,
		Role: item.Role, Spec: spec, ExpiresAt: expires, CoordinatorLaneID: req.CoordinatorLaneID, ApprovalID: req.ApprovalID, StreamID: stream, Lead: req.Lead,
		IssueRef: item.IssueRef, Branch: branchOf(item), Mode: item.Mode, PromptBytes: len(item.Prompt), Model: item.Model, Effort: item.Effort, Title: item.Name, RequestedBy: by,
		Tier: req.Tier, TierReason: req.TierReason, TierOverride: req.TierOverride, TierEffortDropped: req.TierEffortDropped, EscalatedFromLaneID: req.escalatedFrom,
		Handle:   store.HandleSource{Name: item.Name, Prefix: protocol.HandlePrefix(project.Slug, machine.Name), Role: handleRole(item.Role, req.Lead)},
		Override: item.OwnerOverride, Overridden: overridden,
	}, nil
}

// resolve finds the machine and the project a request names, and refuses what cannot take a launch.
func (m *Module) resolve(ctx context.Context, req LaunchRequest) (store.Machine, store.Project, error) {
	st := m.routes.Store()
	if req.Machine == "" || req.Project == "" || !protocol.ValidProvider(req.Provider) {
		return store.Machine{}, store.Project{}, protocol.Invalid("a launch names a machine, a project and a provider (claude or codex)")
	}
	machine, err := st.GetMachine(ctx, req.Machine)
	if errors.Is(err, store.ErrNotFound) {
		machine, err = st.GetLiveMachineByName(ctx, req.Machine)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && machine.Revoked()) {
		return store.Machine{}, store.Project{}, protocol.NewError(protocol.CodeNotFound, "no such machine")
	}
	if err != nil {
		return store.Machine{}, store.Project{}, err
	}
	project, err := st.GetProject(ctx, req.Project)
	if errors.Is(err, store.ErrNotFound) {
		project, err = st.GetProjectBySlug(ctx, req.Project)
	}
	if errors.Is(err, store.ErrNotFound) || (err == nil && project.ArchivedAt != nil) {
		return store.Machine{}, store.Project{}, protocol.NewError(protocol.CodeNotFound, "no such project")
	}
	if err != nil {
		return store.Machine{}, store.Project{}, err
	}
	return machine, project, nil
}

// existingLaunch finds the session an earlier request with this launch ID made.
func (m *Module) existingLaunch(ctx context.Context, launchID string) (store.Session, bool, error) {
	s, err := m.routes.Store().GetSessionByLaunchID(ctx, launchID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, false, nil
	}
	return s, err == nil, err
}

// sameLaunch is nil when a repeated request asks for what the stored launch is, and 409 launch_id_conflict when it
// asks for something else under the same launch ID.
func (m *Module) sameLaunch(existing store.Session, machine store.Machine, item protocol.LaunchItem) error {
	var stored protocol.LaunchItem
	if err := json.Unmarshal(existing.LaunchSpec, &stored); err != nil {
		return protocol.NewError(protocol.CodeLaunchIDConflict, "the launch ID names a launch that cannot be compared with this request")
	}
	// What is not part of the request: the times, the identity the row owns, and whether the launch went over the
	// machine's safeties, which depends on the machine when it was accepted.
	normalize := func(l protocol.LaunchItem) []byte {
		l.IssueRef = l.Issue()
		l.BeadsIssue = l.IssueRef
		l.RequestedAt, l.ExpiresAt, l.Generation, l.LaneID, l.LaunchID, l.OwnerOverride = 0, 0, 0, "", "", false
		l.TrustOwnDirs = false          // the project's setting, which desired state reads anew
		l.AnswerFirstRunDialogs = false // the console's setting, likewise

		out, _ := json.Marshal(l)
		return out
	}
	if existing.MachineID != machine.ID || existing.LaneID != item.LaneID || !bytes.Equal(normalize(stored), normalize(item)) {
		return protocol.NewError(protocol.CodeLaunchIDConflict, "the launch ID was used for a different launch")
	}
	return nil
}

// itemFor builds the launch item atcd reads from desired state: the project with the repository the launch runs in
// and its checkout path on the machine, the worktree path, branch and base the console computes (terminal.md,
// "Worktrees"), and the rest of the request.
func (m *Module) itemFor(ctx context.Context, req LaunchRequest, laneID string, machine store.Machine, project store.Project) (protocol.LaunchItem, error) {
	folders, err := m.itemFolders(ctx, &req, machine, project)
	if err != nil {
		return protocol.LaunchItem{}, err
	}
	defaultMode := protocol.ModeWorktree
	if req.Directory != "" {
		defaultMode = protocol.ModeDirectory
	}
	role, mode := cmpOr(req.Role, protocol.RoleWorker), cmpOr(req.Mode, defaultMode)
	if req.resumedFrom != "" {
		role = protocol.RoleDriven
	} else if role != protocol.RoleWorker && role != protocol.RoleCoordinator {
		if err := m.checkRoleLaunch(ctx, role, machine, project, req.storeOnly); err != nil {
			return protocol.LaunchItem{}, err
		}
	}
	switch {
	case mode != protocol.ModeWorktree && mode != protocol.ModeCheckout && mode != protocol.ModeDirectory:
		return protocol.LaunchItem{}, protocol.Invalid("mode is worktree, checkout or directory")
	case mode == protocol.ModeDirectory && req.Directory == "":
		return protocol.LaunchItem{}, protocol.Invalid("a directory launch names its directory")
	case mode != protocol.ModeDirectory && req.Directory != "":
		return protocol.LaunchItem{}, protocol.Invalid("a directory is named only with the mode directory")
	case req.Directory != "" && protocol.ValidDirectory(req.Directory) != nil:
		return protocol.LaunchItem{}, protocol.Invalid("%s", protocol.ValidDirectory(req.Directory))
	case mode == protocol.ModeDirectory && req.Branch != "":
		return protocol.LaunchItem{}, protocol.Invalid("a directory launch runs on the directory's own branch: name no branch")
	}
	permission, err := allowedPermission(req, folders.folder, project)
	if err != nil {
		return protocol.LaunchItem{}, err
	}
	issue, err := protocol.ResolveIssue(req.IssueRef, req.BeadsIssue)
	if err != nil {
		return protocol.LaunchItem{}, err
	}
	req.IssueRef = issue
	if err := ValidateIssue(project.TrackerKind, issue); err != nil {
		return protocol.LaunchItem{}, err
	}
	if err := checkLaunchText(req); err != nil {
		return protocol.LaunchItem{}, err
	}
	if err := m.CheckOptions(ctx, req.Options(), req.Provider, machine, project, req.CoordinatorScope); err != nil {
		var refused *protocol.Error
		if !req.storeOnly || !errors.As(err, &refused) || (refused.Code() != protocol.CodeLaunchOptionsUnsupported && refused.Code() != protocol.CodeLaunchEffortUnsupported) {
			return protocol.LaunchItem{}, err
		}
	}
	if !req.storeOnly {
		if err := RequirePermission(req.Provider, permission, machine); err != nil {
			return protocol.LaunchItem{}, err
		}
	}
	if req.resumedFrom != "" {
		// An older atcd drops a driven item, so Resume here needs one that applies launch options (release A2).
		if err := requireLaunchOptions(machine); err != nil {
			return protocol.LaunchItem{}, err
		}
	}

	repo, err := m.repository(ctx, project, req.Repository)
	if err != nil {
		return protocol.LaunchItem{}, err
	}
	home := machine.Home()
	checkout, ok, err := m.routes.Store().RepositoryCheckoutPath(ctx, repo, machine.ID, home)
	if err != nil {
		return protocol.LaunchItem{}, err
	}
	if !ok {
		return protocol.LaunchItem{}, protocol.Invalid("the console does not know where the repository %s is checked out on this machine yet", repo.Slug)
	}
	item := protocol.LaunchItem{
		LaunchID: req.LaunchID, LaneID: laneID, Generation: 1, Provider: req.Provider, Role: role,
		Project: protocol.ProjectRef{
			ID: project.ID, Slug: project.Slug, RepoURL: repo.RepoURL, CheckoutPath: checkout, DefaultBranch: repo.DefaultBranch,
			Repository: repo.Slug,
		},
		Name: strings.TrimSpace(req.Name), Mode: mode, Directory: req.Directory, IssueRef: req.IssueRef, BeadsIssue: req.IssueRef, Prompt: req.Prompt, Model: req.Model, Effort: req.Effort, PermissionMode: permission,
		ResumeProviderSessionID: req.ResumeProviderSessionID, CoordinatorLaneID: req.CoordinatorLaneID,
		RequestedAt: m.routes.Store().Now().UnixMilli(), AddDirs: req.AddDirs, CodexConfig: req.CodexConfig,
		Folder: folders.folder, Folders: folders.folders,
	}
	// An older atcd ignores the field, and a newer one takes it absent as off (worker-protocol.md, "Desired state").
	// Desired state replaces it with the project's setting at the time it is built.
	item.TrustOwnDirs = project.TrustOwnWorktrees
	// A Beads project's launch gets BEADS_ACTOR (terminal.md, "Environment"); atcd reads the field from release A5.
	if project.TrackerKind == protocol.TrackerBeads || protocol.APITracker(project.TrackerKind) {
		item.TrackerKind = project.TrackerKind
	}
	if req.CoordinatorScope && len(req.AddDirs) > 0 {
		item.AddDirRoots, err = m.coordinatorRoots(ctx, machine, project)
		if err != nil {
			return protocol.LaunchItem{}, err
		}
	}
	item.ExpiresAt = item.RequestedAt + store.DefaultLaunchTTL.Milliseconds()
	if mode == protocol.ModeWorktree {
		root, why, err := m.routes.Store().ResolveWorktreeRoot(ctx, machine)
		if err != nil {
			return protocol.LaunchItem{}, err
		}
		if root == "" {
			return protocol.LaunchItem{}, protocol.Invalid("%s has no worktree root to place a worktree in: %s", machine.Name, why)
		}
		branch := req.Branch
		switch {
		case branch != "":
		case req.IssueRef != "":
			branch = trackers[project.TrackerKind].branch(req.IssueRef)
		default:
			branch = "lab/" + strings.ToLower(laneID)
		}
		item.Worktree = &protocol.WorktreeSpec{
			Path:   path.Join(root, project.Slug, repo.Slug, laneID),
			Branch: branch, BaseRef: "origin/" + repo.DefaultBranch,
		}
	}
	return item, item.Validate()
}

// WorktreePath is where a lane's worktree of a repository lives below the default worktree root of a machine
// (terminal.md, "Worktrees"): <home>/development/.worktrees/<project slug>/<repository slug>/<lane id>. A launch
// places it below the machine's own root (store.MachineWorktreeRoot).
func WorktreePath(home, projectSlug, repositorySlug, laneID string) string {
	return path.Join(protocol.WorktreeRoot(home), projectSlug, repositorySlug, laneID)
}

// repository finds the repository of the project a launch names, by ID or slug, or the project's home repository
// when it names none.
func (m *Module) repository(ctx context.Context, project store.Project, idOrSlug string) (store.Repository, error) {
	st := m.routes.Store()
	var repo store.Repository
	var err error
	if idOrSlug == "" {
		repo, err = st.HomeRepository(ctx, project)
		if errors.Is(err, store.ErrNotFound) {
			return repo, protocol.Invalid("the project %s has no repository to launch in yet", project.Slug)
		}
		return repo, err
	}
	repo, err = st.FindRepository(ctx, project.ID, idOrSlug)
	if errors.Is(err, store.ErrNotFound) {
		return repo, protocol.NewError(protocol.CodeNotFound, "the project %s has no repository %s", project.Slug, idOrSlug)
	}
	return repo, err
}

// WorkerPrompt is the opening prompt of a new launch: for a worker, the project's worker prompt (the owner's
// instructions for every worker of the project) before the prompt the launch gives, with a blank line between them;
// for a coordinator, or in a project with no worker prompt, the prompt as given. A relaunch repeats the prompt of
// its last generation, which holds the worker prompt already.
func WorkerPrompt(project store.Project, role, prompt string) string {
	return workerPrompt(project, role, nil, prompt)
}

// workerPrompt is WorkerPrompt with the stream block of a worker's stream between the project's worker prompt and the
// launch's prompt (coordinators.md, "Opening prompts").
func workerPrompt(project store.Project, role string, stream *store.Stream, prompt string) string {
	instructions := strings.TrimSpace(project.WorkerPrompt)
	if block := StreamBlock(project, stream); block != "" && cmpOr(role, protocol.RoleWorker) == protocol.RoleWorker {
		instructions = strings.TrimSpace(instructions + "\n\n" + block)
	}
	switch {
	case instructions == "" || cmpOr(role, protocol.RoleWorker) != protocol.RoleWorker:
		return prompt
	case strings.TrimSpace(prompt) == "":
		return instructions
	}
	return instructions + "\n\n" + prompt
}

// checkLaunchText refuses a request with a field that is too long or has the wrong shape. The prompt is text of the
// owner's, and the other fields end up on command lines and in git, so each has a shape.
func checkLaunchText(req LaunchRequest) error {
	if name := strings.TrimSpace(req.Name); name != "" {
		if err := protocol.ValidSessionName(name); err != nil {
			return protocol.Invalid("%s", err)
		}
	}
	switch {
	case len(req.Prompt) > MaxPromptBytes:
		return protocol.Invalid("the prompt is longer than %d bytes", MaxPromptBytes)
	case strings.ContainsRune(req.Prompt, 0):
		return protocol.Invalid("the prompt holds a null character")
	case req.Branch != "" && (!branchPattern.MatchString(req.Branch) || strings.Contains(req.Branch, "..")):
		return protocol.Invalid("branch is not a branch name the console passes on")
	case len(req.Model) > maxTextField || strings.ContainsFunc(req.Model, unicode.IsControl) || strings.HasPrefix(req.Model, "-"):
		return protocol.Invalid("model is a model name")
	case len(req.ResumeProviderSessionID) > 256 || strings.ContainsFunc(req.ResumeProviderSessionID, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) || strings.HasPrefix(req.ResumeProviderSessionID, "-"):
		return protocol.Invalid("resume_provider_session_id is a provider session ID")
	case req.CoordinatorLaneID != "" && !protocol.ValidULID(req.CoordinatorLaneID):
		return protocol.Invalid("coordinator_lane_id is a ULID")
	}
	return nil
}

func branchOf(item protocol.LaunchItem) string {
	if item.Worktree != nil {
		return item.Worktree.Branch
	}
	return ""
}

func cmpOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// postLaunch is `POST /v1/launches`: the owner starts a managed session. It answers 201 with the session's identity
// for a launch it accepted, and 200 for a repeat of one it accepted before.
func (m *Module) postLaunch(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var body struct {
		LaunchRequest
		// Override launches over the machine's safeties that a first request was refused for (terminal.md, "Owner
		// override").
		Override bool `json:"override"`
	}
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	req := body.LaunchRequest
	req.Safety = OwnerSafety(body.Override)
	if _, err := protocol.QueueTTL(req.Queue, req.TTL); err != nil {
		return protocol.Invalid("%s", err)
	}
	if req.Queue {
		if body.Override {
			return protocol.Invalid("queue and override cannot be combined")
		}
		if m.queueLaunch == nil {
			return protocol.Invalid("launch queue is unavailable")
		}
		reply, err := m.queueLaunch(r.Context(), req, store.OwnerActor(owner.Login))
		if err != nil {
			return err
		}
		status := http.StatusCreated
		if reply.Queued {
			status = http.StatusAccepted
		} else if !reply.Created {
			status = http.StatusOK
		}
		protocol.WriteJSON(w, status, reply)
		return nil
	}
	launched, err := m.Launch(r.Context(), req, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	status := http.StatusOK
	if launched.Created {
		status = http.StatusCreated
	}
	s := launched.Session
	protocol.WriteJSON(w, status, map[string]any{
		"lane_id": s.LaneID, "handle": s.Handle, "launch_id": deref(s.LaunchID), "machine_id": s.MachineID, "state": s.State,
		"generation": s.Generation, "expires_at": deref(s.LaunchExpiresAt), "created": launched.Created,
	})
	return nil
}

// launchCheck uses only transaction queries for capacity and policy reads.
func (m *Module) launchCheck(safety Safety, coordinator bool) func(context.Context, *store.Queries, *store.LaunchRequest) error {
	return func(ctx context.Context, q *store.Queries, r *store.LaunchRequest) error {
		machine, err := q.GetMachine(ctx, r.MachineID)
		if err != nil {
			return err
		}
		project, err := q.GetProject(ctx, r.ProjectID)
		if err != nil {
			return err
		}
		blocks, err := m.guardWith(ctx, q, safety, machine, project, r.Role)
		if err != nil {
			return err
		}
		if m.launchLimits != nil {
			if err := m.launchLimits(ctx, q, project, machine, r.Role, r.Provider, r.IssueRef, r.StreamID, r.Lead, coordinator); err != nil {
				return err
			}
		}
		r.Override, r.Overridden = len(blocks) > 0, blocks
		var spec storedSpec
		if err := json.Unmarshal(r.Spec, &spec); err != nil {
			return err
		}
		spec.OwnerOverride = r.Override
		r.Spec, err = json.Marshal(spec)
		return err
	}
}
