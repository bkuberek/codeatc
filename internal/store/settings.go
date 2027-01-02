package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The runtime settings: rows of console_settings that the owner changes with no restart (data-model.md,
// "Settings").
const (
	SettingDefaultWorktreeRoot       = "default_worktree_root"
	SettingTimeZone                  = "time_zone"
	SettingDefaultWorkerCap          = "default_worker_cap"
	SettingDefaultCoordinatorMachine = "default_coordinator_machine"
	SettingNewMachinesRunWorkers     = "new_machines_run_workers"
	SettingMemoryFloorBytes          = "memory_floor_bytes"
	// SettingUnreadBadge shows the inbox's unread count on the tab and the app icon (notifications.md, "The unread
	// count outside the page").
	SettingUnreadBadge = "unread_badge"
	// SettingWorkSummariesAutoRefresh reads tracker summaries while a browser is connected.
	SettingWorkSummariesAutoRefresh = "work_summaries_auto_refresh"
	// SettingNoticesInInbox shows the console's notices as one digest row in the owner's Inbox; off, the Inbox hides them and the
	// unread count leaves them out (messaging.md, "Owner inbox").
	SettingNoticesInInbox = "notices_in_inbox"
	// SettingAutoPlacement places a worker launch that names no machine, or auto, on the machine with the most room
	// (coordinators.md, "Automatic placement").
	SettingAutoPlacement = "auto_placement"
	// SettingNewProjectEconomy and SettingNewProjectStopIdle are the console's defaults for new projects (proposal 0011,
	// slice E6; console-api.md, "Settings"): the economy settings and the idle stop a new project starts with.
	SettingNewProjectEconomy  = "new_project_economy"
	SettingNewProjectStopIdle = "new_project_stop_idle_workers_after_minutes"
	// SettingDialogOwnerGraceMinutes is how long a dialog a worker waits on before its first prompt stays with the
	// coordinator that launched it before the owner is told (terminal.md, "First-run dialogs"); 0 tells the owner at once.
	SettingDialogOwnerGraceMinutes = "dialog_owner_grace_minutes"
	// SettingAnswerFirstRunDialogs has atcd answer Claude Code's first-run dialogs to match the console's permission mode
	// for the launch: the auto mode offer and the Bypass Permissions warning (terminal.md, "First-run dialogs").
	SettingAnswerFirstRunDialogs = "answer_first_run_dialogs"
	// SettingCommandWaitNoticeMinutes is how long a coordinator's pending command waits before the console tells the
	// coordinator why (coordinators.md, "Commands when idle"); 0 turns the notice off.
	SettingCommandWaitNoticeMinutes = "command_wait_notice_minutes"
	// SettingProjectWorkerCapMax is the most workers a project may allow: the ceiling of a new max_workers of a project
	// or a stream (data-model.md, "Projects"). It bounds nothing a launch reads.
	SettingProjectWorkerCapMax = "project_worker_cap_max"
	// SettingApprovalsInInbox also writes a message of the owner's inbox for each approval and owner request that waits
	// for the owner, as the Approvals page shows them (owner-requests.md, "Where an approval shows").
	SettingApprovalsInInbox = "approvals_in_inbox"
	// SettingNotificationActions puts Approve and Deny on the Web Push alert of one pending approval or one
	// approve-or-deny owner request, and lets the service worker answer it (notifications.md, "Answering from an alert").
	SettingNotificationActions = "notification_actions"
	// SettingShowProjectSpend shows each project's API-equivalent spend of the last 7 days on its card of the Projects list
	// (console-api.md, "The Projects list"); off, the cards show none, for an owner on flat subscriptions.
	SettingShowProjectSpend = "show_project_spend"
)

// RuntimeSettingKeys lists the runtime settings in the order the API shows them.
var RuntimeSettingKeys = []string{
	SettingDefaultWorktreeRoot, SettingTimeZone, SettingDefaultWorkerCap, SettingMemoryFloorBytes, SettingNewMachinesRunWorkers,
	SettingDefaultCoordinatorMachine, SettingWorkSummariesAutoRefresh, SettingUnreadBadge, SettingNoticesInInbox, SettingAutoPlacement, SettingDialogOwnerGraceMinutes, SettingAnswerFirstRunDialogs,
	SettingNewProjectEconomy, SettingNewProjectStopIdle,
	SettingCommandWaitNoticeMinutes,
	SettingProjectWorkerCapMax,
	SettingApprovalsInInbox,
	SettingNotificationActions,
	SettingShowProjectSpend,
}

// The defaults of a missing row, and the bounds a stored value keeps to.
const (
	// DefaultWorkerCap is how many workers of all projects a machine with no cap of its own takes.
	DefaultWorkerCap = 2
	// MaxWorkerCap is the largest cap of workers, a machine's own or the default.
	MaxWorkerCap = 100
	// DefaultMemoryFloorBytes is the free memory below which a machine takes no new worker: 4 GiB.
	DefaultMemoryFloorBytes int64 = 4 << 30
	// MaxMemoryFloorBytes is the largest memory floor: 1 TiB.
	MaxMemoryFloorBytes int64 = 1 << 40
	// DefaultStopIdleWorkersAfterMinutes is a project's idle stop when nothing names one; MaxStopIdleWorkersAfterMinutes
	// its bound, a week.
	DefaultStopIdleWorkersAfterMinutes = 30
	MaxStopIdleWorkersAfterMinutes     = 10080
	// DefaultDialogOwnerGraceMinutes is how long a dialog stays with the coordinator before the owner is told.
	DefaultDialogOwnerGraceMinutes = 5
	// MaxDialogOwnerGraceMinutes is the longest grace period: a day.
	MaxDialogOwnerGraceMinutes = 1440
	// DefaultCommandWaitNoticeMinutes is how long a pending command waits before its coordinator is told why.
	DefaultCommandWaitNoticeMinutes = 10
	// MaxCommandWaitNoticeMinutes is the longest such wait: a day, the longest a pending command lives.
	MaxCommandWaitNoticeMinutes = 1440
	// DefaultProjectWorkerCapMax is the ceiling of a project's max_workers when no row is stored, the bound the schema
	// held before migration 0056; MaxProjectWorkerCapMax is the largest ceiling the setting takes.
	DefaultProjectWorkerCapMax = 20
	MaxProjectWorkerCapMax     = 1000
)

// timeZoneLockKey serializes first-start zone settlement.
const timeZoneLockKey = "atc_tower.time_zone"

// ErrNoTimeZone says that no time_zone is stored, which only happens before the console settles one at start.
var ErrNoTimeZone = errors.New("the time zone is not settled")

// Settings are the runtime settings as they are now: the stored value of each, or its default.
type Settings struct {
	DefaultWorktreeRoot string
	// TimeZone is the IANA display zone, also used by wall-clock schedules and retention timing. Empty only before the console
	// settles it at start.
	TimeZone string
	// DefaultWorkerCap is the cap of workers of a machine whose worker_cap is NULL.
	DefaultWorkerCap int
	// DefaultCoordinatorMachine is the ID of the machine a coordinator starts on when its project names none, as
	// stored: empty when no row is stored. It may name a machine revoked since, which counts as no row; see
	// Queries.DefaultCoordinatorMachine for the machine it resolves to.
	DefaultCoordinatorMachine string
	// NewMachinesRunWorkers is the allow_workers a new machine registers with.
	NewMachinesRunWorkers bool
	// MemoryFloorBytes is the free memory below which a machine takes no new worker.
	MemoryFloorBytes int64
	// UnreadBadge shows the inbox's unread count in the tab's title, on the favicon and on the app's icon, and puts it
	// in Web Push payloads.
	UnreadBadge bool
	// WorkSummariesAutoRefresh enables the shared ten-minute tracker summary schedule.
	WorkSummariesAutoRefresh bool
	// NoticesInInbox shows the console's notices in the Inbox's digest; off, the unread count leaves them out.
	NoticesInInbox bool
	// AutoPlacement places a worker launch that names no machine, or auto; off, such a launch is refused.
	AutoPlacement bool
	// NewProjectEconomy is the economy object a new project starts with, as stored: only the keys the owner set; ""
	// is {}, every setting at its default. A string keeps Settings comparable.
	NewProjectEconomy string
	// NewProjectStopIdleMinutes is the stop_idle_workers_after_minutes of a new project that names none.
	NewProjectStopIdleMinutes int
	// DialogOwnerGraceMinutes is how many minutes a dialog a worker waits on stays with its coordinator before the owner
	// is told; 0 tells the owner at once.
	DialogOwnerGraceMinutes int
	// AnswerFirstRunDialogs has atcd answer Claude Code's first-run dialogs to match the console's permission mode.
	AnswerFirstRunDialogs bool
	// CommandWaitNoticeMinutes is how long a pending command waits before the console tells the coordinator that
	// queued it why it waits; 0 is never.
	CommandWaitNoticeMinutes int
	// ProjectWorkerCapMax is the most workers a project, or a stream of one, may allow: a new max_workers above it is
	// refused, and a stored one above it stays.
	ProjectWorkerCapMax int
	// ApprovalsInInbox also writes an inbox message for each approval and owner request that waits for the owner; off,
	// they show on the Approvals page alone.
	ApprovalsInInbox bool
	// NotificationActions puts Approve and Deny on the Web Push alert of one approval or approve-or-deny request, and
	// lets the owner answer from it.
	NotificationActions bool
	// ShowProjectSpend shows the week's API-equivalent spend on the cards of the Projects list.
	ShowProjectSpend bool
}

// DefaultSettings are the settings of a console with no stored row. local is ATC_TOWER_MODE=local, which turns
// new_machines_run_workers on.
func DefaultSettings(local bool) Settings {
	return Settings{DefaultWorktreeRoot: protocol.DefaultWorktreeRoot, DefaultWorkerCap: DefaultWorkerCap, NewMachinesRunWorkers: local, MemoryFloorBytes: DefaultMemoryFloorBytes, UnreadBadge: true, NoticesInInbox: true, WorkSummariesAutoRefresh: true, AutoPlacement: true,
		NewProjectStopIdleMinutes: DefaultStopIdleWorkersAfterMinutes, DialogOwnerGraceMinutes: DefaultDialogOwnerGraceMinutes, AnswerFirstRunDialogs: true, CommandWaitNoticeMinutes: DefaultCommandWaitNoticeMinutes, ProjectWorkerCapMax: DefaultProjectWorkerCapMax, NotificationActions: true, ShowProjectSpend: true}
}

// EffectiveWorkerCap is the cap of workers the limits apply to a machine: its own, else the default setting.
func EffectiveWorkerCap(m Machine, s Settings) int {
	if m.WorkerCap != nil {
		return *m.WorkerCap
	}
	return s.DefaultWorkerCap
}

// Location is the time zone as a location. It falls back to UTC when the zone is not settled or does not load,
// Go tries host zone data before the embedded fallback (store.go). A zone is checked before it is stored.
func (s Settings) Location() *time.Location { return LoadZone(s.TimeZone) }

// LoadZone loads an IANA zone name, UTC when it is empty or does not load.
func LoadZone(zone string) *time.Location {
	if zone == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// settingsCache is the console's memory copy of the runtime settings. The console is the only writer of
// console_settings, so it reads the table once at start and updates the copy after each change commits; no
// request, job or limit check reads the table for a runtime setting.
type settingsCache struct {
	mu     sync.RWMutex
	loaded bool
	local  bool
	values Settings
	set    map[string]bool
}

func (c *settingsCache) snapshot() (Settings, []string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	set := make([]string, 0, len(c.set))
	for _, k := range RuntimeSettingKeys {
		if c.set[k] {
			set = append(set, k)
		}
	}
	return c.values, set, c.loaded
}

// LoadSettings reads every row of console_settings into the store's memory, once at start and before the console
// listens. local is ATC_TOWER_MODE=local, which picks the default of new_machines_run_workers. It returns the
// keys of stored rows it does not know, which a newer release may have written; the console logs them and ignores
// them.
func (s *Store) LoadSettings(ctx context.Context, local bool) (unknown []string, err error) {
	return s.loadSettings(ctx, local)
}

func (q *Queries) loadSettings(ctx context.Context, local bool) (unknown []string, err error) {
	rows, err := q.db.Query(ctx, "SELECT key, value FROM console_settings")
	if err != nil {
		return nil, fmt.Errorf("store: load settings: %w", mapErr(err))
	}
	type row struct {
		Key   string          `db:"key"`
		Value json.RawMessage `db:"value"`
	}
	stored, err := collect(rows, scanStruct[row])
	if err != nil {
		return nil, fmt.Errorf("store: load settings: %w", mapErr(err))
	}
	values, set := DefaultSettings(local), map[string]bool{}
	for _, r := range stored {
		switch r.Key {
		case SettingHandsOff, SettingTestedVersions:
			continue
		}
		if !slices.Contains(RuntimeSettingKeys, r.Key) {
			unknown = append(unknown, r.Key)
			continue
		}
		v, err := decodeSetting(r.Key, r.Value)
		if err != nil {
			return nil, fmt.Errorf("store: load settings: the stored %s: %w", r.Key, err)
		}
		applySetting(&values, r.Key, v, local)
		set[r.Key] = true
	}
	sort.Strings(unknown)
	c := q.settings
	c.mu.Lock()
	c.loaded, c.local, c.values, c.set = true, local, values, set
	c.mu.Unlock()
	return unknown, nil
}

// GetSettings returns the runtime settings from the store's memory. A store whose settings were never loaded
// loads them once, with the defaults of fleet mode.
func (q *Queries) GetSettings(ctx context.Context) (Settings, error) {
	s, _, err := q.SettingsState(ctx)
	return s, err
}

// SettingsState returns the runtime settings and the keys of those with a stored row, in RuntimeSettingKeys order.
func (q *Queries) SettingsState(ctx context.Context) (Settings, []string, error) {
	values, set, loaded := q.settings.snapshot()
	if loaded {
		return values, set, nil
	}
	if _, err := q.loadSettings(ctx, false); err != nil {
		return Settings{}, nil, err
	}
	values, set, _ = q.settings.snapshot()
	return values, set, nil
}

// SettingsLocal reports whether the settings were loaded for ATC_TOWER_MODE=local.
func (q *Queries) SettingsLocal() bool {
	q.settings.mu.RLock()
	defer q.settings.mu.RUnlock()
	return q.settings.local
}

// DefaultCoordinatorMachine is the machine a coordinator of a project with no machine of its own starts on now:
// the default_coordinator_machine setting while it names a live machine, else the only live machine when exactly
// one is live. It returns ErrNotFound when there is none (coordinators.md, "How the console applies this").
func (q *Queries) DefaultCoordinatorMachine(ctx context.Context) (Machine, error) {
	s, err := q.GetSettings(ctx)
	if err != nil {
		return Machine{}, err
	}
	if s.DefaultCoordinatorMachine != "" {
		m, err := q.GetMachine(ctx, s.DefaultCoordinatorMachine)
		if err == nil && !m.Revoked() {
			return m, nil
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return Machine{}, err
		}
	}
	live, err := queryAll[Machine](ctx, q.db, "SELECT "+machineCols+" FROM machines WHERE revoked_at IS NULL LIMIT 2")
	if err != nil {
		return Machine{}, fmt.Errorf("store: default coordinator machine: %w", err)
	}
	if len(live) != 1 {
		return Machine{}, fmt.Errorf("store: default coordinator machine: %w", ErrNotFound)
	}
	q.applyHeartbeat(&live[0])
	return live[0], nil
}

// SettingsHookFunc runs inside the transaction of a change of the settings, after the upserts: with the
// transaction, the settings before and after, and the keys that changed. Its error rolls the change back.
type SettingsHookFunc func(ctx context.Context, tx *Tx, old, next Settings, changed []string) error

// EconomyMergePatch is a merge patch for new_project_economy. ChangeSettings merges it with the stored object inside
// its transaction, so two concurrent patches cannot lose one merge; a plain json.RawMessage replaces the object.
type EconomyMergePatch json.RawMessage

// ChangeSettings changes the runtime settings the patch names, in one transaction (data-model.md, "Settings"): a
// value is the setting's own (a string, an int, an int64 or a bool), and nil resets it to its default, which
// deletes its row. Only the keys whose value differs from the stored one are written; the hook then runs, and one
// console.settings_changed event names the keys that changed with their new values (null for a reset). A patch
// that changes nothing writes nothing. The memory copy changes after the transaction commits. It returns the keys
// that changed.
//
// A new time_zone must load from the binary's embedded zone data and changes freely.
// A default_coordinator_machine
// must be the ID of a live machine. An unknown key, a bad value and a reset of time_zone are ErrInvalid.
func (s *Store) ChangeSettings(ctx context.Context, patch map[string]any, by string, hook SettingsHookFunc) ([]string, error) {
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return slices.Index(RuntimeSettingKeys, a) - slices.Index(RuntimeSettingKeys, b)
	})
	for _, k := range keys {
		if !slices.Contains(RuntimeSettingKeys, k) {
			return nil, invalid("%s is not a setting", k)
		}
		if err := validateSetting(k, patch[k]); err != nil {
			return nil, err
		}
	}
	old, _, err := s.SettingsState(ctx)
	if err != nil {
		return nil, err
	}
	if zone, ok := patch[SettingTimeZone].(string); ok && zone != old.TimeZone {
		// A statement the server refuses aborts a transaction, so a new zone is checked before it starts.
		if err := s.CheckTimeZone(ctx, zone); err != nil {
			return nil, err
		}
	}
	local := s.SettingsLocal()
	var changed []string
	var next Settings
	set := map[string]bool{}
	final := map[string]any{}
	err = s.InTx(ctx, func(ctx context.Context, tx *Tx) error {
		changed, next = nil, old
		clear(final)
		stored, err := tx.storedSettings(ctx, keys)
		if err != nil {
			return err
		}
		data := map[string]any{}
		for _, k := range keys {
			v := patch[k]
			raw, has := stored[k]
			if mp, ok := v.(EconomyMergePatch); ok {
				merged, err := MergeEconomy(raw, json.RawMessage(mp))
				if err != nil {
					return err
				}
				v = merged
				if string(merged) == "{}" {
					v = nil
				}
			}
			final[k] = v
			if v == nil {
				if !has {
					continue
				}
				if _, err := tx.db.Exec(ctx, "DELETE FROM console_settings WHERE key = $1", k); err != nil {
					return fmt.Errorf("store: reset setting %s: %w", k, mapErr(err))
				}
				set[k] = false
			} else {
				b, err := json.Marshal(v)
				if err != nil {
					return err
				}
				if has && jsonEqual(raw, b) {
					continue
				}
				if err := tx.settingChecks(ctx, k, v); err != nil {
					return err
				}
				if err := tx.SetSetting(ctx, k, v, by); err != nil {
					return err
				}
				set[k] = true
			}
			applySetting(&next, k, v, local)
			changed = append(changed, k)
			data[k] = v
		}
		if len(changed) == 0 {
			return nil
		}
		// The default coordinator machine's own checkout paths give the projects' layout, which every machine's
		// registry holds (data-model.md, "Checkout paths").
		if slices.Contains(changed, SettingDefaultCoordinatorMachine) || slices.Contains(changed, SettingDefaultWorktreeRoot) {
			if err := tx.bumpAllDesiredRevs(ctx); err != nil {
				return err
			}
		}
		if hook != nil {
			if err := hook(ctx, tx, old, next, changed); err != nil {
				return err
			}
		}
		return tx.emit(ctx, OwnerActor(by), "console.settings_changed", Subject{SubjectConsole, ConsoleSubjectID},
			map[string]any{"changed": data})
	})
	if err != nil {
		return nil, err
	}
	if len(changed) > 0 {
		s.storeSettings(func(v *Settings) {
			for _, k := range changed {
				applySetting(v, k, final[k], local)
			}
		}, set)
	}
	return changed, nil
}

