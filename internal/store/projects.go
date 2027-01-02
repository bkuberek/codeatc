package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Autonomy levels and merge policies from the projects table.
const (
	AutonomyManual     = "manual"
	AutonomySupervised = "supervised"
	AutonomyAutonomous = "autonomous"

	MergeOwner                  = "owner"
	MergeCoordinatorAfterReview = "coordinator_after_review"

	ReviewReviewerRole       = "reviewer_role"
	ReviewCoordinatorChooses = "coordinator_chooses"
	ReviewOtherProvider      = "other_provider"
)

// Defaults data-model.md sets for a new project.
const (
	DefaultMaxWorkers      = 3
	DefaultCeilingPct      = 80
	DefaultLaunchesPerHour = 12
)

// Project is a registry entry that launches and coordinators read.
type Project struct {
	ID               string  `db:"id"`
	Slug             string  `db:"slug"`
	Name             string  `db:"name"`
	HomeRepositoryID *string `db:"home_repository_id"`
	TrackerKind      string  `db:"tracker_kind"` // none, beads or files (data-model.md, "Projects")
	TrackerRef       *string `db:"tracker_ref"`  // beads: the database name or .beads; files: the glob; nil for none
	// TrackerConfig is the kind's settings (work.md, "Trackers"), {} when none; TrackerMachineID the machine whose atcd
	// reads the tracker, nil for the default (migration 0018).
	TrackerConfig               json.RawMessage `db:"tracker_config"`
	TrackerMachineID            *string         `db:"tracker_machine_id"`
	MemoryKind                  string          `db:"memory_kind"` // none or engram
	MemoryRef                   *string         `db:"memory_ref"`  // engram: the Engram project; nil for none
	BriefTemplate               string          `db:"brief_template"`
	Autonomy                    string          `db:"autonomy"`
	Paused                      bool            `db:"paused"`
	MergePolicy                 string          `db:"merge_policy"`
	ReviewPolicy                string          `db:"review_policy"`
	CoordinatorProvider         *string         `db:"coordinator_provider"`
	CoordinatorModel            *string         `db:"coordinator_model"`
	CoordinatorEffort           *string         `db:"coordinator_effort"`
	CoordinatorMachineID        *string         `db:"coordinator_machine_id"`
	CoordinatorBrief            string          `db:"coordinator_brief"`
	CoordinatorPrompt           string          `db:"coordinator_prompt"`
	WorkerPrompt                string          `db:"worker_prompt"`
	CoordinatorLaneID           *string         `db:"coordinator_lane_id"`
	CoordinatorAdopted          bool            `db:"coordinator_adopted"`
	MaxWorkers                  int             `db:"max_workers"`
	StopIdleWorkersAfterMinutes int             `db:"stop_idle_workers_after_minutes"`
	LaunchesPerHour             int             `db:"launches_per_hour"`
	AllowedMachineIDs           []string        `db:"allowed_machine_ids"`
	SubscriptionCeilingPct      int             `db:"subscription_ceiling_pct"`
	ClaudePermissionMode        string          `db:"claude_permission_mode"`
	CodexPermissionMode         string          `db:"codex_permission_mode"`
	Color                       *string         `db:"color"` // the web UI's colour, '#rrggbb' in lowercase; nil when none is chosen
	CreatedAt                   int64           `db:"created_at"`
	UpdatedAt                   int64           `db:"updated_at"`
	ArchivedAt                  *int64          `db:"archived_at"`
	// CoordinatorRestartResume makes the console's restart of a coordinator it launched resume the last
	// conversation (migration 0014; coordinators.md, "How the console applies this", Restart).
	CoordinatorRestartResume bool `db:"coordinator_restart_resume"`
	// TrustOwnWorktrees is "Trust the project's own worktrees automatically" (terminal.md, "First-run dialogs").
	TrustOwnWorktrees bool `db:"trust_own_worktrees"`
	// DoneKeepDays and DoneMaxItems are "Keep done items on the board for N days" and "Show at most M done items"
	// (migration 0051; work.md, "The Work page", Archived done items): the Work page filters the rest out.
	DoneKeepDays int `db:"done_keep_days"`
	DoneMaxItems int `db:"done_max_items"`
	// The stream settings (data-model.md, "Workstreams"): what happens to a tracker project no stream claims, the
	// tracker projects `create` leaves alone, and the delegation settings W3 and W4 read.
	StreamsFromTracker   string   `db:"streams_from_tracker"`
	StreamSkip           []string `db:"stream_skip"`
	LeadsAllowed         bool     `db:"leads_allowed"`
	LeadDepth            int      `db:"lead_depth"`
	MaxLeads             int      `db:"max_leads"`
	MaxLeadsPerStream    int      `db:"max_leads_per_stream"`
	StandingLeadsAllowed bool     `db:"standing_leads_allowed"`
	// Economy is the economy settings (migration 0057; data-model.md, "Projects"), an object whose absent keys take
	// their defaults; EconomySettings reads it.
	Economy json.RawMessage `db:"economy"`
}

