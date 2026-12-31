package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The file browser's limits (files.md, "The files relay").
const (
	// MaxListEntries is the most entries a listing holds.
	MaxListEntries = 2000
	// MaxBrowseFileBytes is the largest file the view reads, as an attachment.
	MaxBrowseFileBytes = MaxAttachmentBytes
	// FileChunkBytes is the most bytes of a file one file_chunk frame carries.
	FileChunkBytes = 512 << 10
	// MaxBrowsePath is the longest relative path.
	MaxBrowsePath = 1024
	// MaxListPrefix is the longest name prefix of a listing.
	MaxListPrefix = 255
	// MaxFilesRelays is how many files relays a machine holds at once.
	MaxFilesRelays = 4
	// MaxFilesInFlight is how many requests one files relay carries at once.
	MaxFilesInFlight = 2
	// MaxRoots is the most roots a roots_result names, worktrees included.
	MaxRoots = 500
)

// The frames of a files relay (files.md, "The files relay").
const (
	FrameRoots       = "roots"
	FrameRootsResult = "roots_result"
	FrameList        = "list"
	FrameListResult  = "list_result"
	FrameRead        = "read"
	FrameFileHead    = "file_head"
	FrameFileChunk   = "file_chunk"
)

// The error codes atcd answers a files request with (files.md, "The files relay"), besides not_found, invalid,
// too_large and busy.
const (
	FilesErrRootMissing = "root_missing"
	FilesErrOutsideRoot = "outside_root"
	FilesErrRefused     = "refused"
	FilesErrNotRegular  = "not_regular"
	FilesErrChanged     = "changed"
)

// CodeFilesUnsupported refuses the Files view of a machine whose atcd does not name the files feature.
const CodeFilesUnsupported = "files_unsupported"

// The kinds of a root and of a listing's entry.
const (
	RootRepository = "repository"
	RootFolder     = "folder"
	EntryDir       = "dir"
	EntryFile      = "file"
	EntryOther     = "other"
)

// MediaOctetStream is the type of a browsed file that is no attachment type and no text.
const MediaOctetStream = "application/octet-stream"

var worktreeName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ValidWorktreeName says whether s is Git's name of a worktree, as .git/worktrees holds it.
func ValidWorktreeName(s string) bool { return worktreeName.MatchString(s) && s != "." && s != ".." }

// ValidBrowsePath checks the shape of a path relative to a root (files.md, "Confinement"): empty for the root
// itself; otherwise at most 1,024 bytes, no control character, no empty, . or .. element, no leading or trailing
// slash, and no .git element in any case (.GIT is .git on a case-insensitive file system).
func ValidBrowsePath(p string) error {
	if p == "" {
		return nil
	}
	switch {
	case len(p) > MaxBrowsePath:
		return fmt.Errorf("a path is at most %d bytes", MaxBrowsePath)
	case !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl):
		return errors.New("a path holds no control character")
	case strings.HasPrefix(p, "/"):
		return errors.New("a path is relative to its root")
	}
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "":
			return errors.New("a path has no empty element and no leading or trailing slash")
		case ".", "..":
			return errors.New("a path has no . or .. element")
		}
		if IsGitName(part) {
			return errors.New("a path has no .git element, in any case")
		}
	}
	return nil
}

// validTarget checks a request's root, worktree and path.
func validTarget(root, worktree, p string) error {
	if !ValidRootSlug(root) {
		return errors.New("root is a repository's or a folder's slug")
	}
	if worktree != "" && !ValidWorktreeName(worktree) {
		return errors.New("worktree is a worktree's name")
	}
	return ValidBrowsePath(p)
}

// BrowseMediaType is the type of a browsed file from its first bytes and its name: an attachment type
// (MediaTypeOf), else text/plain for valid UTF-8 without a NUL byte, else application/octet-stream.
func BrowseMediaType(head []byte, name string) string {
	if media, ok := MediaTypeOf(head, name); ok {
		return media
	}
	if looksLikeText(head) {
		return MediaPlainText
	}
	return MediaOctetStream
}

