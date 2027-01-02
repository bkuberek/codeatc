package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console/economy"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/version"
)

// SettingsHook is a module that keeps state derived from a runtime setting. PATCH /v1/settings runs every
// registered hook inside its transaction, after the upserts; a hook writes only its own rows, and its error rolls
// the whole change back and is the answer (data-model.md, "Settings"). Settling the time zone at start runs no
// hook.
type SettingsHook interface {
	SettingsChanged(ctx context.Context, tx *store.Tx, change SettingsChange) error
}

// SettingsCommitter is a SettingsHook that also acts once a change it saw has committed, such as waking a timer
// that reads what the hook wrote.
type SettingsCommitter interface {
	SettingsCommitted(change SettingsChange)
}

// SettingsChange is what a hook sees of a change: the settings before and after, and the keys that changed.
type SettingsChange struct {
	Old, New store.Settings
	Changed  []string
}

// Has reports whether the change touched a key.
func (c SettingsChange) Has(key string) bool {
	for _, k := range c.Changed {
		if k == key {
			return true
		}
	}
	return false
}

// UpgradeTimeZone is the zone every release before phase A counted its days in. A database whose daily rollup has
// counted days and that stores no zone comes from such a release, so the console keeps that zone: days already
// rolled up must not move (deployment.md, "atc-tower serve", step 4).
const UpgradeTimeZone = "America/New_York"

// DefaultZone is the zone a console stores when none is stored and ATC_TOWER_TIME_ZONE is unset, told whether the
// daily rollup has counted days: UpgradeTimeZone when it has, else machine, the machine's zone, when it is one
// time_zone takes, else UTC.
func DefaultZone(machine string) func(daysCounted bool) string {
	return func(daysCounted bool) string {
		if daysCounted {
			return UpgradeTimeZone
		}
		if (&store.Queries{}).CheckTimeZone(context.Background(), machine) != nil {
			return "UTC"
		}
		return machine
	}
}

// settleSettings reads the runtime settings into the store's memory and settles the time zone, at start and
// before the console listens (deployment.md, "atc-tower serve", step 4). A failure that the environment must
// cure wraps ErrConfig.
func settleSettings(ctx context.Context, cfg Config, st *store.Store, o options) error {
	unknown, err := st.LoadSettings(ctx, cfg.Mode == ModeLocal)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}
	if len(unknown) > 0 {
		o.logger.Warn("ignoring settings this release does not know", "keys", strings.Join(unknown, ","))
	}
	s, err := st.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}
	switch {
	case s.TimeZone != "" && cfg.TimeZone == s.TimeZone:
		o.logger.Info("the time zone is stored: "+EnvTimeZone+" can be removed", "zone", s.TimeZone)
		return nil
	case s.TimeZone != "" && cfg.TimeZone != "":
		o.logger.Warn(EnvTimeZone+" is ignored: the time zone is stored, and is changed in Settings", "zone", s.TimeZone)
		return nil
	case s.TimeZone != "":
		return nil
	case cfg.TimeZone != "":
		if err := st.CheckTimeZone(ctx, cfg.TimeZone); err != nil {
			if errors.Is(err, store.ErrInvalid) {
				return fmt.Errorf("%w: %s names a time zone the database does not know", ErrConfig, EnvTimeZone)
			}
			return fmt.Errorf("check the time zone: %w", err)
		}
		zone, err := st.SettleTimeZone(ctx, cfg.TimeZone)
		if err != nil {
			return fmt.Errorf("store the time zone: %w", err)
		}
		o.logger.Info("the time zone is stored from "+EnvTimeZone, "zone", zone)
		return nil
	}
	zone, stored, counted, err := st.SettleTimeZoneByDefault(ctx, DefaultZone(o.machineZone()))
	switch {
	case err != nil:
		return fmt.Errorf("store the time zone: %w", err)
	case !stored:
		// Another process stored one meanwhile.
	case counted:
		o.logger.Warn("the time zone was not set and this database holds daily rollups from a release before phase A, "+
			"which counted days in "+UpgradeTimeZone+": stored that zone for legacy history; the display zone can change", "zone", zone)
	default:
		o.logger.Warn("the time zone was not set: stored this machine's; change the display zone in Settings, "+
			"or set "+EnvTimeZone+" before the first start", "zone", zone)
	}
	return nil
}