// storeSettings changes the memory copy after a commit: apply sets the committed values, and set names the keys
// whose row was written (true) or deleted (false).
func (s *Store) storeSettings(apply func(*Settings), set map[string]bool) {
	c := s.settings
	c.mu.Lock()
	defer c.mu.Unlock()
	apply(&c.values)
	if c.set == nil {
		c.set = map[string]bool{}
	}
	for k, on := range set {
		if on {
			c.set[k] = true
		} else {
			delete(c.set, k)
		}
	}
}

// settingChecks are the checks of a new value that read the database, inside the change's transaction.
func (q *Queries) settingChecks(ctx context.Context, key string, v any) error {
	switch key {
	case SettingDefaultWorktreeRoot:
		// The default applies on every machine without an override, so each of them checks it (terminal.md,
		// "Worktrees").
		machines, err := q.ListMachines(ctx, false)
		if err != nil {
			return err
		}
		for _, machine := range machines {
			if machine.WorktreeRoot == nil {
				if err := q.validMachineWorktreeRoot(ctx, machine, v.(string), SettingDefaultWorktreeRoot); err != nil {
					return err
				}
			}
		}
	case SettingDefaultCoordinatorMachine:
		var live bool
		err := q.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM machines WHERE id = $1 AND revoked_at IS NULL)", v).Scan(&live)
		if err != nil {
			return fmt.Errorf("store: default coordinator machine: %w", mapErr(err))
		}
		if !live {
			return invalid("%s names no live machine", key)
		}
	}
	return nil
}

