package coordinators

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/template"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

//go:embed brief/core.tmpl
var coreTemplate string

//go:embed brief/role_core.tmpl
var roleCoreTemplate string

//go:embed brief/tracker_*.tmpl brief/memory_*.tmpl
var fragments embed.FS

// briefTool is a tracker or a memory as the brief reads it; Layout is a files tracker's layout (files or table), and
// Root the root its reference is relative to, as text ("the folder notes"), empty for the home repository.
type briefTool struct {
	Kind, Ref, Layout, Root, Project, ProjectOwner, ProjectNumber, URL, Board, Scope, Projects, ProjectNames string
	AssignedToMe, WorkSnapshot                                                                               bool
}

func executeBrief(source string, d briefData) (string, error) {
	if source == "" {
		source = coreTemplate
	}
	if d.Address == "" {
		d.Address = protocol.AddressCoordinator + d.Slug
	}
	var tools []string
	if d.Tracker.Kind == "beads" {
		tools = append(tools, "bd")
	}
	if d.Tracker.Kind == protocol.TrackerGitHub {
		tools = append(tools, "gh")
	}
	if d.Tracker.Kind == protocol.TrackerGitLab {
		tools = append(tools, "your GitLab tools")
	}
	if d.Memory.Kind == "engram" {
		tools = append(tools, "Engram")
	}
	d.DirectTools = strings.Join(tools, " and ")
	tmpl, err := template.New("brief").ParseFS(fragments, "brief/tracker_"+d.Tracker.Kind+".tmpl", "brief/memory_"+d.Memory.Kind+".tmpl")
	if err == nil {
		tmpl, err = tmpl.Parse(source)
	}
	var b strings.Builder
	if err == nil {
		err = tmpl.Execute(&b, d)
	}
	if err != nil {
		return "", protocol.Invalid("brief_template: %s", err)
	}
	return b.String(), nil
}

// briefData is what the template reads.
type briefData struct {
	Name, Slug, Machine, Home, DefaultBranch, Goal, DirectTools, MemoryFloor              string
	Autonomy, AutonomyText, MergePolicy, ReviewPolicy, MergeText, CycleReview, CycleMerge string
	Machines, MachineCaps, CWD, Branch                                                    string
	Repositories                                                                          []briefRepository
	Folders                                                                               []briefFolder
	Generation, MaxWorkers, LaunchesPerHour, Ceiling                                      int
	// BudgetGuard says the project's budget guard is on, with its thresholds SoftPct and HardPct: it then takes the
	// ceiling's place (coordinators.md, "Budget guard").
	BudgetGuard         bool
	SoftPct, HardPct    int
	Tracker, Memory     briefTool
	Supervised, Adopted bool
	// AutoPlacement is the auto_placement setting: the work cycle launches with machine auto (coordinators.md,
	// "Automatic placement").
	AutoPlacement bool
	// ReuseBelowTokens and CompactAboveTokens are the project's reuse_below_tokens and coordinator_compact_above_tokens
	// (coordinators.md, "Rules in the coordinator brief"); 0 is off.
	ReuseBelowTokens, CompactAboveTokens int64
	// Roles are the project's roles, for the coordinator's Roles section, and Reviewer the reviewer role's address,
	// empty without one (roles.md, "The brief"). Role is the role a role brief is for.
	Roles    []briefRoleEntry
	Reviewer string
	Role     briefRole
	// Streams are the project's streams, for the coordinator's Streams section, in their order (data-model.md,
	// "Workstreams"); empty in a role's brief and in a project without streams.
	Streams []briefStream
	// Tiers is the project's tiers and order of work (coordinators.md, "Tiers").
	Tiers briefTiers
	// ReviewSizing is the project's review_sizing (coordinators.md, "Review sizing"): step 6 and the reviewer's brief
	// gain its rules.
	ReviewSizing bool
	// Escalation is the project's rule for a failed attempt (coordinators.md, "Escalation").
	Escalation briefEscalation
	// Stream is the stream a stream coordinator's brief is for, nil in every other brief; Address is the address that
	// reaches the coordinator the brief is for, coordinator:<project> or coordinator:<project>/<stream> (slice W3b of
	// proposal 0012). StreamsOwnPaths says a stream owns paths, for the reviewer's rule.
	Stream          *briefStream
	Address         string
	StreamsOwnPaths bool
	// Leads are the project's lead settings, set only when one of its streams has the lead on_demand (coordinators.md,
	// "Leads").
	Leads *briefLeads
}

