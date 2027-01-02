package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Session enumerations from the sessions table's CHECK constraints.
const (
	ProviderClaude = "claude"
	ProviderCodex  = "codex"

	KindManaged  = "managed"
	KindObserved = "observed"

	RoleWorker      = "worker"
	RoleCoordinator = "coordinator"
	RoleDriven      = "driven"

	StatePending         = "pending"
	StateStarting        = "starting"
	StateWorking         = "working"
	StateWaitingForInput = "waiting_for_input"
	StateIdle            = "idle"
	StateEnded           = "ended"

	StateSourceRegistry   = "registry"
	StateSourceTranscript = "transcript"
	StateSourceRollout    = "rollout"
	StateSourceProcess    = "process"
	StateSourceConsole    = "console"

	StopGraceful = "graceful"
	StopKill     = "kill"

	EndExited         = "exited"
	EndDormant        = "dormant"
	EndStopped        = "stopped"
	EndKilled         = "killed"
	EndLaunchFailed   = "launch_failed"
	EndLaunchExpired  = "launch_expired"
	EndProcessGone    = "process_gone"
	EndMachineRevoked = "machine_revoked"

	StartInitial    = "initial"
	StartDiscovered = "discovered"
	StartClear      = "clear"
	StartResume     = "resume"
	StartRelaunch   = "relaunch"

	WorktreeNone    = "none"
	WorktreePresent = "present"
	WorktreeKept    = "kept"
	WorktreeRemoved = "removed"
)

// DefaultLaunchTTL and MaxLaunchTTL are the launch expiry bounds in
// terminal.md: 10 minutes by default, up to 24 hours on request.
const (
	DefaultLaunchTTL = 10 * time.Minute
	MaxLaunchTTL     = 24 * time.Hour
)

// activityEventInterval is how often session.activity may be written per lane.
const activityEventInterval = time.Minute

// Session is one lane: a managed launch or an observed process.
type Session struct {
	StopKeepWorktree      bool            `db:"stop_keep_worktree"`
	IdleStopInvalidatedAt *int64          `db:"idle_stop_invalidated_at"`
	StopIdleStateAt       *int64          `db:"stop_idle_state_at"`
	LaneID                string          `db:"lane_id"`
	Handle                string          `db:"handle"`
	HandleSetAt           int64           `db:"handle_set_at"`
	MachineID             string          `db:"machine_id"`
	ProjectID             *string         `db:"project_id"`
	ParentLaneID          *string         `db:"parent_lane_id"`
	Provider              string          `db:"provider"`
	Kind                  string          `db:"kind"`
	Role                  string          `db:"role"`
	State                 string          `db:"state"`
	StateReason           *string         `db:"state_reason"`
	StateSource           *string         `db:"state_source"`
	StateAt               int64           `db:"state_at"`
	Generation            int             `db:"generation"`
	ProviderSessionID     *string         `db:"provider_session_id"`
	LaunchID              *string         `db:"launch_id"`
	LaunchSpec            json.RawMessage `db:"launch_spec"`
	LaunchExpiresAt       *int64          `db:"launch_expires_at"`
	ApprovalID            *string         `db:"approval_id"`
	CoordinatorLaneID     *string         `db:"coordinator_lane_id"`
	TerminalKind          *string         `db:"terminal_kind"`
	TTY                   *string         `db:"tty"`
	TmuxSocket            *string         `db:"tmux_socket"`
	TmuxConsole           bool            `db:"tmux_console"`
	TmuxTarget            *string         `db:"tmux_target"`
	PID                   *int            `db:"pid"`
	ProcessStartedAt      *int64          `db:"process_started_at"`
	ClientPID             *int            `db:"client_pid"`
	CWD                   *string         `db:"cwd"`
	WorktreePath          *string         `db:"worktree_path"`
	WorktreeState         string          `db:"worktree_state"`
	Branch                *string         `db:"branch"`
	IssueRef              *string         `db:"issue_ref"`
	Title                 *string         `db:"title"`
	Model                 *string         `db:"model"`
	Effort                *string         `db:"effort"`
	CLIVersion            *string         `db:"cli_version"`
	Entrypoint            *string         `db:"entrypoint"`
	Subagents             int             `db:"subagents"`
	Messaging             json.RawMessage `db:"messaging"`
	SubagentList          json.RawMessage `db:"subagent_list"` // migration 0053; session-discovery.md, "Subagents"
	Warnings              []string        `db:"warnings"`
	LastActivityAt        *int64          `db:"last_activity_at"`
	StopRequestedAt       *int64          `db:"stop_requested_at"`
	StopRequestedBy       *string         `db:"stop_requested_by"`
	StopMode              *string         `db:"stop_mode"`
	StartedAt             *int64          `db:"started_at"`
	EndedAt               *int64          `db:"ended_at"`
	EndReason             *string         `db:"end_reason"`
	CreatedAt             int64           `db:"created_at"`
	UpdatedAt             int64           `db:"updated_at"`
	// ResumedFromLaneID is the ended observed lane a Resume here lane continues (migration 0014).
	ResumedFromLaneID *string `db:"resumed_from_lane_id"`
	// WorkState, WorkNote and WorkAt are what the session last said with atc_progress (migration 0018; work.md).
	WorkState          *string `db:"work_state"`
	WorkNote           *string `db:"work_note"`
	WorkAt             *int64  `db:"work_at"`
	WorkItemProjectID  *string `db:"work_item_project_id"`
	WorkItemGeneration *int    `db:"work_item_generation"`
	WorkItemRef        *string `db:"work_item_ref"`
	// WorkDone and WorkTotal are the steps of atc_progress, both set or both null (migration 0021; work.md).
	WorkDone  *int `db:"work_done"`
	WorkTotal *int `db:"work_total"`
	// StreamID is the workstream the session works for (data-model.md, "Workstreams"): set by its launch, kept by a
	// relaunch, taken from the served lane by a role launch with for_lane and from the parent by a nested session.
	StreamID *string `db:"stream_id"`
	// Tier is the tier the launch ran at (migration 0054), and TierReason the coordinator's one line on why
	// (migration 0058; coordinators.md, "Tiers"). Both are empty for a launch that named none and resolved none.
	Tier       string `db:"tier"`
	TierReason string `db:"tier_reason"`
	// EscalatedFromLaneID is the lane of the failed attempt this launch escalated to a higher tier (migration 0059;
	// coordinators.md, "Escalation"), or nil. A relaunch keeps it.
	EscalatedFromLaneID *string `db:"escalated_from_lane_id"`
	// Lead is 1 for an on-demand lead and 2 for a sub-lead, 0 for any other session (coordinators.md, "Leads"): a
	// session with the coordinator role that counts on its machine's cap and in its project's launch rate (migration 0060).
	Lead int `db:"lead"`
}

const sessionCols = `lane_id, handle, handle_set_at, machine_id, project_id, provider, kind, role, state, state_reason, state_source,
  state_at, generation, provider_session_id, launch_id, launch_spec, launch_expires_at, approval_id,
  coordinator_lane_id, terminal_kind, tty, tmux_socket, tmux_console, tmux_target, pid, process_started_at,
  client_pid, cwd, worktree_path, worktree_state, branch, issue_ref, title, model, effort, cli_version,
  entrypoint, subagents, messaging, warnings, last_activity_at, stop_requested_at, stop_requested_by,
  stop_mode, started_at, ended_at, end_reason, created_at, updated_at, resumed_from_lane_id, work_state, work_note, work_at,
  work_done, work_total, parent_lane_id, idle_stop_invalidated_at, stop_idle_state_at, stop_keep_worktree, subagent_list, stream_id, tier, tier_reason, escalated_from_lane_id, lead, work_item_project_id, work_item_generation, work_item_ref`

// HasCurrentProgress reports whether progress still belongs to this task context.
func (s Session) HasCurrentProgress() bool {
	return s.WorkItemGeneration != nil && *s.WorkItemGeneration == s.Generation &&
		deref(s.WorkItemProjectID) == deref(s.ProjectID) && deref(s.WorkItemRef) == deref(s.IssueRef)
}

// Live reports whether the session has not ended.
func (s Session) Live() bool { return s.State != StateEnded }

