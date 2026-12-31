package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

var machineNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidMachineName reports whether name matches the machines.name rule.
func ValidMachineName(name string) bool { return machineNameRE.MatchString(name) }

// Machine is one atcd installation.
type Machine struct {
	WorktreeRoot       *string         `db:"worktree_root"`
	ID                 string          `db:"id"`
	Name               string          `db:"name"`
	CredentialDigest   *string         `db:"credential_digest"` // nil once revoked
	CredentialIssuedAt *int64          `db:"credential_issued_at"`
	Epoch              int64           `db:"epoch"`
	Protocol           *int            `db:"protocol"`
	LabdVersion        *string         `db:"labd_version"`
	OS                 *string         `db:"os"`
	Arch               *string         `db:"arch"`
	Manifest           json.RawMessage `db:"manifest"`
	LastReport         json.RawMessage `db:"last_report"`
	ReportedAt         *int64          `db:"reported_at"`
	LastBeatAt         *int64          `db:"last_beat_at"`
	Reachable          bool            `db:"reachable"`
	CapacityAvailable  bool            `db:"capacity_available"`
	AllowWorkers       bool            `db:"allow_workers"`
	WorkerCap          *int            `db:"worker_cap"` // nil: the default_worker_cap setting
	DesiredRev         int64           `db:"desired_rev"`
	EventsHighWater    int64           `db:"events_high_water"`
	CreatedAt          int64           `db:"created_at"`
	UpdatedAt          int64           `db:"updated_at"`
	RevokedAt          *int64          `db:"revoked_at"`
	// HomeDir is the last home directory a report named (migration 0041): a report that names none keeps it.
	HomeDir *string `db:"home"`
}

const machineCols = `id, name, credential_digest, credential_issued_at, epoch, protocol, labd_version, os, arch,
  manifest, last_report, reported_at, last_beat_at, reachable, capacity_available, allow_workers,
  worker_cap, desired_rev, events_high_water, created_at, updated_at, revoked_at, home, worktree_root`

// Revoked reports whether the machine was revoked.
func (m Machine) Revoked() bool { return m.RevokedAt != nil }

// Home is the machine's home directory: the last one a report named (HomeDir), or "" before any did. A report whose
// disk part did not finish names none, and the home stays (data-model.md, "Checkout paths"). Default checkout paths
// and worktrees are placed below it.
func (m Machine) Home() string {
	if m.HomeDir != nil && *m.HomeDir != "" {
		return *m.HomeDir
	}
	return reportHome(m.LastReport)
}

// reportHome is the path of the home volume of a resource report, or "" when it names none.
func reportHome(report json.RawMessage) string {
	var parsed struct {
		Machine struct {
			Volumes []protocol.Volume `json:"volumes"`
		} `json:"machine"`
	}
	if len(report) == 0 || json.Unmarshal(report, &parsed) != nil {
		return ""
	}
	for _, v := range parsed.Machine.Volumes {
		if slices.Contains(v.Roles, "home") && path.IsAbs(v.Path) {
			return v.Path
		}
	}
	return ""
}

// JoinGrant is a one-time token that lets one named machine register.
type JoinGrant struct {
	ID           string  `db:"id"`
	SecretDigest string  `db:"secret_digest"`
	MachineName  string  `db:"machine_name"`
	CreatedBy    string  `db:"created_by"`
	CreatedAt    int64   `db:"created_at"`
	ExpiresAt    int64   `db:"expires_at"`
	RevokedAt    *int64  `db:"revoked_at"`
	UsedBy       *string `db:"used_by"`
	UsedAt       *int64  `db:"used_at"`
}

const joinGrantCols = "id, secret_digest, machine_name, created_by, created_at, expires_at, revoked_at, used_by, used_at"

