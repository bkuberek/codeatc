package console

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// handleDesired answers a read of desired state (worker-protocol.md, "Desired state"). A machine that holds the
// revision it asks about gets the unchanged answer; any other revision, and 0 which asks for a snapshot, gets the
// whole state.
func (c *Console) handleDesired(w http.ResponseWriter, r *http.Request, m store.Machine) error {
	since, err := protocol.ParseSince(r.URL.Query().Get("since"))
	if err != nil {
		return err
	}
	if since != 0 && since == m.DesiredRev {
		protocol.WriteJSON(w, http.StatusOK, protocol.UnchangedState(m.DesiredRev))
		return nil
	}
	state, err := c.buildDesired(r.Context(), m)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, state)
	return nil
}

// buildDesired assembles everything the console wants the machine to do now. The revision is the one the caller
// read before the items, so an item that changes while the snapshot is built shows up in the next one: the machine
// reads again when the revision moves, and never holds a revision newer than what it has seen.
func (c *Console) buildDesired(ctx context.Context, m store.Machine) (protocol.DesiredState, error) {
	state := protocol.DesiredState{Rev: m.DesiredRev, AcceptLaunches: m.CapacityAvailable}
	// The root is always named, "" when the machine has none, so atcd never falls back to the default root.
	root, err := c.st.MachineWorktreeRoot(ctx, m)
	if err != nil {
		return state, err
	}
	state.WorktreeRoot = &root
	if state.SubscriptionHMACSecret, err = c.st.SubscriptionSecret(ctx); err != nil {
		return state, err
	}
	if state.Projects, err = c.desiredProjects(ctx, m); err != nil {
		return state, err
	}
	if state.Launches, err = c.desiredLaunches(ctx, m); err != nil {
		return state, err
	}
	if state.Stops, err = c.desiredStops(ctx, m); err != nil {
		return state, err
	}
	if state.Messages, err = c.desiredMessages(ctx, m); err != nil {
		return state, err
	}
	if state.Commands, err = c.desiredCommands(ctx, m); err != nil {
		return state, err
	}
	if protocol.HasFeature(machineFeatures(m), protocol.FeatureTerminals) {
		if err := c.st.DesiredTerminals(ctx, m.ID, &state); err != nil {
			return state, err
		}
	}
	if protocol.HasFeature(machineFeatures(m), protocol.FeatureTerminalFiles) {
		if err := c.st.DesiredFileDeliveries(ctx, m.ID, &state); err != nil {
			return state, err
		}
	}
	if protocol.HasFeature(machineFeatures(m), protocol.FeatureTmuxRename) {
		if state.TmuxRenames, err = c.desiredTmuxRenames(ctx, m); err != nil {
			return state, err
		}
	}
	for _, d := range c.contributors {
		if err := d.Desired(ctx, m, &state); err != nil {
			return state, err
		}
	}
	return state, nil
}