// MachineZone is the zone of the machine the console runs on: TZ when it names a zone that loads, else the zone
// /etc/localtime links to, else UTC. Setup stores it for a new install that names no zone.
func MachineZone() string {
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" && tz != "Local" {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz
		}
	}
	if target, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if _, zone, ok := strings.Cut(target, "zoneinfo/"); ok && zone != "" {
			if _, err := time.LoadLocation(zone); err == nil {
				return zone
			}
		}
	}
	return "UTC"
}

// SettingsResponse is the answer of GET and PATCH /v1/settings (console-api.md, "Settings").
type SettingsResponse struct {
	Settings SettingsValues  `json:"settings"`
	Set      []string        `json:"set"`
	Defaults SettingDefaults `json:"defaults"`
	Console  BootstrapInfo   `json:"console"`
	// EconomyPresets are the presets of the Defaults for new projects panel (console-api.md, "Economy presets").
	EconomyPresets *economy.File `json:"economy_presets"`
}

// SettingsValues are the value each runtime setting has now.
type SettingsValues struct {
	DefaultWorktreeRoot       string          `json:"default_worktree_root"`
	TimeZone                  string          `json:"time_zone"`
	DefaultWorkerCap          int             `json:"default_worker_cap"`
	MemoryFloorBytes          int64           `json:"memory_floor_bytes"`
	NewMachinesRunWorkers     bool            `json:"new_machines_run_workers"`
	DefaultCoordinatorMachine *MachineRefView `json:"default_coordinator_machine"`
	WorkSummariesAutoRefresh  bool            `json:"work_summaries_auto_refresh"`
	UnreadBadge               bool            `json:"unread_badge"`
	NoticesInInbox            bool            `json:"notices_in_inbox"`
	AutoPlacement             bool            `json:"auto_placement"`
	// NewProjectEconomy is the economy settings a new project starts with, each key at its value or its default, and
	// NewProjectStopIdleMinutes its idle stop (console-api.md, "Settings").
	NewProjectEconomy         store.Economy `json:"new_project_economy"`
	NewProjectStopIdleMinutes int           `json:"new_project_stop_idle_workers_after_minutes"`
	DialogOwnerGraceMinutes   int           `json:"dialog_owner_grace_minutes"`
	AnswerFirstRunDialogs     bool          `json:"answer_first_run_dialogs"`
	CommandWaitNoticeMinutes  int           `json:"command_wait_notice_minutes"`
	// ProjectWorkerCapMax is the most workers a project may allow, the ceiling of a new max_workers (console-api.md,
	// "Settings").
	ProjectWorkerCapMax int `json:"project_worker_cap_max"`
	// ApprovalsInInbox also writes an inbox message for each approval and owner request that waits for the owner
	// (owner-requests.md, "Where an approval shows").
	ApprovalsInInbox bool `json:"approvals_in_inbox"`
	// NotificationActions puts Approve and Deny on the Web Push alert of one approval or approve-or-deny request
	// (notifications.md, "Answering from an alert").
	NotificationActions bool `json:"notification_actions"`
	// ShowProjectSpend shows the week's API-equivalent spend on the cards of the Projects list (console-api.md, "The
	// Projects list").
	ShowProjectSpend bool `json:"show_project_spend"`
}

