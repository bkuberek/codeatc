package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Routes of the worker protocol (worker-protocol.md). The {id} of a machine route is the machine ID.
const (
	PathJoinTokens = "/v1/join-tokens"
	PathRegister   = "/v1/machines/register"
)

// MachinePath returns "/v1/machines/<id>" followed by each rest element, each after a slash.
func MachinePath(machineID string, rest ...string) string {
	path := "/v1/machines/" + machineID
	for _, part := range rest {
		path += "/" + part
	}
	return path
}

// JoinTokenRevokePath returns the route that revokes a join token.
func JoinTokenRevokePath(grantID string) string { return PathJoinTokens + "/" + grantID + "/revoke" }

// CreateJoinToken is the body of POST /v1/join-tokens (owner session required).
type CreateJoinToken struct {
	MachineName string `json:"machine_name"`
	// ExpiresInMs defaults to DefaultJoinTokenLifetimeMs when zero.
	ExpiresInMs int64 `json:"expires_in_ms,omitempty"`
}

// Validate checks the machine name and the lifetime.
func (c CreateJoinToken) Validate() error {
	if !ValidMachineName(c.MachineName) {
		return errors.New("machine_name is a lowercase short host name: a letter, then up to 31 letters, digits or hyphens")
	}
	if ReservedMachineName(c.MachineName) {
		return errors.New("machine_name: " + ReservedMachineNameMessage)
	}
	if c.ExpiresInMs < 0 || c.ExpiresInMs > MaxJoinTokenLifetimeMs {
		return fmt.Errorf("expires_in_ms is from 1 to %d", int64(MaxJoinTokenLifetimeMs))
	}
	return nil
}

// Lifetime returns the lifetime in milliseconds with the default applied.
func (c CreateJoinToken) Lifetime() int64 {
	if c.ExpiresInMs == 0 {
		return DefaultJoinTokenLifetimeMs
	}
	return c.ExpiresInMs
}

// JoinTokenCreated is the 201 answer to CreateJoinToken. The join string holds the token's
// secret and is shown once.
type JoinTokenCreated struct {
	ID         string `json:"id"`
	JoinString string `json:"join_string"`
	ExpiresAt  int64  `json:"expires_at"`
}

// IDResponse is the answer to a revocation: {"id": "..."}.
type IDResponse struct {
	ID string `json:"id"`
}

// RegisterRequest is the body of POST /v1/machines/register (no bearer). atcd generates the machine
// ID, so a retry after a lost answer is the same registration.
type RegisterRequest struct {
	JoinToken   string `json:"join_token"`
	MachineID   string `json:"machine_id"`
	Name        string `json:"name"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	LabdVersion string `json:"labd_version"`
}

// Validate checks the shape of every field. It never repeats the join token.
func (r RegisterRequest) Validate() error {
	if _, _, err := ParseJoinToken(r.JoinToken); err != nil {
		return err
	}
	switch {
	case !ValidULID(r.MachineID):
		return errors.New("machine_id is not a ULID")
	case !ValidMachineName(r.Name):
		return errors.New("name is a lowercase short host name: a letter, then up to 31 letters, digits or hyphens")
	case r.OS == "" || len(r.OS) > 32:
		return errors.New("os is missing or too long")
	case r.Arch == "" || len(r.Arch) > 32:
		return errors.New("arch is missing or too long")
	case r.LabdVersion == "" || len(r.LabdVersion) > 64:
		return errors.New("labd_version is missing or too long")
	}
	return nil
}

// RegisterResponse is the 200 answer to a registration.
type RegisterResponse struct {
	MachineID  string `json:"machine_id"`
	Credential string `json:"credential"`
}

// TmuxInfo is what atcd found of tmux.
type TmuxInfo struct {
	Present bool   `json:"present"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
}

// ProviderInfo is what atcd found of one provider CLI. Only the sign-in status crosses the wire,
// never an account.
type ProviderInfo struct {
	Provider string `json:"provider"`
	Present  bool   `json:"present"`
	Path     string `json:"path,omitempty"`
	Version  string `json:"version,omitempty"`
	SignIn   string `json:"sign_in"`
	// CheckedAgeMs is how long before the report was measured atcd last asked the CLI (worker-protocol.md,
	// "Heartbeat"); absent from an older atcd and from a manifest.
	CheckedAgeMs *int64 `json:"checked_age_ms,omitempty"`
}