// GenerationRow is one provider session of a lane.
type GenerationRow struct {
	LaneID            string  `db:"lane_id"`
	Generation        int     `db:"generation"`
	ProviderSessionID *string `db:"provider_session_id"`
	StartReason       string  `db:"start_reason"`
	StartedAt         int64   `db:"started_at"`
	EndedAt           *int64  `db:"ended_at"`
	EndReason         *string `db:"end_reason"`
}

const generationCols = "lane_id, generation, provider_session_id, start_reason, started_at, ended_at, end_reason"

// GetSession returns one session by lane ID.
func (q *Queries) GetSession(ctx context.Context, laneID string) (Session, error) {
	return queryOne[Session](ctx, q.db, "SELECT "+sessionCols+" FROM sessions WHERE lane_id = $1", laneID)
}

// GetSessionByLaunchID returns the managed session of a launch.
func (q *Queries) GetSessionByLaunchID(ctx context.Context, launchID string) (Session, error) {
	return queryOne[Session](ctx, q.db, "SELECT "+sessionCols+" FROM sessions WHERE launch_id = $1", launchID)
}

// FindLiveSessionByProcess returns the live session that owns a process key,
// the identity rule of an observed lane.
func (q *Queries) FindLiveSessionByProcess(ctx context.Context, machineID string, pid int, startedAt int64) (Session, error) {
	return queryOne[Session](ctx, q.db, `SELECT `+sessionCols+` FROM sessions
		WHERE machine_id = $1 AND pid = $2 AND process_started_at = $3 AND state <> 'ended'`,
		machineID, pid, startedAt)
}

// lineageOf is the condition that the session aliased l is the managed lane that the session aliased s descends
// from: an ended managed lane of the same machine, provider and process key, ended as gone (process_gone or exited)
// with no stop requested, and created before s. The console adopted that lane's process when it ended the lane
// while the process ran, and the adopted session stays the launch's (worker-protocol.md, "Heartbeat"). Retention
// keeps an ended lane 400 days, longer than any process lives.
func lineageOf(l, s string) string {
	return lineageMatch(l, s+".machine_id", s+".pid", s+".process_started_at", s+".provider", s+".created_at", s+".lane_id")
}

// lineageMatch is lineageOf with each part of the descendant given as an SQL expression: a column or a parameter.
func lineageMatch(l, machine, pid, start, provider, created, lane string) string {
	return l + ".machine_id = " + machine + " AND " + l + ".pid = " + pid + " AND " +
		l + ".process_started_at = " + start + " AND " + l + ".provider = " + provider + " AND " +
		l + ".kind = 'managed' AND " + l + ".state = 'ended' AND " + l + ".end_reason IN ('process_gone', 'exited') AND " +
		l + ".stop_requested_at IS NULL AND " + l + ".created_at <= " + created + " AND " + l + ".lane_id <> " + lane
}

// launchedSQL is the condition that the session aliased s is a launch's: managed, or the observed session the
// console adopted from a managed lane it ended while the process ran, while it still holds that lane's role and
// coordinator (the owner can give it another role, or release it). The kill switches and the idle-worker stop select
// their workers with it (coordinators.md, "How the console applies this").
//
// Like FindLaunchLineage, it reads the newest lineage only (by ended_at, then lane_id): no newer one may exist.
func launchedSQL(s string) string {
	return "(" + s + ".kind = 'managed' OR (" + s + ".kind = 'observed' AND EXISTS (SELECT 1 FROM sessions lineage WHERE " +
		lineageOf("lineage", s) + " AND lineage.role = " + s + ".role" +
		" AND coalesce(lineage.coordinator_lane_id, '') = coalesce(" + s + ".coordinator_lane_id, '')" +
		" AND NOT EXISTS (SELECT 1 FROM sessions newer WHERE " + lineageOf("newer", s) +
		" AND (newer.ended_at > lineage.ended_at OR (newer.ended_at = lineage.ended_at AND newer.lane_id > lineage.lane_id))))))"
}

// FindLaunchLineage returns the managed lane an observed session descends from (lineageOf), the newest when there
// are several. ErrNotFound when there is none.
func (q *Queries) FindLaunchLineage(ctx context.Context, s Session) (Session, error) {
	if s.Kind != KindObserved || s.PID == nil || s.ProcessStartedAt == nil {
		return Session{}, ErrNotFound
	}
	return queryOne[Session](ctx, q.db, `SELECT `+prefixed("lineage", sessionCols)+` FROM sessions lineage JOIN sessions s ON s.lane_id = $1
		WHERE `+lineageOf("lineage", "s")+`
		ORDER BY lineage.ended_at DESC, lineage.lane_id DESC LIMIT 1`, s.LaneID)
}

// FindLaunchOfProcess returns the managed lane a process about to be discovered descends from, as FindLaunchLineage
// does for a session: the console discovers an adopted worker again with its launch's ownership after the absence
// rule ended its observed lane (worker-protocol.md, "Heartbeat"). ErrNotFound when there is none.
func (q *Queries) FindLaunchOfProcess(ctx context.Context, machineID, provider string, pid int, startedAt int64) (Session, error) {
	return queryOne[Session](ctx, q.db, `SELECT `+prefixed("lineage", sessionCols)+` FROM sessions lineage
		WHERE `+lineageMatch("lineage", "$1", "$2", "$3", "$4", "$5", "''")+`
		ORDER BY lineage.ended_at DESC, lineage.lane_id DESC LIMIT 1`, machineID, pid, startedAt, provider, q.nowMs())
}

// FindPredecessorOfProcess returns the newest ended observed session of a process key created at or after since:
// the session a process had before the console discovers it again. Its role and coordinator say whether the owner
// still left it to its launch, which a new lane must not undo (worker-protocol.md, "Heartbeat"). ErrNotFound when
// there is none.
func (q *Queries) FindPredecessorOfProcess(ctx context.Context, machineID, provider string, pid int, startedAt, since int64) (Session, error) {
	return queryOne[Session](ctx, q.db, `SELECT `+sessionCols+` FROM sessions
		WHERE machine_id = $1 AND pid = $2 AND process_started_at = $3 AND provider = $4 AND kind = 'observed'
		  AND state = 'ended' AND created_at >= $5
		ORDER BY ended_at DESC, created_at DESC, lane_id DESC LIMIT 1`, machineID, pid, startedAt, provider, since)
}

// ListGenerations returns a lane's generations, oldest first.
func (q *Queries) ListGenerations(ctx context.Context, laneID string) ([]GenerationRow, error) {
	return queryAll[GenerationRow](ctx, q.db,
		"SELECT "+generationCols+" FROM session_generations WHERE lane_id = $1 ORDER BY generation", laneID)
}

// SessionFilter selects sessions. Zero fields do not filter.
type SessionFilter struct {
	MachineID string
	ProjectID string
	StreamID  string
	Provider  string
	Role      string
	// CapCounted keeps the sessions a machine's worker cap counts: every one that is neither a coordinator nor
	// driven, workers and role sessions alike (roles.md, "Limits"), and on-demand leads, which hold the coordinator role
	// (coordinators.md, "Leads").
	CapCounted bool
	// Leads keeps on-demand leads and sub-leads.
	Leads        bool
	Kind         string
	States       []string
	Live         bool  // state <> 'ended'
	CreatedSince int64 // created_at >= CreatedSince, epoch ms
	Limit        int
}