// MachineRefView names a machine by ID and name.
type MachineRefView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SettingDefaults are what a reset gives. time_zone has none.
type SettingDefaults struct {
	DefaultWorktreeRoot       string        `json:"default_worktree_root"`
	DefaultWorkerCap          int           `json:"default_worker_cap"`
	MemoryFloorBytes          int64         `json:"memory_floor_bytes"`
	NewMachinesRunWorkers     bool          `json:"new_machines_run_workers"`
	WorkSummariesAutoRefresh  bool          `json:"work_summaries_auto_refresh"`
	UnreadBadge               bool          `json:"unread_badge"`
	NoticesInInbox            bool          `json:"notices_in_inbox"`
	AutoPlacement             bool          `json:"auto_placement"`
	NewProjectEconomy         store.Economy `json:"new_project_economy"`
	NewProjectStopIdleMinutes int           `json:"new_project_stop_idle_workers_after_minutes"`
	DialogOwnerGraceMinutes   int           `json:"dialog_owner_grace_minutes"`
	AnswerFirstRunDialogs     bool          `json:"answer_first_run_dialogs"`
	CommandWaitNoticeMinutes  int           `json:"command_wait_notice_minutes"`
	ProjectWorkerCapMax       int           `json:"project_worker_cap_max"`
	ApprovalsInInbox          bool          `json:"approvals_in_inbox"`
	NotificationActions       bool          `json:"notification_actions"`
	ShowProjectSpend          bool          `json:"show_project_spend"`
}

// BootstrapInfo is what the owner may see of the bootstrap settings: never a secret.
type BootstrapInfo struct {
	Mode   string `json:"mode"`
	Access string `json:"access"`
	// BaseURL is ATC_TOWER_BASE_URL, or, when it is unset, the address the request was sent to (Config.BaseURLFor).
	BaseURL string `json:"base_url"`
	// BaseURLSet says whether ATC_TOWER_BASE_URL is set.
	BaseURLSet bool   `json:"base_url_set"`
	Version    string `json:"version"`
	// Commit and Built are the build's commit and date (internal/version), "none" and "unknown" for a build without them.
	Commit string `json:"commit"`
	Built  string `json:"built"`
}

// getSettings answers the runtime settings from memory.
func (c *Console) getSettings(w http.ResponseWriter, r *http.Request, _ Owner) error {
	resp, err := c.settingsResponse(r)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, resp)
	return nil
}

func (c *Console) settingsResponse(r *http.Request) (SettingsResponse, error) {
	ctx := r.Context()
	base, _ := c.cfg.BaseURLFor(r)
	s, set, err := c.st.SettingsState(ctx)
	if err != nil {
		return SettingsResponse{}, err
	}
	def := store.DefaultSettings(c.cfg.Mode == ModeLocal)
	presets, err := economy.Default()
	if err != nil {
		return SettingsResponse{}, err
	}
	resp := SettingsResponse{
		Settings: SettingsValues{
			DefaultWorktreeRoot: s.DefaultWorktreeRoot,
			TimeZone:            s.TimeZone, DefaultWorkerCap: s.DefaultWorkerCap, MemoryFloorBytes: s.MemoryFloorBytes,
			NewMachinesRunWorkers: s.NewMachinesRunWorkers, UnreadBadge: s.UnreadBadge, NoticesInInbox: s.NoticesInInbox, WorkSummariesAutoRefresh: s.WorkSummariesAutoRefresh, AutoPlacement: s.AutoPlacement,
			NewProjectEconomy: store.ParseEconomy(json.RawMessage(s.NewProjectEconomy)), NewProjectStopIdleMinutes: s.NewProjectStopIdleMinutes,
			DialogOwnerGraceMinutes: s.DialogOwnerGraceMinutes, AnswerFirstRunDialogs: s.AnswerFirstRunDialogs,
			CommandWaitNoticeMinutes: s.CommandWaitNoticeMinutes,
			ProjectWorkerCapMax:      s.ProjectWorkerCapMax,
			ApprovalsInInbox:         s.ApprovalsInInbox,
			NotificationActions:      s.NotificationActions,
			ShowProjectSpend:         s.ShowProjectSpend,
		},
		Set: set,
		Defaults: SettingDefaults{
			DefaultWorktreeRoot: def.DefaultWorktreeRoot,
			DefaultWorkerCap:    def.DefaultWorkerCap, MemoryFloorBytes: def.MemoryFloorBytes,
			NewMachinesRunWorkers: def.NewMachinesRunWorkers, UnreadBadge: def.UnreadBadge, NoticesInInbox: def.NoticesInInbox, WorkSummariesAutoRefresh: def.WorkSummariesAutoRefresh, AutoPlacement: def.AutoPlacement,
			NewProjectEconomy: store.ParseEconomy(nil), NewProjectStopIdleMinutes: def.NewProjectStopIdleMinutes,
			DialogOwnerGraceMinutes: def.DialogOwnerGraceMinutes, AnswerFirstRunDialogs: def.AnswerFirstRunDialogs,
			CommandWaitNoticeMinutes: def.CommandWaitNoticeMinutes,
			ProjectWorkerCapMax:      def.ProjectWorkerCapMax,
			ApprovalsInInbox:         def.ApprovalsInInbox,
			NotificationActions:      def.NotificationActions,
			ShowProjectSpend:         def.ShowProjectSpend,
		},
		EconomyPresets: presets,
		Console:        BootstrapInfo{Mode: c.cfg.Mode, Access: c.cfg.Access, BaseURL: base, BaseURLSet: c.cfg.BaseURL != "", Version: version.Version, Commit: version.Commit, Built: version.Date},
	}
	// The machine a coordinator with no machine of its own would start on now, which the start reads anyway.
	m, err := c.st.DefaultCoordinatorMachine(ctx)
	switch {
	case err == nil:
		resp.Settings.DefaultCoordinatorMachine = &MachineRefView{ID: m.ID, Name: m.Name}
	case !errors.Is(err, store.ErrNotFound):
		return SettingsResponse{}, err
	}
	return resp, nil
}