func (q *Queries) storedSettings(ctx context.Context, keys []string) (map[string]json.RawMessage, error) {
	rows, err := q.db.Query(ctx, "SELECT key, value FROM console_settings WHERE key = ANY($1) FOR UPDATE", keys)
	if err != nil {
		return nil, fmt.Errorf("store: read settings: %w", mapErr(err))
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v json.RawMessage
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("store: read settings: %w", mapErr(err))
		}
		out[k] = v
	}
	return out, mapErr(rows.Err())
}

// TimeZoneNow is the time_zone setting as the database holds it, for a transaction that must see a change a
// concurrent PATCH /v1/settings committed: the memory copy changes only after that commit returns, so it can lag
// a transaction that took the events lock after it. Every settings write holds the events lock, so inside a
// transaction the row cannot change under the caller. A console with no stored row has the memory copy's zone.
func (q *Queries) TimeZoneNow(ctx context.Context) (string, error) {
	zone, err := q.storedTimeZone(ctx)
	if errors.Is(err, ErrNoTimeZone) {
		s, err := q.GetSettings(ctx)
		return s.TimeZone, err
	}
	return zone, err
}

// CheckTimeZone checks a zone for time_zone: time.LoadLocation loads it from the embedded zone data and it is not ""
// or "Local". That is all the rollup needs, because it computes the days in Go (data-model.md, Storage); it reads
// nothing. It returns ErrInvalid for a zone that fails.
func (q *Queries) CheckTimeZone(_ context.Context, zone string) error {
	return validateZoneName(zone)
}

