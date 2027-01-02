package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// RelaunchRequest asks for the next generation of an ended managed lane (data-model.md, "Sessions and generations").
type RelaunchRequest struct {
	Model  *string
	Effort *string
	// Resume passes the provider's resume flag with the session ID of the lane's last generation, so the new process
	// continues that conversation (start reason resume). Without it the lane starts afresh (start reason relaunch).
	Resume bool
	// ResumeAttempted lets a resume continue, when the last generation bound no provider session ID, the conversation
	// its launch tried to resume (its launch item's resume_provider_session_id): a resumed generation whose launch
	// expired or failed bound none. Only the console's own restart of a coordinator sets it (coordinators.md, Restart).
	ResumeAttempted bool
	// Prompt replaces the opening prompt. Nil sends none for a resume, whose conversation holds its task already, and
	// repeats the one of the lane's last launch otherwise (terminal.md, "Resuming a conversation").
	Prompt *string
	// ExpiresInMs is how long the launch may wait for the machine: 10 minutes by default.
	ExpiresInMs int64
	// Repository names the repository of the next generation, by ID or slug; empty keeps the last launch's. The
	// coordinators feature names the project's home repository, so a restarted coordinator follows a change of it.
	Repository string
	// Directory, when not nil, moves the next generation: a path runs it in that directory as it is (the mode
	// directory), and an empty string in the checkout of its repository.
	Directory *string
	// Name, when not empty, renames the next generation; empty keeps the last launch's name.
	Name string
	// Options, when not nil, replace the launch options of the last launch; an empty one clears them. Nil keeps them.
	Options *protocol.LaunchOptions
	// CoordinatorScope checks the add_dirs, carried or given, against a coordinator's scope as the registry is now.
	CoordinatorScope bool
	// LaunchID is the new generation's launch ID; one is made when it is empty.
	LaunchID string
	// ResumeSkipped and ContextPct say why a coordinator restart that meant to resume starts fresh, for
	// session.launch_requested; ScheduleID names the schedule whose run relaunches the lane.
	ResumeSkipped string
	ContextPct    *float64
	ScheduleID    string
	// PromptIsNotice says Prompt is the console's resume notice to a coordinator, not a task: the lane's opening
	// prompt stays the task its earlier launches brought.
	PromptIsNotice bool
	// Safety is whether the machine's safeties are checked first, and whether the relaunch may go over them: set by
	// the owner's browser routes only. The console's own restarts of a coordinator, approvals and schedules check
	// nothing.
	Safety Safety
	// Guard, when not nil, runs first in the transaction that stores the relaunch, after the events lock (data-model.md): a
	// caller reads again there what it decided the relaunch on, and refuses it with an error when that changed.
	Guard func(context.Context, *store.Queries) error
}

// PreparedRelaunch is a relaunch the console has worked out and not stored yet: the lane as it was read, and the
// store's form of its next generation.
type PreparedRelaunch struct {
	Lane     store.Session
	Relaunch store.Relaunch
}

// Relaunch starts generation n + 1 of an ended managed lane, on the same machine, in the same project, repository,
// directory and branch, with the provider, role, model, permission mode and launch options of its last launch. The
// repository's checkout path and default branch are read again, so a change of the registry reaches the next
// generation, and a worktree keeps its path. A last launch that names no repository (one made before projects had
// repositories) is taken to have run in the home repository. A live lane is refused.
func (m *Module) Relaunch(ctx context.Context, laneID string, req RelaunchRequest, by store.Actor) (store.Session, error) {
	p, err := m.PrepareRelaunch(ctx, laneID, req, by)
	if err != nil {
		return p.Lane, err
	}
	out, err := m.routes.Store().RelaunchSession(ctx, p.Relaunch)
	if err != nil {
		return p.Lane, relaunchError(err)
	}
	m.routes.Hub().Poke()
	return out, nil
}

// RelaunchTx is Relaunch in the caller's transaction, for a schedule's run (schedules.md, "Actions"). The caller
// wakes the machines once the transaction committed (Module.Poke).
func (m *Module) RelaunchTx(ctx context.Context, tx *store.Tx, laneID string, req RelaunchRequest, by store.Actor) (store.Session, error) {
	p, err := m.PrepareRelaunch(ctx, laneID, req, by)
	if err != nil {
		return p.Lane, err
	}
	out, err := tx.RelaunchSession(ctx, p.Relaunch)
	if err != nil {
		return p.Lane, relaunchError(err)
	}
	return out, nil
}