// patchSettings changes the runtime settings the body names, and only those.
func (c *Console) patchSettings(w http.ResponseWriter, r *http.Request, owner Owner) error {
	var body map[string]json.RawMessage
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	ctx := r.Context()
	patch := make(map[string]any, len(body))
	for key, raw := range body {
		v, err := c.settingValue(ctx, key, raw)
		if err != nil {
			return err
		}
		patch[key] = v
	}
	changed, err := c.st.ChangeSettings(ctx, patch, owner.Login, c.runSettingsHooks)
	switch {
	case errors.Is(err, store.ErrInvalid) && namesASetting(err):
		return protocol.Invalid("%s", invalidDetail(err))
	case err != nil:
		return err
	}
	for _, k := range changed {
		if k == store.SettingTimeZone {
			c.wakeRetention()
		}
	}
	if len(changed) > 0 {
		for _, h := range c.settingsHooks {
			if after, ok := h.(SettingsCommitter); ok {
				after.SettingsCommitted(SettingsChange{Changed: changed})
			}
		}
	}
	if len(changed) > 0 {
		c.log.Info("settings changed", "keys", strings.Join(changed, ","), "login", owner.Login)
		c.hub.Poke()
	}
	return c.getSettings(w, r, owner)
}

// runSettingsHooks runs the hooks of the modules inside the change's transaction.
func (c *Console) runSettingsHooks(ctx context.Context, tx *store.Tx, old, next store.Settings, changed []string) error {
	if slices.Contains(changed, store.SettingApprovalsInInbox) && !next.ApprovalsInInbox {
		if _, err := tx.HideApprovalCopies(ctx); err != nil {
			return err
		}
	}
	change := SettingsChange{Old: old, New: next, Changed: changed}
	for _, h := range c.settingsHooks {
		if err := h.SettingsChanged(ctx, tx, change); err != nil {
			return err
		}
	}
	return nil
}

