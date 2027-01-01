package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ProjectRef is a project as atcd needs it: to launch into one of its repositories and to resolve a working
// directory to a project (metrics.md, "Project resolution"). Every path is the path on this machine.
//
// RepoURL, CheckoutPath, DefaultBranch and Repository name one repository of the project: in the registry its
// primary one here (the home repository, or the oldest with a checkout path on this machine when the home has
// none), and in a launch item the repository the launch runs in. An atcd of v0.1, which knows one repository per
// project, reads only them. Repositories lists every repository with a checkout path on this machine; a launch item
// leaves it out.
type ProjectRef struct {
	WorktreePaths []string        `json:"worktree_paths,omitempty"`
	ID            string          `json:"id"`
	Slug          string          `json:"slug"`
	RepoURL       string          `json:"repo_url"`
	CheckoutPath  string          `json:"checkout_path"`
	DefaultBranch string          `json:"default_branch"`
	Repository    string          `json:"repository,omitempty"`
	Repositories  []RepositoryRef `json:"repositories,omitempty"`
	// Folders lists the project's folders with a path on this machine, in the registry only (folders.md, "Project
	// resolution"). A project with folders and no repository has no flat fields.
	Folders []FolderPlace `json:"folders,omitempty"`
}

// RepositoryRef is one repository of a project with its checkout path on this machine.
type RepositoryRef struct {
	ID            string `json:"id"`
	Slug          string `json:"slug"`
	RepoURL       string `json:"repo_url"`
	CheckoutPath  string `json:"checkout_path"`
	DefaultBranch string `json:"default_branch"`
}

// Validate requires the identity and absolute checkout paths.
func (p ProjectRef) Validate() error {
	for _, root := range p.WorktreePaths {
		if err := ValidDirectory(root); err != nil {
			return err
		}
	}
	switch {
	case !ValidULID(p.ID):
		return errors.New("project id is a ULID")
	case p.Slug == "":
		return errors.New("project slug is required")
	case !absolute(p.CheckoutPath) && !p.foldersOnly():
		return errors.New("project checkout_path is absolute")
	}
	for _, r := range p.Repositories {
		if !ValidULID(r.ID) || r.Slug == "" || !absolute(r.CheckoutPath) {
			return fmt.Errorf("repository %q of project %s needs a ULID id, a slug and an absolute checkout_path", r.Slug, p.Slug)
		}
	}
	for _, f := range p.Folders {
		if err := f.Validate(); err != nil {
			return fmt.Errorf("project %s: %w", p.Slug, err)
		}
	}
	return nil
}

// foldersOnly says whether a registry project has folders and no repository, and so no flat fields.
func (p ProjectRef) foldersOnly() bool {
	return p.CheckoutPath == "" && p.RepoURL == "" && len(p.Repositories) == 0 && len(p.Folders) > 0
}

// CheckoutPaths lists the checkout paths of every repository of the project on this machine: those of Repositories,
// or the one path of a registry entry that has no list.
func (p ProjectRef) CheckoutPaths() []string {
	if len(p.Repositories) == 0 {
		if p.CheckoutPath == "" {
			return nil
		}
		return []string{p.CheckoutPath}
	}
	paths := make([]string, 0, len(p.Repositories))
	for _, r := range p.Repositories {
		paths = append(paths, r.CheckoutPath)
	}
	return paths
}

func absolute(path string) bool { return len(path) > 0 && path[0] == '/' }

// WorktreeSpec is the path, branch and base the console computes for a worktree launch.
type WorktreeSpec struct {
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	BaseRef string `json:"base_ref"`
}