const projectCols = `id, slug, name, home_repository_id, tracker_kind, tracker_ref, memory_kind, memory_ref,
  brief_template, autonomy, paused,
  merge_policy, review_policy, coordinator_provider, coordinator_model, coordinator_effort, coordinator_machine_id, coordinator_brief, coordinator_prompt, worker_prompt, coordinator_lane_id, coordinator_adopted, max_workers, launches_per_hour,
  allowed_machine_ids, subscription_ceiling_pct, claude_permission_mode, codex_permission_mode, color, created_at,
  updated_at, archived_at, coordinator_restart_resume, tracker_config, tracker_machine_id, stop_idle_workers_after_minutes, trust_own_worktrees,
  done_keep_days, done_max_items,
  streams_from_tracker, stream_skip, leads_allowed, lead_depth, max_leads, max_leads_per_stream, standing_leads_allowed, economy`

// colorPattern is the CHECK on projects.color.
var colorPattern = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// NormalizeColor reads a project's colour as the owner gives it: '#rrggbb' with hex digits in either case and
// blanks around it allowed. It answers the stored form, in lowercase, or "" for no colour, and ok is false for
// anything else.
func NormalizeColor(s string) (string, bool) {
	c := strings.ToLower(strings.TrimSpace(s))
	if c == "" || colorPattern.MatchString(c) {
		return c, true
	}
	return "", false
}

// NewProject describes a project to register. Zero fields take the defaults
// of the schema.
type NewProject struct {
	ID   string // generated when empty
	Slug string
	Name string
	// Repositories are added with the project; the first becomes its home repository.
	Repositories                []NewRepository
	TrackerKind                 string // "" is none
	TrackerRef                  string
	TrackerConfig               json.RawMessage // nil is {}
	TrackerMachineID            string          // "" is the default
	MemoryKind                  string          // "" is none
	MemoryRef                   string
	BriefTemplate               string
	CoordinatorPrompt           string // the coordinator's opening prompt; "" is the coordinator brief
	WorkerPrompt                string // put before every worker's opening prompt; "" is none
	Autonomy                    string
	MergePolicy                 string
	ReviewPolicy                string // empty: reviewer_role for a new project
	CoordinatorProvider         string
	CoordinatorModel            string
	CoordinatorEffort           string
	CoordinatorMachineID        string
	CoordinatorBrief            string
	MaxWorkers                  *int
	StopIdleWorkersAfterMinutes *int
	LaunchesPerHour             *int     // nil: DefaultLaunchesPerHour; 0 is no limit
	AllowedMachineIDs           []string // nil: the live machines marked for workers
	SubscriptionCeilingPct      int
	ClaudePermissionMode        string
	CodexPermissionMode         string
	Color                       string // '#rrggbb' in either case; "" is none
	// Economy is the economy settings, checked as MergeEconomy checks a patch; nil is {}.
	Economy json.RawMessage
}