// looksLikeText says whether the first bytes of a file are UTF-8 text: no NUL byte, and valid UTF-8 but for a rune
// the cut may have split at the end.
func looksLikeText(head []byte) bool {
	if bytes.IndexByte(head, 0) >= 0 {
		return false
	}
	for cut := 0; cut < utf8.UTFMax && cut <= len(head); cut++ {
		if utf8.Valid(head[:len(head)-cut]) {
			return true
		}
	}
	return false
}

// Roots asks atcd for the project's roots on its machine.
type Roots struct {
	Type  string `json:"type"`
	ReqID string `json:"req_id"`
}

// NewRoots returns a roots frame.
func NewRoots(reqID string) Roots { return Roots{Type: FrameRoots, ReqID: reqID} }

// FrameType implements Frame.
func (Roots) FrameType() string { return FrameRoots }

// Validate requires the request ID.
func (r Roots) Validate() error { return needReq(r.ReqID) }

func needReq(id string) error {
	if id == "" || len(id) > 64 {
		return errors.New("a request names its req_id")
	}
	return nil
}

// Worktree is one worktree of a checkout.
type Worktree struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Branch string `json:"branch,omitempty"`
}

// Root is one root of a project on a machine.
type Root struct {
	Slug      string     `json:"slug"`
	Kind      string     `json:"kind"`
	Path      string     `json:"path"`
	Exists    bool       `json:"exists"`
	Branch    string     `json:"branch,omitempty"`
	Worktrees []Worktree `json:"worktrees"`
}

// RootsResult answers roots.
type RootsResult struct {
	Type  string `json:"type"`
	ReqID string `json:"req_id"`
	Roots []Root `json:"roots"`
}

// NewRootsResult returns a roots_result frame.
func NewRootsResult(reqID string, roots []Root) RootsResult {
	for i := range roots {
		roots[i].Worktrees = nonNil(roots[i].Worktrees)
	}
	return RootsResult{Type: FrameRootsResult, ReqID: reqID, Roots: nonNil(roots)}
}

// FrameType implements Frame.
func (RootsResult) FrameType() string { return FrameRootsResult }

// Validate checks every root and worktree.
func (r RootsResult) Validate() error {
	if err := needReq(r.ReqID); err != nil {
		return err
	}
	n := 0
	for _, root := range r.Roots {
		n += 1 + len(root.Worktrees)
		if !ValidRootSlug(root.Slug) || (root.Kind != RootRepository && root.Kind != RootFolder) || !absolute(root.Path) {
			return errors.New("a root names its slug, its kind and its absolute path")
		}
		for _, w := range root.Worktrees {
			if !ValidWorktreeName(w.Name) || !absolute(w.Path) {
				return errors.New("a worktree names its name and its absolute path")
			}
		}
	}
	if n > MaxRoots {
		return fmt.Errorf("at most %d roots", MaxRoots)
	}
	return nil
}

// List asks for the entries of a directory below a root.
type List struct {
	Type     string `json:"type"`
	ReqID    string `json:"req_id"`
	Root     string `json:"root"`
	Worktree string `json:"worktree,omitempty"`
	Path     string `json:"path"`
	Prefix   string `json:"prefix,omitempty"`
}

// NewList returns a list frame.
func NewList(reqID, root, worktree, p, prefix string) List {
	return List{Type: FrameList, ReqID: reqID, Root: root, Worktree: worktree, Path: p, Prefix: prefix}
}

// FrameType implements Frame.
func (List) FrameType() string { return FrameList }

// Validate checks the target and the prefix.
func (l List) Validate() error {
	if err := needReq(l.ReqID); err != nil {
		return err
	}
	if len(l.Prefix) > MaxListPrefix || strings.ContainsAny(l.Prefix, "/\x00") || strings.ContainsFunc(l.Prefix, unicode.IsControl) {
		return errors.New("prefix is part of one name")
	}
	return validTarget(l.Root, l.Worktree, l.Path)
}

