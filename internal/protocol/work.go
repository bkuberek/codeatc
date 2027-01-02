package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tracker kinds (work.md, "Trackers"). API readers are added individually in phase E.
const (
	TrackerNone     = "none"
	TrackerBeads    = "beads"
	TrackerFiles    = "files"
	TrackerGitHub   = "github"
	TrackerGitLab   = "gitlab"
	TrackerLinear   = "linear"
	TrackerYouTrack = "youtrack"
	TrackerJira     = "jira"
)

// TrackerKinds are the kinds a project may name, in the order of the spec's table.
var TrackerKinds = []string{TrackerNone, TrackerBeads, TrackerFiles, TrackerGitHub, TrackerLinear, TrackerYouTrack, TrackerJira, TrackerGitLab}

// ReadableTracker says whether atcd reads a tracker of the kind: every kind but none.
func ReadableTracker(kind string) bool {
	return kind == TrackerBeads || kind == TrackerFiles || kind == TrackerGitHub || kind == TrackerLinear || kind == TrackerYouTrack || kind == TrackerJira || kind == TrackerGitLab
}

// APITracker says whether a kind reads an API without requiring a local checkout.
func APITracker(kind string) bool {
	return kind == TrackerGitHub || kind == TrackerLinear || kind == TrackerYouTrack || kind == TrackerJira || kind == TrackerGitLab
}

// BeadsOwnDatabase is the tracker reference of a Beads project that reads its checkout's own .beads.
const BeadsOwnDatabase = ".beads"

// Task-file layouts.
const (
	LayoutFiles = "files"
	LayoutTable = "table"
)

// Work states: the categories every tracker's states map onto (work.md, "The work item").
const (
	WorkBacklog    = "backlog"
	WorkTodo       = "todo"
	WorkInProgress = "in_progress"
	WorkInReview   = "in_review"
	WorkBlocked    = "blocked"
	WorkDone       = "done"
	WorkCanceled   = "canceled"
	WorkUnknown    = "unknown"
)

// WorkStates are the categories in the board's order; unknown is last.
var WorkStates = []string{WorkBacklog, WorkTodo, WorkInProgress, WorkInReview, WorkBlocked, WorkDone, WorkCanceled, WorkUnknown}

// ReportStates are the states a session may report with atc_progress.
var ReportStates = []string{WorkInProgress, WorkInReview, WorkBlocked, WorkDone}

// WorkKindOwner is the kind of an owner item: a decision or a task only the owner can settle, from a ledger's
// "Waiting on the owner" table (work.md, "Owner items").
const WorkKindOwner = "owner"

// DefaultOwnerHeading is the heading of a ledger's owner items' table when columns.owner_heading does not rename it.
const DefaultOwnerHeading = "Waiting on the owner"

// Closed says whether a work state is finished: done or canceled.
func Closed(state string) bool { return state == WorkDone || state == WorkCanceled }

// Limits of the work item and the snapshot (work.md, "The work item").
const (
	MaxWorkItems = 2000
	MaxWorkTitle = 300
	// MaxWorkEstimate bounds an item's estimate, in the tracker's own unit.
	MaxWorkEstimate      = 10000
	MaxWorkLabels        = 20
	MaxWorkLabel         = 64
	MaxWorkAssignee      = 128
	MaxWorkBlockers      = 50
	MaxWorkUnresolved    = 10
	MaxWorkOwnerItems    = 10
	MaxWorkOutside       = 10
	MaxWorkOutsideWho    = 64
	MaxWorkOutsideWhat   = 200
	MaxWorkBody          = 64 << 10
	MaxWorkChecklist     = 200
	MaxTrackerConfig     = 16 << 10
	MaxStateMapEntries   = 64
	MaxTrackerRef        = 256
	MaxProgressNote      = 200
	MaxProgressSteps     = 10000
	MaxWorkStatesSeen    = 200
	WorkClosedWindowDays = 14
)