// briefLeads are what the coordinator's brief says of on-demand leads: whether the owner allows them, how deep they go
// and how many may run.
type briefLeads struct {
	Allowed                  bool
	Depth, Max, MaxPerStream int
}

// briefRoleEntry is one role of the project as the coordinator's brief lists it.
type briefRoleEntry struct {
	Slug, Name, Description, Address, Lifecycle, Provider, Model string
	MachineChooses                                               bool
	CoordinatorMayStart, CoordinatorChooses, Reviews             bool
	// boundToModel is a role bound to its own model and effort, which review sizing leaves as they are.
	boundToModel bool
}

// briefStream is one stream of the project as the coordinator's brief lists it. ScopeName is the tracker project's name
// when the console knows it, Notes the notes file as "<path> in <root>", and MaxWorkers nil without a cap of its own.
type briefStream struct {
	Slug, Name, ScopeKind, ScopeRef, ScopeName, Notes, Lead, Address string
	// Earlier is the labels of the label streams before it, for a label stream coordinator's scope.
	Earlier    string
	Paths      []string
	MaxWorkers *int
}

// briefRole is the role a role brief is for: who it is, where it runs, and to whom it answers.
type briefRole struct {
	Slug, Name, Description, Address, Instructions, Lifecycle string
	HomeKind, Home, Mode, Path, AnswersTo                     string
	Reviews                                                   bool
}

// briefPlace is where the coordinator a brief is for runs. A coordinator the console launches runs on the project's
// coordinator machine, in the checkout of the home repository; a session the owner adopted runs where it already
// runs, on any machine and in any directory.
type briefPlace struct {
	// machine is the machine whose checkout paths the brief lists; zero when the console does not know it.
	machine store.Machine
	// machineName names it, or names the machine the console would launch on when it is not enrolled.
	machineName string
	generation  int
	adopted     bool
	cwd, branch string
}

// launchPlace is where the console launches the project's coordinator: its coordinator machine, the default
// coordinator machine, or the only live machine; with none, the brief says that none is set. It reads through q, so
// a brief rendered inside a transaction sees the project and machines of that transaction.
func launchPlace(ctx context.Context, q *store.Queries, p store.Project, generation int) (briefPlace, error) {
	place := briefPlace{machineName: "(no coordinator machine set)", generation: generation}
	machine, err := coordinatorMachine(ctx, q, p)
	if err == nil {
		place.machine, place.machineName = machine, machine.Name
		return place, nil
	}
	var refused *protocol.Error
	if !errors.As(err, &refused) {
		return place, err
	}
	return place, nil
}

// sessionPlace is where a session the owner adopts runs.
func (m *Module) sessionPlace(ctx context.Context, s store.Session) (briefPlace, error) {
	machine, err := m.st.GetMachine(ctx, s.MachineID)
	if err != nil {
		return briefPlace{}, err
	}
	return briefPlace{
		machine: machine, machineName: machine.Name, generation: s.Generation, adopted: true,
		cwd: deref(s.CWD), branch: deref(s.Branch),
	}, nil
}

// briefRepository is one repository of the project as the brief lists it, with its checkout path on the
// coordinator's machine.
type briefRepository struct {
	Slug, Name, RepoURL, DefaultBranch, Path string
	Home                                     bool
}

// briefFolder is one folder of the project as the brief lists it (folders.md, "The brief"): its path on the
// coordinator's machine, or the machines where it has one. Description has each line after the first indented under
// its folder.
type briefFolder struct {
	Slug, Name, Purpose, Description, Path, Elsewhere, Access, Manager string
	Writable, GitPush                                                  bool
}