// CreateProject registers a project and writes project.created, then adds its
// repositories, the first of which becomes its home repository. When
// AllowedMachineIDs is nil it holds the IDs of the live machines whose
// allow_workers is true (data-model.md, "Projects").
func (q *Queries) CreateProject(ctx context.Context, p NewProject, by string) (Project, error) {
	if !ValidSlug(p.Slug) {
		return Project{}, invalid("project slug %q does not match %s", p.Slug, slugPattern)
	}
	var out Project
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		id := p.ID
		if id == "" {
			id = q.newID()
		}
		allowed := p.AllowedMachineIDs
		if allowed == nil {
			var err error
			if allowed, err = q.defaultAllowedMachines(ctx); err != nil {
				return err
			}
		}
		// A new project's cap fits the project_worker_cap_max setting, read in this transaction: a named one is checked,
		// and the default is lowered to a ceiling below it (data-model.md, "Projects").
		ceiling, err := q.projectWorkerCapMaxNow(ctx)
		if err != nil {
			return err
		}
		maxWorkers := min(DefaultMaxWorkers, ceiling)
		if p.MaxWorkers != nil {
			maxWorkers = *p.MaxWorkers
			if err := checkWorkerCapCeiling(ceiling, "max_workers", maxWorkers); err != nil {
				return err
			}
		}
		launchesPerHour := DefaultLaunchesPerHour
		if p.LaunchesPerHour != nil {
			launchesPerHour = *p.LaunchesPerHour
		}
		color, ok := NormalizeColor(p.Color)
		if !ok {
			return invalid("color %q is #rrggbb", p.Color)
		}
		economy, err := MergeEconomy(nil, p.Economy)
		if err != nil {
			return err
		}
		idleMinutes := DefaultStopIdleWorkersAfterMinutes
		if p.StopIdleWorkersAfterMinutes != nil {
			idleMinutes = *p.StopIdleWorkersAfterMinutes
		}
		out, err = queryOne[Project](ctx, q.db, `
INSERT INTO projects (id, slug, name, tracker_kind, tracker_ref, autonomy,
  merge_policy, coordinator_provider, coordinator_machine_id, coordinator_brief, max_workers, allowed_machine_ids,
  subscription_ceiling_pct, claude_permission_mode, codex_permission_mode, created_at, updated_at, coordinator_model,
  memory_kind, memory_ref, brief_template, coordinator_prompt, worker_prompt, color, launches_per_hour,
  tracker_config, tracker_machine_id, coordinator_effort, review_policy, stop_idle_workers_after_minutes, economy)
VALUES ($1, $2, $3, coalesce($4, 'none'), $5, coalesce($6, 'manual'), coalesce($7, 'owner'), $8, $9,
  $10, $11, $12, $13, coalesce($14, 'default'), coalesce($15, 'default'), $16, $16, $17,
  coalesce($18, 'none'), $19, $20, $21, $22, $23, $24, $25, $26, $27, coalesce($28, 'reviewer_role'), $29, $30)
RETURNING `+projectCols,
			id, p.Slug, p.Name, nullString(p.TrackerKind),
			nullString(p.TrackerRef), nullString(p.Autonomy), nullString(p.MergePolicy),
			nullString(p.CoordinatorProvider), nullString(p.CoordinatorMachineID), p.CoordinatorBrief, maxWorkers,
			allowed, ceilingOrDefault(p.SubscriptionCeilingPct), nullString(p.ClaudePermissionMode),
			nullString(p.CodexPermissionMode), now, nullString(p.CoordinatorModel),
			nullString(p.MemoryKind), nullString(p.MemoryRef), p.BriefTemplate, p.CoordinatorPrompt, p.WorkerPrompt,
			nullString(color), launchesPerHour, []byte(orEmptyObject(p.TrackerConfig)), nullString(p.TrackerMachineID), nullString(p.CoordinatorEffort), nullString(p.ReviewPolicy), idleMinutes, []byte(economy))
		if err != nil {
			return fmt.Errorf("store: create project: %w", err)
		}
		// The registry is part of every machine's desired state (worker-protocol.md, "Desired state").
		if err := q.bumpAllDesiredRevs(ctx); err != nil {
			return err
		}
		repositories := make([]map[string]any, 0, len(p.Repositories))
		for _, r := range p.Repositories {
			created, err := q.insertRepository(ctx, id, r)
			if err != nil {
				return err
			}
			if out.HomeRepositoryID == nil {
				if err := q.setHome(ctx, id, &created.ID); err != nil {
					return err
				}
				out.HomeRepositoryID = &created.ID
			}
			repositories = append(repositories, created.changes())
		}
		data := map[string]any{
			"slug": out.Slug, "name": out.Name, "repositories": repositories, "home_repository_id": out.HomeRepositoryID,
			"tracker_kind": out.TrackerKind, "tracker_ref": out.TrackerRef, "tracker_config": out.TrackerConfig, "tracker_machine_id": out.TrackerMachineID, "memory_kind": out.MemoryKind, "memory_ref": out.MemoryRef,
			"brief_template":       map[string]int{"bytes": len(out.BriefTemplate)},
			"coordinator_prompt":   map[string]int{"bytes": len(out.CoordinatorPrompt)},
			"worker_prompt":        map[string]int{"bytes": len(out.WorkerPrompt)},
			"coordinator_provider": out.CoordinatorProvider, "coordinator_model": out.CoordinatorModel, "coordinator_effort": out.CoordinatorEffort,
			"autonomy": out.Autonomy, "merge_policy": out.MergePolicy, "review_policy": out.ReviewPolicy, "max_workers": out.MaxWorkers,
			"stop_idle_workers_after_minutes": out.StopIdleWorkersAfterMinutes,
			"economy":                         out.Economy,
			"launches_per_hour":               out.LaunchesPerHour, "allowed_machine_ids": out.AllowedMachineIDs, "subscription_ceiling_pct": out.SubscriptionCeilingPct,
		}
		if out.Color != nil {
			data["color"] = *out.Color
		}
		return q.emit(ctx, OwnerActor(by), "project.created", Subject{SubjectProject, id}, data)
	})
	return out, err
}

func ceilingOrDefault(n int) int {
	if n == 0 {
		return DefaultCeilingPct
	}
	return n
}

// defaultAllowedMachines is a new project's allowed machines when the owner names none: the live machines marked
// for workers at that moment, in one read of machines.
func (q *Queries) defaultAllowedMachines(ctx context.Context) ([]string, error) {
	rows, err := q.db.Query(ctx,
		"SELECT id FROM machines WHERE allow_workers AND revoked_at IS NULL ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("store: default allowed machines: %w", mapErr(err))
	}
	ids, err := collect(rows, scanValue[string])
	if err != nil {
		return nil, fmt.Errorf("store: default allowed machines: %w", mapErr(err))
	}
	return nonNil(ids), nil
}

// GetProject returns one project by ID.
func (q *Queries) GetProject(ctx context.Context, id string) (Project, error) {
	return queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1", id)
}

// LockProject reads a project FOR UPDATE in the caller's transaction: a change of its coordinator, its pause or its
// autonomy waits until the transaction ends, so a decision taken on what it read still holds when it commits.
func (q *Queries) LockProject(ctx context.Context, id string) (Project, error) {
	return q.lockProject(ctx, id)
}

// GetProjectBySlug returns one project by slug.
func (q *Queries) GetProjectBySlug(ctx context.Context, slug string) (Project, error) {
	return queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE slug = $1", slug)
}