func (f SessionFilter) where() (string, []any) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.MachineID != "" {
		add("machine_id = ?", f.MachineID)
	}
	if f.ProjectID != "" {
		add("project_id = ?", f.ProjectID)
	}
	if f.StreamID != "" {
		add("stream_id = ?", f.StreamID)
	}
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.Role != "" {
		add("role = ?", f.Role)
	}
	if f.CapCounted {
		conds = append(conds, "(role NOT IN ('coordinator', 'driven') OR lead > 0)", "parent_lane_id IS NULL")
	}
	if f.Leads {
		conds = append(conds, "lead > 0")
	}
	if f.Kind != "" {
		add("kind = ?", f.Kind)
	}
	if len(f.States) > 0 {
		add("state = ANY(?)", f.States)
	}
	if f.Live {
		conds = append(conds, "state <> 'ended'")
	}
	if f.CreatedSince > 0 {
		add("created_at >= ?", f.CreatedSince)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListSessions returns the matching sessions, oldest first.
func (q *Queries) ListSessions(ctx context.Context, f SessionFilter) ([]Session, error) {
	where, args := f.where()
	args = append(args, clampLimit(f.Limit))
	return queryAll[Session](ctx, q.db,
		"SELECT "+sessionCols+" FROM sessions"+where+" ORDER BY created_at, lane_id LIMIT $"+strconv.Itoa(len(args)), args...)
}

// CountSessions counts the matching sessions. The coordinator limits use it:
// live workers of a project or machine, launches in the last hour.
func (q *Queries) CountSessions(ctx context.Context, f SessionFilter) (int, error) {
	where, args := f.where()
	var n int
	err := q.db.QueryRow(ctx, "SELECT count(*) FROM sessions"+where, args...).Scan(&n)
	return n, mapErr(err)
}

// Discovered is the first sight of an observed process.
type Discovered struct {
	ParentLaneID string
	LaneID       string // generated when empty
	MachineID    string
	ProjectID    string
	Provider     string
	Role         string // defaults to driven
	// CoordinatorLaneID is the coordinator that launched the managed lane whose process the console adopts: the
	// adopted session keeps the launch's ownership (worker-protocol.md, "Heartbeat").
	CoordinatorLaneID string
	// StreamID is the parent's stream of a nested session, or the stream of the launch an adopted process descends from.
	StreamID          string
	State             string // not pending, not ended
	StateReason       string
	StateSource       string
	StateAt           int64 // defaults to now
	ProviderSessionID string
	TerminalKind      string
	TTY               string
	TmuxSocket        string
	TmuxConsole       bool
	TmuxTarget        string
	PID               *int
	ProcessStartedAt  *int64
	ClientPID         *int
	CWD               string
	Branch            string
	Title             string
	Model             string
	Effort            string
	CLIVersion        string
	Entrypoint        string
	Subagents         int
	SubagentList      json.RawMessage
	Messaging         json.RawMessage
	Warnings          []string
	LastActivityAt    *int64
	StartedAt         *int64
	// HandlePrefix is the prefix of the new session's default handle (protocol.HandlePrefix); empty reads it from
	// the project and the machine.
	HandlePrefix string
	// HandleName is a name the new session's handle derives from instead of the default (HandleSource.Name): the
	// handle of the managed lane whose process the console adopts, which keeps it, so the new one takes a suffix.
	HandleName string
}

// DiscoverSession records an observed session and its first generation, keyed
// by (machine, pid, process start) while the session lives. It is idempotent:
// a live session with the same process key is returned unchanged with created
// false. It writes session.discovered for a new lane.
func (q *Queries) DiscoverSession(ctx context.Context, d Discovered) (Session, bool, error) {
	if d.PID != nil && d.ProcessStartedAt == nil {
		return Session{}, false, invalid("a process key needs the pid and the process start time")
	}
	if d.State == StatePending || d.State == StateEnded || d.State == "" {
		return Session{}, false, invalid("a discovered session cannot start in state %q", d.State)
	}
	role := d.Role
	if role == "" {
		role = RoleDriven
	}
	var out Session
	var created bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		laneID := d.LaneID
		if laneID == "" {
			laneID = q.newID()
		}
		stateAt := d.StateAt
		if stateAt == 0 {
			stateAt = now
		}
		startedAt := d.StartedAt
		if startedAt == nil {
			startedAt = &now
		}
		if d.PID != nil {
			// A live session already owns the process: nothing is created, and no handle is spent.
			existing, err := q.FindLiveSessionByProcess(ctx, d.MachineID, *d.PID, *d.ProcessStartedAt)
			if err == nil {
				out = existing
				return nil
			}
			if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		handle, err := q.assignHandle(ctx, laneID, d.MachineID, d.ProjectID, HandleSource{Name: d.HandleName, Prefix: d.HandlePrefix, Role: role})
		if err != nil {
			return err
		}
		rows, err := q.db.Query(ctx, `
INSERT INTO sessions (lane_id, machine_id, project_id, provider, kind, role, state, state_reason, state_source,
  state_at, provider_session_id, terminal_kind, tty, tmux_socket, tmux_console, tmux_target, pid,
  process_started_at, client_pid, cwd, branch, title, model, effort, cli_version, entrypoint, subagents,
  messaging, warnings, last_activity_at, started_at, created_at, updated_at, handle, handle_set_at, parent_lane_id,
  coordinator_lane_id, subagent_list, stream_id)
VALUES ($1, $2, $3, $4, 'observed', $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21,
  $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $31, $32, $31, $33, $34, $35, $36)
ON CONFLICT (machine_id, pid, process_started_at) WHERE state <> 'ended' AND pid IS NOT NULL DO NOTHING
RETURNING `+sessionCols,
			laneID, d.MachineID, nullString(d.ProjectID), d.Provider, role, d.State, nullString(d.StateReason),
			nullString(d.StateSource), stateAt, nullString(d.ProviderSessionID), nullString(d.TerminalKind),
			nullString(d.TTY), nullString(d.TmuxSocket), d.TmuxConsole, nullString(d.TmuxTarget), d.PID,
			d.ProcessStartedAt, d.ClientPID, nullString(d.CWD), nullString(d.Branch), nullString(d.Title),
			nullString(d.Model), nullString(d.Effort), nullString(d.CLIVersion), nullString(d.Entrypoint),
			d.Subagents, jsonArg(d.Messaging, "{}"), nonNil(d.Warnings), d.LastActivityAt, *startedAt, now, handle, nullString(d.ParentLaneID),
			nullString(d.CoordinatorLaneID), jsonArg(d.SubagentList, "[]"), nullString(d.StreamID))
		if err != nil {
			return fmt.Errorf("store: discover session: %w", mapErr(err))
		}
		inserted, err := collectSessions(rows)
		if err != nil {
			return fmt.Errorf("store: discover session: %w", mapErr(err))
		}
		if len(inserted) == 0 {
			if d.PID == nil {
				return fmt.Errorf("store: discover session: no row inserted")
			}
			out, err = q.FindLiveSessionByProcess(ctx, d.MachineID, *d.PID, *d.ProcessStartedAt)
			return err
		}
		out, created = inserted[0], true
		if _, err := q.db.Exec(ctx, `
INSERT INTO session_generations (lane_id, generation, provider_session_id, start_reason, started_at)
VALUES ($1, 1, $2, 'discovered', $3)`, laneID, nullString(d.ProviderSessionID), *startedAt); err != nil {
			return fmt.Errorf("store: discover session: %w", mapErr(err))
		}
		return q.emit(ctx, MachineActor(d.MachineID), "session.discovered", Subject{SubjectSession, laneID}, map[string]any{
			"handle": out.Handle, "provider": out.Provider, "pid": out.PID, "process_started_at": out.ProcessStartedAt,
			"client_pid": out.ClientPID, "cwd": out.CWD, "terminal_kind": out.TerminalKind, "tty": out.TTY,
			"tmux_socket": out.TmuxSocket, "tmux_console": out.TmuxConsole, "tmux_target": out.TmuxTarget,
			"provider_session_id": out.ProviderSessionID, "title": out.Title, "model": out.Model,
			"effort": out.Effort, "branch": out.Branch, "cli_version": out.CLIVersion,
			"entrypoint": out.Entrypoint, "messaging": out.Messaging, "warnings": out.Warnings,
		})
	})
	return out, created, err
}

func collectSessions(rows interface {
	Close()
	Next() bool
	Err() error
	Scan(...any) error
}) ([]Session, error) {
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.LaneID, &s.Handle, &s.HandleSetAt, &s.MachineID, &s.ProjectID, &s.Provider, &s.Kind, &s.Role, &s.State,
			&s.StateReason, &s.StateSource, &s.StateAt, &s.Generation, &s.ProviderSessionID, &s.LaunchID,
			&s.LaunchSpec, &s.LaunchExpiresAt, &s.ApprovalID, &s.CoordinatorLaneID, &s.TerminalKind, &s.TTY,
			&s.TmuxSocket, &s.TmuxConsole, &s.TmuxTarget, &s.PID, &s.ProcessStartedAt, &s.ClientPID, &s.CWD,
			&s.WorktreePath, &s.WorktreeState, &s.Branch, &s.IssueRef, &s.Title, &s.Model, &s.Effort,
			&s.CLIVersion, &s.Entrypoint, &s.Subagents, &s.Messaging, &s.Warnings, &s.LastActivityAt,
			&s.StopRequestedAt, &s.StopRequestedBy, &s.StopMode, &s.StartedAt, &s.EndedAt, &s.EndReason,
			&s.CreatedAt, &s.UpdatedAt, &s.ResumedFromLaneID, &s.WorkState, &s.WorkNote, &s.WorkAt,
			&s.WorkDone, &s.WorkTotal, &s.ParentLaneID, &s.IdleStopInvalidatedAt, &s.StopIdleStateAt, &s.StopKeepWorktree, &s.SubagentList, &s.StreamID, &s.Tier, &s.TierReason, &s.EscalatedFromLaneID, &s.Lead, &s.WorkItemProjectID, &s.WorkItemGeneration, &s.WorkItemRef); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// LaunchRequest is a managed launch the console accepts.
