package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// hosts is what atc_hosts shows: every live machine with its state, memory, sessions and workers, and each
// provider's CLI and subscription windows on the machine's login (coordinators.md, "Tools").
func (m *Module) hosts(ctx context.Context) (protocol.Hosts, error) {
	out := protocol.Hosts{Hosts: []protocol.Host{}}
	var err error
	if out.HandsOff, err = m.st.HandsOff(ctx); err != nil {
		return out, err
	}
	machines, err := m.st.ListMachines(ctx, false)
	if err != nil {
		return out, err
	}
	windows, err := m.st.CurrentProviderWindows(ctx)
	if err != nil {
		return out, err
	}
	settings, err := m.consoleSettings(ctx)
	if err != nil {
		return out, err
	}
	subscriptions, err := m.st.MachineSubscriptions(ctx)
	if err != nil {
		return out, err
	}
	now := m.nowMs()
	for _, machine := range machines {
		h := protocol.Host{
			ID: machine.ID, Name: machine.Name, Status: "unreachable", CapacityAvailable: machine.CapacityAvailable,
			AllowWorkers: machine.AllowWorkers, WorkerCap: store.EffectiveWorkerCap(machine, settings), Providers: []protocol.HostCLI{},
		}
		if machine.Reachable {
			h.Status = "reachable"
		}
		var clis []protocol.ProviderInfo
		if r := report(machine); r != nil {
			h.MemoryPressure, h.MemoryAvailableBytes = r.Machine.MemoryPressure, r.Machine.MemoryAvailableBytes
			h.Load1, h.Cores, clis = r.Machine.Load1, r.Machine.Cores, r.Providers
			h.Worktrees = r.Worktrees
		}
		if len(clis) == 0 {
			clis = manifestProviders(machine.Manifest)
		}
		for _, cli := range clis {
			subID, subName := "", "Unattributed"
			for _, sub := range subscriptions {
				if sub.MachineID == machine.ID && sub.Provider == cli.Provider {
					if sub.SubscriptionID != nil {
						subID = *sub.SubscriptionID
					}
					if sub.Name != nil {
						subName = *sub.Name
					}
				}
			}
			h.Providers = append(h.Providers, protocol.HostCLI{
				SubscriptionID: subID, SubscriptionName: subName, Provider: cli.Provider, Present: cli.Present, Version: protocol.CLIVersion(cli.Version), SignIn: cli.SignIn,
				Windows: hostWindows(windows, machine.ID, cli.Provider, now),
			})
		}
		if h.LiveSessions, err = m.st.CountSessions(ctx, store.SessionFilter{MachineID: machine.ID, Live: true}); err != nil {
			return out, err
		}
		if h.Workers, err = m.liveWorkers(ctx, store.SessionFilter{MachineID: machine.ID}); err != nil {
			return out, err
		}
		if h.CapCounted, err = m.st.CountSessions(ctx, store.SessionFilter{MachineID: machine.ID, CapCounted: true, Kind: store.KindManaged, Live: true}); err != nil {
			return out, err
		}
		if h.Blocked, err = m.machineBlocks(ctx, machine); err != nil {
			return out, err
		}
		if h.Blocked == nil {
			h.Blocked = []string{}
		}
		out.Hosts = append(out.Hosts, h)
	}
	fairShares(out.Hosts)
	return out, nil
}

// fairShares sets each host's fair share of the pool's cap-counted sessions, in proportion to its cap, and marks a
// host that runs at least one session more than its share (coordinators.md, "Automatic placement"). The pool is the
// reachable hosts marked for workers; the others have a share of 0.
func fairShares(hosts []protocol.Host) {
	sessions, caps := 0, 0
	inPool := func(h protocol.Host) bool { return h.Status == "reachable" && h.AllowWorkers }
	for _, h := range hosts {
		if inPool(h) {
			sessions, caps = sessions+h.CapCounted, caps+h.WorkerCap
		}
	}
	for i := range hosts {
		h := &hosts[i]
		h.FairShare, h.OverFairShare = 0, false
		if !inPool(*h) || caps == 0 {
			continue
		}
		h.FairShare = float64(sessions*h.WorkerCap) / float64(caps)
		h.OverFairShare = float64(h.CapCounted)-h.FairShare >= 1
	}
}