// Entry is one entry of a listing.
type Entry struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Size    int64  `json:"size,omitempty"`
	MtimeMs int64  `json:"mtime_ms,omitempty"`
	Link    bool   `json:"link,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// ListResult answers list.
type ListResult struct {
	Type    string  `json:"type"`
	ReqID   string  `json:"req_id"`
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
	More    int     `json:"more"`
}

// NewListResult returns a list_result frame.
func NewListResult(reqID, p string, entries []Entry, more int) ListResult {
	return ListResult{Type: FrameListResult, ReqID: reqID, Path: p, Entries: nonNil(entries), More: more}
}

// FrameType implements Frame.
func (ListResult) FrameType() string { return FrameListResult }

// Validate checks the entries.
func (l ListResult) Validate() error {
	if err := needReq(l.ReqID); err != nil {
		return err
	}
	if len(l.Entries) > MaxListEntries || l.More < 0 {
		return fmt.Errorf("a listing holds at most %d entries", MaxListEntries)
	}
	for _, e := range l.Entries {
		if e.Name == "" || strings.Contains(e.Name, "/") || (e.Kind != EntryDir && e.Kind != EntryFile && e.Kind != EntryOther) {
			return errors.New("an entry names itself and its kind")
		}
	}
	return ValidBrowsePath(l.Path)
}

// Read asks for a file below a root.
type Read struct {
	Type     string `json:"type"`
	ReqID    string `json:"req_id"`
	Root     string `json:"root"`
	Worktree string `json:"worktree,omitempty"`
	Path     string `json:"path"`
	Limit    int64  `json:"limit"`
}

// NewRead returns a read frame.
func NewRead(reqID, root, worktree, p string, limit int64) Read {
	return Read{Type: FrameRead, ReqID: reqID, Root: root, Worktree: worktree, Path: p, Limit: limit}
}

// FrameType implements Frame.
func (Read) FrameType() string { return FrameRead }

// Validate checks the target and the limit.
func (r Read) Validate() error {
	if err := needReq(r.ReqID); err != nil {
		return err
	}
	if r.Limit < 1 || r.Limit > MaxBrowseFileBytes {
		return fmt.Errorf("limit is from 1 to %d bytes", MaxBrowseFileBytes)
	}
	if r.Path == "" {
		return errors.New("a read names a file")
	}
	return validTarget(r.Root, r.Worktree, r.Path)
}

// FileHead starts the answer to a read.
type FileHead struct {
	Type    string `json:"type"`
	ReqID   string `json:"req_id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	MtimeMs int64  `json:"mtime_ms"`
	Media   string `json:"media"`
	SHA256  string `json:"sha256"`
}

// FrameType implements Frame.
func (FileHead) FrameType() string { return FrameFileHead }

// Validate checks the size, the type and the hash.
func (f FileHead) Validate() error {
	if err := needReq(f.ReqID); err != nil {
		return err
	}
	switch {
	case f.Name == "" || strings.Contains(f.Name, "/"):
		return errors.New("a file head names the file")
	case f.Size < 0 || f.Size > MaxBrowseFileBytes:
		return fmt.Errorf("size is at most %d bytes", MaxBrowseFileBytes)
	case f.Media == "":
		return errors.New("a file head names its media type")
	case len(f.SHA256) != 64:
		return errors.New("sha256 is 64 hexadecimal characters")
	}
	return nil
}

// FileChunk carries part of a file, base64 in JSON.
type FileChunk struct {
	Type  string `json:"type"`
	ReqID string `json:"req_id"`
	Seq   int    `json:"seq"`
	Data  []byte `json:"data"`
	Last  bool   `json:"last"`
}

// FrameType implements Frame.
func (FileChunk) FrameType() string { return FrameFileChunk }

// Validate checks the sequence and the size.
func (f FileChunk) Validate() error {
	if err := needReq(f.ReqID); err != nil {
		return err
	}
	if f.Seq < 0 || len(f.Data) > FileChunkBytes {
		return fmt.Errorf("a chunk holds at most %d bytes", FileChunkBytes)
	}
	return nil
}