type LaunchRequest struct {
	// Check runs after idempotency under the write lock, before any launch writes.
	Check func(context.Context, *Queries, *LaunchRequest) error

	// QueueID permits only the runner to consume a launch ID reserved by this queued entry.
	QueueID           string
	LaneID            string // generated when empty
	LaunchID          string // required; a retry reuses it and creates nothing
	MachineID         string
	ProjectID         string
	Provider          string
	Role              string          // worker, coordinator, driven, or a role of the project (checked in the transaction)
	Spec              json.RawMessage // the desired-state launch item
	ExpiresAt         int64           // epoch ms; defaults to now + DefaultLaunchTTL
	CoordinatorLaneID string
	ApprovalID        string
	// StreamID is the workstream of the project the session works for, "" for none (data-model.md, "Workstreams").
	StreamID string
	// Lead marks the launch of an on-demand lead (1) or a sub-lead (2) (coordinators.md, "Leads").
	Lead        int
	IssueRef    string
	Branch      string
	Mode        string // checkout or worktree, for the event
	PromptBytes int
	Model       string
	Effort      string
	// Tier is the tier the launch resolved its model and effort from, and TierReason the coordinator's reason for it
	// (coordinators.md, "Tiers"); both empty when the launch has none.
	Tier       string
	TierReason string
	// TierOverride names the fields (model, effort) the launch set over its tier's entry, for session.launch_requested.
	TierOverride []string
	// TierEffortDropped says the tier's effort was dropped on a machine whose atcd cannot apply one.
	TierEffortDropped bool
	// EscalatedFromLaneID is the lane of the failed attempt the launch escalates (coordinators.md, "Escalation"), or
	// empty.
	EscalatedFromLaneID string
	// Title is the session's name until discovery reports the one the CLI shows: the launch's name, or its handle
	// when the launch gave none.
	Title       string
	RequestedBy Actor
	// Handle says what the new session's handle comes from: the launch's name, else the default for the project
	// and the role (HandleSource.Role defaults to Role).
	Handle HandleSource

	// StartReason is the start reason of generation 1: initial, relaunch for a role machine failover,
	// or resume for a Resume here lane, which also names
	// the observed lane it continues in ResumedFromLaneID (terminal.md, "Resume here").
	StartReason       string
	ResumedFromLaneID string
	// AddDirs and CodexConfig are what session.launch_requested records of the launch options: the paths, and each
	// codex_config key with its recorded value.
	AddDirs     []string
	CodexConfig map[string]any
	// Folder and Folders are the launch's folders by slug, the attached ones included (folders.md, "Launches").
	Folder  string
	Folders []string
	// ScheduleID names the schedule whose run launches the session (schedules.md, "Actions").
	ScheduleID string
	// Override is the owner's launch over the machine's safeties, and Overridden names them, for the event.
	Override   bool
	Overridden []protocol.LaunchBlock
}

// CreateLaunch accepts a managed launch: a pending session with its initial
// generation, the machine's desired revision bumped, and session.launch_requested
// written. It is idempotent on LaunchID: a retry returns the existing session
// with created false.
func (q *Queries) CreateLaunch(ctx context.Context, r LaunchRequest) (Session, bool, error) {
	if r.LaunchID == "" || r.MachineID == "" {
		return Session{}, false, invalid("launch needs a launch ID and a machine")
	}
	if !protocol.ValidSessionRole(r.Role) {
		return Session{}, false, invalid("a launch has the role worker, coordinator, driven or a role's slug, not %q", r.Role)
	}
	if r.StartReason == "" {
		r.StartReason = StartInitial
	}
	if r.StartReason != StartInitial && r.StartReason != StartResume && (r.StartReason != StartRelaunch || !protocol.ValidRoleSlug(r.Role)) {
		return Session{}, false, invalid("a new lane starts with the reason initial or resume, or relaunch for a role failover, not %q", r.StartReason)
	}
	var out Session
	var created bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		expires := r.ExpiresAt
		if expires == 0 {
			expires = now + DefaultLaunchTTL.Milliseconds()
		}
		if expires <= now || expires > now+MaxLaunchTTL.Milliseconds() {
			return invalid("launch expiry must be within the next %s", MaxLaunchTTL)
		}
		laneID := r.LaneID
		if laneID == "" {
			laneID = q.newID()
		}
		// A retry of an accepted launch creates nothing, and spends no handle.
		if existing, err := q.GetSessionByLaunchID(ctx, r.LaunchID); err == nil {
			out = existing
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if entry, err := q.GetQueuedLaunchByLaunchID(ctx, r.LaunchID); err == nil {
			if r.QueueID != entry.ID || entry.State != "queued" || entry.RequestedByKind != r.RequestedBy.Kind || entry.RequestedByID != r.RequestedBy.ID {
				return protocol.NewError(protocol.CodeLaunchIDConflict, "launch_id is reserved by a queued launch")
			}
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if err := q.checkSessionRole(ctx, r.Role, r.ProjectID); err != nil {
			return err
		}
		if err := q.checkSessionStream(ctx, r.StreamID, r.ProjectID); err != nil {
			return err
		}
		if r.Check != nil {
			if err := r.Check(ctx, q, &r); err != nil {
				return err
			}
		}
		src := r.Handle
		if src.Role == "" {
			src.Role = r.Role
		}
		handle, err := q.assignHandle(ctx, laneID, r.MachineID, r.ProjectID, src)
		if err != nil {
			return err
		}
		title := r.Title
		if title == "" {
			title = handle
		}
		rows, err := q.db.Query(ctx, `
INSERT INTO sessions (lane_id, machine_id, project_id, provider, kind, role, state, state_source, state_at,
  launch_id, launch_spec, launch_expires_at, approval_id, coordinator_lane_id, issue_ref, branch, title,
  created_at, updated_at, handle, handle_set_at, resumed_from_lane_id, stream_id, tier, tier_reason, escalated_from_lane_id, lead)
VALUES ($1, $2, $3, $4, 'managed', $5, 'pending', 'console', $6, $7, $8, $9, $10, $11, $12, $13, $14, $6, $6, $15, $6, $16, $17, $18, $19, $20, $21)
ON CONFLICT (launch_id) DO NOTHING
RETURNING `+sessionCols,
			laneID, r.MachineID, nullString(r.ProjectID), r.Provider, r.Role, now, r.LaunchID,
			nullJSON(r.Spec), expires, nullString(r.ApprovalID), nullString(r.CoordinatorLaneID),
			nullString(r.IssueRef), nullString(r.Branch), title, handle, nullString(r.ResumedFromLaneID), nullString(r.StreamID), r.Tier, r.TierReason, nullString(r.EscalatedFromLaneID), r.Lead)
		if err != nil {
			return fmt.Errorf("store: create launch: %w", mapErr(err))
		}
		inserted, err := collectSessions(rows)
		if err != nil {
			return fmt.Errorf("store: create launch: %w", mapErr(err))
		}
		if len(inserted) == 0 {
			out, err = q.GetSessionByLaunchID(ctx, r.LaunchID)
			return err
		}
		out, created = inserted[0], true
		if _, err := q.db.Exec(ctx, `
INSERT INTO session_generations (lane_id, generation, start_reason, started_at) VALUES ($1, 1, $3, $2)`,
			laneID, now, r.StartReason); err != nil {
			return fmt.Errorf("store: create launch: %w", mapErr(err))
		}
		if _, err := q.bumpDesiredRev(ctx, r.MachineID); err != nil {
			return err
		}
		// The first launch into a checkout pins it to the machine (data-model.md, "Checkout paths").
		if err := q.pinLaunchCheckout(ctx, r); err != nil {
			return err
		}
		return q.emit(ctx, r.RequestedBy, "session.launch_requested", Subject{SubjectSession, laneID},
			launchRequestedData(r, handle))
	})
	return out, created, err
}