// DaysCounted reports whether the daily rollup has counted a day: usage_daily holds a rollup row. ccusage rows are
// the machines' own days and do not count.
func (q *Queries) DaysCounted(ctx context.Context) (bool, error) {
	var counted bool
	err := q.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM usage_daily WHERE source = 'rollup')").Scan(&counted)
	if err != nil {
		return false, fmt.Errorf("store: days counted: %w", mapErr(err))
	}
	return counted, nil
}

// SettleTimeZone stores the time zone the console settled at start, when none is stored yet, with
// console.settings_changed by the system actor. It runs no settings hook: nothing a hook keeps exists before the
// first zone. A zone stored meanwhile wins, and SettleTimeZone returns it. The zone must have passed CheckTimeZone.
func (s *Store) SettleTimeZone(ctx context.Context, zone string) (string, error) {
	if err := validateZoneName(zone); err != nil {
		return "", err
	}
	settled := zone
	err := s.InTx(ctx, func(ctx context.Context, tx *Tx) error {
		if err := tx.lockTimeZone(ctx); err != nil {
			return err
		}
		stored, err := tx.storedSettings(ctx, []string{SettingTimeZone})
		if err != nil {
			return err
		}
		if raw, ok := stored[SettingTimeZone]; ok {
			return json.Unmarshal(raw, &settled)
		}
		if err := tx.SetSetting(ctx, SettingTimeZone, zone, SystemActor.ID); err != nil {
			return err
		}
		return tx.emit(ctx, SystemActor, "console.settings_changed", Subject{SubjectConsole, ConsoleSubjectID},
			map[string]any{"changed": map[string]any{SettingTimeZone: zone}})
	})
	if err != nil {
		return "", err
	}
	s.storeSettings(func(v *Settings) { v.TimeZone = settled }, map[string]bool{SettingTimeZone: true})
	return settled, nil
}