// settingValue reads one key of a PATCH body into the value ChangeSettings takes: nil for a reset. Every refusal
// names the key and never repeats the value.
func (c *Console) settingValue(ctx context.Context, key string, raw json.RawMessage) (any, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if key == store.SettingTimeZone {
			return nil, protocol.Invalid("%s cannot be reset", key)
		}
		if !knownSetting(key) {
			return nil, protocol.Invalid("%s is not a setting", key)
		}
		return nil, nil
	}
	switch key {
	case store.SettingDefaultWorktreeRoot:
		var root string
		if json.Unmarshal(raw, &root) != nil || protocol.ValidateWorktreeRoot(root) != nil {
			return nil, protocol.Invalid("default_worktree_root is a clean absolute or home-relative directory")
		}
		return root, nil
	case store.SettingTimeZone:
		var zone string
		if json.Unmarshal(raw, &zone) != nil || zone == "" || zone == "Local" {
			return nil, protocol.Invalid("%s is an IANA zone name, such as Europe/Berlin", key)
		}
		if _, err := time.LoadLocation(zone); err != nil {
			return nil, protocol.Invalid("%s is not a time zone this console knows", key)
		}
		// ChangeSettings applies the validated zone and recomputes active schedules.
		return zone, nil
	case store.SettingDefaultWorkerCap:
		n, ok := jsonInt(raw, store.MaxWorkerCap)
		if !ok {
			return nil, protocol.Invalid("%s is an integer from 0 to %d", key, store.MaxWorkerCap)
		}
		return int(n), nil
	case store.SettingDialogOwnerGraceMinutes:
		n, ok := jsonInt(raw, store.MaxDialogOwnerGraceMinutes)
		if !ok {
			return nil, protocol.Invalid("%s is a number of minutes from 0 to %d", key, store.MaxDialogOwnerGraceMinutes)
		}
		return int(n), nil
	case store.SettingCommandWaitNoticeMinutes:
		n, ok := jsonInt(raw, store.MaxCommandWaitNoticeMinutes)
		if !ok {
			return nil, protocol.Invalid("%s is a number of minutes from 0 (never) to %d", key, store.MaxCommandWaitNoticeMinutes)
		}
		return int(n), nil
	case store.SettingProjectWorkerCapMax:
		n, ok := jsonInt(raw, store.MaxProjectWorkerCapMax)
		if !ok || n < 1 {
			return nil, protocol.Invalid("%s is an integer from 1 to %d", key, store.MaxProjectWorkerCapMax)
		}
		return int(n), nil
	case store.SettingMemoryFloorBytes:
		n, ok := jsonInt(raw, store.MaxMemoryFloorBytes)
		if !ok {
			return nil, protocol.Invalid("%s is a number of bytes from 0 to %d (1 TiB)", key, store.MaxMemoryFloorBytes)
		}
		return n, nil
	case store.SettingWorkSummariesAutoRefresh, store.SettingNewMachinesRunWorkers, store.SettingUnreadBadge, store.SettingNoticesInInbox, store.SettingAutoPlacement, store.SettingAnswerFirstRunDialogs, store.SettingApprovalsInInbox, store.SettingNotificationActions, store.SettingShowProjectSpend:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return nil, protocol.Invalid("%s is true or false", key)
		}
		return b, nil
	case store.SettingNewProjectStopIdle:
		n, ok := jsonInt(raw, store.MaxStopIdleWorkersAfterMinutes)
		if !ok {
			return nil, protocol.Invalid("%s is an integer from 0 to %d", key, store.MaxStopIdleWorkersAfterMinutes)
		}
		return int(n), nil
	case store.SettingNewProjectEconomy:
		// A merge patch on the stored object, as a project's economy takes one: a key replaces its value, and null
		// returns it to its default. An object left with no key is the default, no row.
		s, err := c.st.GetSettings(ctx)
		if err != nil {
			return nil, err
		}
		_, err = store.MergeEconomy(json.RawMessage(s.NewProjectEconomy), raw)
		if errors.Is(err, store.ErrInvalid) {
			return nil, protocol.Invalid("%s: %s", key, invalidDetail(err))
		}
		if err != nil {
			return nil, err
		}
		// The merge is tried here for a clear refusal; ChangeSettings merges the patch inside its transaction.
		return store.EconomyMergePatch(raw), nil
	case store.SettingDefaultCoordinatorMachine:
		var ref string
		if json.Unmarshal(raw, &ref) != nil || strings.TrimSpace(ref) == "" {
			return nil, protocol.Invalid("%s is a machine's ID or name", key)
		}
		m, err := c.liveMachine(ctx, strings.TrimSpace(ref))
		if errors.Is(err, store.ErrNotFound) {
			return nil, protocol.Invalid("%s names no live machine", key)
		}
		if err != nil {
			return nil, err
		}
		return m.ID, nil
	}
	return nil, protocol.Invalid("%s is not a setting", key)
}