// ListProjects returns projects by slug, with archived ones only when asked.
func (q *Queries) ListProjects(ctx context.Context, includeArchived bool) ([]Project, error) {
	return queryAll[Project](ctx, q.db,
		"SELECT "+projectCols+" FROM projects WHERE $1 OR archived_at IS NULL ORDER BY slug", includeArchived)
}

// ProjectUpdate patches a project. A nil field is left as it is. Autonomy and
// pause have their own functions, because they write their own events.
type ProjectUpdate struct {
	Name *string
	// TrackerKind and TrackerRef change together, and so do MemoryKind and MemoryRef: a kind other than none
	// needs its reference, and none has none (the table's constraints). A nil field is left as it is.
	TrackerKind                 *string
	TrackerRef                  *string // "" clears it
	TrackerConfig               *json.RawMessage
	TrackerMachineID            *string // "" clears it: the default
	MemoryKind                  *string
	MemoryRef                   *string // "" clears it
	BriefTemplate               *string // the owner's template of the brief; "" is the console's
	MergePolicy                 *string
	ReviewPolicy                *string
	CoordinatorProvider         *string // a new coordinator's provider; "" clears it, so the console starts none
	CoordinatorModel            *string // a new coordinator's model; "" clears it
	CoordinatorEffort           *string // a new coordinator's effort; "" clears it
	CoordinatorMachineID        *string // a new coordinator's machine; "" clears it: the default coordinator machine
	CoordinatorBrief            *string
	CoordinatorPrompt           *string // the coordinator's opening prompt; "" is the coordinator brief
	WorkerPrompt                *string // put before every worker's opening prompt; "" is none
	MaxWorkers                  *int
	StopIdleWorkersAfterMinutes *int
	LaunchesPerHour             *int // 0 is no limit
	AllowedMachineIDs           *[]string
	SubscriptionCeilingPct      *int
	ClaudePermissionMode        *string
	CodexPermissionMode         *string
	Color                       *string // '#rrggbb' in either case; "" clears it
	// CoordinatorRestartResume: the console's restarts of the coordinator resume its conversation.
	CoordinatorRestartResume *bool
	// TrustOwnWorktrees: atcd answers Claude Code's trust dialog for the project's own worktrees and checkouts.
	TrustOwnWorktrees *bool
	// DoneKeepDays and DoneMaxItems: the Work page's archive of done items (0 to 3650 days, 0 to 1000 items).
	DoneKeepDays *int
	DoneMaxItems *int
	// The stream settings (data-model.md, "Workstreams"). StreamSkip replaces the list.
	StreamsFromTracker   *string
	StreamSkip           *[]string
	LeadsAllowed         *bool
	LeadDepth            *int
	MaxLeads             *int
	MaxLeadsPerStream    *int
	StandingLeadsAllowed *bool
	// Economy is a merge patch of the economy settings (MergeEconomy): a key replaces its value, a null removes it.
	Economy *json.RawMessage
}

type setClause struct {
	cols    []string
	args    []any
	changed map[string]any
}

func (s *setClause) add(col string, v any, shown any) {
	s.args = append(s.args, v)
	s.cols = append(s.cols, col+" = $"+strconv.Itoa(len(s.args)+1)) // $1 is the project ID
	s.changed[col] = shown
}