// briefFolders lists the project's folders by slug, with their paths on the machine the session runs on, whether a
// session of the role (its ID; empty for the coordinator) may write each, and each one's manager by address.
func briefFolders(ctx context.Context, q *store.Queries, p store.Project, machine store.Machine, names map[string]string, roleID string, roles []store.Role) ([]briefFolder, error) {
	folders, err := q.ListFolders(ctx, p.ID)
	if err != nil || len(folders) == 0 {
		return nil, err
	}
	managers := map[string]string{}
	for _, r := range roles {
		managers[r.ID] = protocol.RoleAddress(r.Slug, p.Slug)
	}
	ids := make([]string, 0, len(folders))
	for _, f := range folders {
		ids = append(ids, f.ID)
	}
	paths, err := q.ListFolderPaths(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]briefFolder, 0, len(folders))
	for _, f := range folders {
		b := briefFolder{
			Slug: f.Slug, Name: f.Name, Purpose: f.Purpose, Access: f.Access, Writable: f.WritableBy(roleID), GitPush: f.GitPush,
			Manager:     managers[deref(f.ManagerRoleID)],
			Description: strings.ReplaceAll(strings.TrimSpace(f.Description), "\n", "\n    "),
		}
		var elsewhere []string
		for _, path := range paths {
			switch {
			case path.FolderID != f.ID:
			case machine.ID != "" && path.MachineID == machine.ID:
				b.Path = path.Path
			case names[path.MachineID] != "":
				elsewhere = append(elsewhere, names[path.MachineID])
			}
		}
		slices.Sort(elsewhere)
		b.Elsewhere = strings.Join(elsewhere, ", ")
		if b.Elsewhere == "" {
			b.Elsewhere = "no machine yet"
		}
		out = append(out, b)
	}
	return out, nil
}

// trackerRoot is the text of a files tracker's root for the brief: empty for the home repository, else the folder or
// repository its config names.
func trackerRoot(t briefTool, config json.RawMessage, folders []briefFolder) string {
	if t.Kind != protocol.TrackerFiles {
		return ""
	}
	c, err := protocol.ParseTrackerConfig(t.Kind, config)
	if err != nil || c.Root == "" {
		return ""
	}
	if slices.ContainsFunc(folders, func(f briefFolder) bool { return f.Slug == c.Root }) {
		return "the folder " + c.Root
	}
	return "the repository " + c.Root
}

// briefRepositories lists the project's repositories, the home one first, with their checkout paths on the machine
// the coordinator runs on (none when the machine is zero), and returns the home one's slug and default branch.
func briefRepositories(ctx context.Context, q *store.Queries, p store.Project, machine store.Machine) (repos []briefRepository, home, branch string, err error) {
	list, err := q.ListRepositories(ctx, p.ID)
	if err != nil {
		return nil, "", "", err
	}
	homeRepo, err := q.HomeRepository(ctx, p)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, "", "", err
	}
	for _, r := range list {
		path := "a path the console does not know yet"
		if machine.ID != "" {
			found, ok, err := q.RepositoryCheckoutPath(ctx, r, machine.ID, machine.Home())
			if err != nil {
				return nil, "", "", err
			}
			if ok {
				path = found
			}
		}
		b := briefRepository{Slug: r.Slug, Name: r.Name, RepoURL: r.RepoURL, DefaultBranch: r.DefaultBranch, Path: path, Home: r.ID == homeRepo.ID}
		if b.Home {
			repos = append([]briefRepository{b}, repos...)
			home, branch = r.Slug, r.DefaultBranch
		} else {
			repos = append(repos, b)
		}
	}
	return repos, home, branch, nil
}

// brief renders the coordinator brief of a project for a generation of a coordinator the console launches.
func (m *Module) brief(ctx context.Context, p store.Project, generation int) (string, error) {
	return m.renderBrief(ctx, m.st.Queries, p, briefPlace{generation: generation})
}