// liveMachine finds a machine that is not revoked by its ID or its name.
func (c *Console) liveMachine(ctx context.Context, ref string) (store.Machine, error) {
	m, err := c.st.GetMachine(ctx, ref)
	if err == nil && !m.Revoked() {
		return m, nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Machine{}, err
	}
	if !store.ValidMachineName(ref) {
		return store.Machine{}, store.ErrNotFound
	}
	return c.st.GetLiveMachineByName(ctx, ref)
}

// putWorkerCap sets a machine's own cap of workers, or null for the default.
func (c *Console) putWorkerCap(w http.ResponseWriter, r *http.Request, owner Owner) error {
	var body struct {
		// A json.RawMessage, not a pointer: JSON null reaches it as the text null, while an absent field leaves it empty.
		WorkerCap json.RawMessage `json:"worker_cap"`
	}
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	if len(body.WorkerCap) == 0 {
		return protocol.Invalid("worker_cap is an integer from 0 to %d, or null for the default", store.MaxWorkerCap)
	}
	var workerCap *int
	if !bytes.Equal(bytes.TrimSpace(body.WorkerCap), []byte("null")) {
		n, ok := jsonInt(body.WorkerCap, store.MaxWorkerCap)
		if !ok {
			return protocol.Invalid("worker_cap is an integer from 0 to %d, or null for the default", store.MaxWorkerCap)
		}
		v := int(n)
		workerCap = &v
	}
	id := r.PathValue("id")
	m, err := c.st.SetWorkerCap(r.Context(), id, workerCap, owner.Login)
	if errors.Is(err, store.ErrInvalid) {
		return protocol.Invalid("the machine is revoked")
	}
	if err != nil {
		return err
	}
	s, err := c.st.GetSettings(r.Context())
	if err != nil {
		return err
	}
	c.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]any{
		"id": m.ID, "worker_cap": m.WorkerCap, "effective_worker_cap": store.EffectiveWorkerCap(m, s),
	})
	return nil
}

// jsonInt reads a JSON integer from 0 to limit. A fraction, a string or a number out of range is refused.
func jsonInt(raw json.RawMessage, limit int64) (int64, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	// Decode into any: json.Number alone also takes a quoted number such as "3", which is a string, not an integer.
	var x any
	if err := dec.Decode(&x); err != nil {
		return 0, false
	}
	n, ok := x.(json.Number)
	if !ok {
		return 0, false
	}
	v, err := n.Int64()
	if err != nil || v < 0 || v > limit {
		return 0, false
	}
	return v, true
}

func knownSetting(key string) bool {
	for _, k := range store.RuntimeSettingKeys {
		if k == key {
			return true
		}
	}
	return false
}

// namesASetting and invalidDetail pass on the refusals of the store's own checks of a setting: a zone the database
// does not know, a default coordinator machine revoked meanwhile. Their text starts with the key and holds no value.
func namesASetting(err error) bool {
	detail := invalidDetail(err)
	for _, k := range store.RuntimeSettingKeys {
		if strings.HasPrefix(detail, k+" ") {
			return true
		}
	}
	return false
}

func invalidDetail(err error) string {
	_, detail, _ := strings.Cut(err.Error(), store.ErrInvalid.Error()+": ")
	return detail
}

// wakeRetention tells the retention scheduler that the time zone changed, so the next run moves at once.
func (c *Console) wakeRetention() {
	select {
	case c.zoneChanged <- struct{}{}:
	default:
	}
}
