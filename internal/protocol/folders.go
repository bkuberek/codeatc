package protocol

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// Folder access and attach values (folders.md, "Data").
const (
	FolderAccessRead     = "read"
	FolderAccessWrite    = "write"
	AttachAlways         = "always"
	AttachOnRequest      = "on_request"
	MaxLaunchFolders     = 8
	MaxFolderName        = 200
	MaxFolderPurpose     = 64
	MaxFolderDescription = 2000
)

// Error codes of folders (folders.md).
const (
	// CodeFoldersUnsupported refuses a launch with folders to a machine whose atcd does not name the folders
	// feature.
	CodeFoldersUnsupported = "folders_unsupported"
	// CodeFolderWriteTaken refuses a second project write access to a path on a machine.
	CodeFolderWriteTaken = "folder_write_taken"
)

// rootSlug is the shape of a repository's or a folder's slug: one root of a project.
var rootSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidRootSlug says whether s is the slug of a repository or a folder.
func ValidRootSlug(s string) bool { return rootSlug.MatchString(s) }

// ValidFolderAccess and ValidFolderAttach check a folder's access and attach.
func ValidFolderAccess(s string) bool { return s == FolderAccessRead || s == FolderAccessWrite }

// ValidFolderAttach checks a folder's attach.
func ValidFolderAttach(s string) bool { return s == AttachAlways || s == AttachOnRequest }

// DefaultWorktreeRoot is the default location of new worktrees relative to a machine home.
const DefaultWorktreeRoot = "~/development/.worktrees"

// WorktreeRoot expands a configured root, or the default, against the machine home.
func WorktreeRoot(home string, configured ...string) string {
	root := DefaultWorktreeRoot
	if len(configured) > 0 && configured[0] != "" {
		root = configured[0]
	}
	if strings.HasPrefix(root, "~/") {
		if home == "" {
			return ""
		}
		return path.Join(home, strings.TrimPrefix(root, "~/"))
	}
	return root
}

// ValidateWorktreeRoot checks the clean absolute or home-relative root shape.
func ValidateWorktreeRoot(root string) error {
	if len(root) > 1024 {
		return errors.New("worktree root is longer than 1024 bytes")
	}
	absolute := root
	if strings.HasPrefix(root, "~/") {
		absolute = "/" + strings.TrimPrefix(root, "~/")
	}
	if err := ValidDirectory(absolute); err != nil {
		return err
	}
	if absolute == "/" {
		return errors.New("worktree root is not / or the home directory")
	}
	return nil
}

// RefusedFolderPlace is the rule of folders.md, "Paths", that a folder path breaks beyond its shape: a place no
// launch may name (RefusedPlace), or the worktree root or a path inside it. p is a clean absolute path and home the
// machine's home ("" when unknown, which leaves only the root's check). It returns the rule and whether p is refused.
func RefusedFolderPlace(p, home string, foldCase bool) (string, bool) {
	return RefusedFolderPlaceAtRoot(p, home, foldCase, WorktreeRoot(home))
}

// RefusedFolderPlaceAtRoot applies folder exclusions using the configured worktree root.
func RefusedFolderPlaceAtRoot(p, home string, foldCase bool, root string) (string, bool) {
	if rule, refused := RefusedPlace(p, home, foldCase); refused {
		return rule, true
	}
	if root == "" {
		return "", false
	}
	dir := path.Clean(p)
	if foldCase {
		root, dir = strings.ToLower(root), strings.ToLower(dir)
	}
	if Holds(root, dir) {
		return "the worktree root or a path inside it, which belongs to launches", true
	}
	return "", false
}

// CheckFolderPath checks a folder path the owner saves: its shape (400 invalid), then its place (403 forbidden,
// naming the rule).
func CheckFolderPath(p, home string, foldCase bool) error {
	if err := ValidDirectory(p); err != nil {
		return Invalid("a folder path: %s", strings.TrimPrefix(err.Error(), "directory "))
	}
	if rule, refused := RefusedFolderPlace(p, home, foldCase); refused {
		return NewError(CodeForbidden, "the folder path %s is %s, which no folder may be", p, rule)
	}
	return nil
}

// FolderPlace is one folder of a registry project with its path on this machine (folders.md, "Project
// resolution").
type FolderPlace struct {
	ID     string `json:"id"`
	Slug   string `json:"slug"`
	Path   string `json:"path"`
	Access string `json:"access"`
}

// Validate checks the folder's identity, path and access.
func (f FolderPlace) Validate() error {
	switch {
	case !ValidULID(f.ID) || !ValidRootSlug(f.Slug):
		return fmt.Errorf("folder %q needs a ULID id and a slug", f.Slug)
	case ValidDirectory(f.Path) != nil:
		return fmt.Errorf("folder %s: %w", f.Slug, ValidDirectory(f.Path))
	case !ValidFolderAccess(f.Access):
		return fmt.Errorf("folder %s: access is read or write", f.Slug)
	}
	return nil
}