// SettleTimeZoneByDefault stores a time zone when none is stored, in one transaction under the time zone's lock:
// pick chooses it, told whether the daily rollup has counted days (usage_daily holds a rollup row), and must
// return a zone that passed CheckTimeZone. A stored zone is never changed, and pick is then not called. It returns
// the zone the console has, whether this call stored it, and whether days were counted (false when it stored
// nothing). Like SettleTimeZone it writes console.settings_changed by the system actor and runs no hook.
func (s *Store) SettleTimeZoneByDefault(ctx context.Context, pick func(daysCounted bool) string) (zone string, stored, counted bool, err error) {
	err = s.InTx(ctx, func(ctx context.Context, tx *Tx) error {
		if err := tx.lockTimeZone(ctx); err != nil {
			return err
		}
		have, err := tx.storedSettings(ctx, []string{SettingTimeZone})
		if err != nil {
			return err
		}
		if raw, ok := have[SettingTimeZone]; ok {
			return json.Unmarshal(raw, &zone)
		}
		if counted, err = tx.DaysCounted(ctx); err != nil {
			return err
		}
		zone = pick(counted)
		if err := validateZoneName(zone); err != nil {
			return err
		}
		if err := tx.SetSetting(ctx, SettingTimeZone, zone, SystemActor.ID); err != nil {
			return err
		}
		stored = true
		return tx.emit(ctx, SystemActor, "console.settings_changed", Subject{SubjectConsole, ConsoleSubjectID},
			map[string]any{"changed": map[string]any{SettingTimeZone: zone}})
	})
	if err != nil {
		return "", false, false, err
	}
	settled := zone
	s.storeSettings(func(v *Settings) { v.TimeZone = settled }, map[string]bool{SettingTimeZone: true})
	return zone, stored, counted, nil
}