// openingPrompt is what a new coordinator of the project gets when the owner gives no prompt: the project's
// coordinator prompt, or the coordinator brief when the owner saved none.
func (m *Module) openingPrompt(ctx context.Context, p store.Project, generation int) (string, error) {
	if own := strings.TrimSpace(p.CoordinatorPrompt); own != "" {
		return own, nil
	}
	return m.brief(ctx, p, generation)
}

// adoptedBrief renders the coordinator brief of a project for a session the owner makes its coordinator, from where
// the session runs.
func (m *Module) adoptedBrief(ctx context.Context, p store.Project, s store.Session) (string, error) {
	place, err := m.sessionPlace(ctx, s)
	if err != nil {
		return "", err
	}
	return m.renderBrief(ctx, m.st.Queries, p, place)
}

// renderBrief renders the coordinator brief of a project for a coordinator that runs at place.
func (m *Module) renderBrief(ctx context.Context, q *store.Queries, p store.Project, place briefPlace) (string, error) {
	if !place.adopted {
		var err error
		if place, err = launchPlace(ctx, q, p, place.generation); err != nil {
			return "", err
		}
	}
	d, err := briefDataFor(ctx, q, p, place, "")
	if err != nil {
		return "", err
	}
	m.nameLinearProjects(p, &d.Tracker)
	m.nameStreamScopes(p, d.Streams)
	return executeBrief(p.BriefTemplate, d)
}

// briefDataFor is what a brief of the project reads, for a session that runs at place: the coordinator's (roleID
// empty) or a role's, which sees the folders it may write.
func briefDataFor(ctx context.Context, q *store.Queries, p store.Project, place briefPlace, roleID string) (briefData, error) {
	live, err := q.ListMachines(ctx, false)
	if err != nil {
		return briefData{}, err
	}
	names := make(map[string]string, len(live))
	for _, machine := range live {
		names[machine.ID] = machine.Name
	}
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return briefData{}, err
	}
	var allowed []string
	for _, id := range p.AllowedMachineIDs {
		if names[id] != "" {
			allowed = append(allowed, names[id])
		}
	}
	slices.Sort(allowed)
	machines := strings.Join(allowed, ", ")
	if machines == "" {
		machines = "none yet; ask the owner which machines this project may use"
	}
	repos, home, branch, err := briefRepositories(ctx, q, p, place.machine)
	if err != nil {
		return briefData{}, err
	}
	if home == "" {
		home, branch = "(none yet)", "main"
	}
	roles, err := q.ListRoles(ctx, p.ID)
	if err != nil {
		return briefData{}, err
	}
	folders, err := briefFolders(ctx, q, p, place.machine, names, roleID, roles)
	if err != nil {
		return briefData{}, err
	}
	tracker := trackerOf(p)
	tracker.Root = trackerRoot(tracker, p.TrackerConfig, folders)
	guard := p.EconomySettings().BudgetGuard
	d := briefData{
		Name: p.Name, Slug: p.Slug, Machine: place.machineName, Home: home, DefaultBranch: branch, Goal: strings.TrimSpace(p.CoordinatorBrief),
		Repositories: repos, Folders: folders, Tracker: tracker, Memory: briefTool{Kind: p.MemoryKind, Ref: deref(p.MemoryRef)}, Autonomy: p.Autonomy,
		MergePolicy: p.MergePolicy, ReviewPolicy: p.ReviewPolicy, Machines: machines, MachineCaps: machineCapsText(live, settings), Generation: place.generation,
		MaxWorkers: p.MaxWorkers, LaunchesPerHour: p.LaunchesPerHour, Ceiling: p.SubscriptionCeilingPct,
		BudgetGuard: guard.Enabled, SoftPct: guard.SoftPct, HardPct: guard.HardPct,
		MemoryFloor: formatGiB(settings.MemoryFloorBytes), Supervised: p.Autonomy == store.AutonomySupervised,
		Adopted: place.adopted, CWD: place.cwd, Branch: place.branch, AutoPlacement: settings.AutoPlacement, Tiers: briefTiersOf(p, roles), Escalation: briefEscalationOf(p),
		ReviewSizing:     p.EconomySettings().ReviewSizing,
		ReuseBelowTokens: p.EconomySettings().ReuseBelowTokens, CompactAboveTokens: p.EconomySettings().CoordinatorCompactAboveTokens,
	}
	for _, r := range roles {
		entry := briefRoleEntry{
			Slug: r.Slug, Name: r.Name, Description: r.Description, Address: protocol.RoleAddress(r.Slug, p.Slug),
			MachineChooses: r.MachineChoice == "choose", Lifecycle: r.Lifecycle, Provider: r.Provider, Model: r.Model, CoordinatorChooses: r.CoordinatorChooses, CoordinatorMayStart: r.CoordinatorMayStart, Reviews: r.Reviews,
			boundToModel: !r.CoordinatorChooses && r.Tier == "",
		}
		d.Roles = append(d.Roles, entry)
		if r.Reviews {
			d.Reviewer = entry.Address
		}
	}
	if d.Streams, err = briefStreams(ctx, q, p); err != nil {
		return briefData{}, err
	}
	for _, s := range d.Streams {
		if s.Lead == protocol.StreamLeadOnDemand {
			d.Leads = &briefLeads{Allowed: p.LeadsAllowed, Depth: p.LeadDepth, Max: p.MaxLeads, MaxPerStream: p.MaxLeadsPerStream}
			break
		}
	}
	for _, s := range d.Streams {
		d.StreamsOwnPaths = d.StreamsOwnPaths || len(s.Paths) > 0
	}
	d.Address = protocol.AddressCoordinator + p.Slug
	switch p.Autonomy {
	case store.AutonomySupervised:
		d.AutonomyText = "Each atc_launch becomes an approval request that waits for the owner on the Approvals page; it proceeds when the owner approves it, and expires after 2 hours."
	case store.AutonomyAutonomous:
		d.AutonomyText = "Your launches proceed within the limits below."
	default:
		d.AutonomyText = "Only the owner launches; your atc_launch calls are refused."
	}
	setReviewPolicy(&d)

	return d, nil
}