// MaxCLIVersionLen bounds a provider CLI's version (worker-protocol.md, "Heartbeat").
const MaxCLIVersionLen = 32

// CLIVersion returns a provider CLI's version when it is one CodeATC stores and shows: at most MaxCLIVersionLen
// bytes, a digit first, then only ASCII letters, digits, '.', '+' and '-'. Anything else is "", an unknown version.
// The version is what the CLI printed, so it is untrusted.
func CLIVersion(version string) string {
	if version == "" || len(version) > MaxCLIVersionLen || version[0] < '0' || version[0] > '9' {
		return ""
	}
	for i := 0; i < len(version); i++ {
		c := version[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '.' && c != '+' && c != '-' {
			return ""
		}
	}
	return version
}

// CleanProviderVersions replaces each version that CLIVersion refuses with "", in place, so that a version an atcd
// read wrongly never reaches the store or a page.
func CleanProviderVersions(providers []ProviderInfo) {
	for i := range providers {
		providers[i].Version = CLIVersion(providers[i].Version)
	}
}

// Validate checks the enumerations.
func (p ProviderInfo) Validate() error {
	switch {
	case !ValidProvider(p.Provider):
		return errors.New("provider is claude or codex")
	case !oneOf(p.SignIn, SignedIn, SignedOut, SignedUnknown):
		return errors.New("sign_in is signed_in, signed_out or unknown")
	case p.CheckedAgeMs != nil && *p.CheckedAgeMs < 0:
		return errors.New("checked_age_ms is not negative")
	}
	return nil
}

// Manifest is what atcd advertises for one epoch. Features is not sent in it: the console copies the session open's
// features into the manifest it stores, so a machine's page shows them.
type Manifest struct {
	Hostname  string         `json:"hostname"`
	OS        string         `json:"os"`
	OSVersion string         `json:"os_version,omitempty"`
	Arch      string         `json:"arch"`
	Tmux      TmuxInfo       `json:"tmux"`
	Providers []ProviderInfo `json:"providers"`
	Features  []string       `json:"features,omitempty"`
}

// The features an atcd names at session open (worker-protocol.md, "Open a session and negotiate"): what it and the
// atc of its release handle beyond protocol 1's items. The console sends an item only to an atcd that names its
// feature, and ignores a name it does not know.
const (
	// FeatureHandles: handle: addresses and handles where a lane is taken.
	FeatureHandles = "handles"
	// FeatureLaunchOptions: the launch item's add_dirs and codex_config.
	FeatureLaunchOptions = "launch_options"
	FeatureLaunchEffort  = "launch_effort"
	// FeatureAllPermissionModes: a launch item's permission_mode beyond Claude's default, acceptEdits, plan and
	// bypassPermissions and Codex's default, full_auto and bypass (terminal.md, "Launch command").
	FeatureAllPermissionModes = "all_permission_modes"
	// FeatureTerminals: the terminals and terminal_closes items and terminal relays.
	FeatureTerminals = "terminals"
	// FeatureTmuxRename: the tmux_renames item.
	FeatureTmuxRename = "tmux_rename"
	// FeatureIdleWorkerStops promises conditional stop validation and persistent retention.
	FeatureIdleWorkerStops = "idle_worker_stops"
	// FeatureOwnerOverride: a launch item with owner_override is taken while the machine reports no capacity
	// (terminal.md, "Owner override").
	FeatureOwnerOverride = "owner_override"
	// FeatureWork: work relays, BEADS_ACTOR on a Beads project's launches, and atc progress (work.md).
	FeatureWork = "work"
	// FeatureFolders: a launch's folder and folders, a registry project's folders, a files tracker rooted in a
	// folder, and folder relays (folders.md).
	FeatureFolders = "folders"
	// FeatureFiles: files relays, the read-only file browser (files.md).
	FeatureFiles = "files"
	// FeatureRoles: a launch item whose role is a project role's slug (roles.md, "Role launches").
	FeatureRoles = "roles"
	// FeatureCommandEnter: the pane relay's command_enter frame, a guarded Enter on a command left unsent
	// (terminal.md, "Slash command input").
	FeatureCommandEnter = "command_enter"
)

// KnownFeatures are the features this release knows, in the order the spec lists them.
var KnownFeatures = []string{FeatureIdleWorkerStops, FeatureHandles, FeatureLaunchOptions, FeatureTerminals, FeatureTmuxRename, FeatureOwnerOverride, FeatureWork, FeatureFolders, FeatureFiles, FeatureRoles, FeatureTerminalFiles, FeatureLaunchEffort, FeatureProviderLogin, FeatureCheckouts, FeatureAllPermissionModes, FeatureCommandEnter}

// MaxFeatures bounds the features a session open names.
const MaxFeatures = 32

// KnownFeaturesOf keeps the names of features this release knows, each once, in the order of KnownFeatures; it
// drops any other name.
func KnownFeaturesOf(features []string) []string {
	var out []string
	for _, f := range KnownFeatures {
		if slices.Contains(features, f) {
			out = append(out, f)
		}
	}
	return out
}

// ManifestFeatures reads the features the console keeps in a machine's stored manifest; none for a manifest without
// them or one it cannot read.
func ManifestFeatures(manifest json.RawMessage) []string {
	var m struct {
		Features []string `json:"features"`
	}
	if len(manifest) == 0 || json.Unmarshal(manifest, &m) != nil {
		return nil
	}
	return m.Features
}

// HasFeature says whether a list of features names one.
func HasFeature(features []string, feature string) bool { return slices.Contains(features, feature) }

// Validate checks the manifest.
func (m Manifest) Validate() error {
	if m.Hostname == "" || m.OS == "" || m.Arch == "" {
		return errors.New("manifest needs hostname, os and arch")
	}
	seen := map[string]bool{}
	for _, p := range m.Providers {
		if err := p.Validate(); err != nil {
			return fmt.Errorf("manifest providers: %w", err)
		}
		if seen[p.Provider] {
			return fmt.Errorf("manifest lists provider %s twice", p.Provider)
		}
		seen[p.Provider] = true
	}
	return nil
}

// SessionRequest is the body of POST /v1/machines/{id}/sessions. Each atcd process start opens a
// new epoch.
type SessionRequest struct {
	Protocol    int      `json:"protocol"`
	LabdVersion string   `json:"labd_version"`
	Manifest    Manifest `json:"manifest"`
	// Features names what this atcd handles beyond protocol 1's items (from release A2). Absent: none.
	Features []string `json:"features,omitempty"`
}

// Validate checks the request. The protocol number itself is negotiated, not validated here.
func (s SessionRequest) Validate() error {
	if s.Protocol < 1 {
		return errors.New("protocol is a positive number")
	}
	if s.LabdVersion == "" || len(s.LabdVersion) > 64 {
		return errors.New("labd_version is missing or too long")
	}
	if len(s.Features) > MaxFeatures {
		return fmt.Errorf("a session open names at most %d features", MaxFeatures)
	}
	return s.Manifest.Validate()
}

// SessionResponse is the 200 answer to a session open.
type SessionResponse struct {
	Epoch             int64 `json:"epoch"`
	Protocol          int   `json:"protocol"`
	HeartbeatMs       int64 `json:"heartbeat_ms"`
	DesiredRev        int64 `json:"desired_rev"`
	EventsHighWater   int64 `json:"events_high_water"`
	ServerTimeMs      int64 `json:"server_time_ms"`
	SummaryIntervalMs int64 `json:"summary_interval_ms"`
	PaneIntervalMs    int64 `json:"pane_interval_ms"`
}

// Validate checks that the answer is one atcd can run on.
func (s SessionResponse) Validate() error {
	switch {
	case s.Epoch < 1:
		return errors.New("epoch is a positive number")
	case s.Protocol < 1:
		return errors.New("protocol is a positive number")
	case s.HeartbeatMs < 1000:
		return errors.New("heartbeat_ms is at least 1000")
	case s.DesiredRev < 0 || s.EventsHighWater < 0:
		return errors.New("desired_rev and events_high_water are not negative")
	case s.SummaryIntervalMs < 100 || s.PaneIntervalMs < 50:
		return errors.New("summary_interval_ms and pane_interval_ms are too small")
	}
	return nil
}

// Volume is one filesystem a resource report names.
type Volume struct {
	Path       string   `json:"path"`
	Roles      []string `json:"roles"`
	FreeBytes  int64    `json:"free_bytes"`
	TotalBytes int64    `json:"total_bytes"`
}

// MachineLoad is the load and memory part of a resource report, which a live summary repeats.
type MachineLoad struct {
	Load1                float64 `json:"load_1"`
	Load5                float64 `json:"load_5"`
	Load15               float64 `json:"load_15"`
	MemoryTotalBytes     int64   `json:"memory_total_bytes"`
	MemoryAvailableBytes int64   `json:"memory_available_bytes"`
	MemoryPressure       string  `json:"memory_pressure"`
	// MemoryPressureSomeAvg10 is absent on macOS, where only the level exists.
	MemoryPressureSomeAvg10 *float64 `json:"memory_pressure_some_avg10,omitempty"`
}

// Validate checks the pressure level.
func (m MachineLoad) Validate() error {
	if !oneOf(m.MemoryPressure, PressureNormal, PressureWarn, PressureCritical, PressureUnknown) {
		return errors.New("memory_pressure is normal, warn, critical or unknown")
	}
	if m.MemoryTotalBytes < 0 || m.MemoryAvailableBytes < 0 {
		return errors.New("memory sizes are not negative")
	}
	return nil
}

// Volume roles of a resource report (worker-protocol.md, "Heartbeat").
const (
	VolumeRoleHome      = "home"
	VolumeRoleWorktrees = "worktrees"
	VolumeRoleProjects  = "projects"
)

// MaxVolumes is how many volumes a resource report holds at most (worker-protocol.md, "Heartbeat").
const MaxVolumes = 8

// MachineReadings are the readings of machine health beyond load, memory and disks (metrics.md, "Readings"). Each
// is absent when the machine cannot give it, never zero; an older atcd sends none.
type MachineReadings struct {
	CPUUsedPct              *float64 `json:"cpu_used_pct,omitempty"`
	SwapTotalBytes          *int64   `json:"swap_total_bytes,omitempty"`
	SwapUsedBytes           *int64   `json:"swap_used_bytes,omitempty"`
	MemoryPressureSomeAvg60 *float64 `json:"memory_pressure_some_avg60,omitempty"`
	CPUPressureSomeAvg10    *float64 `json:"cpu_pressure_some_avg10,omitempty"`
	CPUPressureSomeAvg60    *float64 `json:"cpu_pressure_some_avg60,omitempty"`
	IOPressureSomeAvg10     *float64 `json:"io_pressure_some_avg10,omitempty"`
	IOPressureSomeAvg60     *float64 `json:"io_pressure_some_avg60,omitempty"`
	UptimeMs                *int64   `json:"uptime_ms,omitempty"`
	// The CPU readings of G42 (worker-protocol.md, "Heartbeat"): PSI over 5 minutes on Linux, the CPU model, the
	// performance and efficiency cores on macOS, the busiest process names on Linux, and whether the CPU was thermally
	// throttled since the previous report on Linux.
	CPUPressureSomeAvg300 *float64     `json:"cpu_pressure_some_avg300,omitempty"`
	IOPressureSomeAvg300  *float64     `json:"io_pressure_some_avg300,omitempty"`
	CPUModel              string       `json:"cpu_model,omitempty"`
	PerformanceCores      *int         `json:"performance_cores,omitempty"`
	EfficiencyCores       *int         `json:"efficiency_cores,omitempty"`
	TopProcesses          []TopProcess `json:"top_processes,omitempty"`
	CPUThrottled          *bool        `json:"cpu_throttled,omitempty"`
}

// Validate checks that the shares are 0 to 100 and the sizes and the uptime not negative.
func (r MachineReadings) Validate() error {
	shares := []struct {
		name  string
		value *float64
	}{
		{"cpu_used_pct", r.CPUUsedPct},
		{"memory_pressure_some_avg60", r.MemoryPressureSomeAvg60},
		{"cpu_pressure_some_avg10", r.CPUPressureSomeAvg10},
		{"cpu_pressure_some_avg60", r.CPUPressureSomeAvg60},
		{"io_pressure_some_avg10", r.IOPressureSomeAvg10},
		{"io_pressure_some_avg60", r.IOPressureSomeAvg60},
		{"cpu_pressure_some_avg300", r.CPUPressureSomeAvg300},
		{"io_pressure_some_avg300", r.IOPressureSomeAvg300},
	}
	for _, share := range shares {
		if share.value != nil && !(*share.value >= 0 && *share.value <= 100) {
			return fmt.Errorf("%s is from 0 to 100", share.name)
		}
	}
	sizes := []struct {
		name  string
		value *int64
	}{
		{"swap_total_bytes", r.SwapTotalBytes},
		{"swap_used_bytes", r.SwapUsedBytes},
		{"uptime_ms", r.UptimeMs},
	}
	for _, size := range sizes {
		if size.value != nil && *size.value < 0 {
			return fmt.Errorf("%s is not negative", size.name)
		}
	}
	return r.validateCPU()
}

// MachineReport is what atcd measured of its machine.
type MachineReport struct {
	Cores int `json:"cores"`
	MachineLoad
	MachineReadings
	Volumes []Volume `json:"volumes"`
}

// Validate checks the load and memory part, the readings and the number of volumes.
func (m MachineReport) Validate() error {
	if err := m.MachineLoad.Validate(); err != nil {
		return err
	}
	if len(m.Volumes) > MaxVolumes {
		return fmt.Errorf("volumes holds at most %d", MaxVolumes)
	}
	return m.MachineReadings.Validate()
}

// Capacity says whether the machine can take workers, and why not.
type Capacity struct {
	Available bool     `json:"available"`
	Reasons   []string `json:"reasons"`
}

// ResourceReport is what atcd measured at one moment. Its shape follows RopeShift's ResourceReport and
// adds a memory pressure level, disk free and provider CLI versions; it drops lane recommendations and caps.
// Every measure the machine could not provide is absent, never zero.
type ResourceReport struct {
	// IntervalMs is how often atcd measures.
	IntervalMs int64 `json:"interval_ms"`
	// AgeMs is how long before the heartbeat that carried it atcd measured. Only durations cross the
	// wire, so the console dates the report by its own clock.
	AgeMs           int64          `json:"age_ms"`
	Machine         MachineReport  `json:"machine"`
	Providers       []ProviderInfo `json:"providers"`
	SessionsRunning int            `json:"sessions_running"`
	Capacity        Capacity       `json:"capacity"`
	// Warnings are machine warnings such as otlp_unavailable (metrics.md), absent when there are none.
	Warnings []string `json:"warnings,omitempty"`
	// ParseRejects is how many records discovery rejected in the last hour, for the Fleet chart.
	ParseRejects int `json:"parse_rejects_1h,omitempty"`
	// Checkouts is what is at each repository's path of the registry (feature checkouts), absent from an older atcd.
	Checkouts []CheckoutStatus `json:"checkouts,omitempty"`
	// Worktrees is how many worktrees the machine keeps below its worktree root and their size, absent from an older
	// atcd and before its first count.
	Worktrees *WorktreeUsage `json:"worktrees,omitempty"`
}

// Validate checks the report.
func (r ResourceReport) Validate() error {
	if r.IntervalMs < 0 || r.AgeMs < 0 || r.SessionsRunning < 0 {
		return errors.New("report durations and counts are not negative")
	}
	if err := r.Machine.Validate(); err != nil {
		return fmt.Errorf("report machine: %w", err)
	}
	for _, p := range r.Providers {
		if err := p.Validate(); err != nil {
			return fmt.Errorf("report providers: %w", err)
		}
	}
	for _, reason := range r.Capacity.Reasons {
		if !oneOf(reason, ReasonMemoryLow, ReasonMemoryPressure, ReasonDiskLow, ReasonTmuxMissing) {
			return errors.New("capacity reasons name an unknown reason")
		}
	}
	if r.Capacity.Available && len(r.Capacity.Reasons) > 0 {
		return errors.New("a machine with capacity gives no reasons")
	}
	for _, w := range r.Warnings {
		if !ValidWarning(w) {
			return errors.New("warnings hold a malformed code")
		}
	}
	if len(r.Checkouts) > MaxCheckouts {
		return fmt.Errorf("checkouts holds at most %d", MaxCheckouts)
	}
	for _, c := range r.Checkouts {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("report checkouts: %w", err)
		}
	}
	if w := r.Worktrees; w != nil && (w.Count < 0 || w.Bytes < 0 || w.CheckedAgeMs < 0) {
		return errors.New("worktree counts, sizes and ages are not negative")
	}
	return nil
}