// manifestProviders is the providers of a session-open manifest, for a machine that has not reported yet.
func manifestProviders(raw json.RawMessage) []protocol.ProviderInfo {
	var manifest protocol.Manifest
	if len(raw) == 0 || json.Unmarshal(raw, &manifest) != nil {
		return nil
	}
	return manifest.Providers
}

// hostWindows is the newest reading of each window of a provider on a machine's subscription, whichever machine
// reported it (CurrentProviderWindows). A reading past its reset has no use: its used and headroom percentages are
// null.
func hostWindows(windows []store.ProviderWindow, machineID, provider string, now int64) []protocol.HostWindow {
	out := []protocol.HostWindow{}
	latest := map[string]store.ProviderWindow{}
	for _, w := range windows {
		if w.MachineID == machineID && w.Provider == provider {
			if prev, ok := latest[w.WindowName]; !ok || w.ObservedAt > prev.ObservedAt {
				latest[w.WindowName] = w
			}
		}
	}
	for _, w := range latest {
		if w.MachineID != machineID || w.Provider != provider {
			continue
		}
		hw := protocol.HostWindow{Window: w.WindowName, Freshness: w.Freshness(now), ResetsAt: deref(w.ResetsAt), ObservedAt: w.ObservedAt}
		if hw.Freshness != store.WindowExpired {
			used, headroom := w.UsedPct, 100-w.UsedPct
			hw.UsedPct, hw.HeadroomPct = &used, &headroom
			hw.EvenPct = w.EvenPctOf(now)
		}
		out = append(out, hw)
	}
	slices.SortFunc(out, func(a, b protocol.HostWindow) int {
		if a.Window < b.Window {
			return -1
		}
		if a.Window > b.Window {
			return 1
		}
		return 0
	})
	return out
}

// getHosts is the route atcd forwards atc_hosts to. Any caller may read it: it acts as no one.
func (m *Module) getHosts(w http.ResponseWriter, r *http.Request, _ store.Machine) error {
	hosts, err := m.hosts(r.Context())
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, hosts)
	return nil
}

// getOwnerHosts is `GET /v1/hosts`: the same view for the owner's browser.
func (m *Module) getOwnerHosts(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	hosts, err := m.hosts(r.Context())
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, hosts)
	return nil
}