// setReviewPolicy describes review selection separately from the repository's merge tools.
func setReviewPolicy(d *briefData) {
	policy := d.ReviewPolicy
	if d.MergePolicy != store.MergeCoordinatorAfterReview || policy == "" {
		policy = store.ReviewOtherProvider
	}
	requirement := "a worker of the other provider"
	d.CycleReview = "Ask a worker of the other provider to review: Claude implements and Codex reviews, or the reverse."
	reviewerStep := ""
	reviewerChooses := false
	for _, role := range d.Roles {
		if !role.Reviews {
			continue
		}
		reviewerChooses = role.CoordinatorChooses
		switch {
		case role.Lifecycle == "standing":
			reviewerStep = "Ask the standing reviewer role (" + d.Reviewer + ") by message for this review."
		case !role.CoordinatorMayStart:
			reviewerStep = "Ask the owner to launch the reviewer role (" + d.Reviewer + ") with for_lane set to the worker whose work it reviews."
		default:
			reviewerStep = "Launch the reviewer: use atc_launch with role " + role.Slug + " and for_lane set to the worker whose work it reviews."
		}
		break
	}
	switch {
	case policy == store.ReviewReviewerRole && d.Reviewer != "":
		requirement = "a session of the reviewer role (" + d.Reviewer + "), using the role's configured provider and model"
		d.CycleReview = reviewerStep + " Use the role's configured provider and model, following its existing launch rules. A different provider is not required."
		if reviewerChooses {
			requirement = "a session of the reviewer role (" + d.Reviewer + "), with provider and model you choose for this launch"
			d.CycleReview = reviewerStep + " Choose provider and model for this launch, following the role's existing launch rules. A different provider is not required."
		}
	case policy == store.ReviewCoordinatorChooses || policy == store.ReviewReviewerRole:
		requirement = "a separate reviewer whose provider and model you choose for each review"
		d.CycleReview = "Choose the reviewer's provider and model for this review, and launch a separate reviewing worker with those choices. The same provider as the author is allowed."
	case d.Reviewer != "":
		requirement = "a session of the reviewer role (" + d.Reviewer + ") of the other provider"
		d.CycleReview = reviewerStep + " It must review as the other provider, following the role's existing launch rules."
	}
	d.CycleReview += " Name the pull request or, when the project lands without pull requests, the branch and range (base..head) in the repository in its opening prompt. Never use the session that wrote the work. Tell the reviewer to answer " + cmpOr(d.Address, protocol.AddressCoordinator+d.Slug) + " in the same thread with [review approve] <branch>@<sha> or [review changes] <branch>@<sha>, naming the exact reviewed head commit."
	if d.ReviewSizing {
		d.CycleReview += " " + reviewSizingText(reviewerTierText(d, policy))
	}
	if d.MergePolicy == store.MergeCoordinatorAfterReview {
		d.MergeText = "You may merge only after an approving review from " + requirement + ", with green CI where the repository has it. Never use the session that wrote the work. Check the approving review on the pull request itself or, without a pull request, the reviewer's [review approve] <branch>@<sha> answer in the thread of your message."
		d.CycleMerge = "Once you have checked the reviewer's approval on the pull request or, without one, its [review approve] <branch>@<sha> answer in the thread of your message, and CI is green where the repository has it, verify the sender is the assigned reviewer and the head still matches the approved SHA, then merge and tell the owner. Without a pull request, fast-forward the default branch to the approved SHA; if it cannot fast-forward, request a new review."
	} else {
		d.MergeText = "The owner merges every reviewed target; you never merge."
		d.CycleMerge = "Report the reviewed target to the owner, who merges it."
	}
}