// LaunchItem asks atcd to start one session. atcd applies it idempotently, keyed by LaunchID, and
// reports session.launch_started or session.launch_failed.
type LaunchItem struct {
	AddDirRoots []string `json:"add_dir_roots,omitempty"`
	LaunchID    string   `json:"launch_id"`
	LaneID      string   `json:"lane_id"`
	Generation  int      `json:"generation"`
	Provider    string   `json:"provider"`
	Role        string   `json:"role"`
	// Name is the session's name: Claude Code shows it and Remote Control uses it. The console sends the handle when
	// the launch gave none. Codex has no name.
	Name string `json:"name,omitempty"`
	// Handle is the session's handle, and TmuxSession the tmux session atcd names it (atc-<handle>; terminal.md,
	// "Session naming"). A launch stored before handles has neither, and atcd then names the session
	// atc-<lane_id in lowercase>.
	Handle      string        `json:"handle,omitempty"`
	TmuxSession string        `json:"tmux_session,omitempty"`
	Project     ProjectRef    `json:"project"`
	Mode        string        `json:"mode"`
	Worktree    *WorktreeSpec `json:"worktree,omitempty"`
	// Directory is the working directory of a directory launch: an absolute path on the machine.
	Directory               string `json:"directory,omitempty"`
	IssueRef                string `json:"issue_ref"`
	BeadsIssue              string `json:"beads_issue"`
	Prompt                  string `json:"prompt"`
	Model                   string `json:"model"`
	Effort                  string `json:"effort,omitempty"`
	PermissionMode          string `json:"permission_mode"`
	ResumeProviderSessionID string `json:"resume_provider_session_id"`
	CoordinatorLaneID       string `json:"coordinator_lane_id"`
	RequestedAt             int64  `json:"requested_at"`
	ExpiresAt               int64  `json:"expires_at"`

	// AddDirs and CodexConfig are the launch's typed options (terminal.md, "Launch options"), absent when empty.
	AddDirs     []string    `json:"add_dirs,omitempty"`
	CodexConfig CodexConfig `json:"codex_config,omitempty"`
	// OwnerOverride is the owner's launch over the machine's safeties: atcd takes it while the machine reports no
	// capacity or is at its cap, and still refuses what cannot work (terminal.md, "Owner override"). Only the
	// owner's browser routes set it.
	OwnerOverride bool `json:"owner_override,omitempty"`
	// TrackerKind is the project's tracker kind; with beads atcd sets BEADS_ACTOR to the handle (terminal.md,
	// "Environment").
	TrackerKind string `json:"tracker_kind,omitempty"`
	// Folder is the folder a directory launch runs in, and Folders the project's folders the launch adds (folders.md,
	// "Launches"); atcd applies them from release A6 (the folders feature).
	Folder  *FolderRef  `json:"folder,omitempty"`
	Folders []FolderRef `json:"folders,omitempty"`
	// TrustOwnDirs is the project's "Trust the project's own worktrees automatically" (terminal.md, "First-run dialogs"):
	// atcd answers Claude Code's trust dialog for the launch's own worktree or checkout. Absent, from a console that
	// does not know the setting, it is off.
	TrustOwnDirs bool `json:"trust_own_dirs,omitempty"`
	// AnswerFirstRunDialogs is the console's "atcd answers Claude's first-run dialogs to match the console's permission
	// mode" (terminal.md, "First-run dialogs"): atcd answers "Make auto mode your default permission mode?" with "No,
	// keep …", which keeps the launch's own mode and sets no default, and accepts the Bypass Permissions warning for a
	// launch in bypassPermissions and declines it for any other. Absent, from a console that does not know the setting,
	// it is off.
	AnswerFirstRunDialogs bool `json:"answer_first_run_dialogs,omitempty"`
}

// Issue returns the issue of a validated item, including launches stored before 0011.
func (l LaunchItem) Issue() string {
	if l.IssueRef != "" {
		return l.IssueRef
	}
	return l.BeadsIssue
}