// WorktreeUsage is what the worktree root holds (worker-protocol.md, "Heartbeat", worktrees).
type WorktreeUsage struct {
	// Count is how many Git worktrees lie below the root.
	Count int `json:"count"`
	// Bytes is the disk space their files take.
	Bytes int64 `json:"bytes"`
	// Partial says the count ran out of time, so the count and the size are at least what they say.
	Partial bool `json:"partial,omitempty"`
	// CheckedAgeMs is how long before the measurement atcd counted.
	CheckedAgeMs int64 `json:"checked_age_ms"`
}

// SessionSnapshot is the state of every live session of a machine. It is state, not history, so it
// travels in the heartbeat and is never journaled.
type SessionSnapshot struct {
	Sessions []SessionRow `json:"sessions"`
}

// HeartbeatRequest is the body of POST /v1/machines/{id}/heartbeat.
type HeartbeatRequest struct {
	Epoch         int64  `json:"epoch"`
	Protocol      int    `json:"protocol"`
	Nonce         string `json:"nonce"`
	DesiredRev    int64  `json:"desired_rev"`
	EventsThrough int64  `json:"events_through"`
	// Report is absent when nothing was measured since the last answered heartbeat.
	Report *ResourceReport `json:"report,omitempty"`
	// Snapshot is present in the first heartbeat of each epoch and then every SnapshotEveryBeats beats.
	Snapshot *SessionSnapshot `json:"snapshot,omitempty"`
}