func launchRequestedData(r LaunchRequest, handle string) map[string]any {
	data := map[string]any{
		"launch_id": r.LaunchID, "handle": handle, "provider": r.Provider, "project_id": nullString(r.ProjectID),
		"machine_id": r.MachineID, "role": r.Role, "mode": nullString(r.Mode), "branch": nullString(r.Branch),
		"issue_ref": nullString(r.IssueRef), "model": r.Model, "effort": r.Effort, "prompt_bytes": r.PromptBytes, "approval_id": nullString(r.ApprovalID),
	}
	addLaunchOptions(data, r.AddDirs, r.CodexConfig)
	if r.Tier != "" {
		data["tier"] = r.Tier
	}
	if r.TierReason != "" {
		data["tier_reason"] = r.TierReason
	}
	if len(r.TierOverride) > 0 {
		data["tier_override"] = r.TierOverride
	}
	if r.TierEffortDropped {
		data["tier_effort_dropped"] = true
	}
	if r.EscalatedFromLaneID != "" {
		data["escalates"] = r.EscalatedFromLaneID
	}
	if r.Folder != "" {
		data["folder"] = r.Folder
	}
	if len(r.Folders) > 0 {
		data["folders"] = r.Folders
	}
	if r.ScheduleID != "" {
		data["schedule_id"] = r.ScheduleID
	}
	data["generation"], data["start_reason"] = 1, r.StartReason
	if r.ResumedFromLaneID != "" {
		data["resumed_from_lane_id"] = r.ResumedFromLaneID
	}
	if r.StreamID != "" {
		data["stream_id"] = r.StreamID
	}
	if r.Lead > 0 {
		data["lead"] = r.Lead
	}
	addOverride(data, r.Override, r.Overridden)
	return data
}

// addOverride adds to a session.launch_requested that the owner launched over the machine's safeties, and which; a
// launch that went over none says nothing of it.
func addOverride(data map[string]any, override bool, overridden []protocol.LaunchBlock) {
	if override {
		data["override"], data["overridden"] = true, overridden
	}
}

// Relaunch asks for the next generation of an ended managed lane, with the
// provider's resume flag (StartResume) or without it (StartRelaunch). The lane
// goes back to pending with a new launch ID.
type Relaunch struct {
	// Check runs under the write lock before the next generation is written.
	Check func(context.Context, *Queries, *Relaunch) error

	LaneID      string
	LaunchID    string
	ProjectID   string // Validated immutable launch project; empty preserves legacy callers.
	Reason      string // StartResume or StartRelaunch
	Spec        json.RawMessage
	ExpiresAt   int64
	RequestedBy Actor

	// For session.launch_requested: the opening prompt's size, the launch options as RelaunchSession records them,
	// the approval a supervised coordinator's relaunch was approved under (also stored as the session's approval_id),
	// and why a coordinator restart that meant to resume started fresh, with the context use that decided it.
	PromptBytes   int
	Model         string
	Effort        string
	AddDirs       []string
	CodexConfig   map[string]any
	ApprovalID    string
	ResumeSkipped string
	ContextPct    *float64
	// ScheduleID names the schedule whose run relaunches the lane (release A3).
	ScheduleID string
	// TierOverride names the fields (model, effort) a relaunch replaced with a value that differs from the last
	// generation's, for a lane that has a tier (coordinators.md, "Tiers").
	TierOverride []string
	// Override and Overridden are those of LaunchRequest.
	Override   bool
	Overridden []protocol.LaunchBlock
}

// RelaunchSession starts the next generation of an ended managed lane as a
// pending launch. It writes session.launch_requested and
// session.generation_started. A live lane returns ErrInvalidTransition.
func (q *Queries) RelaunchSession(ctx context.Context, r Relaunch) (Session, error) {
	if r.LaunchID == "" || (r.Reason != StartResume && r.Reason != StartRelaunch) {
		return Session{}, invalid("relaunch needs a launch ID and the reason resume or relaunch")
	}
	var out Session
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, r.LaneID)
		if err != nil {
			return err
		}
		if s.Kind != KindManaged || s.State != StateEnded {
			return fmt.Errorf("store: relaunch %s: %w", r.LaneID, ErrInvalidTransition)
		}
		now := q.nowMs()
		expires := r.ExpiresAt
		if expires == 0 {
			expires = now + DefaultLaunchTTL.Milliseconds()
		}
		if expires <= now || expires > now+MaxLaunchTTL.Milliseconds() {
			return invalid("launch expiry must be within the next %s", MaxLaunchTTL)
		}
		if r.Check != nil {
			if err := r.Check(ctx, q, &r); err != nil {
				return err
			}
		}
		gen := s.Generation + 1
		out, err = queryOne[Session](ctx, q.db, `
UPDATE sessions SET state = 'pending', state_reason = NULL, state_source = 'console', state_at = $2,
  generation = $3, provider_session_id = NULL, launch_id = $4, launch_spec = $5, launch_expires_at = $6,
  pid = NULL, process_started_at = NULL, client_pid = NULL, tmux_target = NULL, stop_requested_at = NULL, stop_requested_by = NULL, stop_mode = NULL, stop_idle_state_at = NULL, stop_keep_worktree = FALSE, idle_stop_invalidated_at = NULL,
  ended_at = NULL, end_reason = NULL, updated_at = $2, approval_id = COALESCE($7, approval_id), project_id = COALESCE($8, project_id)
WHERE lane_id = $1 RETURNING `+sessionCols,
			r.LaneID, now, gen, r.LaunchID, nullJSON(r.Spec), expires, nullString(r.ApprovalID), nullString(r.ProjectID))
		if err != nil {
			return fmt.Errorf("store: relaunch %s: %w", r.LaneID, err)
		}
		if _, err := q.db.Exec(ctx, `
INSERT INTO session_generations (lane_id, generation, start_reason, started_at) VALUES ($1, $2, $3, $4)`,
			r.LaneID, gen, r.Reason, now); err != nil {
			return fmt.Errorf("store: relaunch %s: %w", r.LaneID, mapErr(err))
		}
		if _, err := q.bumpDesiredRev(ctx, s.MachineID); err != nil {
			return err
		}
		if err := q.emit(ctx, r.RequestedBy, "session.launch_requested", Subject{SubjectSession, r.LaneID}, relaunchRequestedData(r, out, gen)); err != nil {
			return err
		}
		return q.emit(ctx, r.RequestedBy, "session.generation_started", Subject{SubjectSession, r.LaneID}, map[string]any{
			"generation": gen, "start_reason": r.Reason, "provider_session_id": nil,
			"previous_session_id": s.ProviderSessionID,
		})
	})
	return out, err
}

// LaunchStarted is the session.launch_started fact from atcd.
type LaunchStarted struct {
	LaunchID         string
	PID              int
	ProcessStartedAt int64
	TmuxSocket       string
	TmuxConsole      bool
	TmuxTarget       string
	CWD              string
	WorktreePath     string
	Branch           string
	CLIVersion       string
	At               int64 // occurred_at; defaults to now
}