// Validate checks what the console must have settled before it hands a launch to a machine. atcd
// fails a launch whose permission mode is not allowed with spawn_failed, so the console refuses one first.
func (l LaunchItem) Validate() error {
	for _, root := range l.AddDirRoots {
		if err := ValidDirectory(root); err != nil {
			return err
		}
	}
	if _, err := ResolveIssue(l.IssueRef, l.BeadsIssue); err != nil {
		return err
	}
	switch {
	case !ValidULID(l.LaunchID) || !ValidULID(l.LaneID):
		return errors.New("launch_id and lane_id are ULIDs")
	case l.Generation < 1:
		return errors.New("generation is at least 1")
	case !ValidProvider(l.Provider):
		return errors.New("provider is claude or codex")
	case !ValidSessionRole(l.Role):
		return errors.New("a launched session is a worker, a coordinator, a project role's slug or, resumed here, driven")
	case !oneOf(l.Mode, ModeCheckout, ModeWorktree, ModeDirectory):
		return errors.New("mode is checkout, worktree or directory")
	case l.Mode == ModeDirectory && ValidDirectory(l.Directory) != nil:
		return ValidDirectory(l.Directory)
	case l.Mode != ModeDirectory && l.Directory != "":
		return errors.New("only a directory launch names a directory")
	case l.Mode == ModeDirectory && l.Worktree != nil:
		return errors.New("a directory launch has no worktree")
	case l.Mode == ModeWorktree && (l.Worktree == nil || l.Worktree.Path == "" || l.Worktree.Branch == "" || l.Worktree.BaseRef == ""):
		return errors.New("a worktree launch names the worktree path, branch and base_ref")
	case l.Mode == ModeCheckout && l.Worktree != nil:
		return errors.New("a checkout launch has no worktree")
	case !ValidPermissionMode(l.Provider, l.PermissionMode):
		return errors.New("permission_mode is not allowed for the provider")
	case l.RequestedAt < 1 || l.ExpiresAt <= l.RequestedAt:
		return errors.New("requested_at and expires_at are epoch milliseconds, and the launch expires after it is requested")
	case l.CoordinatorLaneID != "" && !ValidULID(l.CoordinatorLaneID):
		return errors.New("coordinator_lane_id is a ULID")
	case l.Name != "" && ValidSessionName(l.Name) != nil:
		return ValidSessionName(l.Name)
	case l.Handle != "" && ValidHandle(l.Handle) != nil:
		return ValidHandle(l.Handle)
	case l.TmuxSession != "" && ValidTmuxSessionName(l.TmuxSession) != nil:
		return ValidTmuxSessionName(l.TmuxSession)
	}
	if err := ValidateLaunchOptions(l.Options(), l.Provider); err != nil {
		return err
	}
	if err := l.validateLaunchFolders(); err != nil {
		return err
	}
	return l.Project.Validate()
}

// Options are the item's launch options.
func (l LaunchItem) Options() LaunchOptions {
	return LaunchOptions{AddDirs: l.AddDirs, CodexConfig: l.CodexConfig, Effort: l.Effort}
}

// TmuxSessionOf is the tmux session atcd names a launch's session: the item's tmux_session, else atc-<lane_id in
// lowercase>, the name of a launch stored before handles.
func (l LaunchItem) TmuxSessionOf() string {
	if l.TmuxSession != "" {
		return l.TmuxSession
	}
	return TmuxSessionPrefix + strings.ToLower(l.LaneID)
}

// MaxSessionName bounds a session's name, in characters.
const MaxSessionName = 64

// ValidSessionName checks a session's name, which callers have trimmed: one to MaxSessionName characters, no
// control character, and no leading hyphen, which the CLI would take for a flag.
func ValidSessionName(name string) error {
	switch {
	case name == "" || utf8.RuneCountInString(name) > MaxSessionName:
		return fmt.Errorf("name is 1 to %d characters", MaxSessionName)
	case strings.ContainsFunc(name, unicode.IsControl):
		return errors.New("name has no control character")
	case strings.HasPrefix(name, "-"):
		return errors.New("name does not start with a hyphen")
	}
	return nil
}

// ValidDirectory checks the working directory of a directory launch: an absolute, clean path of at most 1024 bytes
// with no control character. atcd checks that it is a directory when it launches.
func ValidDirectory(dir string) error {
	switch {
	case !absolute(dir):
		return errors.New("directory is an absolute path")
	case len(dir) > 1024:
		return errors.New("directory is longer than 1024 bytes")
	case strings.ContainsFunc(dir, unicode.IsControl):
		return errors.New("directory holds a control character")
	case path.Clean(dir) != dir:
		return errors.New("directory is a clean path, with no . or .. and no trailing slash")
	}
	return nil
}

// StopItem asks atcd to stop one session. Observed sessions are stopped only with ObservedConfirmed.
type StopItem struct {
	KeepWorktree      bool   `json:"keep_worktree,omitempty"`
	IdleStateAt       int64  `json:"idle_state_at,omitempty"`
	LaneID            string `json:"lane_id"`
	Generation        int    `json:"generation"`
	Kind              string `json:"kind"`
	TmuxTarget        string `json:"tmux_target"`
	PID               int    `json:"pid"`
	ProcessStartedAt  int64  `json:"process_started_at"`
	Mode              string `json:"mode"`
	ObservedConfirmed bool   `json:"observed_confirmed"`
	RequestedAt       int64  `json:"requested_at"`
}