// clause gives the columns of the patch whose value differs from the stored row's, so that a patch that changes
// nothing writes nothing.
func (u ProjectUpdate) clause(cur Project) *setClause {
	s := &setClause{changed: map[string]any{}}
	str := func(col string, p *string, stored string) {
		if p != nil && *p != stored {
			s.add(col, *p, *p)
		}
	}
	// The nullable columns take NULL for an empty string, so that a setting can be cleared.
	null := func(col string, p, stored *string) {
		if p == nil {
			return
		}
		was := ""
		if stored != nil {
			was = *stored
		}
		if *p != was {
			s.add(col, nullString(*p), nullString(*p))
		}
	}
	// A prompt is long text of the owner's: the event records its size, not the text.
	prompt := func(col string, p *string, stored string) {
		if p != nil && *p != stored {
			s.add(col, *p, map[string]int{"bytes": len(*p)})
		}
	}
	num := func(col string, p *int, stored int) {
		if p != nil && *p != stored {
			s.add(col, *p, *p)
		}
	}
	str("name", u.Name, cur.Name)
	str("tracker_kind", u.TrackerKind, cur.TrackerKind)
	null("tracker_ref", u.TrackerRef, cur.TrackerRef)
	null("tracker_machine_id", u.TrackerMachineID, cur.TrackerMachineID)
	if u.TrackerConfig != nil && !sameJSON(*u.TrackerConfig, cur.TrackerConfig) {
		config := *u.TrackerConfig
		if len(bytes.TrimSpace(config)) == 0 || string(bytes.TrimSpace(config)) == "null" {
			config = json.RawMessage(`{}`)
		}
		s.add("tracker_config", []byte(config), config)
	}
	str("memory_kind", u.MemoryKind, cur.MemoryKind)
	null("memory_ref", u.MemoryRef, cur.MemoryRef)
	str("merge_policy", u.MergePolicy, cur.MergePolicy)
	str("review_policy", u.ReviewPolicy, cur.ReviewPolicy)
	null("coordinator_provider", u.CoordinatorProvider, cur.CoordinatorProvider)
	null("coordinator_model", u.CoordinatorModel, cur.CoordinatorModel)
	null("coordinator_effort", u.CoordinatorEffort, cur.CoordinatorEffort)
	null("coordinator_machine_id", u.CoordinatorMachineID, cur.CoordinatorMachineID)
	null("color", u.Color, cur.Color)
	str("coordinator_brief", u.CoordinatorBrief, cur.CoordinatorBrief)
	prompt("coordinator_prompt", u.CoordinatorPrompt, cur.CoordinatorPrompt)
	prompt("worker_prompt", u.WorkerPrompt, cur.WorkerPrompt)
	prompt("brief_template", u.BriefTemplate, cur.BriefTemplate)
	str("claude_permission_mode", u.ClaudePermissionMode, cur.ClaudePermissionMode)
	str("codex_permission_mode", u.CodexPermissionMode, cur.CodexPermissionMode)
	num("max_workers", u.MaxWorkers, cur.MaxWorkers)
	num("launches_per_hour", u.LaunchesPerHour, cur.LaunchesPerHour)
	num("stop_idle_workers_after_minutes", u.StopIdleWorkersAfterMinutes, cur.StopIdleWorkersAfterMinutes)
	num("subscription_ceiling_pct", u.SubscriptionCeilingPct, cur.SubscriptionCeilingPct)
	num("done_keep_days", u.DoneKeepDays, cur.DoneKeepDays)
	num("done_max_items", u.DoneMaxItems, cur.DoneMaxItems)
	if u.CoordinatorRestartResume != nil && *u.CoordinatorRestartResume != cur.CoordinatorRestartResume {
		s.add("coordinator_restart_resume", *u.CoordinatorRestartResume, *u.CoordinatorRestartResume)
	}
	if u.TrustOwnWorktrees != nil && *u.TrustOwnWorktrees != cur.TrustOwnWorktrees {
		s.add("trust_own_worktrees", *u.TrustOwnWorktrees, *u.TrustOwnWorktrees)
	}
	if u.AllowedMachineIDs != nil && !slices.Equal(nonNil(*u.AllowedMachineIDs), nonNil(cur.AllowedMachineIDs)) {
		s.add("allowed_machine_ids", nonNil(*u.AllowedMachineIDs), nonNil(*u.AllowedMachineIDs))
	}
	str("streams_from_tracker", u.StreamsFromTracker, cur.StreamsFromTracker)
	if u.StreamSkip != nil && !slices.Equal(nonNil(*u.StreamSkip), nonNil(cur.StreamSkip)) {
		s.add("stream_skip", nonNil(*u.StreamSkip), nonNil(*u.StreamSkip))
	}
	flag := func(col string, p *bool, stored bool) {
		if p != nil && *p != stored {
			s.add(col, *p, *p)
		}
	}
	flag("leads_allowed", u.LeadsAllowed, cur.LeadsAllowed)
	flag("standing_leads_allowed", u.StandingLeadsAllowed, cur.StandingLeadsAllowed)
	num("lead_depth", u.LeadDepth, cur.LeadDepth)
	num("max_leads", u.MaxLeads, cur.MaxLeads)
	num("max_leads_per_stream", u.MaxLeadsPerStream, cur.MaxLeadsPerStream)
	return s
}

// UpdateProject applies the patch and writes project.updated with the changed
// columns and their new values. A field equal to the stored value is no change:
// a patch that changes nothing writes nothing and returns the project. A change
// of the colour alone moves no machine's desired state, which does not hold it.
func (q *Queries) UpdateProject(ctx context.Context, id string, u ProjectUpdate, by string) (Project, error) {
	if err := u.checkStreamSettings(); err != nil {
		return Project{}, err
	}
	if u.Color != nil {
		color, ok := NormalizeColor(*u.Color)
		if !ok {
			return Project{}, invalid("color %q is #rrggbb", *u.Color)
		}
		u.Color = &color
	}
	var out Project
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return fmt.Errorf("store: update project: %w", err)
		}
		out = cur
		// Only a new cap must fit the ceiling: a stored one above a lowered setting stays, and a patch that names it as it
		// is still saves its other fields (data-model.md, "Projects").
		if u.MaxWorkers != nil && *u.MaxWorkers != cur.MaxWorkers {
			ceiling, err := q.projectWorkerCapMaxNow(ctx)
			if err != nil {
				return err
			}
			if err := checkWorkerCapCeiling(ceiling, "max_workers", *u.MaxWorkers); err != nil {
				return err
			}
		}
		set := u.clause(cur)
		if u.Economy != nil {
			merged, err := MergeEconomy(cur.Economy, *u.Economy)
			if err != nil {
				return err
			}
			if !sameJSON(merged, cur.Economy) {
				set.add("economy", []byte(merged), merged)
			}
		}
		if len(set.cols) == 0 { // nothing differs from the stored row: no write, no event
			return nil
		}
		now := q.nowMs()
		args := append([]any{id}, set.args...)
		args = append(args, now)
		out, err = queryOne[Project](ctx, q.db,
			"UPDATE projects SET "+strings.Join(set.cols, ", ")+", updated_at = $"+strconv.Itoa(len(args))+
				" WHERE id = $1 RETURNING "+projectCols, args...)
		if err != nil {
			return fmt.Errorf("store: update project: %w", err)
		}
		if _, changed := set.changed["stop_idle_workers_after_minutes"]; changed {
			if _, err := q.db.Exec(ctx, "DELETE FROM idle_worker_watches WHERE lane_id IN (SELECT lane_id FROM sessions WHERE project_id = $1)", id); err != nil {
				return err
			}
		}
		if desiredChange(set.changed) {
			if err := q.bumpAllDesiredRevs(ctx); err != nil {
				return err
			}
		}
		return q.emit(ctx, OwnerActor(by), "project.updated", Subject{SubjectProject, id}, set.changed)
	})
	return out, err
}