// FolderRef is a folder a launch carries: its slug, its path on the target machine, and whether the session may
// write it (folders.md, "Launches").
type FolderRef struct {
	Slug  string `json:"slug"`
	Path  string `json:"path"`
	Write bool   `json:"write"`
}

// Validate checks the slug and the path's shape.
func (f FolderRef) Validate() error {
	if !ValidRootSlug(f.Slug) {
		return fmt.Errorf("folder slug %q is not a slug", f.Slug)
	}
	if err := ValidDirectory(f.Path); err != nil {
		return fmt.Errorf("folder %s: %w", f.Slug, err)
	}
	return nil
}

// validateLaunchFolders checks a launch item's folders: the working folder of a directory launch is its directory,
// and the others are at most MaxLaunchFolders, none twice and none the working folder.
func (l LaunchItem) validateLaunchFolders() error {
	if l.Folder != nil {
		if err := l.Folder.Validate(); err != nil {
			return err
		}
		if l.Mode != ModeDirectory || l.Directory != l.Folder.Path {
			return errors.New("a launch in a folder is a directory launch in the folder's path")
		}
	}
	if len(l.Folders) > MaxLaunchFolders {
		return fmt.Errorf("a launch carries at most %d folders", MaxLaunchFolders)
	}
	seen := map[string]bool{}
	if l.Folder != nil {
		seen[l.Folder.Slug] = true
	}
	for _, f := range l.Folders {
		if err := f.Validate(); err != nil {
			return err
		}
		if seen[f.Slug] {
			return fmt.Errorf("the folder %s is named twice", f.Slug)
		}
		seen[f.Slug] = true
	}
	return nil
}

// HasFolders says whether the launch carries a folder of either kind, which only an atcd with the folders feature
// applies.
func (l LaunchItem) HasFolders() bool { return l.Folder != nil || len(l.Folders) > 0 }

// FolderProbe names what a folder relay checks (folders.md, "Check").
type FolderProbe struct {
	Path string `json:"path"`
}

// Validate requires a clean absolute path.
func (f FolderProbe) Validate() error { return ValidDirectory(f.Path) }

// FrameFolderCheck is atcd's answer on a folder relay.
const FrameFolderCheck = "folder_check"

// FolderGit is what a folder that is a Git checkout's top level holds: its branch and its origin remote without
// credentials.
type FolderGit struct {
	Branch string `json:"branch"`
	Remote string `json:"remote"`
}

// FolderCheck is what atcd found at a folder's path (folders.md, "Check").
type FolderCheck struct {
	Type     string     `json:"type"`
	Path     string     `json:"path"`
	Exists   bool       `json:"exists"`
	Dir      bool       `json:"dir"`
	RealPath string     `json:"real_path"`
	Refused  string     `json:"refused"`
	Git      *FolderGit `json:"git,omitempty"`
}

// NewFolderCheck returns a folder_check frame for a path.
func NewFolderCheck(p string) FolderCheck { return FolderCheck{Type: FrameFolderCheck, Path: p} }

// FrameType implements Frame.
func (FolderCheck) FrameType() string { return FrameFolderCheck }

// Validate requires the path, and a real path for a path that exists.
func (f FolderCheck) Validate() error {
	switch {
	case !absolute(f.Path):
		return errors.New("a folder check names the folder's absolute path")
	case f.Exists && !absolute(f.RealPath):
		return errors.New("a folder that exists has an absolute real path")
	case len(f.Refused) > 300:
		return errors.New("refused is a short rule")
	}
	if f.Git != nil && (len(f.Git.Branch) > 256 || len(f.Git.Remote) > 1024) {
		return errors.New("a folder's branch or remote is too long")
	}
	return nil
}

// StripURLCredentials removes the user information of a remote URL (https://token@host/x is https://host/x), which
// may hold a token. A scp-like address (git@host:owner/repo) keeps its user, which is no secret.
func StripURLCredentials(remote string) string {
	if !strings.Contains(remote, "://") {
		return remote
	}
	u, err := url.Parse(remote)
	if err != nil {
		// A URL that does not parse may still hold a token before its @: drop everything up to it.
		scheme, rest, _ := strings.Cut(remote, "://")
		if at := strings.LastIndex(strings.SplitN(rest, "/", 2)[0], "@"); at >= 0 {
			return scheme + "://" + rest[at+1:]
		}
		return remote
	}
	u.User = nil
	return u.String()
}