// Validate checks the item.
func (s StopItem) Validate() error {
	switch {
	case !ValidULID(s.LaneID) || s.Generation < 1:
		return errors.New("a stop names a lane ULID and a generation")
	case !oneOf(s.Kind, KindManaged, KindObserved):
		return errors.New("kind is managed or observed")
	case !oneOf(s.Mode, StopGraceful, StopKill):
		return errors.New("mode is graceful or kill")
	case s.PID < 1 || s.ProcessStartedAt < 1:
		return errors.New("a stop names the process by pid and process_started_at")
	case s.Kind == KindObserved && !s.ObservedConfirmed:
		return errors.New("an observed session is stopped only with observed_confirmed")
	}
	return nil
}

// MessageSender says who sent a message, as atcd wraps it for the recipient (messaging.md,
// "What the recipient sees"). Address, Provider and Machine are optional and describe a sending session.
type MessageSender struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Address  string `json:"address,omitempty"`
	Provider string `json:"provider,omitempty"`
	Machine  string `json:"machine,omitempty"`
}

// MessageItem carries one message to a session on this machine. This protocol only carries it;
// delivery is in the messaging spec.
type MessageItem struct {
	ID                string        `json:"id"`
	LaneID            string        `json:"lane_id"`
	Generation        int           `json:"generation"`
	ProviderSessionID string        `json:"provider_session_id"`
	ThreadID          string        `json:"thread_id,omitempty"`
	From              MessageSender `json:"from"`
	Kind              string        `json:"kind"`
	ReplyTo           string        `json:"reply_to"`
	Body              string        `json:"body"`
	AgeMs             int64         `json:"age_ms"`
	// Schedule is the name of the schedule that sent the owner's message, empty for any other; atcd names it in
	// the wrapper line (schedules.md, "What a recipient sees").
	Schedule      string `json:"schedule,omitempty"`
	StaleAfterMs  int64  `json:"stale_after_ms"`
	ExpireAfterMs int64  `json:"expire_after_ms"`
	// Attachments are the files of the message, which atcd fetches before it delivers (PatternDownloadAttachment).
	Attachments []Attachment `json:"attachments,omitempty"`
}