// projectWorkerCapMaxNow is the project_worker_cap_max setting as the database holds it, for a write that checks a cap
// against it: the memory copy changes only after a settings write commits, so it can lag a transaction that took the
// events lock after that write. Every settings write holds the events lock, so inside a transaction the row cannot
// change under the caller. No stored row is the default.
func (q *Queries) projectWorkerCapMaxNow(ctx context.Context) (int, error) {
	raw, err := q.GetSetting(ctx, SettingProjectWorkerCapMax)
	if errors.Is(err, ErrNotFound) {
		return DefaultProjectWorkerCapMax, nil
	}
	if err != nil {
		return 0, err
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, fmt.Errorf("store: the stored %s is not an integer: %w", SettingProjectWorkerCapMax, err)
	}
	return n, nil
}

// checkWorkerCapCeiling refuses a worker cap above the ceiling, naming the field and the project_worker_cap_max
// setting (data-model.md, "Projects"). It is for a new value only: the caller leaves out a cap the row already holds.
func checkWorkerCapCeiling(ceiling int, field string, n int) error {
	if n > ceiling {
		return protocol.Invalid("%s is at most %d, the %s setting (Most workers a project may allow, in Settings)",
			field, ceiling, SettingProjectWorkerCapMax)
	}
	return nil
}

// SetCoordinatorLane records a coordinator session the console launched as the
// project's coordinator, or clears it with an empty lane ID.
func (q *Queries) SetCoordinatorLane(ctx context.Context, projectID, laneID string) error {
	return q.SetProjectCoordinator(ctx, projectID, laneID, false, SystemActor)
}

// SetProjectCoordinator records the project's coordinator session and whether
// the owner adopted it (an existing session the console did not launch) or the
// console launched it. An empty lane ID clears both. It writes project.updated
// with the actor.
func (q *Queries) SetProjectCoordinator(ctx context.Context, projectID, laneID string, adopted bool, by Actor) error {
	adopted = adopted && laneID != ""
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		tag, err := q.db.Exec(ctx,
			"UPDATE projects SET coordinator_lane_id = $2, coordinator_adopted = $3, updated_at = $4 WHERE id = $1",
			projectID, nullString(laneID), adopted, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set coordinator lane: %w", mapErr(err))
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		// A request that waits on another coordinator of the project goes to the owner (owner-requests.md), unless it
		// waits on a stream's coordinator.
		if err := q.escalateForProjectCoordinator(ctx, projectID, laneID); err != nil {
			return err
		}
		return q.emit(ctx, by, "project.updated", Subject{SubjectProject, projectID},
			map[string]any{"coordinator_lane_id": nullString(laneID), "coordinator_adopted": adopted})
	})
}

// ArchiveProject archives a project; it stays readable.
func (q *Queries) ArchiveProject(ctx context.Context, id, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		tag, err := q.db.Exec(ctx,
			"UPDATE projects SET archived_at = coalesce(archived_at, $2), updated_at = $2 WHERE id = $1 AND archived_at IS NULL", id, now)
		if err != nil {
			return fmt.Errorf("store: archive project: %w", mapErr(err))
		}
		if tag.RowsAffected() == 0 {
			if _, err := q.GetProject(ctx, id); err != nil {
				return err
			}
			return nil
		}
		if _, err := q.cancelPendingApprovals(ctx, id, "archived"); err != nil {
			return err
		}
		if err := q.pauseSchedulesOfProject(ctx, id); err != nil {
			return err
		}
		if err := q.bumpAllDesiredRevs(ctx); err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), "project.updated", Subject{SubjectProject, id}, map[string]any{"archived_at": now})
	})
}