// CreateJoinGrant stores a join token's digest for one machine name. ID and
// SecretDigest come from the caller; ExpiresAt is epoch milliseconds.
func (q *Queries) CreateJoinGrant(ctx context.Context, g JoinGrant) (JoinGrant, error) {
	if g.ID == "" || g.SecretDigest == "" {
		return JoinGrant{}, invalid("join grant needs an ID and a secret digest")
	}
	if !ValidMachineName(g.MachineName) {
		return JoinGrant{}, invalid("machine name %q does not match %s", g.MachineName, machineNameRE)
	}
	if protocol.ReservedMachineName(g.MachineName) {
		return JoinGrant{}, invalid("machine name %q: %s", g.MachineName, protocol.ReservedMachineNameMessage)
	}
	var out JoinGrant
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		if g.ExpiresAt <= now {
			return invalid("join grant expires in the past")
		}
		var err error
		out, err = queryOne[JoinGrant](ctx, q.db,
			`INSERT INTO join_grants (id, secret_digest, machine_name, created_by, created_at, expires_at)
			 VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+joinGrantCols,
			g.ID, g.SecretDigest, g.MachineName, g.CreatedBy, now, g.ExpiresAt)
		if err != nil {
			return fmt.Errorf("store: create join grant: %w", err)
		}
		return q.emit(ctx, OwnerActor(g.CreatedBy), "join_grant.created", Subject{SubjectJoinGrant, g.ID},
			map[string]any{"machine_name": g.MachineName, "expires_at": g.ExpiresAt})
	})
	return out, err
}

// GetJoinGrant returns one grant.
func (q *Queries) GetJoinGrant(ctx context.Context, id string) (JoinGrant, error) {
	return queryOne[JoinGrant](ctx, q.db, "SELECT "+joinGrantCols+" FROM join_grants WHERE id = $1", id)
}

// ListOpenJoinGrants returns the grants that are unused, unrevoked and
// unexpired, oldest first.
func (q *Queries) ListOpenJoinGrants(ctx context.Context) ([]JoinGrant, error) {
	return queryAll[JoinGrant](ctx, q.db,
		`SELECT `+joinGrantCols+` FROM join_grants
		 WHERE used_by IS NULL AND revoked_at IS NULL AND expires_at > $1 ORDER BY created_at`, q.nowMs())
}

// RevokeJoinGrant revokes an unused grant. A used grant returns
// ErrJoinTokenUsed; revoking twice is a no-op.
func (q *Queries) RevokeJoinGrant(ctx context.Context, id, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		g, err := queryOne[JoinGrant](ctx, q.db, "SELECT "+joinGrantCols+" FROM join_grants WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return fmt.Errorf("store: revoke join grant: %w", err)
		}
		if g.UsedBy != nil {
			return ErrJoinTokenUsed
		}
		if g.RevokedAt != nil {
			return nil
		}
		if _, err := q.db.Exec(ctx, "UPDATE join_grants SET revoked_at = $2 WHERE id = $1", id, q.nowMs()); err != nil {
			return fmt.Errorf("store: revoke join grant: %w", mapErr(err))
		}
		return q.emit(ctx, OwnerActor(by), "join_grant.revoked", Subject{SubjectJoinGrant, id}, nil)
	})
}

// Registration is what a machine presents to join. SecretDigest is the
// SHA-256 of the join token's secret and CredentialDigest the SHA-256 of the
// credential the console issues, both lowercase hex.
type Registration struct {
	GrantID          string
	SecretDigest     string
	MachineID        string
	Name             string
	OS               string
	Arch             string
	LabdVersion      string
	CredentialDigest string
}

// RegisterMachine consumes a join grant and creates the machine, as
// worker-protocol.md's Register rules say. The same machine ID may register
// again with the same grant, and receives a new credential digest, until it
// opens its first session or the grant expires. It returns ErrBadJoinToken,
// ErrJoinTokenRevoked, ErrJoinTokenExpired, ErrJoinTokenUsed,
// ErrNameMismatch or ErrNameTaken for the refusals.
func (q *Queries) RegisterMachine(ctx context.Context, r Registration) (Machine, error) {
	if r.MachineID == "" || r.CredentialDigest == "" {
		return Machine{}, invalid("registration needs a machine ID and a credential digest")
	}
	if !ValidMachineName(r.Name) {
		return Machine{}, invalid("machine name %q does not match %s", r.Name, machineNameRE)
	}
	var out Machine
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		g, err := queryOne[JoinGrant](ctx, q.db, "SELECT "+joinGrantCols+" FROM join_grants WHERE id = $1 FOR UPDATE", r.GrantID)
		if errors.Is(err, ErrNotFound) {
			return ErrBadJoinToken
		}
		if err != nil {
			return fmt.Errorf("store: register machine: %w", err)
		}
		if subtle.ConstantTimeCompare([]byte(g.SecretDigest), []byte(r.SecretDigest)) != 1 {
			return ErrBadJoinToken
		}
		if g.RevokedAt != nil {
			return ErrJoinTokenRevoked
		}
		if g.ExpiresAt <= now {
			return ErrJoinTokenExpired
		}
		if g.MachineName != r.Name {
			return ErrNameMismatch
		}
		if g.UsedBy != nil {
			out, err = q.reissueCredential(ctx, g, r)
			return err
		}
		taken, err := q.nameTaken(ctx, r.Name, r.MachineID)
		if err != nil {
			return err
		}
		if taken {
			return ErrNameTaken
		}
		// A new machine takes the new_machines_run_workers setting from the memory copy (data-model.md,
		// "Machines and credentials"); the column's default is never what it gets.
		settings, err := q.GetSettings(ctx)
		if err != nil {
			return err
		}
		out, err = queryOne[Machine](ctx, q.db, `
INSERT INTO machines (id, name, credential_digest, credential_issued_at, os, arch, labd_version, allow_workers, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $4, $4) RETURNING `+machineCols,
			r.MachineID, r.Name, r.CredentialDigest, now, nullString(r.OS), nullString(r.Arch), nullString(r.LabdVersion),
			settings.NewMachinesRunWorkers)
		if err != nil {
			return fmt.Errorf("store: register machine: %w", err)
		}
		if _, err := q.db.Exec(ctx, "UPDATE join_grants SET used_by = $2, used_at = $3 WHERE id = $1", g.ID, r.MachineID, now); err != nil {
			return fmt.Errorf("store: register machine: %w", mapErr(err))
		}
		if err := q.emit(ctx, MachineActor(r.MachineID), "machine.registered", Subject{SubjectMachine, r.MachineID},
			map[string]any{"name": r.Name, "os": r.OS, "arch": r.Arch, "labd_version": r.LabdVersion}); err != nil {
			return err
		}
		if out.AllowWorkers && q.SettingsLocal() {
			return q.fillAllowedMachines(ctx, r.MachineID)
		}
		return nil
	})
	return out, err
}

// fillAllowedMachines gives a machine that registers in local mode with allow_workers on to every project whose
// allowed machines are empty or name only revoked machines, such as a project the owner created before atcd
// enrolled (data-model.md, "Projects"). Each project it changes gets project.updated by the system actor. In
// fleet mode registration changes no project.
func (q *Queries) fillAllowedMachines(ctx context.Context, machineID string) error {
	rows, err := q.db.Query(ctx, `
UPDATE projects p SET allowed_machine_ids = array_append(p.allowed_machine_ids, $1), updated_at = $2
WHERE NOT EXISTS (SELECT 1 FROM machines m WHERE m.id = ANY (p.allowed_machine_ids) AND m.revoked_at IS NULL)
RETURNING p.id, p.allowed_machine_ids`, machineID, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: allowed machines at registration: %w", mapErr(err))
	}
	type filled struct {
		ID      string   `db:"id"`
		Allowed []string `db:"allowed_machine_ids"`
	}
	changed, err := collect(rows, scanStruct[filled])
	if err != nil {
		return fmt.Errorf("store: allowed machines at registration: %w", mapErr(err))
	}
	if len(changed) == 0 {
		return nil
	}
	// The registry is part of every machine's desired state, as for any change of a project.
	if err := q.bumpAllDesiredRevs(ctx); err != nil {
		return err
	}
	for _, p := range changed {
		if err := q.emit(ctx, SystemActor, "project.updated", Subject{SubjectProject, p.ID},
			map[string]any{"allowed_machine_ids": p.Allowed}); err != nil {
			return err
		}
	}
	return nil
}

func (q *Queries) nameTaken(ctx context.Context, name, exceptID string) (bool, error) {
	var taken bool
	err := q.db.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM machines WHERE name = $1 AND revoked_at IS NULL AND id <> $2)", name, exceptID).Scan(&taken)
	return taken, mapErr(err)
}

// reissueCredential handles a retried registration: the grant was used by this
// same machine, which has not opened a session yet.
func (q *Queries) reissueCredential(ctx context.Context, g JoinGrant, r Registration) (Machine, error) {
	if g.UsedBy == nil || *g.UsedBy != r.MachineID {
		return Machine{}, ErrJoinTokenUsed
	}
	m, err := queryOne[Machine](ctx, q.db, "SELECT "+machineCols+" FROM machines WHERE id = $1 FOR UPDATE", r.MachineID)
	if err != nil {
		return Machine{}, fmt.Errorf("store: register machine: %w", err)
	}
	if m.Epoch > 0 || m.Revoked() {
		return Machine{}, ErrJoinTokenUsed
	}
	now := q.nowMs()
	m, err = queryOne[Machine](ctx, q.db, `
UPDATE machines SET credential_digest = $2, credential_issued_at = $3, os = $4, arch = $5, labd_version = $6, updated_at = $3
WHERE id = $1 RETURNING `+machineCols,
		r.MachineID, r.CredentialDigest, now, nullString(r.OS), nullString(r.Arch), nullString(r.LabdVersion))
	if err != nil {
		return Machine{}, fmt.Errorf("store: register machine: %w", err)
	}
	return m, nil
}

// GetMachine returns one machine, revoked or not.
func (q *Queries) GetMachine(ctx context.Context, id string) (Machine, error) {
	m, err := queryOne[Machine](ctx, q.db, "SELECT "+machineCols+" FROM machines WHERE id = $1", id)
	q.applyHeartbeat(&m)
	return m, err
}

// GetLiveMachineByName returns the unrevoked machine with that name.
func (q *Queries) GetLiveMachineByName(ctx context.Context, name string) (Machine, error) {
	m, err := queryOne[Machine](ctx, q.db,
		"SELECT "+machineCols+" FROM machines WHERE name = $1 AND revoked_at IS NULL", name)
	q.applyHeartbeat(&m)
	return m, err
}

// ListMachines returns machines by name, with the revoked ones only when asked.
func (q *Queries) ListMachines(ctx context.Context, includeRevoked bool) ([]Machine, error) {
	machines, err := queryAll[Machine](ctx, q.db,
		"SELECT "+machineCols+" FROM machines WHERE $1 OR revoked_at IS NULL ORDER BY name, created_at", includeRevoked)
	for i := range machines {
		q.applyHeartbeat(&machines[i])
	}
	return machines, err
}

// AuthenticateMachine finds the unrevoked machine that holds the credential
// with this SHA-256 digest. The digest of a high-entropy credential is not
// guessable, so an indexed comparison in Postgres is enough. It returns
// ErrBadCredential for an unknown or revoked credential, and any other error
// as it is: a database that cannot answer is not a refused credential.
func (q *Queries) AuthenticateMachine(ctx context.Context, credentialDigest string) (Machine, error) {
	if credentialDigest == "" {
		return Machine{}, ErrBadCredential
	}
	m, err := queryOne[Machine](ctx, q.db,
		"SELECT "+machineCols+" FROM machines WHERE credential_digest = $1 AND revoked_at IS NULL", credentialDigest)
	if errors.Is(err, ErrNotFound) {
		return Machine{}, ErrBadCredential
	}
	if err != nil {
		return Machine{}, fmt.Errorf("store: authenticate machine: %w", err)
	}
	return m, nil
}

// SessionOpen is what atcd sends when a process opens a new epoch.
type SessionOpen struct {
	Protocol    int
	LabdVersion string
	Manifest    json.RawMessage
}

// OpenMachineSession increments the machine's epoch, so any older process
// becomes stale at commit, and records the manifest.
func (q *Queries) OpenMachineSession(ctx context.Context, machineID string, s SessionOpen) (Machine, error) {
	var out Machine
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.lockLiveMachine(ctx, machineID)
		if err != nil {
			return err
		}
		out, err = queryOne[Machine](ctx, q.db, `
UPDATE machines SET epoch = epoch + 1, protocol = $2, labd_version = $3, manifest = $4, updated_at = $5
WHERE id = $1 RETURNING `+machineCols,
			cur.ID, s.Protocol, s.LabdVersion, jsonArg(s.Manifest, "{}"), q.nowMs())
		if err != nil {
			return fmt.Errorf("store: open machine session: %w", err)
		}
		return q.emit(ctx, MachineActor(machineID), "machine.session_opened", Subject{SubjectMachine, machineID},
			map[string]any{"epoch": out.Epoch, "protocol": s.Protocol, "labd_version": s.LabdVersion})
	})
	return out, err
}

// LockMachine reads the machine's row for update, so that the rest of the
// transaction is the only writer of it, and refuses a revoked machine with
// ErrMachineRevoked. A caller that applies a batch of a machine's reports locks
// the machine first.
func (q *Queries) LockMachine(ctx context.Context, id string) (Machine, error) {
	return q.lockLiveMachine(ctx, id)
}

// lockLiveMachine reads the machine's row for update and refuses a revoked one.
func (q *Queries) lockLiveMachine(ctx context.Context, id string) (Machine, error) {
	m, err := queryOne[Machine](ctx, q.db, "SELECT "+machineCols+" FROM machines WHERE id = $1 FOR UPDATE", id)
	if err != nil {
		return Machine{}, fmt.Errorf("store: machine %s: %w", id, err)
	}
	if m.Revoked() {
		return Machine{}, ErrMachineRevoked
	}
	return m, nil
}

// RequireEpoch returns ErrStaleEpoch when the epoch is not the machine's
// current one, ErrMachineRevoked for a revoked machine.
func (q *Queries) RequireEpoch(ctx context.Context, machineID string, epoch int64) error {
	m, err := q.GetMachine(ctx, machineID)
	if err != nil {
		return err
	}
	if m.Revoked() {
		return ErrMachineRevoked
	}
	if m.Epoch != epoch {
		return ErrStaleEpoch
	}
	return nil
}

// Heartbeat is one liveness report. Report is absent when nothing was
// measured; ReportAgeMs dates the report by the console's clock.
type Heartbeat struct {
	Epoch             int64
	Report            json.RawMessage
	ReportAgeMs       int64
	CapacityAvailable *bool
}

// HeartbeatResult says what the heartbeat changed.
type HeartbeatResult struct {
	Machine         Machine
	BecameReachable bool
	CapacityChanged bool
}

const heartbeatCheckpoint = 5 * time.Minute

type heartbeatState struct {
	at         int64
	report     json.RawMessage
	reportedAt *int64
	available  bool
}

func heartbeatOf(m Machine) heartbeatState {
	beat := heartbeatState{at: *m.LastBeatAt, available: m.CapacityAvailable, report: slices.Clone(m.LastReport)}
	if m.ReportedAt != nil {
		beat.reportedAt = new(*m.ReportedAt)
	}
	return beat
}

func (q *Queries) applyHeartbeat(m *Machine) {
	value, ok := q.beats.Load(m.ID)
	if !ok {
		return
	}
	beat := value.(heartbeatState)
	if m.LastBeatAt == nil || beat.at > *m.LastBeatAt {
		m.LastBeatAt = new(beat.at)
	}
	if beat.reportedAt != nil && (m.ReportedAt == nil || *beat.reportedAt >= *m.ReportedAt) {
		m.LastReport, m.ReportedAt = slices.Clone(beat.report), new(*beat.reportedAt)
	}
	// An uploaded availability fact can supersede the beat, so reads keep the row's capacity.
}

func (q *Queries) heartbeatMachine(ctx context.Context, id string, epoch int64, lock bool) (Machine, error) {
	sql := "SELECT " + machineCols + " FROM machines WHERE id = $1"
	if lock {
		sql += " FOR UPDATE"
	}
	m, err := queryOne[Machine](ctx, q.db, sql, id)
	if err != nil {
		return Machine{}, err
	}
	if m.Revoked() {
		return Machine{}, ErrMachineRevoked
	}
	if m.Epoch != epoch {
		return Machine{}, ErrStaleEpoch
	}
	return m, nil
}

// RecordHeartbeat publishes liveness only after any required write commits.
func (s *Store) RecordHeartbeat(ctx context.Context, machineID string, h Heartbeat) (HeartbeatResult, error) {
	s.beatMu.Lock()
	defer s.beatMu.Unlock()
	cur, err := s.heartbeatMachine(ctx, machineID, h.Epoch, false)
	if err != nil {
		return HeartbeatResult{}, err
	}
	now := s.nowMs()
	// A report that names another home than the one the machine has moves every machine's checkout paths, which
	// the registry holds (data-model.md, "Checkout paths"), so it is written at once. A report that names none keeps
	// the home the machine has.
	nextHome := reportHome(h.Report)
	homeMoved := func(m Machine) bool { return nextHome != "" && nextHome != m.Home() }
	needsWrite := func(m Machine) bool {
		return homeMoved(m) || !m.Reachable || m.LastBeatAt == nil || now-*m.LastBeatAt > heartbeatCheckpoint.Milliseconds() ||
			(h.CapacityAvailable != nil && *h.CapacityAvailable != m.CapacityAvailable)
	}
	var res HeartbeatResult
	prepare := func(m Machine) Machine {
		s.applyHeartbeat(&m)
		m.LastBeatAt = &now
		if len(h.Report) > 0 {
			at := now - h.ReportAgeMs
			m.LastReport, m.ReportedAt = h.Report, &at
		}
		if h.CapacityAvailable != nil {
			res.CapacityChanged = m.CapacityAvailable != *h.CapacityAvailable
			m.CapacityAvailable = *h.CapacityAvailable
		}
		return m
	}
	if !needsWrite(cur) {
		res.Machine = prepare(cur)
	} else {
		err = s.atomic(ctx, func(ctx context.Context, q *Queries) error {
			locked, err := q.heartbeatMachine(ctx, machineID, h.Epoch, true)
			if err != nil {
				return err
			}
			res.BecameReachable = !locked.Reachable
			moved := homeMoved(locked)
			m := prepare(locked)
			if !needsWrite(locked) {
				res.Machine = m
				return nil
			}
			res.Machine, err = queryOne[Machine](ctx, q.db, `
UPDATE machines SET last_beat_at = $2, reachable = true, updated_at = $2,
  last_report = $3, reported_at = $4, capacity_available = $5, home = coalesce($6, home),
  desired_rev = CASE WHEN capacity_available <> $5 THEN nextval('desired_rev_seq') ELSE desired_rev END
WHERE id = $1 RETURNING `+machineCols, machineID, now, nullJSON(m.LastReport), m.ReportedAt, m.CapacityAvailable, nullString(nextHome))
			if err != nil {
				return fmt.Errorf("store: record heartbeat: %w", err)
			}
			if moved {
				if err := q.bumpAllDesiredRevs(ctx); err != nil {
					return err
				}
				if err := q.db.QueryRow(ctx, "SELECT desired_rev FROM machines WHERE id = $1", machineID).Scan(&res.Machine.DesiredRev); err != nil {
					return fmt.Errorf("store: record heartbeat: %w", mapErr(err))
				}
			}
			if res.BecameReachable {
				return q.emit(ctx, SystemActor, "machine.reachable", Subject{SubjectMachine, machineID}, map[string]any{"last_beat_at": now})
			}
			return nil
		})
		if err != nil {
			return HeartbeatResult{}, err
		}
	}
	s.beats.Store(machineID, heartbeatOf(res.Machine))
	if len(h.Report) > 0 {
		if sample, ok := sampleOf(h.Report); ok {
			s.stats.ring.add(machineID, now-h.ReportAgeMs, sample)
		}
	}
	return res, nil
}

// SetCapacityAvailable applies a machine.availability_changed fact.
func (q *Queries) SetCapacityAvailable(ctx context.Context, machineID string, available bool) error {
	// An unchanged value writes nothing.
	tag, err := q.exec(ctx,
		"UPDATE machines SET capacity_available = $2, updated_at = $3 WHERE id = $1 AND capacity_available IS DISTINCT FROM $2",
		machineID, available, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: set capacity: %w", mapErr(err))
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var found bool
	if err := q.db.QueryRow(ctx, "SELECT true FROM machines WHERE id = $1", machineID).Scan(&found); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("store: set capacity: %w", mapErr(err))
	}
	return nil
}

// StartLiveness gives previously reachable machines a full stale interval to check in.
func (s *Store) StartLiveness() {
	s.beatMu.Lock()
	defer s.beatMu.Unlock()
	s.started = s.nowMs()
	s.seeded = false
	s.beats.Clear()
}

// Seed once, after migrations and the startup grace period. Keep the actual
// checkpoint for the event if no heartbeat arrived during the grace period.
func (s *Store) seedReachable(ctx context.Context) error {
	machines, err := queryAll[Machine](ctx, s.db, "SELECT "+machineCols+" FROM machines WHERE reachable AND revoked_at IS NULL")
	if err != nil {
		return err
	}
	for _, m := range machines {
		if m.LastBeatAt == nil {
			m.LastBeatAt = new(s.started)
		}
		s.beats.LoadOrStore(m.ID, heartbeatOf(m))
	}
	s.seeded = true
	return nil
}

// MarkUnreachable marks every reachable, unrevoked machine whose last
// heartbeat is older than staleAfter as unreachable and writes
// machine.unreachable for each. The console calls it every few seconds with
// the 30 seconds worker-protocol.md sets. It returns the IDs it changed.
func (s *Store) MarkUnreachable(ctx context.Context, staleAfter time.Duration) ([]string, error) {
	s.beatMu.Lock()
	defer s.beatMu.Unlock()
	now := s.nowMs()
	cutoff := now - staleAfter.Milliseconds()
	if s.started >= cutoff {
		return nil, nil
	}
	if !s.seeded {
		if err := s.seedReachable(ctx); err != nil {
			return nil, err
		}
	}
	var stale []string
	s.beats.Range(func(key, value any) bool {
		if value.(heartbeatState).at < cutoff {
			stale = append(stale, key.(string))
		}
		return true
	})
	if len(stale) == 0 {
		return nil, nil
	}
	var ids []string
	err := s.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for _, id := range stale {
			value, _ := s.beats.Load(id)
			beat := value.(heartbeatState)
			tag, err := q.exec(ctx, `
UPDATE machines SET reachable = false, updated_at = $2, last_beat_at = $3, last_report = $4, reported_at = $5
WHERE id = $1 AND reachable AND revoked_at IS NULL AND (last_beat_at IS NULL OR last_beat_at < $6)`,
				id, now, beat.at, nullJSON(beat.report), beat.reportedAt, cutoff)
			if err != nil {
				return fmt.Errorf("store: mark unreachable: %w", mapErr(err))
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			ids = append(ids, id)
			if err := q.emit(ctx, SystemActor, "machine.unreachable", Subject{SubjectMachine, id}, map[string]any{"last_beat_at": beat.at}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range stale {
		s.beats.Delete(id)
	}
	return ids, nil
}

// RevokeMachine clears the machine's credential, sets revoked_at, ends its
// live sessions with end_reason machine_revoked and writes machine.revoked.
// Revoking a revoked machine is a no-op.
func (q *Queries) RevokeMachine(ctx context.Context, machineID, by string) error {
	err := q.revokeMachine(ctx, machineID, by)
	if err == nil {
		// A revoked machine has no resource ring (metrics.md, "Resource ring").
		q.stats.ring.drop(machineID)
	}
	return err
}

func (q *Queries) revokeMachine(ctx context.Context, machineID, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		m, err := queryOne[Machine](ctx, q.db, "SELECT "+machineCols+" FROM machines WHERE id = $1 FOR UPDATE", machineID)
		if err != nil {
			return fmt.Errorf("store: revoke machine: %w", err)
		}
		if m.Revoked() {
			return nil
		}
		now := q.nowMs()
		if _, err := q.db.Exec(ctx, `
UPDATE machines SET credential_digest = NULL, revoked_at = $2, reachable = false, updated_at = $2 WHERE id = $1`,
			machineID, now); err != nil {
			return fmt.Errorf("store: revoke machine: %w", mapErr(err))
		}
		lanes, err := queryAll[laneRef](ctx, q.db,
			"SELECT lane_id FROM sessions WHERE machine_id = $1 AND state <> 'ended'", machineID)
		if err != nil {
			return fmt.Errorf("store: revoke machine: %w", err)
		}
		for _, l := range lanes {
			if _, _, err := q.endSession(ctx, l.LaneID, EndParams{Reason: EndMachineRevoked, Actor: SystemActor}, true); err != nil {
				return err
			}
		}
		if err := q.revokeTerminals(ctx, machineID); err != nil {
			return err
		}
		if err := q.pauseSchedulesOfMachine(ctx, machineID); err != nil {
			return err
		}
		// A revoked machine no longer gives a project's checkout layout (data-model.md, "Checkout paths").
		if err := q.bumpAllDesiredRevs(ctx); err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), "machine.revoked", Subject{SubjectMachine, machineID}, nil)
	})
}

type laneRef struct {
	LaneID string `db:"lane_id"`
}

// SetAllowWorkers sets whether coordinators may launch workers on the machine.
func (q *Queries) SetAllowWorkers(ctx context.Context, machineID string, allow bool, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if _, err := q.lockLiveMachine(ctx, machineID); err != nil {
			return err
		}
		if _, err := q.db.Exec(ctx, "UPDATE machines SET allow_workers = $2, updated_at = $3 WHERE id = $1",
			machineID, allow, q.nowMs()); err != nil {
			return fmt.Errorf("store: set allow workers: %w", mapErr(err))
		}
		if _, err := q.bumpDesiredRev(ctx, machineID); err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), "machine.workers_allowed_changed", Subject{SubjectMachine, machineID},
			map[string]any{"allow_workers": allow})
	})
}

// SetWorkerCap sets the machine's own cap of workers, nil for the default_worker_cap setting, and writes
// machine.worker_cap_changed. A value equal to the stored one writes nothing. A revoked machine is ErrInvalid and
// an unknown one ErrNotFound.
func (q *Queries) SetWorkerCap(ctx context.Context, machineID string, workerCap *int, by string) (Machine, error) {
	if workerCap != nil && (*workerCap < 0 || *workerCap > MaxWorkerCap) {
		return Machine{}, invalid("worker_cap is an integer from 0 to %d", MaxWorkerCap)
	}
	var out Machine
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		m, err := q.lockLiveMachine(ctx, machineID)
		if errors.Is(err, ErrMachineRevoked) {
			return invalid("machine %s is revoked", machineID)
		}
		if err != nil {
			return err
		}
		out = m
		if (m.WorkerCap == nil) == (workerCap == nil) && (workerCap == nil || *m.WorkerCap == *workerCap) {
			return nil
		}
		out, err = queryOne[Machine](ctx, q.db,
			"UPDATE machines SET worker_cap = $2, updated_at = $3 WHERE id = $1 RETURNING "+machineCols,
			machineID, workerCap, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set worker cap: %w", err)
		}
		return q.emit(ctx, OwnerActor(by), "machine.worker_cap_changed", Subject{SubjectMachine, machineID},
			map[string]any{"worker_cap": workerCap})
	})
	q.applyHeartbeat(&out)
	return out, err
}

// BumpDesiredRev moves the machine to the next revision of the shared
// sequence, so its daemon reads desired state again. Every change that affects
// a machine's desired state calls it.
func (q *Queries) BumpDesiredRev(ctx context.Context, machineID string) (int64, error) {
	return q.bumpDesiredRev(ctx, machineID)
}

func (q *Queries) bumpDesiredRev(ctx context.Context, machineID string) (int64, error) {
	var rev int64
	err := q.serialized(ctx, func() error {
		err := q.db.QueryRow(ctx,
			"UPDATE machines SET desired_rev = nextval('desired_rev_seq'), updated_at = $2 WHERE id = $1 RETURNING desired_rev",
			machineID, q.nowMs()).Scan(&rev)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("store: bump desired rev: %w", mapErr(err))
	}
	return rev, nil
}

// NextDesiredRev takes the next revision from the shared sequence without
// touching a machine; relays, which live in memory, use it.
func (q *Queries) NextDesiredRev(ctx context.Context) (int64, error) {
	var rev int64
	err := q.serialized(ctx, func() error {
		return q.db.QueryRow(ctx, "SELECT nextval('desired_rev_seq')").Scan(&rev)
	})
	if err != nil {
		return 0, fmt.Errorf("store: next desired rev: %w", mapErr(err))
	}
	return rev, nil
}

// AdvanceEventsHighWater raises the machine's high-water mark of processed
// event sequences to through and returns the stored value. It never lowers it.
func (q *Queries) AdvanceEventsHighWater(ctx context.Context, machineID string, through int64) (int64, error) {
	var hw int64
	err := q.serialized(ctx, func() error {
		err := q.db.QueryRow(ctx, `
UPDATE machines SET events_high_water = greatest(events_high_water, $2) WHERE id = $1 RETURNING events_high_water`,
			machineID, through).Scan(&hw)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("store: advance high water: %w", mapErr(err))
	}
	return hw, nil
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// jsonArg returns raw as a JSON argument, or def when raw is empty.
func jsonArg(raw json.RawMessage, def string) []byte {
	if len(raw) == 0 {
		return []byte(def)
	}
	return raw
}

// nullJSON returns raw as a JSON argument, or nil (SQL NULL) when empty.
func nullJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return nil
	}
	return raw
}