// Validate checks the request, including the report and every snapshot row.
func (h HeartbeatRequest) Validate() error {
	switch {
	case h.Epoch < 1:
		return errors.New("epoch is a positive number")
	case h.Protocol < 1:
		return errors.New("protocol is a positive number")
	case !ValidULID(h.Nonce):
		return errors.New("nonce is not a ULID")
	case h.DesiredRev < 0 || h.EventsThrough < 0:
		return errors.New("desired_rev and events_through are not negative")
	}
	if h.Report != nil {
		if err := h.Report.Validate(); err != nil {
			return err
		}
	}
	if h.Snapshot != nil {
		for i, row := range h.Snapshot.Sessions {
			if err := row.Validate(); err != nil {
				return fmt.Errorf("snapshot row %d: %w", i, err)
			}
		}
	}
	return nil
}

// LaneAssignment gives an observed session its lane ID. The console assigns a lane the first time it
// sees a row with no lane_id, keyed by (machine, pid, process_started_at).
type LaneAssignment struct {
	PID              int    `json:"pid"`
	ProcessStartedAt int64  `json:"process_started_at"`
	LaneID           string `json:"lane_id"`
	Generation       int    `json:"generation"`
	// Replaces is the managed lane the assignment takes the process from. The console sets it only when it
	// adopts a managed lane it does not know; atcd then reports the session as observed under LaneID. Any
	// other assignment leaves it empty, and atcd never moves a managed session to another lane.
	Replaces string `json:"replaces,omitempty"`
}