// ApplyLaunchStarted moves a pending launch to starting and records its
// process and tmux target. The caller stores the uploaded event itself. A
// launch that is no longer pending is returned unchanged (changed false), so a
// repeated upload does nothing. If discovery already created an observed row
// for the same process key it returns ErrConflict, and the caller must settle
// the duplicate first.
func (q *Queries) ApplyLaunchStarted(ctx context.Context, l LaunchStarted) (Session, bool, error) {
	var out Session
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := queryOne[Session](ctx, q.db, "SELECT "+sessionCols+" FROM sessions WHERE launch_id = $1 FOR UPDATE", l.LaunchID)
		if err != nil {
			return fmt.Errorf("store: apply launch started: %w", err)
		}
		if s.State != StatePending {
			out = s
			return nil
		}
		now := q.nowMs()
		at := l.At
		if at == 0 {
			at = now
		}
		worktreeState := WorktreeNone
		if l.WorktreePath != "" {
			worktreeState = WorktreePresent
		}
		out, err = queryOne[Session](ctx, q.db, `
UPDATE sessions SET state = 'starting', state_reason = NULL, state_source = 'process', state_at = $2,
  pid = $3, process_started_at = $4, terminal_kind = 'tmux', tmux_socket = $5, tmux_console = $6, tmux_target = $7,
  cwd = coalesce($8, cwd), worktree_path = $9, worktree_state = $10, branch = coalesce($11, branch),
  cli_version = coalesce($12, cli_version), started_at = $2, updated_at = $13
WHERE lane_id = $1 RETURNING `+sessionCols,
			s.LaneID, at, l.PID, l.ProcessStartedAt, nullString(l.TmuxSocket), l.TmuxConsole, nullString(l.TmuxTarget),
			nullString(l.CWD), nullString(l.WorktreePath), worktreeState, nullString(l.Branch),
			nullString(l.CLIVersion), now)
		if err != nil {
			return fmt.Errorf("store: apply launch started: %w", err)
		}
		changed = true
		return q.emit(ctx, MachineActor(s.MachineID), "session.state_changed", Subject{SubjectSession, s.LaneID},
			map[string]any{"from": StatePending, "to": StateStarting, "reason": nil, "state_source": StateSourceProcess})
	})
	return out, changed, err
}

// FailLaunch ends a pending launch because atcd reported session.launch_failed
// (the caller stores that event) or because it expired. code is the event's
// code; launch_expired ends with end_reason launch_expired, any other code with
// launch_failed. A session that already left pending is returned unchanged.
func (q *Queries) FailLaunch(ctx context.Context, launchID, code string, at int64) (Session, bool, error) {
	reason := EndLaunchFailed
	if code == "launch_expired" {
		reason = EndLaunchExpired
	}
	var out Session
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		ref, err := queryOne[laneRef](ctx, q.db, "SELECT lane_id FROM sessions WHERE launch_id = $1", launchID)
		if err != nil {
			return fmt.Errorf("store: fail launch: %w", err)
		}
		cur, err := q.lockSession(ctx, ref.LaneID)
		if err != nil {
			return err
		}
		if cur.State != StatePending {
			out = cur
			return nil
		}
		out, changed, err = q.endSession(ctx, cur.LaneID, EndParams{Reason: reason, At: at, Actor: MachineActor(cur.MachineID)}, false)
		return err
	})
	return out, changed, err
}

// ExpireLaunches ends every pending launch whose launch_expires_at has passed:
// the machine never took it. It writes session.launch_failed with code
// launch_expired as actor system and returns the lanes it ended. The console
// runs it every few seconds.
func (q *Queries) ExpireLaunches(ctx context.Context) ([]Session, error) {
	var ended []Session
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		refs, err := queryAll[laneRef](ctx, q.db,
			"SELECT lane_id FROM sessions WHERE state = 'pending' AND launch_expires_at <= $1 ORDER BY launch_expires_at", q.nowMs())
		if err != nil {
			return fmt.Errorf("store: expire launches: %w", err)
		}
		for _, ref := range refs {
			s, changed, err := q.endSession(ctx, ref.LaneID, EndParams{Reason: EndLaunchExpired, Actor: SystemActor}, false)
			if err != nil {
				return err
			}
			if !changed {
				continue
			}
			ended = append(ended, s)
			if err := q.emit(ctx, SystemActor, "session.launch_failed", Subject{SubjectSession, s.LaneID},
				map[string]any{"launch_id": s.LaunchID, "code": "launch_expired", "detail": "no machine took the launch"}); err != nil {
				return err
			}
		}
		return nil
	})
	return ended, err
}

// DesiredLaunches returns the machine's pending launches that have not
// expired, oldest first: the launches item of desired state.
func (q *Queries) DesiredLaunches(ctx context.Context, machineID string) ([]Session, error) {
	return queryAll[Session](ctx, q.db, `SELECT `+sessionCols+` FROM sessions
		WHERE machine_id = $1 AND state = 'pending' AND launch_spec IS NOT NULL AND launch_expires_at > $2
		ORDER BY created_at, lane_id`, machineID, q.nowMs())
}

// DesiredStops returns the machine's live sessions with a stop requested,
// oldest request first: the stops item of desired state.
func (q *Queries) DesiredStops(ctx context.Context, machineID string) ([]Session, error) {
	return queryAll[Session](ctx, q.db, `SELECT `+sessionCols+` FROM sessions
		WHERE machine_id = $1 AND state <> 'ended' AND stop_requested_at IS NOT NULL
		ORDER BY stop_requested_at, lane_id`, machineID)
}

func (q *Queries) lockSession(ctx context.Context, laneID string) (Session, error) {
	s, err := queryOne[Session](ctx, q.db, "SELECT "+sessionCols+" FROM sessions WHERE lane_id = $1 FOR UPDATE", laneID)
	if err != nil {
		return Session{}, fmt.Errorf("store: session %s: %w", laneID, err)
	}
	return s, nil
}

// StateChange moves a live session to another live state.
type StateChange struct {
	To     string
	Reason string
	Source string // registry, transcript, rollout, process or console
	At     int64  // the state's since time; defaults to now
	Actor  Actor  // defaults to the session's machine
}

// SetSessionState moves a session between live states and writes
// session.state_changed. Only these moves are allowed: from any live state to
// any other live state except pending. A session never leaves ended
// (ErrInvalidTransition); EndSession ends one. A move to the current state
// changes nothing and returns changed false, except a provider state clears no_transcript.
func (q *Queries) SetSessionState(ctx context.Context, laneID string, c StateChange) (Session, bool, error) {
	var out Session
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		out = s
		clearingDiagnostic := s.State == StateIdle && c.To == StateIdle && s.StateReason != nil && *s.StateReason == "no_transcript" && c.Reason != "no_transcript" && c.Source != StateSourceProcess
		compaction := CompactionMove(s, c.To, c.Reason)
		if s.State == c.To && !clearingDiagnostic && !compaction {
			return nil
		}
		if !validStateMove(s.State, c.To) && !clearingDiagnostic && !compaction {
			return fmt.Errorf("store: session %s %s -> %s: %w", laneID, s.State, c.To, ErrInvalidTransition)
		}
		if c.At != 0 && c.At <= s.StateAt && s.State != StatePending {
			return nil
		}
		now := q.nowMs()
		at := c.At
		if at == 0 {
			at = now
		}
		if s.StopIdleStateAt != nil {
			if _, err := q.db.Exec(ctx, "UPDATE sessions SET stop_requested_at=NULL,stop_requested_by=NULL,stop_mode=NULL,stop_idle_state_at=NULL,stop_keep_worktree=FALSE WHERE lane_id=$1", laneID); err != nil {
				return err
			}
			if _, err := q.db.Exec(ctx, "DELETE FROM idle_worker_watches WHERE lane_id=$1", laneID); err != nil {
				return err
			}
			if _, err := q.bumpDesiredRev(ctx, s.MachineID); err != nil {
				return err
			}
		}
		out, err = queryOne[Session](ctx, q.db, `
UPDATE sessions SET state = $2, state_reason = $3, state_source = $4, state_at = $5, updated_at = $6,
  started_at = CASE WHEN state = 'pending' THEN coalesce(started_at, $5) ELSE started_at END
WHERE lane_id = $1 RETURNING `+sessionCols,
			laneID, c.To, nullString(c.Reason), nullString(c.Source), at, now)
		if err != nil {
			return fmt.Errorf("store: set session state: %w", err)
		}
		changed = true
		actor := c.Actor
		if actor.Kind == "" {
			actor = MachineActor(s.MachineID)
		}
		return q.emit(ctx, actor, "session.state_changed", Subject{SubjectSession, laneID},
			map[string]any{"from": s.State, "to": c.To, "reason": nullString(c.Reason), "state_source": nullString(c.Source)})
	})
	return out, changed, err
}

// CompactionMove says a change keeps the session's live state but starts or ends a compaction (state_reason
// compacting, session-discovery.md, "Visible prompt fallback"): the console keeps it as a state change, so the
// session's history and the radar show the compaction.
func CompactionMove(s Session, to, reason string) bool {
	was := s.StateReason != nil && *s.StateReason == protocol.StateReasonCompacting
	return s.State == to && to != StateEnded && was != (reason == protocol.StateReasonCompacting)
}

var liveStates = []string{StateStarting, StateWorking, StateWaitingForInput, StateIdle}