// Error codes of a work read (work.md, "The work relay"), in error frames and in project_work.error_code.
const (
	WorkErrBdMissing        = "bd_missing"
	WorkErrBdFailed         = "bd_failed"
	WorkErrDatabaseNotFound = "database_not_found"
	WorkErrCheckoutMissing  = "checkout_missing"
	WorkErrNothingMatched   = "glob_matched_nothing"
	WorkErrFileRefused      = "file_refused"
	WorkErrParseFailed      = "parse_failed"
	WorkErrTooManyFiles     = "too_many_files"
	WorkErrNoMachine        = "no_tracker_machine"
	WorkErrLabdTooOld       = "labd_too_old"
)

// CodeNotOpen answers an item detail asked while the project's work relay is not open.
const CodeNotOpen = "not_open"

// ItemPattern is the shape of an item ID of the none, beads and files trackers, which is what a launch's issue_ref
// takes for them.
var ItemPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// GitHubIssuePattern accepts local and repository-qualified issue IDs.
var GitHubIssuePattern = regexp.MustCompile(`^([A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100})?#[1-9][0-9]{0,9}$`)

// ValidTrackerItem checks the item shape of the project's tracker.
func ValidTrackerItem(kind, id string) bool {
	if kind == TrackerGitLab {
		return GitLabIssuePattern.MatchString(id)
	}
	if kind == TrackerYouTrack {
		return YouTrackIssuePattern.MatchString(id)
	}
	if kind == TrackerJira {
		return len(id) <= 64 && JiraIssuePattern.MatchString(id)
	}
	if kind == TrackerGitHub {
		return GitHubIssuePattern.MatchString(id)
	}
	if kind == TrackerLinear {
		return LinearIssuePattern.MatchString(id)
	}
	return ItemPattern.MatchString(id)
}

var beadsDatabase = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidateTrackerRef checks a tracker's reference by kind. None takes none.
func ValidateTrackerRef(kind, ref string) error {
	switch kind {
	case TrackerNone:
		if ref != "" {
			return errors.New("tracker none takes no tracker_ref")
		}
		return nil
	case TrackerBeads:
		if ref == BeadsOwnDatabase || beadsDatabase.MatchString(ref) {
			return nil
		}
		return errors.New("tracker_ref of beads is .beads (the checkout's own database) or a database name of letters, digits, _ and -")

	case TrackerFiles:
		return validateFilesRef(ref)
	}
	if validator := trackerValidator(kind); validator != nil {
		if ref == "" && kind != TrackerLinear {
			return errors.New("tracker_ref is required for an API tracker")
		}
		return validator(kind, ref, nil)
	}
	return fmt.Errorf("tracker_kind is one of %s", strings.Join(TrackerKinds, ", "))
}