// reviewSizingText is the end of work cycle step 6 with review_sizing on (coordinators.md, "Review sizing"): CI first,
// the reviewer's tier, and a fix round's range.
func reviewSizingText(tier string) string {
	text := "Ask for a review only once CI is green on the head you name, where the repository has it: a red build goes back to its author first."
	if tier != "" {
		text += " " + tier
	}
	return text + " After [review changes], once the author has pushed the fix, have the next review cover only the fix's range (old_head..new_head, from the head the last review named to the new head) and say it is a fix round, unless the fix touched files the first review did not see, or old_head is not an ancestor of new_head (the branch was rebased or force-pushed); then name the whole range again."
}

// reviewerTierText says at what tier the review step's reviewer runs with review_sizing on: a reviewer role launched
// for_lane takes the work's tier unless it binds its own model, a reviewing worker is launched at it, and a standing
// reviewer, asked by message, is launched by nobody.
func reviewerTierText(d *briefData, policy string) string {
	worker := "Launch the reviewing worker at the tier of the work it reviews."
	if policy == store.ReviewCoordinatorChooses || d.Reviewer == "" {
		return worker
	}
	for _, role := range d.Roles {
		switch {
		case !role.Reviews:
			continue
		case role.Lifecycle == "standing":
			return ""
		case role.boundToModel:
			return "The reviewer role binds its own model and effort, so it reviews at them whatever the work's tier."
		default:
			return "It runs at the tier of the work it reviews (the for_lane worker's), unless the launch names another tier, or a model without a tier."
		}
	}
	return worker
}