// lockTimeZone serializes first-start zone settlement for the rest of the transaction.
func (q *Queries) lockTimeZone(ctx context.Context) error {
	if err := q.lockXact(ctx, timeZoneLockKey, 0); err != nil {
		return fmt.Errorf("store: lock time zone: %w", err)
	}
	return nil
}

// storedTimeZone reads time_zone from console_settings, ErrNoTimeZone when no row is stored.
func (q *Queries) storedTimeZone(ctx context.Context) (string, error) {
	raw, err := q.GetSetting(ctx, SettingTimeZone)
	if errors.Is(err, ErrNotFound) {
		return "", ErrNoTimeZone
	}
	if err != nil {
		return "", err
	}
	var zone string
	if err := json.Unmarshal(raw, &zone); err != nil {
		return "", fmt.Errorf("store: the stored %s is not a string: %w", SettingTimeZone, err)
	}
	return zone, nil
}

func validateZoneName(zone string) error {
	if zone == "" || zone == "Local" || strings.TrimSpace(zone) != zone {
		return invalid("%s is not an IANA zone name", SettingTimeZone)
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return invalid("%s is not an IANA zone name", SettingTimeZone)
	}
	return nil
}

// validateSetting checks a value of a patch: its type and its range. nil resets, which time_zone refuses.
func validateSetting(key string, v any) error {
	if v == nil {
		if key == SettingTimeZone {
			return invalid("%s cannot be reset", key)
		}
		return nil
	}
	switch key {
	case SettingDefaultWorktreeRoot:
		root, ok := v.(string)
		if !ok || protocol.ValidateWorktreeRoot(root) != nil {
			return invalid("default_worktree_root is a clean absolute or home-relative directory")
		}
	case SettingTimeZone:
		zone, ok := v.(string)
		if !ok {
			return invalid("%s is an IANA zone name", key)
		}
		return validateZoneName(zone)
	case SettingDefaultWorkerCap:
		n, ok := v.(int)
		if !ok || n < 0 || n > MaxWorkerCap {
			return invalid("%s is an integer from 0 to %d", key, MaxWorkerCap)
		}
	case SettingMemoryFloorBytes:
		n, ok := v.(int64)
		if !ok || n < 0 || n > MaxMemoryFloorBytes {
			return invalid("%s is an integer from 0 to %d", key, MaxMemoryFloorBytes)
		}
	case SettingCommandWaitNoticeMinutes:
		n, ok := v.(int)
		if !ok || n < 0 || n > MaxCommandWaitNoticeMinutes {
			return invalid("%s is an integer from 0 to %d", key, MaxCommandWaitNoticeMinutes)
		}
	case SettingProjectWorkerCapMax:
		n, ok := v.(int)
		if !ok || n < 1 || n > MaxProjectWorkerCapMax {
			return invalid("%s is an integer from 1 to %d", key, MaxProjectWorkerCapMax)
		}
	case SettingWorkSummariesAutoRefresh, SettingNewMachinesRunWorkers, SettingUnreadBadge, SettingNoticesInInbox, SettingAutoPlacement, SettingAnswerFirstRunDialogs, SettingApprovalsInInbox, SettingNotificationActions, SettingShowProjectSpend:
		if _, ok := v.(bool); !ok {
			return invalid("%s is true or false", key)
		}
	case SettingDialogOwnerGraceMinutes:
		n, ok := v.(int)
		if !ok || n < 0 || n > MaxDialogOwnerGraceMinutes {
			return invalid("%s is an integer from 0 to %d", key, MaxDialogOwnerGraceMinutes)
		}
	case SettingDefaultCoordinatorMachine:
		id, ok := v.(string)
		if !ok || id == "" {
			return invalid("%s is a machine", key)
		}
	case SettingNewProjectEconomy:
		if mp, ok := v.(EconomyMergePatch); ok {
			var patchDoc map[string]json.RawMessage
			if json.Unmarshal(mp, &patchDoc) != nil || patchDoc == nil {
				return invalid("%s is an object of economy settings", key)
			}
			return nil
		}
		raw, ok := v.(json.RawMessage)
		var doc map[string]json.RawMessage
		if !ok || json.Unmarshal(raw, &doc) != nil || doc == nil {
			return invalid("%s is an object of economy settings", key)
		}
		if err := ValidateEconomy(doc); err != nil {
			return invalid("%s: %s", key, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
		}
	case SettingNewProjectStopIdle:
		n, ok := v.(int)
		if !ok || n < 0 || n > MaxStopIdleWorkersAfterMinutes {
			return invalid("%s is an integer from 0 to %d", key, MaxStopIdleWorkersAfterMinutes)
		}
	default:
		return invalid("%s is not a setting", key)
	}
	return nil
}

// decodeSetting reads a stored value into the type ChangeSettings takes, and checks it.
func decodeSetting(key string, raw json.RawMessage) (any, error) {
	var v any
	var err error
	switch key {
	case SettingTimeZone, SettingDefaultCoordinatorMachine, SettingDefaultWorktreeRoot:
		var s string
		err = json.Unmarshal(raw, &s)
		v = s
	case SettingDefaultWorkerCap, SettingNewProjectStopIdle, SettingDialogOwnerGraceMinutes, SettingCommandWaitNoticeMinutes, SettingProjectWorkerCapMax:
		var n int
		err = json.Unmarshal(raw, &n)
		v = n
	case SettingNewProjectEconomy:
		v = slices.Clone(raw)
	case SettingMemoryFloorBytes:
		var n int64
		err = json.Unmarshal(raw, &n)
		v = n
	case SettingWorkSummariesAutoRefresh, SettingNewMachinesRunWorkers, SettingUnreadBadge, SettingNoticesInInbox, SettingAutoPlacement, SettingAnswerFirstRunDialogs, SettingApprovalsInInbox, SettingNotificationActions, SettingShowProjectSpend:
		var b bool
		err = json.Unmarshal(raw, &b)
		v = b
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s holds %s", ErrInvalid, key, raw)
	}
	return v, validateSetting(key, v)
}

// applySetting puts a value, or the default for nil, into the settings.
func applySetting(s *Settings, key string, v any, local bool) {
	def := DefaultSettings(local)
	switch key {
	case SettingDefaultWorktreeRoot:
		s.DefaultWorktreeRoot = def.DefaultWorktreeRoot
		if v != nil {
			s.DefaultWorktreeRoot = v.(string)
		}
	case SettingTimeZone:
		if v != nil {
			s.TimeZone = v.(string)
		}
	case SettingDefaultWorkerCap:
		s.DefaultWorkerCap = def.DefaultWorkerCap
		if v != nil {
			s.DefaultWorkerCap = v.(int)
		}
	case SettingMemoryFloorBytes:
		s.MemoryFloorBytes = def.MemoryFloorBytes
		if v != nil {
			s.MemoryFloorBytes = v.(int64)
		}
	case SettingNewMachinesRunWorkers:
		s.NewMachinesRunWorkers = def.NewMachinesRunWorkers
		if v != nil {
			s.NewMachinesRunWorkers = v.(bool)
		}
	case SettingWorkSummariesAutoRefresh:
		s.WorkSummariesAutoRefresh = def.WorkSummariesAutoRefresh
		if v != nil {
			s.WorkSummariesAutoRefresh = v.(bool)
		}
	case SettingUnreadBadge:
		s.UnreadBadge = def.UnreadBadge
		if v != nil {
			s.UnreadBadge = v.(bool)
		}
	case SettingNoticesInInbox:
		s.NoticesInInbox = def.NoticesInInbox
		if v != nil {
			s.NoticesInInbox = v.(bool)
		}
	case SettingAutoPlacement:
		s.AutoPlacement = def.AutoPlacement
		if v != nil {
			s.AutoPlacement = v.(bool)
		}
	case SettingShowProjectSpend:
		s.ShowProjectSpend = def.ShowProjectSpend
		if v != nil {
			s.ShowProjectSpend = v.(bool)
		}
	case SettingNewProjectEconomy:
		s.NewProjectEconomy = ""
		if v != nil {
			s.NewProjectEconomy = string(v.(json.RawMessage))
		}
	case SettingNewProjectStopIdle:
		s.NewProjectStopIdleMinutes = def.NewProjectStopIdleMinutes
		if v != nil {
			s.NewProjectStopIdleMinutes = v.(int)
		}
	case SettingDialogOwnerGraceMinutes:
		s.DialogOwnerGraceMinutes = def.DialogOwnerGraceMinutes
		if v != nil {
			s.DialogOwnerGraceMinutes = v.(int)
		}
	case SettingAnswerFirstRunDialogs:
		s.AnswerFirstRunDialogs = def.AnswerFirstRunDialogs
		if v != nil {
			s.AnswerFirstRunDialogs = v.(bool)
		}
	case SettingApprovalsInInbox:
		s.ApprovalsInInbox = def.ApprovalsInInbox
		if v != nil {
			s.ApprovalsInInbox = v.(bool)
		}
	case SettingCommandWaitNoticeMinutes:
		s.CommandWaitNoticeMinutes = def.CommandWaitNoticeMinutes
		if v != nil {
			s.CommandWaitNoticeMinutes = v.(int)
		}
	case SettingProjectWorkerCapMax:
		s.ProjectWorkerCapMax = def.ProjectWorkerCapMax
		if v != nil {
			s.ProjectWorkerCapMax = v.(int)
		}
	case SettingNotificationActions:
		s.NotificationActions = def.NotificationActions
		if v != nil {
			s.NotificationActions = v.(bool)
		}
	case SettingDefaultCoordinatorMachine:
		s.DefaultCoordinatorMachine = ""
		if v != nil {
			s.DefaultCoordinatorMachine = v.(string)
		}
	}
}

// jsonEqual compares two JSON values by meaning, not by bytes.
func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return string(xb) == string(yb)
}