func validateFilesRef(ref string) error {
	switch {
	case ref == "" || len(ref) > MaxTrackerRef:
		return fmt.Errorf("tracker_ref of files is a glob or a file of 1 to %d bytes", MaxTrackerRef)
	case strings.HasPrefix(ref, "/") || strings.Contains(ref, `\`):
		return errors.New("tracker_ref of files is relative to the home repository's checkout")
	case strings.IndexFunc(ref, unicode.IsControl) >= 0 || !utf8.ValidString(ref):
		return errors.New("tracker_ref of files has no control character")
	case !strings.HasSuffix(ref, ".md"):
		return errors.New("tracker_ref of files ends in .md")
	}
	for _, part := range strings.Split(ref, "/") {
		if part == ".." || part == "." || part == "" || part == ".git" {
			return errors.New("tracker_ref of files has no empty, ., .. or .git element")
		}
	}
	if _, err := path.Match(ref, ""); err != nil {
		return errors.New("tracker_ref of files is not a valid glob")
	}
	return nil
}

// TrackerColumns names a table's columns by their header text, when they differ from the defaults.
type TrackerColumns struct {
	ID        string `json:"id,omitempty"`
	State     string `json:"state,omitempty"`
	DependsOn string `json:"depends_on,omitempty"`
	Owner     string `json:"owner,omitempty"`
	// OwnerHeading is the heading of the owner items' table (work.md, "Owner items").
	OwnerHeading string `json:"owner_heading,omitempty"`
}

// TrackerConfig is a project's tracker_config: only what the owner set (work.md, "Trackers").
type TrackerConfig struct {
	StateMap map[string]string `json:"state_map,omitempty"`
	Layout   string            `json:"layout,omitempty"`
	Columns  *TrackerColumns   `json:"columns,omitempty"`
	// Root is the slug of the repository or folder a files tracker's reference is relative to; empty is the home
	// repository (folders.md, "The files tracker").
	Root         string   `json:"root,omitempty"`
	Project      string   `json:"project,omitempty"`
	Scope        string   `json:"scope,omitempty"`
	Projects     []string `json:"projects,omitempty"`
	AssignedToMe bool     `json:"assigned_to_me,omitempty"`
	// URL is the exact HTTPS API base, validated by each kind.
	URL        string `json:"url,omitempty"`
	Deployment string `json:"deployment,omitempty"`
	// TokenFile names a local credential file on the tracker machine; it never contains a token.
	TokenFile string `json:"token_file,omitempty"`
	Team      string `json:"team,omitempty"`
	Board     string `json:"board,omitempty"`
}

// ParseTrackerConfig reads and validates a tracker_config for a kind. An empty or null config is the zero config.
func ParseTrackerConfig(kind string, raw json.RawMessage) (TrackerConfig, error) {
	var c TrackerConfig
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return c, nil
	}
	if len(trimmed) > MaxTrackerConfig {
		return c, fmt.Errorf("tracker_config is at most %d bytes", MaxTrackerConfig)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("tracker_config: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if err := c.Validate(kind); err != nil {
		return c, err
	}
	if kind == TrackerLinear {
		c.Project = strings.ToLower(c.Project)
		for i := range c.Projects {
			c.Projects[i] = strings.ToLower(c.Projects[i])
		}
	}
	if validator := trackerValidator(kind); validator != nil {
		return c, validator(kind, "", raw)
	}
	return c, nil
}

// Validate checks the config against its kind.
func (c TrackerConfig) Validate(kind string) error {
	if err := c.validateAPI(kind); err != nil {
		return err
	}
	if kind == TrackerNone && (len(c.StateMap) > 0 || c.Layout != "" || c.Columns != nil || c.Root != "") {
		return errors.New("tracker none takes no tracker_config")
	}
	if len(c.StateMap) > MaxStateMapEntries {
		return fmt.Errorf("tracker_config.state_map has at most %d entries", MaxStateMapEntries)
	}
	for word, state := range c.StateMap {
		if word == "" || len(word) > 64 || word != NormalizeStateWord(word) {
			return fmt.Errorf("tracker_config.state_map: %q is not a state in lowercase of 1 to 64 bytes", word)
		}
		if !slices.Contains(WorkStates, state) || state == WorkUnknown {
			return fmt.Errorf("tracker_config.state_map: %q maps to %q, not one of %s", word, state, strings.Join(WorkStates[:7], ", "))
		}
	}
	if kind != TrackerFiles && (c.Layout != "" || c.Columns != nil || c.Root != "") {
		return errors.New("tracker_config.layout, columns and root are for files only")
	}
	if c.Root != "" && !ValidRootSlug(c.Root) {
		return errors.New("tracker_config.root is the slug of one of the project's repositories or folders")
	}
	if c.Layout != "" && c.Layout != LayoutFiles && c.Layout != LayoutTable {
		return errors.New("tracker_config.layout is files or table")
	}
	if c.Columns != nil {
		if c.Layout != LayoutTable {
			return errors.New("tracker_config.columns is for the table layout only")
		}
		for _, name := range []string{c.Columns.ID, c.Columns.State, c.Columns.DependsOn, c.Columns.Owner, c.Columns.OwnerHeading} {
			if len(name) > 64 || strings.ContainsAny(name, "|\n\r") {
				return errors.New("tracker_config.columns: a column is a header text of at most 64 bytes, without |")
			}
		}
	}
	return nil
}

// TableLayout says whether a files tracker reads one table file.
func (c TrackerConfig) TableLayout() bool { return c.Layout == LayoutTable }

// ValidateTracker checks a kind, its reference and its config together, as a project change and a relay item must
// hold them. The table layout names one file, never a glob.
func ValidateTracker(kind, ref string, raw json.RawMessage) (TrackerConfig, error) {
	if kind == TrackerYouTrack && len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if validator := trackerValidator(kind); validator != nil {
		if err := validator(kind, ref, raw); err != nil {
			return TrackerConfig{}, err
		}
	}
	if err := ValidateTrackerRef(kind, ref); err != nil {
		return TrackerConfig{}, err
	}
	c, err := ParseTrackerConfig(kind, raw)
	if err != nil {
		return c, err
	}
	if kind == TrackerLinear && ref == "" && c.Scope != "mine" && len(c.Projects) == 0 {
		return c, errors.New("tracker_ref is required for Linear team scope")
	}
	if kind == TrackerFiles && c.TableLayout() && strings.ContainsAny(ref, "*?[") {
		return c, errors.New("tracker_ref of the table layout names one file, not a glob")
	}
	return c, nil
}

// NormalizeStateWord is how a declared state is matched: lowercase, trimmed, with _ and - as spaces and runs of
// spaces as one.
func NormalizeStateWord(word string) string {
	word = strings.ToLower(strings.TrimSpace(word))
	word = strings.NewReplacer("_", " ", "-", " ", "’", "'").Replace(word)
	return strings.Join(strings.Fields(word), " ")
}

// WorkProgress is a checklist's count.
type WorkProgress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// ChecklistEntry is one line of an item's checklist.
type ChecklistEntry struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// WorkItem is one item of a tracker, in the one shape every reader returns (work.md, "The work item").
type WorkItem struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id,omitempty"`
	ProjectName string    `json:"project_name,omitempty"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	StateLabel  string    `json:"state_label"`
	Ready       bool      `json:"ready"`
	Head        *WorkHead `json:"head,omitempty"`
	Priority    *int      `json:"priority,omitempty"`
	// Estimate is the tracker's own size of the item (work.md, "The work item"): a task file's estimate, Linear's
	// estimate, or the Jira field the tracker configuration names. Absent when the tracker gives none.
	Estimate *float64 `json:"estimate,omitempty"`
	Type     string   `json:"type,omitempty"`
	Labels   []string `json:"labels,omitempty"`
	Assignee string   `json:"assignee,omitempty"`
	Parent   string   `json:"parent,omitempty"`
	// Kind is WorkKindOwner for an owner item, empty for every other item.
	Kind      string   `json:"kind,omitempty"`
	BlockedBy []string `json:"blocked_by,omitempty"`
	// WaitsOnOwner are the open owner items the item waits on, a subset of BlockedBy.
	WaitsOnOwner []string `json:"waits_on_owner,omitempty"`
	// Outside is what the item waits on outside the tracker: a "the <who>: <what>" entry that names no owner item.
	Outside []WorkOutside `json:"outside,omitempty"`
	// Unresolved is what the item waits on that the reader cannot place: a name no item has, or text in no form it
	// knows.
	Unresolved []string      `json:"unresolved,omitempty"`
	Progress   *WorkProgress `json:"progress,omitempty"`
	// Path is a task file's path relative to the tracker's root, for the file browser's link (files.md, "Links").
	Path      string           `json:"path,omitempty"`
	CreatedAt int64            `json:"created_at,omitempty"`
	UpdatedAt int64            `json:"updated_at,omitempty"`
	ClosedAt  int64            `json:"closed_at,omitempty"`
	Body      string           `json:"body,omitempty"`
	Checklist []ChecklistEntry `json:"checklist,omitempty"`
}

// WorkOutside is one reason an item waits outside the tracker: who it waits on, and for what.
type WorkOutside struct {
	Who  string `json:"who"`
	What string `json:"what"`
}

// Validate checks an item's shape and limits.
func (w WorkItem) Validate() error {
	if w.Head != nil {
		if err := w.Head.Validate(); err != nil {
			return err
		}
	}
	switch {
	case w.ID == "" || len(w.ID) > 256 || strings.IndexFunc(w.ID, unicode.IsControl) >= 0:
		return errors.New("an item has an id of 1 to 256 bytes")
	case len(w.Title) > MaxWorkTitle || strings.ContainsAny(w.Title, "\r\n"):
		return fmt.Errorf("item %s: a title is one line of at most %d bytes", w.ID, MaxWorkTitle)
	case !slices.Contains(WorkStates, w.State):
		return fmt.Errorf("item %s: state is one of %s", w.ID, strings.Join(WorkStates, ", "))
	case len(w.StateLabel) > MaxWorkLabel*2:
		return fmt.Errorf("item %s: state_label is too long", w.ID)
	case w.Priority != nil && (*w.Priority < 0 || *w.Priority > 4):
		return fmt.Errorf("item %s: priority is 0 to 4", w.ID)
	case w.Estimate != nil && (*w.Estimate < 0 || *w.Estimate > MaxWorkEstimate || math.IsNaN(*w.Estimate)):
		return fmt.Errorf("item %s: estimate is 0 to %d", w.ID, MaxWorkEstimate)
	case len(w.Labels) > MaxWorkLabels:
		return fmt.Errorf("item %s: at most %d labels", w.ID, MaxWorkLabels)
	case (w.ProjectID != "" && !linearProjectPattern.MatchString(w.ProjectID)) || len(w.ProjectName) > 128 || strings.ContainsAny(w.ProjectName, "\r\n") || (w.ProjectName != "" && w.ProjectID == ""):
		return errors.New("an item project has a UUID and a name of at most 128 bytes on one line")
	case len(w.Assignee) > MaxWorkAssignee:
		return fmt.Errorf("item %s: assignee is too long", w.ID)
	case len(w.BlockedBy) > MaxWorkBlockers:
		return fmt.Errorf("item %s: at most %d blockers", w.ID, MaxWorkBlockers)
	case len(w.Unresolved) > MaxWorkUnresolved:
		return fmt.Errorf("item %s: at most %d unresolved dependencies", w.ID, MaxWorkUnresolved)
	case w.Kind != "" && w.Kind != WorkKindOwner:
		return fmt.Errorf("item %s: kind is owner or absent", w.ID)
	case len(w.WaitsOnOwner) > MaxWorkOwnerItems:
		return fmt.Errorf("item %s: at most %d owner items", w.ID, MaxWorkOwnerItems)
	case len(w.Outside) > MaxWorkOutside:
		return fmt.Errorf("item %s: at most %d outside reasons", w.ID, MaxWorkOutside)
	case len(w.Body) > MaxWorkBody:
		return fmt.Errorf("item %s: the body is at most %d bytes", w.ID, MaxWorkBody)
	case len(w.Checklist) > MaxWorkChecklist:
		return fmt.Errorf("item %s: at most %d checklist entries", w.ID, MaxWorkChecklist)
	case w.Progress != nil && (w.Progress.Done < 0 || w.Progress.Done > w.Progress.Total):
		return fmt.Errorf("item %s: progress counts are 0 to total", w.ID)
	case ValidBrowsePath(w.Path) != nil:
		return fmt.Errorf("item %s: path is a path relative to the tracker's root", w.ID)
	}
	for _, u := range w.Unresolved {
		if len(u) > 200 || strings.ContainsAny(u, "\r\n") {
			return fmt.Errorf("item %s: an unresolved dependency is one line of at most 200 bytes", w.ID)
		}
	}
	for _, o := range w.Outside {
		if o.Who == "" || len(o.Who) > MaxWorkOutsideWho || len(o.What) > MaxWorkOutsideWhat || strings.ContainsAny(o.Who+o.What, "\r\n") {
			return fmt.Errorf("item %s: an outside reason is a who of 1 to %d bytes and a what of at most %d, one line each", w.ID, MaxWorkOutsideWho, MaxWorkOutsideWhat)
		}
	}
	for _, l := range w.Labels {
		if len(l) > MaxWorkLabel {
			return fmt.Errorf("item %s: a label is at most %d bytes", w.ID, MaxWorkLabel)
		}
	}
	return nil
}

// WorkStateSeen is one state label a read saw, with its category and how many items have it.
type WorkStateSeen struct {
	Label string `json:"label"`
	State string `json:"state"`
	Count int    `json:"count"`
}

// Frames of a work relay (work.md, "The work relay").
const (
	FrameRefresh      = "refresh"
	FrameItem         = "item"
	FrameWorkSnapshot = "work_snapshot"
	FrameItemResult   = "item_result"
)

// Refresh asks atcd to read the tracker now.
type Refresh struct {
	Type     string       `json:"type"`
	Branches []WorkBranch `json:"branches"`
}

// NewRefresh returns a refresh frame.
func NewRefresh() Refresh { return Refresh{Type: FrameRefresh} }

// FrameType implements Frame.
func (Refresh) FrameType() string { return FrameRefresh }

// Validate bounds optional session branch hints.
func (r Refresh) Validate() error {
	if len(r.Branches) > MaxWorkItems {
		return errors.New("too many work branch hints")
	}
	for _, b := range r.Branches {
		if err := b.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// ItemRequest asks atcd for one item with its body.
type ItemRequest struct {
	Type  string `json:"type"`
	ReqID string `json:"req_id"`
	ID    string `json:"id"`
}

// NewItemRequest returns an item frame.
func NewItemRequest(reqID, id string) ItemRequest {
	return ItemRequest{Type: FrameItem, ReqID: reqID, ID: id}
}

// FrameType implements Frame.
func (ItemRequest) FrameType() string { return FrameItem }

// Validate requires the request and an ID that cannot pass for a flag.
func (r ItemRequest) Validate() error {
	if r.ReqID == "" || r.ID == "" || len(r.ID) > 256 || strings.HasPrefix(r.ID, "-") || strings.IndexFunc(r.ID, unicode.IsControl) >= 0 {
		return errors.New("an item frame names its req_id and an id")
	}
	return nil
}

// WorkSnapshot is one read of a tracker, without bodies.
type WorkSnapshot struct {
	Type              string          `json:"type"`
	AtMs              int64           `json:"at_ms"`
	Items             []WorkItem      `json:"items"`
	Dropped           int             `json:"dropped"`
	DroppedLowerBound bool            `json:"dropped_lower_bound,omitempty"`
	States            []WorkStateSeen `json:"states"`
}

// NewWorkSnapshot returns a work_snapshot frame.
func NewWorkSnapshot(atMs int64, items []WorkItem, dropped int, states []WorkStateSeen) WorkSnapshot {
	return WorkSnapshot{Type: FrameWorkSnapshot, AtMs: atMs, Items: items, Dropped: dropped, States: states}
}

// FrameType implements Frame.
func (WorkSnapshot) FrameType() string { return FrameWorkSnapshot }

// Validate checks the snapshot's limits and every item, which carries no body.
func (s WorkSnapshot) Validate() error {
	if s.AtMs < 1 || s.Dropped < 0 {
		return errors.New("a work snapshot has at_ms and a count of dropped items")
	}
	if len(s.Items) > MaxWorkItems || len(s.States) > MaxWorkStatesSeen {
		return fmt.Errorf("a work snapshot holds at most %d items", MaxWorkItems)
	}
	for _, item := range s.Items {
		if err := item.Validate(); err != nil {
			return err
		}
		if item.Body != "" || len(item.Checklist) > 0 {
			return fmt.Errorf("item %s: a snapshot carries no body", item.ID)
		}
	}
	for _, seen := range s.States {
		if !slices.Contains(WorkStates, seen.State) || seen.Count < 0 {
			return errors.New("a seen state maps to a work state")
		}
	}
	return nil
}

// MarshalJSON writes the lists as [] when they are empty.
func (s WorkSnapshot) MarshalJSON() ([]byte, error) {
	type plain WorkSnapshot
	s.Items = nonNil(s.Items)
	s.States = nonNil(s.States)
	return json.Marshal(plain(s))
}

// ItemResult answers an item frame.
type ItemResult struct {
	Type  string   `json:"type"`
	ReqID string   `json:"req_id"`
	Item  WorkItem `json:"item"`
}

// NewItemResult returns an item_result frame.
func NewItemResult(reqID string, item WorkItem) ItemResult {
	return ItemResult{Type: FrameItemResult, ReqID: reqID, Item: item}
}

// FrameType implements Frame.
func (ItemResult) FrameType() string { return FrameItemResult }

// Validate requires the request and a valid item.
func (r ItemResult) Validate() error {
	if r.ReqID == "" {
		return errors.New("an item result names its req_id")
	}
	return r.Item.Validate()
}

// WorkRead is what a work relay item asks atcd to read: the tracker, never a credential.
type WorkRead struct {
	Repositories      []WorkRepository `json:"repositories,omitempty"`
	DefaultRepository string           `json:"default_repository,omitempty"`
	Kind              string           `json:"kind"`
	Ref               string           `json:"ref"`
	Config            json.RawMessage  `json:"config,omitempty"`
	CheckoutPath      string           `json:"checkout_path"`
	Once              bool             `json:"once,omitempty"`
}

// Validate checks a read: a readable kind with its reference and config, and an absolute checkout path.
func (w WorkRead) Validate() error {
	if len(w.Repositories) > 64 {
		return errors.New("too many work repositories")
	}
	for _, r := range w.Repositories {
		if !ValidRootSlug(r.Slug) || !path.IsAbs(r.CheckoutPath) || path.Clean(r.CheckoutPath) != r.CheckoutPath || !workRefText(r.DefaultBranch) {
			return errors.New("invalid work repository")
		}
	}
	if w.DefaultRepository != "" && !ValidRootSlug(w.DefaultRepository) {
		return errors.New("invalid default work repository")
	}
	if !ReadableTracker(w.Kind) {
		return errors.New("a work read names a tracker atcd reads: beads, files, github or gitlab")
	}
	if _, err := ValidateTracker(w.Kind, w.Ref, w.Config); err != nil {
		return err
	}
	if (!APITracker(w.Kind) || w.CheckoutPath != "") && (!path.IsAbs(w.CheckoutPath) || path.Clean(w.CheckoutPath) != w.CheckoutPath) {
		return errors.New("a work read names the checkout's absolute path")
	}
	return nil
}

// ProgressBody is what atc_progress says (work.md, "atc_progress"). Done and Total are the steps of the item the
// session has finished and the steps it has in all, given together or not at all.
type ProgressBody struct {
	Item  string `json:"item,omitempty"`
	State string `json:"state,omitempty"`
	Note  string `json:"note,omitempty"`
	Done  *int   `json:"done,omitempty"`
	Total *int   `json:"total,omitempty"`
}

// Check checks the shape: at least one field, a known state, one line of a note, and steps of 0 <= done <= total
// with total at least 1. The item's shape is the project's tracker's, which the console checks.
func (b ProgressBody) Check() *Error {
	switch {
	case b.Item == "" && b.State == "" && b.Note == "" && b.Done == nil && b.Total == nil:
		return Invalid("atc_progress names an item, a state, a note or steps")
	case (b.Done == nil) != (b.Total == nil):
		return Invalid("done and total come together")
	case b.Total != nil && (*b.Total < 1 || *b.Total > MaxProgressSteps):
		return Invalid("total is 1 to %d", MaxProgressSteps)
	case b.Done != nil && (*b.Done < 0 || *b.Done > *b.Total):
		return Invalid("done is 0 to total")
	case b.State != "" && !slices.Contains(ReportStates, b.State):
		return Invalid("state is one of %s", strings.Join(ReportStates, ", "))
	case len(b.Note) > MaxProgressNote:
		return Invalid("note is at most %d bytes", MaxProgressNote)
	case b.Item != "" && (len(b.Item) > 256 || strings.IndexFunc(b.Item, unicode.IsControl) >= 0):
		return Invalid("item is an item ID of the project's tracker")
	case strings.IndexFunc(b.Note, unicode.IsControl) >= 0 || !utf8.ValidString(b.Note) || strings.ContainsAny(b.Note, "\u2028\u2029"):
		return Invalid("note is one line of text with no control character and no line or paragraph separator")
	}
	return nil
}

// ProgressRequest is atc_progress as atcd forwards it: POST /v1/machines/{id}/progress.
type ProgressRequest struct {
	Epoch int64    `json:"epoch"`
	From  SendFrom `json:"from"`
	ProgressBody
}

// ProgressReply is the answer of atc_progress. Done and Total are absent while the session has reported no steps.
type ProgressReply struct {
	LaneID  string `json:"lane_id"`
	Item    string `json:"item"`
	State   string `json:"state"`
	Note    string `json:"note"`
	Done    *int   `json:"done,omitempty"`
	Total   *int   `json:"total,omitempty"`
	Changed bool   `json:"changed"`
}

// ItemIDOf makes an item ID of a unit's name (work.md, "One table"): the name when it is one already, else the name
// with every run of other characters as one hyphen, at most 64 bytes (`AB9 (a)` is AB9-a); "" when nothing is left.
// A dependency names its unit the same way, so the two meet.
func ItemIDOf(name string) string {
	name = strings.TrimSpace(name)
	if ItemPattern.MatchString(name) {
		return name
	}
	var b strings.Builder
	dash := false
	for _, r := range name {
		ok := r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_')
		switch {
		case ok:
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	id := strings.Trim(b.String(), "-.")
	if len(id) > 64 {
		id = strings.TrimRight(id[:64], "-.")
	}
	if !ItemPattern.MatchString(id) {
		return ""
	}
	return id
}

// ItemKey is how an item is named for a match that ignores case and spacing: an owner request's item against an
// item's ID (work.md, "Owner requests on an item"). Paid runs cap and Paid-runs-cap have the same key.
func ItemKey(name string) string {
	if id := ItemIDOf(name); id != "" {
		return strings.ToLower(id)
	}
	return strings.ToLower(strings.TrimSpace(name))
}

// WorkHead describes a recorded commit and locally observed branch and base refs.
type WorkHead struct {
	Commit  string `json:"commit,omitempty"`
	Source  string `json:"source,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Tip     string `json:"tip,omitempty"`
	Base    string `json:"base,omitempty"`
	BaseTip string `json:"base_tip,omitempty"`
	Stale   bool   `json:"stale,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// WorkCommitID accepts only hexadecimal Git object names, never revision expressions.
func WorkCommitID(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func workRefText(s string) bool { return len(s) <= 256 && strings.IndexFunc(s, unicode.IsControl) < 0 }

// Validate bounds all daemon-supplied head fields.
func (h WorkHead) Validate() error {
	for _, sha := range []string{h.Commit, h.Tip, h.BaseTip} {
		if sha != "" && !WorkCommitID(sha) {
			return errors.New("invalid work head commit")
		}
	}
	if h.Source != "" && h.Source != "ledger" && h.Source != "branch" {
		return errors.New("invalid work head source")
	}
	if !workRefText(h.Branch) || !workRefText(h.Base) || len(h.Reason) > 300 || strings.IndexFunc(h.Reason, unicode.IsControl) >= 0 {
		return errors.New("invalid work head text")
	}
	return nil
}

// WorkBranch identifies the newest session branch associated with an item.
type WorkBranch struct {
	ItemID     string `json:"item_id"`
	Branch     string `json:"branch"`
	Repository string `json:"repository,omitempty"`
}

// Validate bounds a branch hint. It is data, never a Git argument.
func (b WorkBranch) Validate() error {
	if b.ItemID == "" || !workRefText(b.ItemID) || b.Branch == "" || !workRefText(b.Branch) || b.Repository != "" && !ValidRootSlug(b.Repository) {
		return errors.New("invalid work branch hint")
	}
	return nil
}

// WorkRepository is a registered checkout available for read-only local Git refs.
type WorkRepository struct {
	Slug          string `json:"slug"`
	CheckoutPath  string `json:"checkout_path"`
	DefaultBranch string `json:"default_branch"`
}