// Validate checks the item.
func (m MessageItem) Validate() error {
	switch {
	case !ValidULID(m.ID) || !ValidULID(m.LaneID):
		return errors.New("message id and lane_id are ULIDs")
	case m.Generation < 1:
		return errors.New("generation is at least 1")
	case !oneOf(m.Kind, MessageInstruction, MessageNotice, MessageAnswer):
		return errors.New("kind is instruction, notice or answer")
	case !oneOf(m.From.Kind, FromSession, FromOwner, FromSystem):
		return errors.New("from.kind is session, owner or system")
	case len(m.Body) == 0 || len(m.Body) > MaxMessageBody:
		return errors.New("body is from 1 to 8192 bytes")
	case m.AgeMs < 0 || m.StaleAfterMs < 1 || m.ExpireAfterMs < m.StaleAfterMs:
		return errors.New("age_ms, stale_after_ms and expire_after_ms are durations")
	case len(m.Attachments) > MaxAttachments:
		return errors.New("a message carries at most 5 attachments")
	}
	for _, a := range m.Attachments {
		if err := a.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// RelayItem asks atcd to open one relay WebSocket to the console (see RelayPath). The console removes the
// item when the socket opens or ExpiresAt passes. Attach relays name the pane; live relays name nothing.
type RelayItem struct {
	TerminalID  string `json:"terminal_id,omitempty"`
	RelayID     string `json:"relay_id"`
	Kind        string `json:"kind"`
	LaneID      string `json:"lane_id,omitempty"`
	Generation  int    `json:"generation,omitempty"`
	TmuxSocket  string `json:"tmux_socket,omitempty"`
	TmuxConsole bool   `json:"tmux_console,omitempty"`
	TmuxTarget  string `json:"tmux_target,omitempty"`
	ReadOnly    bool   `json:"read_only"`
	Cols        int    `json:"cols,omitempty"`
	Rows        int    `json:"rows,omitempty"`
	ExpiresAt   int64  `json:"expires_at"`
	// ProjectID and Work name a work relay's read (work.md, "The work relay"); ProjectID and Folder a folder relay's
	// check (folders.md, "Check"); ProjectID alone a files relay's project (files.md, "The files relay").
	ProjectID string       `json:"project_id,omitempty"`
	Work      *WorkRead    `json:"work,omitempty"`
	Folder    *FolderProbe `json:"folder,omitempty"`
	// Login names a login relay's provider and method (terminal.md, "Provider sign-in").
	Login *LoginRequest `json:"login,omitempty"`
	// RepositoryID names, with ProjectID, the repository a clone relay clones (worker-protocol.md, "On-demand relay
	// WebSocket"): atcd takes its URL and path from its registry.
	RepositoryID string `json:"repository_id,omitempty"`
}

// Validate checks the item by kind.
func (r RelayItem) Validate() error {
	if !ValidULID(r.RelayID) {
		return errors.New("relay_id is a ULID")
	}
	if r.ExpiresAt < 1 {
		return errors.New("expires_at is epoch milliseconds")
	}
	if r.Kind != RelayWork && r.Work != nil || r.Kind != RelayFolder && r.Folder != nil {
		return errors.New("only a work relay names a read, and only a folder relay a folder")
	}
	if r.Kind != RelayWork && r.Kind != RelayFolder && r.Kind != RelayFiles && r.Kind != RelayClone && r.ProjectID != "" {
		return errors.New("only a work, folder, files or clone relay names a project")
	}
	if r.Kind != RelayClone && r.RepositoryID != "" {
		return errors.New("only a clone relay names a repository")
	}
	if r.Kind != RelayLogin && r.Login != nil {
		return errors.New("only a login relay names a login")
	}
	switch r.Kind {
	case RelayProviders, RelayLogin:
		if r.TerminalID != "" || r.LaneID != "" || r.Generation != 0 || r.TmuxSocket != "" || r.TmuxTarget != "" {
			return errors.New("a providers or login relay names no lane, terminal or pane")
		}
		if r.Kind == RelayProviders {
			return nil
		}
		if r.Login == nil {
			return errors.New("a login relay names its provider and method")
		}
		return r.Login.Validate()
	case RelayClone:
		if r.TerminalID != "" || r.LaneID != "" || r.Generation != 0 || r.TmuxSocket != "" || r.TmuxTarget != "" {
			return errors.New("a clone relay names no lane, terminal or pane")
		}
		if !ValidULID(r.ProjectID) || !ValidULID(r.RepositoryID) {
			return errors.New("a clone relay names its project and repository")
		}
		return nil
	case RelayFiles:
		if r.TerminalID != "" || r.LaneID != "" || r.Generation != 0 || r.TmuxSocket != "" || r.TmuxTarget != "" {
			return errors.New("a files relay names no lane, terminal or pane")
		}
		if !ValidULID(r.ProjectID) {
			return errors.New("a files relay names its project")
		}
		return nil
	case RelayFolder:
		if r.TerminalID != "" || r.LaneID != "" || r.Generation != 0 || r.TmuxSocket != "" || r.TmuxTarget != "" {
			return errors.New("a folder relay names no lane, terminal or pane")
		}
		if !ValidULID(r.ProjectID) || r.Folder == nil {
			return errors.New("a folder relay names its project and its folder")
		}
		return r.Folder.Validate()
	case RelayWork:
		if r.TerminalID != "" || r.LaneID != "" || r.Generation != 0 || r.TmuxSocket != "" || r.TmuxTarget != "" {
			return errors.New("a work relay names no lane, terminal or pane")
		}
		if !ValidULID(r.ProjectID) || r.Work == nil {
			return errors.New("a work relay names its project and its read")
		}
		return r.Work.Validate()
	case RelayLive:
		if r.TerminalID != "" {
			return errors.New("live relay cannot name a terminal")
		}
		return nil
	case RelayAttach, RelayPane:
		if r.TerminalID != "" {
			if !validRelayTarget(r.LaneID, r.Generation, r.TerminalID) || !r.TmuxConsole || r.TmuxTarget == "" || r.TmuxSocket == "" {
				return errors.New("a terminal relay names only its terminal and console pane")
			}
			if r.Kind == RelayAttach {
				return ValidateTerminalSize(r.Cols, r.Rows)
			}
			return nil
		}
		if !ValidULID(r.LaneID) || r.Generation < 1 || r.TmuxSocket == "" || r.TmuxTarget == "" {
			return errors.New("an attach or pane relay names the lane, generation, tmux_socket and tmux_target")
		}
		if r.Kind == RelayAttach {
			return ValidateTerminalSize(r.Cols, r.Rows)
		}
		return nil
	}
	return errors.New("kind is attach, pane, live, work, folder, files, providers or login")
}

// ValidateTerminalSize requires cols and rows from MinTerminalDim to MaxTerminalDim.
func ValidateTerminalSize(cols, rows int) error {
	if cols < MinTerminalDim || cols > MaxTerminalDim || rows < MinTerminalDim || rows > MaxTerminalDim {
		return fmt.Errorf("cols and rows are each from %d to %d", MinTerminalDim, MaxTerminalDim)
	}
	return nil
}

// WorktreeRemoval asks atcd to remove the worktree of an ended session. Force is set only after the
// owner confirms. RequestedAt (epoch milliseconds) tells one request from the next for the same lane: atcd applies a
// removal once per lane and request, so the owner can ask again, with force, after atcd kept the worktree.
// Generation is the lane's generation, which the events that report the outcome carry.
type WorktreeRemoval struct {
	LaneID      string `json:"lane_id"`
	Generation  int    `json:"generation,omitempty"`
	Path        string `json:"path"`
	Force       bool   `json:"force"`
	RequestedAt int64  `json:"requested_at,omitempty"`
}

// Validate checks the item.
func (w WorktreeRemoval) Validate() error {
	if !ValidULID(w.LaneID) || len(w.Path) == 0 || w.Path[0] != '/' {
		return errors.New("a worktree removal names a lane ULID and an absolute path")
	}
	return nil
}

// CommandItem is a coordinator's slash command that waits for its worker's prompt (atc_command with when_idle):
// atcd types Text into the lane's pane, then Enter, once the lane is at its prompt in Generation and before
// ExpiresAt (epoch milliseconds), and before any message to the lane.
type CommandItem struct {
	ID         string `json:"id"`
	LaneID     string `json:"lane_id"`
	Generation int    `json:"generation"`
	Command    string `json:"command"`
	Text       string `json:"text"`
	ExpiresAt  int64  `json:"expires_at"`
}

// Validate checks the item: a command of the list, and a text that starts with it and types as one line.
func (c CommandItem) Validate() error {
	switch {
	case !ValidULID(c.ID) || !ValidULID(c.LaneID):
		return errors.New("a command names its ULID and its lane's")
	case c.Generation < 1:
		return errors.New("a command names its lane's generation")
	case !oneOf(c.Command, CommandCompact, CommandClear, CommandNew):
		return errors.New("a command is /compact, /clear or /new")
	case c.Text != c.Command && !strings.HasPrefix(c.Text, c.Command+" "):
		return errors.New("a command's text starts with the command")
	case strings.ContainsFunc(c.Text, unicode.IsControl):
		return errors.New("a command's text is one line, with no control character")
	case c.ExpiresAt <= 0:
		return errors.New("a command has an expiry")
	}
	return nil
}

// TmuxRenameItem asks atcd to rename the tmux session of a live managed lane on the console's socket to Name
// (terminal.md, "Session naming", Renames). RequestedAt (epoch milliseconds) is when the session's handle was last
// set, which tells one request from the next: atcd applies an item once per lane and RequestedAt, so a handle renamed
// back and forth ends with the newest name. atcd finds the session by its @lab_lane option, and takes
// atc-<handle>-<the lane's last six characters> when another tmux session holds Name.
type TmuxRenameItem struct {
	LaneID      string `json:"lane_id"`
	Generation  int    `json:"generation"`
	Name        string `json:"name"`
	RequestedAt int64  `json:"requested_at"`
}

// Validate checks the item.
func (t TmuxRenameItem) Validate() error {
	switch {
	case !ValidULID(t.LaneID) || t.Generation < 1:
		return errors.New("a rename names a lane ULID and a generation")
	case t.RequestedAt < 1:
		return errors.New("a rename names when it was requested, in epoch milliseconds")
	case ValidTmuxSessionName(t.Name) != nil:
		return ValidTmuxSessionName(t.Name)
	}
	return nil
}

// DesiredState is everything the console wants a machine to do now: launches, stops, messages,
// relays and worktree removals, never a lease payload. When the machine already holds the revision it
// asked for, the answer is {"rev": N, "unchanged": true} and nothing else.
type DesiredState struct {
	// WorktreeRoot is the machine's worktree root, absolute (terminal.md, "Worktrees"): "" when the machine has none,
	// and nil, absent, from a console that predates configured roots, for which atcd takes ~/development/.worktrees.
	WorktreeRoot           *string             `json:"worktree_root,omitempty"`
	SubscriptionHMACSecret string              `json:"subscription_hmac_secret,omitempty"`
	Terminals              []TerminalItem      `json:"terminals,omitempty"`
	TerminalCloses         []TerminalCloseItem `json:"terminal_closes,omitempty"`

	Rev       int64 `json:"rev"`
	Unchanged bool  `json:"unchanged,omitempty"`

	AcceptLaunches   bool              `json:"accept_launches"`
	Projects         []ProjectRef      `json:"projects"`
	Launches         []LaunchItem      `json:"launches"`
	Stops            []StopItem        `json:"stops"`
	Messages         []MessageItem     `json:"messages"`
	Relays           []RelayItem       `json:"relays"`
	WorktreeRemovals []WorktreeRemoval `json:"worktree_removals"`
	Commands         []CommandItem     `json:"commands"`
	// TmuxRenames is sent only to an atcd whose features name tmux_rename.
	TmuxRenames []TmuxRenameItem `json:"tmux_renames,omitempty"`
	// FileDeliveries is sent only to an atcd whose features name terminal_files.
	FileDeliveries []FileDeliveryItem `json:"file_deliveries,omitempty"`
}

// UnchangedState is the answer when the machine's revision is current.
func UnchangedState(rev int64) DesiredState { return DesiredState{Rev: rev, Unchanged: true} }

// MarshalJSON writes an unchanged answer as rev and unchanged only, and a full snapshot with every
// list present, empty ones as [].
func (d DesiredState) MarshalJSON() ([]byte, error) {
	if d.Unchanged {
		return json.Marshal(struct {
			Rev       int64 `json:"rev"`
			Unchanged bool  `json:"unchanged"`
		}{d.Rev, true})
	}
	type plain DesiredState
	d.Projects, d.Launches, d.Stops = nonNil(d.Projects), nonNil(d.Launches), nonNil(d.Stops)
	d.Messages, d.Relays, d.WorktreeRemovals = nonNil(d.Messages), nonNil(d.Relays), nonNil(d.WorktreeRemovals)
	d.Commands = nonNil(d.Commands)
	return json.Marshal(plain(d))
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Validate checks every item of a snapshot. The console validates what it sends, and atcd what it receives.
func (d DesiredState) Validate() error {
	if d.WorktreeRoot != nil && *d.WorktreeRoot != "" && (ValidDirectory(*d.WorktreeRoot) != nil || *d.WorktreeRoot == "/") {
		return errors.New("worktree_root is a clean absolute directory other than /, or empty for none")
	}
	if d.Rev < 0 {
		return errors.New("rev is not negative")
	}
	if d.Unchanged {
		return nil
	}
	if len(d.Messages) > MaxDesiredMessages {
		return fmt.Errorf("a snapshot holds at most %d messages", MaxDesiredMessages)
	}
	for i, p := range d.Projects {
		if err := p.Validate(); err != nil {
			return fmt.Errorf("project %d: %w", i, err)
		}
	}
	for i, l := range d.Launches {
		if err := l.Validate(); err != nil {
			return fmt.Errorf("launch %d: %w", i, err)
		}
	}
	for i, s := range d.Stops {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("stop %d: %w", i, err)
		}
	}
	for i, m := range d.Messages {
		if err := m.Validate(); err != nil {
			return fmt.Errorf("message %d: %w", i, err)
		}
	}
	for i, t := range d.Terminals {
		if err := t.Validate(); err != nil {
			return fmt.Errorf("terminal %d: %w", i, err)
		}
	}
	for i, t := range d.TerminalCloses {
		if err := t.Validate(); err != nil {
			return fmt.Errorf("terminal close %d: %w", i, err)
		}
	}
	for i, r := range d.Relays {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("relay %d: %w", i, err)
		}
	}
	for i, w := range d.WorktreeRemovals {
		if err := w.Validate(); err != nil {
			return fmt.Errorf("worktree removal %d: %w", i, err)
		}
	}
	for i, c := range d.Commands {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("command %d: %w", i, err)
		}
	}
	for i, t := range d.TmuxRenames {
		if err := t.Validate(); err != nil {
			return fmt.Errorf("tmux rename %d: %w", i, err)
		}
	}
	for i, f := range d.FileDeliveries {
		if err := f.Validate(); err != nil {
			return fmt.Errorf("file delivery %d: %w", i, err)
		}
	}
	return nil
}