// Poke wakes the watch streams after a caller stored a launch or a relaunch in a transaction of its own.
func (m *Module) Poke() { m.routes.Hub().Poke() }

func relaunchError(err error) error {
	if errors.Is(err, store.ErrInvalidTransition) {
		return protocol.Invalid("the session is live again: another request relaunched it")
	}
	return err
}

// PrepareRelaunch checks a relaunch and works out its next generation without storing it: the coordinators feature
// stores an approved relaunch together with its approval.
func (m *Module) PrepareRelaunch(ctx context.Context, laneID string, req RelaunchRequest, by store.Actor) (PreparedRelaunch, error) {
	st := m.routes.Store()
	s, err := st.GetSession(ctx, laneID)
	if err != nil {
		return PreparedRelaunch{Lane: s}, err
	}
	out := PreparedRelaunch{Lane: s}
	switch {
	case s.Kind != store.KindManaged:
		return out, protocol.Invalid("the console relaunches the sessions it launched, not an observed one")
	case s.State != store.StateEnded:
		return out, protocol.Invalid("the session is still live: stop it first")
	}
	var spec storedSpec
	if err := json.Unmarshal(s.LaunchSpec, &spec); err != nil {
		return out, protocol.Invalid("the session's last launch cannot be read, so it cannot be repeated")
	}
	last := spec.LaunchItem
	// The launch project is the lane's: discovery never moves a managed lane, and migration 0047 repaired the ones
	// it had moved. A spec that names no project (stored before launch items carried one) falls back to the
	// session's own project, the only record such a lane has.
	if last.Project.ID == "" && s.ProjectID != nil {
		last.Project.ID = *s.ProjectID
	}
	if last.Project.ID == "" {
		return out, protocol.Invalid("the session names no project")
	}
	// The task the lane was given last: the opening prompt the spec keeps, or the last launch's prompt for a spec
	// stored before it was kept.
	opening := spec.OpeningPrompt
	if opening == "" {
		opening = last.Prompt
	}
	launchID := req.LaunchID
	if launchID == "" {
		launchID = protocol.NewULID()
	}
	next := LaunchRequest{
		LaunchID: launchID, Machine: s.MachineID, Project: last.Project.ID, Provider: s.Provider, Role: s.Role, Name: last.Name,
		Repository: cmpOr(req.Repository, last.Project.Repository), Mode: last.Mode, Directory: last.Directory, IssueRef: last.Issue(), Prompt: opening, Model: last.Model, Effort: last.Effort,
		PermissionMode: last.PermissionMode, CoordinatorLaneID: last.CoordinatorLaneID, ExpiresInMs: req.ExpiresInMs,
		AddDirs: last.AddDirs, CodexConfig: last.CodexConfig, CoordinatorScope: req.CoordinatorScope,
		ServedLaneID: spec.ForLane, openingPrompt: opening, promptIsNotice: req.PromptIsNotice,
		repeat: &launchFolders{folder: last.Folder, folders: last.Folders},
		Tier:   s.Tier, keepTier: true,
	}
	if s.Role == store.RoleDriven {
		// A lane resumed here stays driven, the owner's own.
		next.resumedFrom = deref(s.ResumedFromLaneID)
		if next.resumedFrom == "" {
			next.resumedFrom = s.LaneID
		}
	}
	if last.Worktree != nil {
		next.Branch = last.Worktree.Branch
	}
	switch {
	case req.Prompt != nil:
		next.Prompt = *req.Prompt
	case req.Resume:
		next.Prompt = ""
	}
	var tierOverride []string
	if s.Tier != "" {
		// A replaced model or effort that differs from the last generation's is recorded over the lane's tier.
		if req.Model != nil && *req.Model != last.Model {
			tierOverride = append(tierOverride, "model")
		}
		if req.Effort != nil && *req.Effort != last.Effort {
			tierOverride = append(tierOverride, "effort")
		}
	}
	if req.Model != nil {
		next.Model = *req.Model
	}
	if req.Effort != nil {
		next.Effort = *req.Effort
	}
	if req.Options != nil {
		next.AddDirs, next.CodexConfig = req.Options.AddDirs, req.Options.CodexConfig
	}
	// A session renamed since its launch keeps its new name.
	if title := strings.TrimSpace(deref(s.Title)); title != "" && protocol.ValidSessionName(title) == nil {
		next.Name = title
	}
	if req.Name != "" {
		next.Name = req.Name
	}
	if req.Directory != nil {
		next.Directory, next.Branch = *req.Directory, ""
		switch {
		case next.Directory != "":
			next.Mode = protocol.ModeDirectory
		case next.Mode == protocol.ModeDirectory:
			next.Mode = protocol.ModeCheckout
		}
	}
	reason := store.StartRelaunch
	if req.Resume {
		conversation := deref(s.ProviderSessionID)
		if conversation == "" && req.ResumeAttempted {
			conversation = last.ResumeProviderSessionID
		}
		if conversation == "" {
			return out, protocol.Invalid("the last generation has no provider session ID to resume")
		}
		if err := m.CheckConversation(ctx, s.Provider, conversation); err != nil {
			return out, err
		}
		next.ResumeProviderSessionID, reason = conversation, store.StartResume
	}
	machine, project, err := m.resolve(ctx, next)
	if err != nil {
		return out, err
	}
	// The stream block the last prompt holds becomes the stream's as it is now, or goes with a stream deleted since.
	block, err := m.relaunchStreamBlock(ctx, s, project)
	if err != nil {
		return out, err
	}
	next.openingPrompt, next.streamBlock = restream(next.openingPrompt, spec.StreamBlock, block)
	if req.Prompt == nil && !req.Resume {
		next.Prompt = next.openingPrompt
	}
	item, err := m.itemFor(ctx, next, s.LaneID, machine, project)
	if err != nil {
		return out, err
	}
	item.Generation = s.Generation + 1
	if last.Worktree != nil && item.Worktree != nil && (last.Project.Repository == "" || last.Project.Repository == item.Project.Repository) {
		item.Worktree.Path = last.Worktree.Path
	}
	overridden, err := m.guard(ctx, req.Safety, machine, project, item.Role)
	if err != nil {
		return out, err
	}
	stored, err := m.storeRequest(next, item, machine, project, by, overridden)
	if err != nil {
		return out, err
	}
	addDirs, codexConfig := recordedOptions(item)
	out.Relaunch = store.Relaunch{
		LaneID: s.LaneID, LaunchID: next.LaunchID, ProjectID: last.Project.ID, Reason: reason, Spec: stored.Spec, ExpiresAt: stored.ExpiresAt, RequestedBy: by,
		PromptBytes: len(item.Prompt), Model: item.Model, Effort: item.Effort, AddDirs: addDirs, CodexConfig: codexConfig,
		ResumeSkipped: req.ResumeSkipped, ContextPct: req.ContextPct, ScheduleID: req.ScheduleID,
		TierOverride: tierOverride,
		Override:     stored.Override, Overridden: stored.Overridden,
	}
	out.Relaunch.Check = func(ctx context.Context, q *store.Queries, r *store.Relaunch) error {
		if req.Guard != nil {
			if err := req.Guard(ctx, q); err != nil {
				return err
			}
		}
		check := store.LaunchRequest{MachineID: s.MachineID, ProjectID: last.Project.ID, Provider: s.Provider, Role: s.Role, Spec: r.Spec, StreamID: deref(s.StreamID)}
		if err := m.launchCheck(req.Safety, req.CoordinatorScope)(ctx, q, &check); err != nil {
			return err
		}
		r.Spec, r.Override, r.Overridden = check.Spec, check.Override, check.Overridden
		return nil
	}
	return out, nil
}

// CheckConversation refuses a resume whose conversation a live session of the provider holds, with 409
// conversation_in_use naming that session's handle: two processes must never write one transcript or rollout.
func (m *Module) CheckConversation(ctx context.Context, provider, providerSessionID string) error {
	holder, held, err := m.routes.Store().LiveConversationHolder(ctx, provider, providerSessionID)
	if err != nil {
		return err
	}
	if held {
		return protocol.NewError(protocol.CodeConversationInUse,
			"the conversation is held by the live session %s (lane:%s): end it before resuming", holder.Handle, holder.LaneID)
	}
	return nil
}
