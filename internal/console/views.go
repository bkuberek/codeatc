package console

import (
	"cmp"
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/health"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Machine statuses of MachineView.
const (
	StatusReachable   = "reachable"
	StatusUnreachable = "unreachable"
	StatusRevoked     = "revoked"
)

// Freshness values of SessionView (data-model.md, "Sessions and generations").
const (
	FreshnessObserved     = "observed"
	FreshnessLastReported = "last_reported"
)

// MachineView is a machine as the owner API shows it. It holds no credential digest.
type MachineView struct {
	WorktreeRoot          *string                     `json:"worktree_root"`
	EffectiveWorktreeRoot string                      `json:"effective_worktree_root"`
	Subscriptions         []store.MachineSubscription `json:"subscriptions"`
	ID                    string                      `json:"id"`
	Name                  string                      `json:"name"`
	Status                string                      `json:"status"`
	Reachable             bool                        `json:"reachable"`
	OS                    string                      `json:"os,omitempty"`
	Arch                  string                      `json:"arch,omitempty"`
	LabdVersion           string                      `json:"labd_version,omitempty"`
	Protocol              int                         `json:"protocol,omitempty"`
	Epoch                 int64                       `json:"epoch"`
	AllowWorkers          bool                        `json:"allow_workers"`
	// WorkerCap is the machine's own cap of workers, nil for none; EffectiveWorkerCap is the cap the limits apply.
	WorkerCap          *int   `json:"worker_cap"`
	EffectiveWorkerCap int    `json:"effective_worker_cap"`
	CapacityAvailable  bool   `json:"capacity_available"`
	DesiredRev         int64  `json:"desired_rev"`
	EventsHighWater    int64  `json:"events_high_water"`
	LastBeatAt         *int64 `json:"last_beat_at"`
	ReportedAt         *int64 `json:"reported_at"`
	CreatedAt          int64  `json:"created_at"`
	RevokedAt          *int64 `json:"revoked_at"`
	// LiveSessions counts the machine's sessions that have not ended.
	LiveSessions int `json:"live_sessions"`
	LiveWorkers  int `json:"live_workers"`
	// Warnings are the machine warnings of the last report (metrics.md, "Console dashboard fields").
	Warnings []string `json:"warnings"`
	// Health is the machine's health (metrics.md, "Machine health"), evaluated when the view is built and never
	// stored.
	Health health.Health `json:"health"`
	// Checkouts is the repositories of the registry on the machine as its last report gives them (console-api.md,
	// "Machines"); empty when its atcd reports none.
	Checkouts []MachineCheckout `json:"checkouts"`
	// Providers is each provider CLI as the last report gives it (console-api.md, "Machines"); empty before one.
	Providers []MachineProvider `json:"providers"`
	// Report is the last heartbeat report and Manifest the last session-open manifest, as stored.
	Report   json.RawMessage `json:"report,omitempty"`
	Manifest json.RawMessage `json:"manifest,omitempty"`
}

// MachineProvider is one provider CLI on a machine: whether it is installed, its version ("" when unknown) and
// whether it is signed in.
type MachineProvider struct {
	Provider string `json:"provider"`
	Present  bool   `json:"present"`
	Version  string `json:"version,omitempty"`
	SignIn   string `json:"sign_in"`
}

// MachineCheckout is one repository's checkout on a machine, as its last report gives it.
type MachineCheckout struct {
	ProjectID    string `json:"project_id"`
	Project      string `json:"project"`
	RepositoryID string `json:"repository_id"`
	Repository   string `json:"repository"`
	Path         string `json:"path"`
	State        string `json:"state"`
	CheckedAt    *int64 `json:"checked_at"`
}

func machineView(m store.Machine, live int, s store.Settings) MachineView {
	v := MachineView{
		ID: m.ID, Name: m.Name, Reachable: m.Reachable, Epoch: m.Epoch, AllowWorkers: m.AllowWorkers,
		WorktreeRoot: m.WorktreeRoot, EffectiveWorktreeRoot: store.EffectiveWorktreeRoot(m, s),
		WorkerCap: m.WorkerCap, EffectiveWorkerCap: store.EffectiveWorkerCap(m, s),
		CapacityAvailable: m.CapacityAvailable, DesiredRev: m.DesiredRev, EventsHighWater: m.EventsHighWater,
		LastBeatAt: m.LastBeatAt, ReportedAt: m.ReportedAt, CreatedAt: m.CreatedAt, RevokedAt: m.RevokedAt,
		LiveSessions: live, Warnings: []string{}, Checkouts: []MachineCheckout{}, Providers: []MachineProvider{},
		Report: m.LastReport, Manifest: m.Manifest,
	}
	v.OS, v.Arch, v.LabdVersion = deref(m.OS), deref(m.Arch), deref(m.LabdVersion)
	if m.Protocol != nil {
		v.Protocol = *m.Protocol
	}
	switch {
	case m.Revoked():
		v.Status = StatusRevoked
	case m.Reachable:
		v.Status = StatusReachable
	default:
		v.Status = StatusUnreachable
	}
	if len(m.LastReport) > 0 {
		var report struct {
			Warnings  []string                `json:"warnings"`
			Providers []protocol.ProviderInfo `json:"providers"`
		}
		if json.Unmarshal(m.LastReport, &report) == nil {
			if report.Warnings != nil {
				v.Warnings = report.Warnings
			}
			// A report stored before the console cleaned versions on receipt is cleaned here.
			for _, p := range report.Providers {
				v.Providers = append(v.Providers, MachineProvider{Provider: p.Provider, Present: p.Present, Version: protocol.CLIVersion(p.Version), SignIn: p.SignIn})
			}
		}
	}
	return v
}

// ClearInputEnabled is the release switch for the reviewed, guarded clear action.
const ClearInputEnabled = true

// SessionView is a session as the owner API shows it. Unreachable, Stalled and Freshness are derived on read, and
// none of them is stored (architecture.md, "Sessions and identifiers"). It leaves out the launch spec, which holds
// the opening prompt.
type SessionView struct {
	ClearInput        bool    `json:"clear_input"`
	ParentLaneID      *string `json:"parent_lane_id"`
	ParentHandle      *string `json:"parent_handle"`
	LaneID            string  `json:"lane_id"`
	Handle            string  `json:"handle"`
	MachineID         string  `json:"machine_id"`
	MachineName       string  `json:"machine_name"`
	ProjectID         *string `json:"project_id"`
	Provider          string  `json:"provider"`
	Kind              string  `json:"kind"`
	Role              string  `json:"role"`
	State             string  `json:"state"`
	StateReason       *string `json:"state_reason"`
	StateSource       *string `json:"state_source"`
	StateAt           int64   `json:"state_at"`
	Generation        int     `json:"generation"`
	ProviderSessionID *string `json:"provider_session_id"`
	LaunchID          *string `json:"launch_id"`
	CoordinatorLaneID *string `json:"coordinator_lane_id"`
	ForLane           string  `json:"for_lane,omitempty"`
	TerminalKind      *string `json:"terminal_kind"`
	TTY               *string `json:"tty"`
	TmuxSocket        *string `json:"tmux_socket"`
	TmuxConsole       bool    `json:"tmux_console"`
	TmuxTarget        *string `json:"tmux_target"`
	PID               *int    `json:"pid"`
	ProcessStartedAt  *int64  `json:"process_started_at"`
	ClientPID         *int    `json:"client_pid"`
	CWD               *string `json:"cwd"`
	WorktreePath      *string `json:"worktree_path"`
	WorktreeState     string  `json:"worktree_state"`
	Branch            *string `json:"branch"`
	IssueRef          *string `json:"issue_ref"`
	Title             *string `json:"title"`
	// Repository is the slug of the project's repository a managed session was launched in, from its launch. A
	// directory launch that took the home repository is in the repository whose checkout holds its directory
	// (placeDirectoryLaunches), or in none.
	Repository string  `json:"repository,omitempty"`
	Model      *string `json:"model"`
	Effort     *string `json:"effort"`
	// Tier is the tier the launch ran at, and TierReason the coordinator's reason (coordinators.md, "Tiers"); empty
	// when it named or resolved none.
	Tier       string `json:"tier,omitempty"`
	TierReason string `json:"tier_reason,omitempty"`
	// EscalatedFromLaneID is the lane of the failed attempt this launch escalated, and EscalatedFrom its handle when
	// known (coordinators.md, "Escalation"): the card's "escalated from <handle>".
	EscalatedFromLaneID *string         `json:"escalated_from_lane_id,omitempty"`
	EscalatedFrom       string          `json:"escalated_from,omitempty"`
	CLIVersion          *string         `json:"cli_version"`
	Entrypoint          *string         `json:"entrypoint"`
	Subagents           int             `json:"subagents"`
	SubagentList        json.RawMessage `json:"subagent_list"`
	Messaging           json.RawMessage `json:"messaging"`
	Warnings            []string        `json:"warnings"`
	LastActivityAt      *int64          `json:"last_activity_at"`
	StopRequestedAt     *int64          `json:"stop_requested_at"`
	StopMode            *string         `json:"stop_mode"`
	StartedAt           *int64          `json:"started_at"`
	EndedAt             *int64          `json:"ended_at"`
	EndReason           *string         `json:"end_reason"`
	CreatedAt           int64           `json:"created_at"`
	UpdatedAt           int64           `json:"updated_at"`

	// Freshness is "observed" while the machine is reachable and "last_reported" otherwise.
	Freshness string `json:"freshness"`
	// Unreachable is true for a live session of a machine whose heartbeat went stale.
	Unreachable bool `json:"unreachable"`
	// Stalled is true for a working session with no activity for StalledAfter.
	Stalled bool `json:"stalled"`
	// ContextUsedTokens, ContextWindowTokens and ContextPct are how full the session's context window is, from its
	// newest usage.session (metrics.md, "Context use"). All three are null while the window is unknown.
	ContextUsedTokens   *int64   `json:"context_used_tokens"`
	ContextWindowTokens *int64   `json:"context_window_tokens"`
	ContextPct          *float64 `json:"context_pct"`
	// Held is how many messages the console holds for a coordinator's digest (messaging.md, "Digest"): the card's
	// "3 held" with Deliver now. 0 for every other session.
	Held int `json:"held"`

	// LaunchOptions are the add_dirs and codex_config of a managed session's launch, each left out when empty, and
	// the whole absent when it had none or the session is observed (terminal.md, "Launch options").
	LaunchDirectory string                  `json:"launch_directory"`
	LaunchModel     string                  `json:"launch_model"`
	LaunchEffort    string                  `json:"launch_effort"`
	LaunchOptions   *protocol.LaunchOptions `json:"launch_options,omitempty"`
	// ResumedFromLaneID is the observed lane a Resume here lane continues (terminal.md, "Resume here").
	ResumedFromLaneID *string `json:"resumed_from_lane_id"`
	// WorkState, WorkNote, WorkAt, WorkDone and WorkTotal are what the session last said with atc_progress (work.md,
	// "atc_progress"): columns of its row, which the radar places it by. All are null until it says them.
	WorkState *string `json:"work_state"`
	WorkNote  *string `json:"work_note"`
	WorkAt    *int64  `json:"work_at"`
	WorkDone  *int    `json:"work_done"`
	WorkTotal *int    `json:"work_total"`
	// Stream is the stream of the project the session works for, null for none (data-model.md, "Workstreams").
	Stream *SessionStream `json:"stream"`
	// Lead is 1 for an on-demand lead and 2 for a sub-lead, absent for any other session (coordinators.md, "Leads").
	Lead int `json:"lead,omitempty"`

	// placeIn is the directory of a directory launch whose repository placeDirectoryLaunches still has to work out,
	// and launchRepository the repository its launch item names.
	placeIn, launchRepository string
}

// SessionStream names a session's stream in its view.
type SessionStream struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// withContext sets the context use of the view from the store's reading, when there is one.
func (v *SessionView) withContext(use store.ContextUse, ok bool) {
	if ok {
		v.ContextUsedTokens, v.ContextWindowTokens, v.ContextPct = use.UsedTokens, use.WindowTokens, use.Pct
	}
}

// sessionView derives the view of a session on its machine at nowMs.
func sessionView(s store.Session, machine store.Machine, nowMs int64) SessionView {
	v := SessionView{
		ClearInput:   ClearInputEnabled,
		ParentLaneID: s.ParentLaneID,
		LaneID:       s.LaneID, Handle: s.Handle, MachineID: s.MachineID, MachineName: machine.Name, ProjectID: s.ProjectID,
		Provider: s.Provider, Kind: s.Kind, Role: s.Role, State: s.State, StateReason: s.StateReason,
		StateSource: s.StateSource, StateAt: s.StateAt, Generation: s.Generation,
		ProviderSessionID: s.ProviderSessionID, LaunchID: s.LaunchID, CoordinatorLaneID: s.CoordinatorLaneID,
		TerminalKind: s.TerminalKind, TTY: s.TTY, TmuxSocket: s.TmuxSocket, TmuxConsole: s.TmuxConsole,
		TmuxTarget: s.TmuxTarget, PID: s.PID, ProcessStartedAt: s.ProcessStartedAt, ClientPID: s.ClientPID,
		CWD: s.CWD, WorktreePath: s.WorktreePath, WorktreeState: s.WorktreeState, Branch: s.Branch,
		IssueRef: s.IssueRef, Title: s.Title, Model: s.Model, Effort: s.Effort, Tier: s.Tier, TierReason: s.TierReason, EscalatedFromLaneID: s.EscalatedFromLaneID, CLIVersion: s.CLIVersion,
		Entrypoint: s.Entrypoint, Subagents: s.Subagents, SubagentList: s.SubagentList, Messaging: s.Messaging, Warnings: s.Warnings,
		LastActivityAt: s.LastActivityAt, StopRequestedAt: s.StopRequestedAt, StopMode: s.StopMode,
		StartedAt: s.StartedAt, EndedAt: s.EndedAt, EndReason: s.EndReason, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
	if v.Warnings == nil {
		v.Warnings = []string{}
	}
	v.ResumedFromLaneID = s.ResumedFromLaneID
	v.Lead = s.Lead
	v.WorkState, v.WorkNote, v.WorkAt, v.WorkDone, v.WorkTotal = s.WorkState, s.WorkNote, s.WorkAt, s.WorkDone, s.WorkTotal
	if s.Kind == store.KindManaged && len(s.LaunchSpec) > 0 {
		var item protocol.LaunchItem
		if json.Unmarshal(s.LaunchSpec, &item) == nil {
			v.LaunchModel, v.LaunchEffort = item.Model, item.Effort
			v.LaunchDirectory = item.Project.CheckoutPath
			if item.Directory != "" {
				v.LaunchDirectory = item.Directory
			} else if item.Worktree != nil {
				v.LaunchDirectory = item.Worktree.Path
			}
			if !item.Options().Empty() {
				opts := item.Options()
				v.LaunchOptions = &opts
			}
		}
	}
	if len(s.LaunchSpec) > 0 {
		var launched struct {
			ForLane   string `json:"for_lane"`
			Mode      string `json:"mode"`
			Directory string `json:"directory"`
			Project   struct {
				Repository string `json:"repository"`
				Slug       string `json:"slug"`
			} `json:"project"`
		}
		if json.Unmarshal(s.LaunchSpec, &launched) == nil {
			v.ForLane = launched.ForLane
			v.Repository = cmp.Or(launched.Project.Repository, launched.Project.Slug)
			if launched.Mode == protocol.ModeDirectory && launched.Directory != "" && s.ProjectID != nil {
				v.placeIn, v.launchRepository = launched.Directory, launched.Project.Repository
			}
		}
	}
	if len(v.Messaging) == 0 {
		v.Messaging = json.RawMessage(`{}`)
	}
	if len(v.SubagentList) == 0 {
		v.SubagentList = json.RawMessage(`[]`)
	}
	v.Freshness = FreshnessLastReported
	if machine.Reachable {
		v.Freshness = FreshnessObserved
	}
	v.Unreachable = s.Live() && !machine.Reachable
	if s.State == store.StateWorking {
		last := s.StateAt
		if s.LastActivityAt != nil && *s.LastActivityAt > last {
			last = *s.LastActivityAt
		}
		v.Stalled = nowMs-last > StalledAfter.Milliseconds()
	}
	return v
}

// placeDirectoryLaunches gives the views of directory launches their repository (console-api.md, "Sessions"). A
// directory launch names no repository of its own, and its launch item carries the home repository it took; such a
// session is in the project's repository whose checkout path on the session's machine holds its directory, the
// deepest one when checkouts nest, and in none when no checkout holds it. A launch that named another repository keeps
// it. It reads the checkouts in one query, and only when a view needs them.
func (c *Console) placeDirectoryLaunches(ctx context.Context, views []SessionView, machines map[string]store.Machine) error {
	var projectIDs, machineIDs []string
	for _, v := range views {
		if v.placeIn == "" {
			continue
		}
		if !slices.Contains(projectIDs, *v.ProjectID) {
			projectIDs = append(projectIDs, *v.ProjectID)
		}
		if !slices.Contains(machineIDs, v.MachineID) {
			machineIDs = append(machineIDs, v.MachineID)
		}
	}
	if len(projectIDs) == 0 {
		return nil
	}
	places, err := c.st.RepositoryPlaces(ctx, projectIDs, machineIDs)
	if err != nil {
		return err
	}
	for i := range views {
		v := &views[i]
		if v.placeIn == "" {
			continue
		}
		home, checkouts := checkoutsOn(places, *v.ProjectID, v.MachineID, machines[v.MachineID].Home())
		if v.launchRepository != "" && v.launchRepository != home {
			continue
		}
		v.Repository = deepestCheckout(v.placeIn, checkouts)
	}
	return nil
}

// checkoutPath is a repository's checkout path on a machine.
type checkoutPath struct{ slug, path string }

// checkoutsOn is the slug of a project's home repository and the checkout paths of its repositories on a machine:
// the machine's own path, or the repository's project path below the machine's home directory (data-model.md,
// "Checkout paths"). A repository with neither is left out.
func checkoutsOn(places []store.RepositoryPlace, projectID, machineID, machineHome string) (string, []checkoutPath) {
	type repository struct{ projectPath, explicit string }
	var home string
	var slugs []string
	repositories := map[string]*repository{}
	for _, p := range places {
		if p.ProjectID != projectID {
			continue
		}
		r, ok := repositories[p.Slug]
		if !ok {
			r = &repository{projectPath: p.ProjectPath}
			repositories[p.Slug] = r
			slugs = append(slugs, p.Slug)
		}
		if p.Home {
			home = p.Slug
		}
		if p.MachineID != nil && *p.MachineID == machineID && p.Path != nil {
			r.explicit = *p.Path
		}
	}
	var out []checkoutPath
	for _, slug := range slugs {
		r := repositories[slug]
		if r.explicit != "" {
			out = append(out, checkoutPath{slug, r.explicit})
		} else if p, ok := store.ExpandCheckoutPath(r.projectPath, machineHome); ok {
			out = append(out, checkoutPath{slug, p})
		}
	}
	return home, out
}

// deepestCheckout is the slug of the repository whose checkout path holds dir, the deepest one when checkouts nest,
// or "" when none holds it. A path holds dir when dir is the path or lies below it: /a/foo holds /a/foo/bar, not
// /a/foobar.
func deepestCheckout(dir string, checkouts []checkoutPath) string {
	dir = path.Clean(dir)
	best, depth := "", -1
	for _, c := range checkouts {
		root := path.Clean(c.path)
		if dir != root && !strings.HasPrefix(dir, strings.TrimSuffix(root, "/")+"/") {
			continue
		}
		if len(root) > depth {
			best, depth = c.slug, len(root)
		}
	}
	return best
}

// GenerationView is one provider session of a lane.
type GenerationView struct {
	Generation        int     `json:"generation"`
	ProviderSessionID *string `json:"provider_session_id"`
	StartReason       string  `json:"start_reason"`
	StartedAt         int64   `json:"started_at"`
	EndedAt           *int64  `json:"ended_at"`
	EndReason         *string `json:"end_reason"`
}

// JoinGrantView is an outstanding join token. It never holds the token or its digest.
type JoinGrantView struct {
	ID          string `json:"id"`
	MachineName string `json:"machine_name"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   int64  `json:"created_at"`
	ExpiresAt   int64  `json:"expires_at"`
}

// eventRecord renders a stored event in the nested envelope of the API.
func eventRecord(e store.Event) protocol.EventRecord {
	rec := protocol.EventRecord{
		Rev: e.Rev, ID: e.ID, Type: e.Type, Actor: protocol.Ref{Kind: e.ActorKind, ID: e.ActorID},
		Subject: protocol.Ref{Kind: e.SubjectKind, ID: e.SubjectID}, Data: e.Data, RecordedAt: e.RecordedAt,
		Traceparent: deref(e.Traceparent),
	}
	if e.OccurredAt != nil {
		rec.OccurredAt = *e.OccurredAt
	}
	if len(rec.Data) == 0 {
		rec.Data = json.RawMessage(`{}`)
	}
	return rec
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