// Validate checks the assignment.
func (a LaneAssignment) Validate() error {
	if a.PID < 1 || a.ProcessStartedAt < 1 || !ValidULID(a.LaneID) || a.Generation < 1 {
		return errors.New("a lane assignment names a process, a lane ULID and a generation")
	}
	if a.Replaces != "" && !ValidULID(a.Replaces) {
		return errors.New("the lane an assignment replaces is a ULID")
	}
	return nil
}

// HeartbeatResponse is the 200 answer to a heartbeat.
type HeartbeatResponse struct {
	Nonce        string `json:"nonce"`
	ServerTimeMs int64  `json:"server_time_ms"`
	DesiredRev   int64  `json:"desired_rev"`
	// ReportError is non-empty when the console did not keep the report; atcd sends it again.
	ReportError string           `json:"report_error"`
	Lanes       []LaneAssignment `json:"lanes"`
}

// MarshalJSON writes an empty lane list as [] and never as null.
func (h HeartbeatResponse) MarshalJSON() ([]byte, error) {
	type plain HeartbeatResponse
	h.Lanes = nonNil(h.Lanes)
	return json.Marshal(plain(h))
}

// ErrNonce says a heartbeat answer did not carry the nonce that atcd sent, which counts as a failed call.
var ErrNonce = errors.New("the heartbeat answer carried another nonce")

// Check verifies the answer against the request that produced it, as RopeShift's ErrNonce does.
func (h HeartbeatResponse) Check(sent HeartbeatRequest) error {
	if h.Nonce != sent.Nonce {
		return ErrNonce
	}
	return nil
}

// ValidLanes returns the lane assignments that pass validation. atcd ignores an assignment that does not,
// and keeps the rest of the answer.
func (h HeartbeatResponse) ValidLanes() []LaneAssignment { return validLanes(h.Lanes) }

func validLanes(lanes []LaneAssignment) []LaneAssignment {
	var kept []LaneAssignment
	for _, lane := range lanes {
		if lane.Validate() == nil {
			kept = append(kept, lane)
		}
	}
	return kept
}

// SnapshotDue says whether the heartbeat with this ordinal in the epoch (the first is 0) carries a snapshot.
func SnapshotDue(beat int) bool { return beat%SnapshotEveryBeats == 0 }