// settings is what atc_project shows of a project: its settings, its limits and what it uses of them now.
func (m *Module) settings(ctx context.Context, p store.Project) (protocol.ProjectSettings, error) {
	names, err := m.machineNames(ctx)
	if err != nil {
		return protocol.ProjectSettings{}, err
	}
	consoleSettings, err := m.consoleSettings(ctx)
	if err != nil {
		return protocol.ProjectSettings{}, err
	}
	// Where a new coordinator would start when the project names no machine: the default coordinator machine, or
	// the only live machine; empty when there is none.
	defaultMachine := ""
	if machine, err := m.st.DefaultCoordinatorMachine(ctx); err == nil {
		defaultMachine = machine.Name
	} else if !errors.Is(err, store.ErrNotFound) {
		return protocol.ProjectSettings{}, err
	}
	// The model and effort a new coordinator starts with: the project's override, else the coordinator tier, whose
	// effort the machine it would start on drops when its atcd cannot apply one, as the start does.
	coordinatorModel, coordinatorEffort := coordinatorTier(p, deref(p.CoordinatorProvider))
	if deref(p.CoordinatorEffort) == "" {
		if machine, err := coordinatorMachine(ctx, m.st.Queries, p); err == nil {
			coordinatorEffort, _ = terminal.TierEffort(machine, coordinatorEffort, "")
		}
	}
	out := protocol.ProjectSettings{
		ID: p.ID, Slug: p.Slug, Name: p.Name, Repositories: []protocol.ProjectRepository{},
		TrackerKind: p.TrackerKind, TrackerRef: deref(p.TrackerRef), MemoryKind: p.MemoryKind, MemoryRef: deref(p.MemoryRef), Autonomy: p.Autonomy,
		Paused: p.Paused, MergePolicy: p.MergePolicy, ReviewPolicy: p.ReviewPolicy,
		Tiers: p.EconomySettings().Project(),
		Coordinator: protocol.ProjectCoordinator{
			Provider: deref(p.CoordinatorProvider), LaneID: deref(p.CoordinatorLaneID), Model: coordinatorModel, Effort: coordinatorEffort,
			Machine: defaultMachine, Address: protocol.AddressCoordinator + p.Slug,
		},
		Limits: protocol.ProjectLimits{
			MaxWorkers: p.MaxWorkers, Machines: []string{}, SubscriptionCeilingPct: p.SubscriptionCeilingPct,
			LaunchesPerHour: p.LaunchesPerHour, StopIdleWorkersAfterMinutes: p.StopIdleWorkersAfterMinutes, MemoryFloorBytes: consoleSettings.MemoryFloorBytes, WorkersPerMachine: map[string]int{},
			LeadsAllowed: p.LeadsAllowed, LeadDepth: p.LeadDepth, MaxLeads: p.MaxLeads, MaxLeadsPerStream: p.MaxLeadsPerStream,
		},
	}
	if p.CoordinatorMachineID != nil {
		out.Coordinator.Machine = names[*p.CoordinatorMachineID]
	}
	// The coordinator the project has, launched or adopted, says where it runs; the settings say where a new one would.
	current, err := m.currentCoordinator(ctx, p)
	if err != nil {
		return out, err
	}
	if current != nil {
		out.Coordinator.Provider, out.Coordinator.Machine = current.Provider, names[current.MachineID]
		// What it runs: what discovery reported, else what its launch asked for; empty, shown as unknown, when neither
		// names it (the CLI's default ran), never the tier's, which a coordinator launched before tiers did not take.
		item := lastOptionsItem(*current)
		out.Coordinator.Model = cmpOr(deref(current.Model), item.Model)
		out.Coordinator.Effort = cmpOr(deref(current.Effort), item.Effort)
	}
	// The names of earlier releases, kept until v0.3.0 for an earlier atc project (worker-protocol.md, "Issue
	// references across versions").
	if p.TrackerKind == "beads" {
		out.BeadsDatabase = out.TrackerRef
	}
	if p.MemoryKind == "engram" {
		out.EngramProject = out.MemoryRef
	}
	repos, _, _, err := briefRepositories(ctx, m.st.Queries, p, store.Machine{})
	if err != nil {
		return out, err
	}
	checkouts, err := m.checkoutsBySlug(ctx, p, names)
	if err != nil {
		return out, err
	}
	for _, r := range repos {
		if r.Home {
			out.RepoURL, out.DefaultBranch = r.RepoURL, r.DefaultBranch
		}
		pr := protocol.ProjectRepository{
			Slug: r.Slug, Name: r.Name, RepoURL: r.RepoURL, DefaultBranch: r.DefaultBranch, Home: r.Home,
			Checkouts: checkouts[r.Slug],
		}
		if pr.Checkouts == nil {
			pr.Checkouts = []protocol.ProjectCheckout{}
		}
		out.Repositories = append(out.Repositories, pr)
	}
	views, err := m.folderViews(ctx, []string{p.ID}, names)
	if err != nil {
		return out, err
	}
	out.Folders = []protocol.ProjectFolder{}
	for _, f := range views[p.ID] {
		pf := protocol.ProjectFolder{Slug: f.Slug, Name: f.Name, Purpose: f.Purpose, Description: f.Description, Access: f.Access,
			Attach: f.Attach, GitPush: f.GitPush, Paths: map[string]string{}}
		for _, path := range f.Paths {
			pf.Paths[path.Machine] = path.Path
		}
		out.Folders = append(out.Folders, pf)
	}
	roles, err := m.roleViews(ctx, []store.Project{p}, names)
	if err != nil {
		return out, err
	}
	out.Roles = []protocol.ProjectRole{}
	for _, r := range roles[p.ID] {
		pr := protocol.ProjectRole{
			MachineChoice: r.MachineChoice, Machine: r.Machine, Slug: r.Slug, Name: r.Name, Description: r.Description, Address: r.Address, Lifecycle: r.Lifecycle, Home: r.Home,
			Provider: r.Provider, Model: r.Model, Effort: r.Effort, Tier: r.Tier, CoordinatorChooses: r.CoordinatorChooses, MaxSessions: r.MaxSessions, CoordinatorMayStart: r.CoordinatorMayStart, Reviews: r.Reviews,
			Sessions: []protocol.ProjectRoleSession{},
		}
		for _, s := range r.Sessions {
			pr.Sessions = append(pr.Sessions, protocol.ProjectRoleSession{LaneID: s.LaneID, Handle: s.Handle, State: s.State, Machine: s.Machine})
		}
		out.Roles = append(out.Roles, pr)
	}
	streams, err := m.st.ListStreams(ctx, p.ID)
	if err != nil {
		return out, err
	}
	out.Streams = []protocol.ProjectStream{}
	for _, s := range streams {
		out.Streams = append(out.Streams, protocol.ProjectStream{
			Slug: s.Slug, Name: s.Name, ScopeKind: s.ScopeKind, ScopeRef: deref(s.ScopeRef), Paths: nonNilStrings(s.Paths),
			NotesRoot: deref(s.NotesRoot), NotesPath: deref(s.NotesPath), MaxWorkers: s.MaxWorkers, Lead: s.Lead,
			Address: protocol.StreamCoordinatorAddress(p.Slug, s.Slug), Broadcast: protocol.StreamProjectAddress(p.Slug, s.Slug),
		})
	}
	all, err := m.st.ListMachines(ctx, true)
	if err != nil {
		return out, err
	}
	for _, id := range p.AllowedMachineIDs {
		out.Limits.Machines = append(out.Limits.Machines, names[id])
		for _, machine := range all {
			if machine.ID == id {
				out.Limits.WorkersPerMachine[names[id]] = store.EffectiveWorkerCap(machine, consoleSettings)
			}
		}
	}
	if out.HandsOff, err = m.st.HandsOff(ctx); err != nil {
		return out, err
	}
	if out.LiveWorkers, err = m.liveWorkers(ctx, store.SessionFilter{ProjectID: p.ID}); err != nil {
		return out, err
	}
	if out.LaunchesLastHour, err = m.launchesLastHour(ctx, p.ID); err != nil {
		return out, err
	}
	if out.LiveLeads, err = m.st.CountSessions(ctx, store.SessionFilter{ProjectID: p.ID, Leads: true, Kind: store.KindManaged, Live: true}); err != nil {
		return out, err
	}
	pending, err := m.st.ListApprovals(ctx, store.ApprovalFilter{ProjectID: p.ID, State: store.ApprovalPending, Limit: 1000})
	if err != nil {
		return out, err
	}
	out.PendingApprovals = len(pending)
	return out, nil
}

// checkoutsBySlug are the explicit checkout paths of each repository of a project, by the repository's slug, with
// the machines by name, as the owner's API lists them (repositoryView).
func (m *Module) checkoutsBySlug(ctx context.Context, p store.Project, names map[string]string) (map[string][]protocol.ProjectCheckout, error) {
	list, err := m.st.ListRepositories(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := map[string][]protocol.ProjectCheckout{}
	for _, r := range list {
		checkouts, err := m.st.ListRepositoryCheckouts(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range checkouts {
			machine := names[c.MachineID]
			if machine == "" {
				machine = c.MachineID
			}
			out[r.Slug] = append(out[r.Slug], protocol.ProjectCheckout{Machine: machine, Path: c.Path})
		}
	}
	return out, nil
}