// valid keeps the items that pass their own validation, and says why each of the others went.
func valid[T interface{ Validate() error }](items []T, name string, dropped *[]error) []T {
	kept := make([]T, 0, len(items))
	for i, item := range items {
		if err := item.Validate(); err != nil {
			*dropped = append(*dropped, fmt.Errorf("%s %d: %w", name, i, err))
			continue
		}
		kept = append(kept, item)
	}
	return kept
}

// Sanitize is what atcd applies to a snapshot it received: it keeps every item that passes validation and drops
// the rest, with one error per dropped item for its log. One malformed launch must not hold back the stops and
// messages beside it, and a snapshot with more than MaxDesiredMessages messages is cut to the oldest of them.
// An unchanged answer comes back as it is.
func (d DesiredState) Sanitize() (DesiredState, []error) {
	if d.Unchanged {
		return d, nil
	}
	var dropped []error
	if len(d.Messages) > MaxDesiredMessages {
		dropped = append(dropped, fmt.Errorf("a snapshot holds at most %d messages, and this one holds %d", MaxDesiredMessages, len(d.Messages)))
		d.Messages = d.Messages[:MaxDesiredMessages]
	}
	d.Projects = valid(d.Projects, "project", &dropped)
	d.Launches = valid(d.Launches, "launch", &dropped)
	d.Stops = valid(d.Stops, "stop", &dropped)
	d.Messages = valid(d.Messages, "message", &dropped)
	d.Terminals = valid(d.Terminals, "terminal", &dropped)
	d.TerminalCloses = valid(d.TerminalCloses, "terminal close", &dropped)
	d.Relays = valid(d.Relays, "relay", &dropped)
	d.WorktreeRemovals = valid(d.WorktreeRemovals, "worktree removal", &dropped)
	d.Commands = valid(d.Commands, "command", &dropped)
	if d.TmuxRenames != nil {
		d.TmuxRenames = valid(d.TmuxRenames, "tmux rename", &dropped)
	}
	if d.FileDeliveries != nil {
		d.FileDeliveries = valid(d.FileDeliveries, "file delivery", &dropped)
	}
	return d, dropped
}

// DesiredQuery returns the query string of GET /v1/machines/{id}/desired.
func DesiredQuery(since int64) string {
	return url.Values{"since": {strconv.FormatInt(since, 10)}}.Encode()
}

// ParseSince reads the since parameter of a desired-state read. An absent one is 0, which asks for a full snapshot.
func ParseSince(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	since, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || since < 0 {
		return 0, Invalid("since is a revision number")
	}
	return since, nil
}

// RelayPath returns the route a relay socket opens at.
func RelayPath(machineID, relayID string) string { return MachinePath(machineID, "relays", relayID) }

// WatchEvent is the data of one server-sent event on the watch stream: a hint, which carries no state.
type WatchEvent struct {
	Rev int64 `json:"rev"`
}

// WatchHint formats one revision hint as the server-sent event the watch stream carries.
func WatchHint(rev int64) []byte {
	data, _ := json.Marshal(WatchEvent{Rev: rev})
	return []byte("id: " + strconv.FormatInt(rev, 10) + "\nevent: revision\ndata: " + string(data) + "\n\n")
}

// WatchKeepaliveComment is what the console writes after WatchKeepalive of silence.
const WatchKeepaliveComment = ": keepalive\n\n"