// SetAutonomy changes the project's autonomy level and writes
// project.autonomy_changed. Setting manual cancels its pending approvals.
// Setting the current level changes nothing.
func (q *Queries) SetAutonomy(ctx context.Context, id, to, by string) (Project, error) {
	if !slices.Contains([]string{AutonomyManual, AutonomySupervised, AutonomyAutonomous}, to) {
		return Project{}, invalid("unknown autonomy level %q", to)
	}
	var out Project
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return fmt.Errorf("store: set autonomy: %w", err)
		}
		out = cur
		if cur.Autonomy == to {
			return nil
		}
		out, err = queryOne[Project](ctx, q.db,
			"UPDATE projects SET autonomy = $2, updated_at = $3 WHERE id = $1 RETURNING "+projectCols, id, to, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set autonomy: %w", err)
		}
		if to == AutonomyManual {
			if _, err := q.cancelPendingApprovals(ctx, id, "autonomy_manual"); err != nil {
				return err
			}
			// At manual the coordinator answers for no one: its workers' requests go to the owner.
			if err := q.escalateForProject(ctx, id, ""); err != nil {
				return err
			}
		}
		if to == AutonomyManual || cur.Autonomy == AutonomyManual {
			// The manual level holds the pending commands of the project's workers.
			if err := q.bumpMachinesWithPendingCommands(ctx, id); err != nil {
				return err
			}
		}
		return q.emit(ctx, OwnerActor(by), "project.autonomy_changed", Subject{SubjectProject, id},
			map[string]any{"from": cur.Autonomy, "to": to})
	})
	return out, err
}

// SetPaused pauses or resumes a project and writes project.paused or
// project.resumed. Pausing cancels its pending approvals. Setting the current
// value changes nothing.
func (q *Queries) SetPaused(ctx context.Context, id string, paused bool, by string) (Project, error) {
	var out Project
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return fmt.Errorf("store: set paused: %w", err)
		}
		out = cur
		if cur.Paused == paused {
			return nil
		}
		out, err = queryOne[Project](ctx, q.db,
			"UPDATE projects SET paused = $2, updated_at = $3 WHERE id = $1 RETURNING "+projectCols, id, paused, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set paused: %w", err)
		}
		typ := "project.resumed"
		if paused {
			typ = "project.paused"
			if _, err := q.cancelPendingApprovals(ctx, id, "paused"); err != nil {
				return err
			}
		} else if err := q.bumpMachinesWithQueuedFrom(ctx, id); err != nil {
			// The messages the pause held back are offered to their machines again.
			return err
		} else if err := q.bumpMachinesWithPendingCommands(ctx, id); err != nil {
			// And so are the pending commands of its workers.
			return err
		}
		return q.emit(ctx, OwnerActor(by), typ, Subject{SubjectProject, id}, nil)
	})
	return out, err
}

// StopProjectWorkers requests a graceful stop of every live managed worker, and
// every live session of an on-demand role, of the project and writes project.workers_stopped. A worker that has not started
// ends at once. It returns the lanes it asked to stop.
func (q *Queries) StopProjectWorkers(ctx context.Context, projectID, by string) ([]string, error) {
	var lanes []string
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if _, err := q.GetProject(ctx, projectID); err != nil {
			return err
		}
		// The project's on-demand role sessions stop with its workers; its standing roles run on, as its coordinator
		// does (roles.md, "Autonomy and kill switches").
		// A worker the console adopted after it ended its managed lane while the process ran is one of them
		// (launchedSQL): a switch that missed it would leave a worker running.
		workers, err := queryAll[struct {
			LaneID string `db:"lane_id"`
			Kind   string `db:"kind"`
		}](ctx, q.db, `SELECT s.lane_id, s.kind FROM sessions s
			WHERE s.project_id = $1 AND `+launchedSQL("s")+` AND s.state <> 'ended'
			  AND (s.role = 'worker' OR s.role IN (SELECT slug FROM project_roles WHERE project_id = $1 AND lifecycle = 'on_demand'))
			ORDER BY s.created_at`, projectID)
		if err != nil {
			return fmt.Errorf("store: stop project workers: %w", err)
		}
		for _, w := range workers {
			stop := StopRequest{Mode: StopGraceful, By: OwnerActor(by), ObservedConfirmed: w.Kind == KindObserved}
			if _, _, err := q.RequestStop(ctx, w.LaneID, stop); err != nil {
				return err
			}
			lanes = append(lanes, w.LaneID)
		}
		return q.emit(ctx, OwnerActor(by), "project.workers_stopped", Subject{SubjectProject, projectID},
			map[string]any{"lane_ids": nonNil(lanes)})
	})
	return lanes, err
}