// desiredProjects lists the registry as atcd needs it: every project, oldest first, with each of its repositories and
// the repository's checkout path on the machine, which is the one stored for the machine or, failing that, the
// repository's project path below the machine's home directory, which the machine's own report names, and its folders with a path on the
// machine (folders.md, "Project resolution"). A repository whose path the console cannot work out yet is left out,
// and so is a project with no repository and no folder left. The flat fields of an entry name its home repository,
// or the oldest one with a path here when the home has none.
func (c *Console) desiredProjects(ctx context.Context, m store.Machine) ([]protocol.ProjectRef, error) {
	projects, err := c.st.ListProjects(ctx, false)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(projects, func(a, b store.Project) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	// An older atcd knows no folders: it gets none, and no project that has only folders.
	var places []store.FolderPlace
	if protocol.HasFeature(protocol.ManifestFeatures(m.Manifest), protocol.FeatureFolders) {
		if places, err = c.st.FolderPlaces(ctx, m.ID); err != nil {
			return nil, err
		}
	}
	folders := map[string][]protocol.FolderPlace{}
	for _, f := range places {
		folders[f.ProjectID] = append(folders[f.ProjectID], protocol.FolderPlace{ID: f.ID, Slug: f.Slug, Path: f.Path, Access: f.Access})
	}
	home := m.Home()
	own, err := c.st.MachineCheckoutRows(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	refs := make([]protocol.ProjectRef, 0, len(projects))
	for _, p := range projects {
		repos, err := c.st.ListRepositories(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		paths, err := c.st.ProjectCheckoutPaths(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		ref := protocol.ProjectRef{ID: p.ID, Slug: p.Slug}
		ref.WorktreePaths, err = c.st.PersistedWorktreePaths(ctx, p.ID, m.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range repos {
			// The machine's own path, else the project path below its home (data-model.md, "Checkout paths").
			checkout, ok := own[r.ID], true
			if checkout == "" {
				checkout, ok = store.ExpandCheckoutPath(paths[r.ID].Path, home)
			}
			if !ok {
				continue
			}
			ref.Repositories = append(ref.Repositories, protocol.RepositoryRef{
				ID: r.ID, Slug: r.Slug, RepoURL: r.RepoURL, CheckoutPath: checkout, DefaultBranch: r.DefaultBranch,
			})
			if ref.CheckoutPath == "" || (p.HomeRepositoryID != nil && *p.HomeRepositoryID == r.ID) {
				ref.RepoURL, ref.CheckoutPath, ref.DefaultBranch, ref.Repository = r.RepoURL, checkout, r.DefaultBranch, r.Slug
			}
		}
		ref.Folders = folders[p.ID]
		if len(ref.Repositories) > 0 || len(ref.Folders) > 0 {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

// desiredLaunches is the launch items of the machine's pending launches. The item is stored in the session when
// the launch is accepted; the identity and the expiry are the session's own, so a stored item cannot disagree
// with its row. An item that no longer validates is left out and logged, and the rest of the snapshot stands.
// trust_own_dirs is the project's setting as it is now, not as it was when the launch was accepted, so a launch that
// waits in the queue or for approval follows the owner turning it off (terminal.md, "First-run dialogs"). So is
// answer_first_run_dialogs, the console's answer_first_run_dialogs setting.
func (c *Console) desiredLaunches(ctx context.Context, m store.Machine) ([]protocol.LaunchItem, error) {
	pending, err := c.st.DesiredLaunches(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	settings, err := c.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	trust := map[string]bool{}
	items := make([]protocol.LaunchItem, 0, len(pending))
	for _, s := range pending {
		var item protocol.LaunchItem
		if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
			c.log.Warn("launch item left out of desired state: unreadable", "machine", m.Name, "lane", s.LaneID)
			continue
		}

		item.LaneID, item.Generation = s.LaneID, s.Generation
		item.LaunchID, item.ExpiresAt = deref(s.LaunchID), deref(s.LaunchExpiresAt)
		// The handle is the row's, which the owner may have changed since the launch was stored, and a launch that
		// gave no name takes it as its name (terminal.md, "Session names").
		item.Handle, item.TmuxSession = s.Handle, protocol.TmuxSessionName(s.Handle)
		if item.Name == "" {
			item.Name = s.Handle
		}
		if item.RequestedAt == 0 {
			item.RequestedAt = s.CreatedAt
		}
		if err := item.Validate(); err != nil {
			c.log.Warn("launch item left out of desired state", "machine", m.Name, "lane", s.LaneID, "reason", err.Error())
			continue
		}
		item.IssueRef = item.Issue()
		item.BeadsIssue = item.IssueRef
		if item.TrustOwnDirs, err = c.trustsOwnDirs(ctx, item.Project.ID, trust); err != nil {
			return nil, err
		}
		item.AnswerFirstRunDialogs = settings.AnswerFirstRunDialogs
		items = append(items, item)
	}
	return items, nil
}

// trustsOwnDirs is a project's "Trust the project's own worktrees automatically", read once per snapshot. A project that
// is gone trusts nothing.
func (c *Console) trustsOwnDirs(ctx context.Context, projectID string, seen map[string]bool) (bool, error) {
	if trust, ok := seen[projectID]; ok {
		return trust, nil
	}
	p, err := c.st.GetProject(ctx, projectID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return false, err
	default:
		seen[projectID] = p.TrustOwnWorktrees
	}
	return seen[projectID], nil
}

// machineFeatures is what the machine's current atcd named at session open, which the console keeps in the
// machine's manifest (worker-protocol.md, "Open a session and negotiate").
func machineFeatures(m store.Machine) []string { return protocol.ManifestFeatures(m.Manifest) }

// desiredTmuxRenames is a tmux_renames item for each live managed session on the console's socket whose tmux session
// (the part of tmux_target before ':') is neither atc-<handle> nor its fallback atc-<handle>-<the lane's last six
// characters> (terminal.md, "Session naming", Renames). It is computed when a snapshot is built and never stored, and
// an item leaves once discovery reports the new tmux_target.
func (c *Console) desiredTmuxRenames(ctx context.Context, m store.Machine) ([]protocol.TmuxRenameItem, error) {
	sessions, err := c.st.LiveConsoleTmuxSessions(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	var items []protocol.TmuxRenameItem
	for _, s := range sessions {
		current, _, _ := strings.Cut(s.TmuxTarget, ":")
		name := protocol.TmuxSessionName(s.Handle)
		if current == name || current == protocol.TmuxFallbackName(s.Handle, s.LaneID) {
			continue
		}
		item := protocol.TmuxRenameItem{LaneID: s.LaneID, Generation: s.Generation, Name: name, RequestedAt: s.HandleSetAt}
		if err := item.Validate(); err != nil {
			c.log.Warn("tmux rename left out of desired state", "machine", m.Name, "lane", s.LaneID, "reason", err.Error())
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

// desiredStops is the stop items of the machine's live sessions that have a stop requested. A stop of an
// observed session exists only because the owner confirmed it.
func (c *Console) desiredStops(ctx context.Context, m store.Machine) ([]protocol.StopItem, error) {
	sessions, err := c.st.DesiredStops(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	items := make([]protocol.StopItem, 0, len(sessions))
	for _, s := range sessions {
		if s.StopIdleStateAt != nil && !protocol.HasFeature(machineFeatures(m), protocol.FeatureIdleWorkerStops) {
			continue
		}
		item := protocol.StopItem{
			LaneID: s.LaneID, Generation: s.Generation, Kind: s.Kind, TmuxTarget: deref(s.TmuxTarget),
			PID: deref(s.PID), ProcessStartedAt: deref(s.ProcessStartedAt), Mode: deref(s.StopMode),
			KeepWorktree: s.StopKeepWorktree, IdleStateAt: deref(s.StopIdleStateAt), ObservedConfirmed: s.Kind == store.KindObserved, RequestedAt: deref(s.StopRequestedAt),
		}
		if err := item.Validate(); err != nil {
			c.log.Warn("stop item left out of desired state", "machine", m.Name, "lane", s.LaneID, "reason", err.Error())
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

// desiredCommands is the pending commands of the machine's live sessions that no switch holds, oldest first
// (coordinators.md, "Commands when idle"). A command that does not validate is left out and logged.
func (c *Console) desiredCommands(ctx context.Context, m store.Machine) ([]protocol.CommandItem, error) {
	pending, err := c.st.DesiredCommands(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	items := make([]protocol.CommandItem, 0, len(pending))
	for _, pc := range pending {
		item := protocol.CommandItem{
			ID: pc.ID, LaneID: pc.LaneID, Generation: pc.Generation, Command: pc.Command, Text: pc.Text, ExpiresAt: pc.ExpiresAt,
		}
		if err := item.Validate(); err != nil {
			c.log.Warn("command left out of desired state", "machine", m.Name, "lane", pc.LaneID, "reason", err.Error())
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

// desiredMessages is the queued messages of the machine's live sessions, oldest first. The messaging task
// refines the wrapper text; the carrier of the worker protocol is this.
func (c *Console) desiredMessages(ctx context.Context, m store.Machine) ([]protocol.MessageItem, error) {
	queued, err := c.st.DesiredMessages(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	now := c.nowMs()
	items := make([]protocol.MessageItem, 0, len(queued))
	for _, msg := range queued {
		to, err := c.st.GetSession(ctx, deref(msg.ToLaneID))
		if err != nil {
			return nil, err
		}
		sender, err := c.messageSender(ctx, msg)
		if err != nil {
			return nil, err
		}
		item := protocol.MessageItem{
			ID: msg.ID, LaneID: to.LaneID, Generation: to.Generation, ProviderSessionID: deref(to.ProviderSessionID),
			ThreadID: msg.ThreadID, From: sender, Kind: msg.Kind, ReplyTo: deref(msg.ReplyTo), Body: msg.Body,
			AgeMs: max(now-msg.CreatedAt, 0), StaleAfterMs: msg.StaleAt - msg.CreatedAt,
			ExpireAfterMs: msg.ExpiresAt - msg.CreatedAt,
		}
		if msg.ScheduleID != nil && msg.FromKind == store.FromOwner {
			// The recipient's wrapper line names the schedule that sent the owner's message.
			if item.Schedule, err = c.st.ScheduleName(ctx, *msg.ScheduleID); err != nil {
				return nil, err
			}
		}
		if err := item.Validate(); err != nil {
			c.log.Warn("message left out of desired state", "machine", m.Name, "message", msg.ID, "reason", err.Error())
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

// messageSender says who sent a message in the terms of a desired-state item.
func (c *Console) messageSender(ctx context.Context, msg store.Message) (protocol.MessageSender, error) {
	sender := protocol.MessageSender{Kind: msg.FromKind, ID: msg.FromID}
	switch msg.FromKind {
	case store.FromOwner:
		sender.Name = "the owner"
	case store.FromSystem:
		sender.Name = "the console"
	default:
		from, err := c.st.GetSession(ctx, msg.FromID)
		if err != nil {
			sender.Name = "a session"
			return sender, nil
		}
		sender.Provider = from.Provider
		sender.Name = from.Provider + " session"
		if title := deref(from.Title); title != "" {
			sender.Name = title
		}
		if machine, err := c.st.GetMachine(ctx, from.MachineID); err == nil {
			sender.Machine = machine.Name
		}
	}
	return sender, nil
}