func validStateMove(from, to string) bool {
	return from != StateEnded && from != to && slices.Contains(liveStates, to)
}

// SessionUpdate patches the observed fields of a session. A nil field is left
// as it is.
type SessionUpdate struct {
	ParentLaneID *string
	// StreamID is set from a nested session's parent, with its project. A ProjectID that moves the session to another
	// project clears the stream it had, unless StreamID names the new one's (data-model.md, "Workstreams").
	StreamID         *string
	PID              *int
	ProcessStartedAt *int64
	ProjectID        *string
	IssueRef         *string
	TerminalKind     *string
	TTY              *string
	TmuxSocket       *string
	TmuxConsole      *bool
	TmuxTarget       *string
	ClientPID        *int
	CWD              *string
	WorktreePath     *string
	WorktreeState    *string
	Branch           *string
	Title            *string
	Model            *string
	Effort           *string
	CLIVersion       *string
	Entrypoint       *string
	Subagents        *int
	SubagentList     json.RawMessage
	Messaging        json.RawMessage
	Warnings         *[]string
	LastActivityAt   *int64
	CoordinatorLane  *string
	Actor            Actor // defaults to the session's machine
}

// UpdateSession applies the patch. When it carries LastActivityAt it writes
// session.activity, at most once a minute per lane.
func (q *Queries) UpdateSession(ctx context.Context, laneID string, u SessionUpdate) (Session, error) {
	var out Session
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		var warnings []string
		if u.Warnings != nil {
			warnings = nonNil(*u.Warnings)
		}
		now := q.nowMs()
		out, err = queryOne[Session](ctx, q.db, `
UPDATE sessions SET
  work_item_generation = CASE WHEN ($2::text IS NOT NULL AND (project_id IS NULL OR $2 <> project_id)) OR ($3::text IS NOT NULL AND (issue_ref IS NULL OR $3 <> issue_ref)) THEN NULL ELSE work_item_generation END,
  project_id = coalesce($2, project_id), issue_ref = coalesce($3, issue_ref),
  terminal_kind = coalesce($4, terminal_kind), tty = coalesce($5, tty), tmux_socket = coalesce($6, tmux_socket),
  tmux_console = coalesce($7, tmux_console), tmux_target = coalesce($8, tmux_target),
  client_pid = coalesce($9, client_pid), cwd = coalesce($10, cwd), worktree_path = coalesce($11, worktree_path),
  worktree_state = coalesce($12, worktree_state), branch = coalesce($13, branch), title = coalesce($14, title),
  model = coalesce($15, model), effort = coalesce($16, effort), cli_version = coalesce($17, cli_version),
  entrypoint = coalesce($18, entrypoint), subagents = coalesce($19, subagents),
  messaging = coalesce($20::jsonb, messaging), warnings = coalesce($21::text[], warnings),
  last_activity_at = coalesce($22, last_activity_at), coordinator_lane_id = coalesce($23, coordinator_lane_id),
  updated_at = $24, pid = coalesce($25, pid), process_started_at = coalesce($26, process_started_at), parent_lane_id = coalesce($27, parent_lane_id),
  subagent_list = coalesce($28::jsonb, subagent_list),
  stream_id = coalesce($29, CASE WHEN $2 IS NOT NULL AND (project_id IS NULL OR $2 <> project_id) THEN NULL ELSE stream_id END)
WHERE lane_id = $1 RETURNING `+sessionCols,
			laneID, u.ProjectID, u.IssueRef, u.TerminalKind, u.TTY, u.TmuxSocket, u.TmuxConsole, u.TmuxTarget,
			u.ClientPID, u.CWD, u.WorktreePath, u.WorktreeState, u.Branch, u.Title, u.Model, u.Effort, u.CLIVersion,
			u.Entrypoint, u.Subagents, nullJSON(u.Messaging), warningsArg(u.Warnings, warnings), u.LastActivityAt,
			u.CoordinatorLane, now, u.PID, u.ProcessStartedAt, u.ParentLaneID, nullJSON(u.SubagentList), u.StreamID)
		if err != nil {
			return fmt.Errorf("store: update session: %w", err)
		}
		if u.LastActivityAt == nil {
			return nil
		}
		return q.emitActivity(ctx, s, out, u)
	})
	return out, err
}

func warningsArg(p *[]string, v []string) any {
	if p == nil {
		return nil
	}
	return v
}

func (q *Queries) emitActivity(ctx context.Context, before, after Session, u SessionUpdate) error {
	subject := Subject{SubjectSession, after.LaneID}
	var last *int64
	err := q.db.QueryRow(ctx, `SELECT recorded_at FROM events
		WHERE subject_kind = 'session' AND subject_id = $1 AND type = 'session.activity'
		ORDER BY rev DESC LIMIT 1`, subject.ID).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: last activity event: %w", mapErr(err))
	}
	if last != nil && q.nowMs()-*last < activityEventInterval.Milliseconds() {
		return nil
	}
	actor := u.Actor
	if actor.Kind == "" {
		actor = MachineActor(before.MachineID)
	}
	return q.emit(ctx, actor, "session.activity", subject, map[string]any{
		"last_activity_at": after.LastActivityAt, "model": after.Model, "effort": after.Effort,
		"branch": after.Branch, "subagents": after.Subagents, "warnings": after.Warnings,
	})
}

// GenerationStart begins the next generation of a live lane: the provider
// session ID changed (clear), or the lane resumed or relaunched.
type GenerationStart struct {
	Reason            string // StartClear, StartResume or StartRelaunch
	ProviderSessionID string
	At                int64
	Actor             Actor // defaults to the session's machine
}

// StartGeneration closes the lane's current generation and opens the next with
// the new provider session ID. It writes session.generation_started and
// settles messages addressed to the older generations as expired with reason
// generation_ended.
func (q *Queries) StartGeneration(ctx context.Context, laneID string, g GenerationStart) (Session, error) {
	if g.Reason != StartClear && g.Reason != StartResume && g.Reason != StartRelaunch {
		return Session{}, invalid("a new generation starts with clear, resume or relaunch, not %q", g.Reason)
	}
	var out Session
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		if s.State == StateEnded {
			return fmt.Errorf("store: session %s is ended: %w", laneID, ErrInvalidTransition)
		}
		if s.StopIdleStateAt != nil {
			if err := q.InvalidateIdleWorker(ctx, laneID); err != nil {
				return err
			}
		}

		now := q.nowMs()
		at := g.At
		if at == 0 {
			at = now
		}
		gen := s.Generation + 1
		if _, err := q.db.Exec(ctx,
			"UPDATE session_generations SET ended_at = $3, end_reason = $4 WHERE lane_id = $1 AND generation = $2",
			laneID, s.Generation, at, g.Reason); err != nil {
			return fmt.Errorf("store: start generation: %w", mapErr(err))
		}
		if _, err := q.db.Exec(ctx, `
INSERT INTO session_generations (lane_id, generation, provider_session_id, start_reason, started_at)
VALUES ($1, $2, $3, $4, $5)`, laneID, gen, nullString(g.ProviderSessionID), g.Reason, at); err != nil {
			return fmt.Errorf("store: start generation: %w", mapErr(err))
		}
		out, err = queryOne[Session](ctx, q.db, `
UPDATE sessions SET generation = $2, provider_session_id = $3, updated_at = $4 WHERE lane_id = $1 RETURNING `+sessionCols,
			laneID, gen, nullString(g.ProviderSessionID), now)
		if err != nil {
			return fmt.Errorf("store: start generation: %w", err)
		}
		// A coordinator's new conversation does not know the requests that waited on it (owner-requests.md,
		// "Escalation"); this runs before the messages are settled, so the reason is the generation's end.
		if err := q.escalateForCoordinator(ctx, laneID); err != nil {
			return err
		}
		// What the console holds for the coordinator waits for the new generation instead (messaging.md, "Digest").
		if err := q.readdressHeld(ctx, laneID, gen); err != nil {
			return err
		}
		if err := q.settleMessages(ctx, laneID, &gen); err != nil {
			return err
		}
		actor := g.Actor
		if actor.Kind == "" {
			actor = MachineActor(s.MachineID)
		}
		return q.emit(ctx, actor, "session.generation_started", Subject{SubjectSession, laneID}, map[string]any{
			"generation": gen, "start_reason": g.Reason, "provider_session_id": nullString(g.ProviderSessionID),
			"previous_session_id": s.ProviderSessionID,
		})
	})
	return out, err
}