// DefaultCheckoutPath is the path below a home directory where a repository's
// checkout lives when no row says otherwise: development/<owner>/<repo>, from
// the repository URL. It accepts https, ssh and scp-style URLs.
func DefaultCheckoutPath(repoURL string) (string, error) {
	p := strings.TrimSpace(repoURL)
	if i := strings.Index(p, "://"); i >= 0 {
		u, err := url.Parse(p)
		if err != nil {
			return "", invalid("repository URL %q does not parse", repoURL)
		}
		p = u.Path
	} else if i := strings.LastIndex(p, ":"); i >= 0 {
		p = p[i+1:]
	}
	p = strings.TrimSuffix(strings.TrimSuffix(strings.Trim(p, "/"), ".git"), "/")
	parts := strings.Split(p, "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" || parts[len(parts)-2] == "" {
		return "", invalid("repository URL %q has no owner and repository", repoURL)
	}
	return "development/" + parts[len(parts)-2] + "/" + parts[len(parts)-1], nil
}

// Setting keys in console_settings.
const (
	SettingHandsOff       = "hands_off"
	SettingTestedVersions = "tested_versions"
)

// GetSetting returns a console setting's JSON value, or ErrNotFound.
func (q *Queries) GetSetting(ctx context.Context, key string) (json.RawMessage, error) {
	var v json.RawMessage
	err := q.db.QueryRow(ctx, "SELECT value FROM console_settings WHERE key = $1", key).Scan(&v)
	if err != nil {
		return nil, mapErr(err)
	}
	return v, nil
}

// SetSetting writes a console setting.
func (q *Queries) SetSetting(ctx context.Context, key string, value any, by string) error {
	b, err := marshalData(value)
	if err != nil {
		return err
	}
	_, err = q.exec(ctx, `
INSERT INTO console_settings (key, value, updated_at, updated_by) VALUES ($1, $2, $3, $4)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
		key, b, q.nowMs(), by)
	if err != nil {
		return fmt.Errorf("store: set setting %s: %w", key, mapErr(err))
	}
	return nil
}

// HandsOff reports whether the global hands-off switch is on. The setting
// holds a JSON boolean; absent means off.
func (q *Queries) HandsOff(ctx context.Context) (bool, error) {
	raw, err := q.GetSetting(ctx, SettingHandsOff)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var on bool
	if err := json.Unmarshal(raw, &on); err != nil {
		return false, fmt.Errorf("store: hands_off setting is not a boolean: %w", err)
	}
	return on, nil
}

// SetHandsOff flips the global hands-off switch and writes
// console.hands_off_changed. Turning it on cancels every pending approval.
// Setting the current value changes nothing.
func (q *Queries) SetHandsOff(ctx context.Context, on bool, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.HandsOff(ctx)
		if err != nil {
			return err
		}
		if cur == on {
			return nil
		}
		if err := q.SetSetting(ctx, SettingHandsOff, on, by); err != nil {
			return err
		}
		if on {
			if _, err := q.cancelPendingApprovals(ctx, "", "hands_off"); err != nil {
				return err
			}
		} else if err := q.bumpMachinesWithQueuedFrom(ctx, ""); err != nil {
			return err
		} else if err := q.bumpMachinesWithPendingCommands(ctx, ""); err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), "console.hands_off_changed", Subject{SubjectConsole, ConsoleSubjectID},
			map[string]any{"on": on})
	})
}

// sameJSON says whether two JSON documents hold the same value; an empty or null one is {}.
func sameJSON(a, b json.RawMessage) bool {
	var va, vb any
	if err := json.Unmarshal(orEmptyObject(a), &va); err != nil {
		return false
	}
	if err := json.Unmarshal(orEmptyObject(b), &vb); err != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

func orEmptyObject(raw json.RawMessage) json.RawMessage {
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		return json.RawMessage(`{}`)
	}
	return raw
}

// consoleOnly are the project columns no machine's desired state holds: a change of them alone moves none.
var consoleOnly = map[string]bool{
	"color": true, "streams_from_tracker": true, "stream_skip": true, "leads_allowed": true, "lead_depth": true,
	"max_leads": true, "max_leads_per_stream": true, "standing_leads_allowed": true,
}

// desiredChange says whether a patch's changed columns include one that desired state holds.
func desiredChange(changed map[string]any) bool {
	for col := range changed {
		if !consoleOnly[col] {
			return true
		}
	}
	return false
}

// checkStreamSettings refuses a stream setting data-model.md, "Workstreams" does not take (400 invalid), and keeps
// stream_skip's tracker project IDs in lowercase, each once.
func (u *ProjectUpdate) checkStreamSettings() error {
	if u.StreamsFromTracker != nil && *u.StreamsFromTracker != protocol.StreamsPropose && *u.StreamsFromTracker != protocol.StreamsCreate {
		return protocol.Invalid("streams_from_tracker is propose or create")
	}
	if u.LeadDepth != nil && (*u.LeadDepth < 2 || *u.LeadDepth > 3) {
		return protocol.Invalid("lead_depth is 2 or 3")
	}
	if u.MaxLeads != nil && (*u.MaxLeads < 1 || *u.MaxLeads > protocol.MaxStreams) {
		return protocol.Invalid("max_leads is from 1 to %d", protocol.MaxStreams)
	}
	if u.MaxLeadsPerStream != nil && (*u.MaxLeadsPerStream < 1 || *u.MaxLeadsPerStream > 4) {
		return protocol.Invalid("max_leads_per_stream is from 1 to 4")
	}
	if u.StreamSkip != nil {
		skip := make([]string, 0, len(*u.StreamSkip))
		for _, id := range *u.StreamSkip {
			id = strings.ToLower(strings.TrimSpace(id))
			if !protocol.ValidTrackerProjectID(id) {
				return protocol.Invalid("stream_skip holds tracker project IDs (Linear project UUIDs)")
			}
			if !slices.Contains(skip, id) {
				skip = append(skip, id)
			}
		}
		if len(skip) > protocol.MaxStreamSkip {
			return protocol.Invalid("stream_skip holds at most %d tracker projects", protocol.MaxStreamSkip)
		}
		u.StreamSkip = &skip
	}
	return nil
}