// roleBrief renders the brief of a session of a role that runs on the machine (roles.md, "The brief"): role_core.tmpl
// with the project's tracker and memory fragments. A project's brief_template replaces the coordinator's core only.
func (m *Module) roleBrief(ctx context.Context, q *store.Queries, p store.Project, r store.Role, machine store.Machine, generation int) (string, error) {
	place := briefPlace{machine: machine, machineName: machine.Name, generation: generation}
	d, err := briefDataFor(ctx, q, p, place, r.ID)
	if err != nil {
		return "", err
	}
	m.nameLinearProjects(p, &d.Tracker)
	answersTo := protocol.AddressCoordinator + p.Slug
	if p.Autonomy == store.AutonomyManual {
		answersTo = protocol.AddressOwner
	}
	d.Role = briefRole{
		Slug: r.Slug, Name: r.Name, Description: r.Description, Address: protocol.RoleAddress(r.Slug, p.Slug),
		Instructions: strings.TrimSpace(r.Instructions), Lifecycle: r.Lifecycle, HomeKind: r.HomeKind, Mode: r.Mode,
		AnswersTo: answersTo, Reviews: r.Reviews,
	}
	switch r.HomeKind {
	case protocol.HomeFolder:
		f, err := q.GetFolder(ctx, r.HomeID)
		if err != nil {
			return "", err
		}
		d.Role.Home, d.Role.Path = f.Slug, "a path the console does not know on "+machine.Name
		for i, bf := range d.Folders {
			if bf.Slug == f.Slug {
				if bf.Path != "" {
					d.Role.Path = bf.Path
				}
				// Its home folder first.
				d.Folders = append(append([]briefFolder{bf}, d.Folders[:i]...), d.Folders[i+1:]...)
				break
			}
		}
	default:
		repo, err := q.GetRepository(ctx, r.HomeID)
		if err != nil {
			return "", err
		}
		d.Role.Home, d.Role.Path = repo.Slug, "a path the console does not know on "+machine.Name
		for _, br := range d.Repositories {
			if br.Slug == repo.Slug {
				d.Role.Path = br.Path
			}
		}
	}
	return executeBrief(roleCoreTemplate, d)
}

// machineCapsText lists the workers each machine takes, across every project: each live machine with a cap of its
// own as "<name> <cap>", highest first and then by name, followed by "any other <default_worker_cap>"
// (coordinators.md, "The brief").
func machineCapsText(machines []store.Machine, s store.Settings) string {
	own := make([]store.Machine, 0, len(machines))
	for _, machine := range machines {
		if machine.WorkerCap != nil && !machine.Revoked() {
			own = append(own, machine)
		}
	}
	slices.SortFunc(own, func(a, b store.Machine) int {
		if *a.WorkerCap != *b.WorkerCap {
			return *b.WorkerCap - *a.WorkerCap
		}
		return strings.Compare(a.Name, b.Name)
	})
	parts := make([]string, 0, len(own)+1)
	for _, machine := range own {
		parts = append(parts, fmt.Sprintf("%s %d", machine.Name, *machine.WorkerCap))
	}
	parts = append(parts, fmt.Sprintf("any other %d", s.DefaultWorkerCap))
	return strings.Join(parts, ", ")
}

// trackerOf is the project's tracker as the brief reads it.
func trackerOf(p store.Project) briefTool {
	t := briefTool{Kind: p.TrackerKind, Ref: deref(p.TrackerRef)}
	if p.TrackerKind == protocol.TrackerGitHub {
		if config, err := protocol.ParseTrackerConfig(p.TrackerKind, p.TrackerConfig); err == nil {
			t.Project = config.Project
		}
		if strings.Contains(t.Ref, "/projects/") {
			t.Project = t.Ref
		}
		if parts := strings.Split(t.Project, "/"); len(parts) == 4 {
			t.ProjectOwner, t.ProjectNumber = parts[1], parts[3]
		}
	}
	if p.TrackerKind == protocol.TrackerLinear {
		if config, err := protocol.ParseTrackerConfig(p.TrackerKind, p.TrackerConfig); err == nil {
			t.Scope, t.Projects, t.AssignedToMe = config.Scope, strings.Join(config.Projects, ", "), config.AssignedToMe
			t.Project = config.Project
		}
	}
	if p.TrackerKind == protocol.TrackerGitLab {
		t.URL = protocol.GitLabAPIBase
		if config, err := protocol.ParseTrackerConfig(p.TrackerKind, p.TrackerConfig); err == nil {
			t.Board = config.Board
			if config.URL != "" {
				t.URL = config.URL
			}
		}
	}
	if p.TrackerKind == protocol.TrackerFiles {
		t.Layout = protocol.LayoutFiles
		if config, err := protocol.ParseTrackerConfig(p.TrackerKind, p.TrackerConfig); err == nil && config.TableLayout() {
			t.Layout = protocol.LayoutTable
		}
	}
	return t
}