// BindProviderSession applies a session.provider_session_bound fact: the
// provider's session ID for the lane's current generation. A fact for an older
// generation changes nothing and returns changed false. The caller stores the
// uploaded event.
func (q *Queries) BindProviderSession(ctx context.Context, laneID string, generation int, providerSessionID string) (bool, error) {
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		if s.Generation != generation {
			return nil
		}
		if _, err := q.db.Exec(ctx,
			"UPDATE sessions SET provider_session_id = $2, updated_at = $3 WHERE lane_id = $1",
			laneID, providerSessionID, q.nowMs()); err != nil {
			return fmt.Errorf("store: bind provider session: %w", mapErr(err))
		}
		if _, err := q.db.Exec(ctx,
			"UPDATE session_generations SET provider_session_id = $3 WHERE lane_id = $1 AND generation = $2",
			laneID, generation, providerSessionID); err != nil {
			return fmt.Errorf("store: bind provider session: %w", mapErr(err))
		}
		changed = s.ProviderSessionID == nil || *s.ProviderSessionID != providerSessionID
		return nil
	})
	return changed, err
}

// EndParams says how a session ended.
type EndParams struct {
	Reason   string // one of the End* constants
	ExitCode *int
	Signal   string
	At       int64  // defaults to now
	Source   string // state_source; defaults to console
	Actor    Actor  // defaults to the session's machine
}

var endReasons = []string{
	EndExited, EndDormant, EndStopped, EndKilled, EndLaunchFailed, EndLaunchExpired, EndProcessGone, EndMachineRevoked,
}

// EndSession ends a live session: state ended, its generation closed, open
// messages to it settled, the machine's desired revision bumped, and
// session.ended written. Ending an ended session changes nothing and returns
// changed false.
func (q *Queries) EndSession(ctx context.Context, laneID string, p EndParams) (Session, bool, error) {
	return q.endSession(ctx, laneID, p, true)
}

func (q *Queries) endSession(ctx context.Context, laneID string, p EndParams, emitEnded bool) (Session, bool, error) {
	if !slices.Contains(endReasons, p.Reason) {
		return Session{}, false, invalid("unknown end reason %q", p.Reason)
	}
	var out Session
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		out = s
		if s.State == StateEnded {
			return nil
		}
		now := q.nowMs()
		at := p.At
		if at == 0 {
			at = now
		}
		source := p.Source
		if source == "" {
			source = StateSourceConsole
		}
		out, err = queryOne[Session](ctx, q.db, `
UPDATE sessions SET state = 'ended', state_reason = $2, state_source = $3, state_at = $4, ended_at = $4,
  end_reason = $2, updated_at = $5 WHERE lane_id = $1 RETURNING `+sessionCols,
			laneID, p.Reason, source, at, now)
		if err != nil {
			return fmt.Errorf("store: end session: %w", err)
		}
		changed = true
		if _, err := q.db.Exec(ctx,
			"UPDATE session_generations SET ended_at = $3, end_reason = $4 WHERE lane_id = $1 AND generation = $2 AND ended_at IS NULL",
			laneID, s.Generation, at, p.Reason); err != nil {
			return fmt.Errorf("store: end session: %w", mapErr(err))
		}
		// The requests that waited on the lane go to the owner, and the lane's own open requests are canceled
		// (owner-requests.md, "Escalation", "Expiry and the asker's end"), before its messages are settled.
		if err := q.escalateForCoordinator(ctx, laneID); err != nil {
			return err
		}
		if err := q.cancelForAsker(ctx, laneID); err != nil {
			return err
		}
		if err := q.settleMessages(ctx, laneID, nil); err != nil {
			return err
		}
		if _, err := q.bumpDesiredRev(ctx, s.MachineID); err != nil {
			return err
		}
		if !emitEnded {
			return nil
		}
		actor := p.Actor
		if actor.Kind == "" {
			actor = MachineActor(s.MachineID)
		}
		return q.emit(ctx, actor, "session.ended", Subject{SubjectSession, laneID},
			map[string]any{"end_reason": p.Reason, "exit_code": p.ExitCode, "signal": nullString(p.Signal)})
	})
	return out, changed, err
}

// StopRequest asks for a session to stop.
type StopRequest struct {
	KeepWorktree bool
	IdleStateAt  int64 // nonzero: conditional automatic idle stop

	Mode              string // StopGraceful or StopKill
	By                Actor  // the owner or the coordinator session
	ObservedConfirmed bool   // required for an observed session
}

// RequestStop records a stop request, bumps the machine's desired revision and
// writes session.stop_requested. An observed session needs ObservedConfirmed
// (ErrNotConfirmed). A pending launch has no process, so it ends at once with
// end_reason stopped. A stop of an ended session changes nothing; asking again
// for the same or a gentler mode changes nothing, and kill escalates a pending
// graceful stop.
func (q *Queries) RequestStop(ctx context.Context, laneID string, r StopRequest) (Session, bool, error) {
	if r.Mode != StopGraceful && r.Mode != StopKill {
		return Session{}, false, invalid("stop mode must be graceful or kill, not %q", r.Mode)
	}
	var out Session
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		out = s
		if s.State == StateEnded {
			return nil
		}
		if s.Kind == KindObserved && !r.ObservedConfirmed {
			return ErrNotConfirmed
		}
		if r.IdleStateAt != 0 {
			if ok, err := q.idleStopEligible(ctx, s, r.IdleStateAt); err != nil || !ok {
				return err
			}
		}
		if s.StopRequestedAt != nil && (r.IdleStateAt != 0 || s.StopIdleStateAt == nil) && (r.Mode == StopGraceful || (s.StopMode != nil && *s.StopMode == StopKill)) {
			return nil
		}
		now := q.nowMs()
		out, err = queryOne[Session](ctx, q.db, `
UPDATE sessions SET stop_requested_at = $2, stop_requested_by = $3, stop_mode = $4, stop_idle_state_at = $5, stop_keep_worktree = $6, updated_at = $2
WHERE lane_id = $1 RETURNING `+sessionCols, laneID, now, r.By.Kind+":"+r.By.ID, r.Mode, nullableIdleState(r.IdleStateAt), r.KeepWorktree)
		if err != nil {
			return fmt.Errorf("store: request stop: %w", err)
		}
		changed = true
		if _, err := q.bumpDesiredRev(ctx, s.MachineID); err != nil {
			return err
		}
		if err := q.emit(ctx, r.By, "session.stop_requested", Subject{SubjectSession, laneID},
			map[string]any{"mode": r.Mode, "observed_confirmed": r.ObservedConfirmed}); err != nil {
			return err
		}
		if s.State != StatePending {
			return nil
		}
		out, _, err = q.endSession(ctx, laneID, EndParams{Reason: EndStopped, Actor: r.By}, true)
		return err
	})
	return out, changed, err
}

// WorktreeOutcome applies session.worktree_removed and session.worktree_kept
// facts: the worktree's state after the stop.
func (q *Queries) WorktreeOutcome(ctx context.Context, laneID string, removed bool) error {
	state := WorktreeKept
	if removed {
		state = WorktreeRemoved
	}
	tag, err := q.exec(ctx, "UPDATE sessions SET worktree_state = $2, updated_at = $3 WHERE lane_id = $1",
		laneID, state, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: worktree outcome: %w", mapErr(err))
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimDialogNotice records that the console tells the owner and the coordinator about a dialog the session waits on
// before its first prompt in this generation (migration 0050; terminal.md, "First-run dialogs"), and says whether it
// is the first to: atcd's session.dialog_waiting and discovery's awaiting_dialog each claim it, and only the first
// tells anyone. A lane the console does not know claims nothing.
func (q *Queries) ClaimDialogNotice(ctx context.Context, laneID string, generation int) (bool, error) {
	tag, err := q.exec(ctx, `UPDATE sessions SET dialog_noticed_generation = $2
WHERE lane_id = $1 AND (dialog_noticed_generation IS NULL OR dialog_noticed_generation <> $2)`, laneID, generation)
	if err != nil {
		return false, fmt.Errorf("store: claim dialog notice: %w", mapErr(err))
	}
	return tag.RowsAffected() == 1, nil
}
