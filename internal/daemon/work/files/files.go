// Package files is atcd's read-only reader of the files of a checkout (work.md, "The file reader"): the task files
// of a project's tracker, and the file browser's roots in browse mode (files.md, "Confinement"). It reads only below the checkout, through
// the attachment path check, without following a link at the last step, and within file and byte limits. It never
// writes.
package files

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// Limits of one read (work.md, "The file reader").
const (
	MaxFiles     = 1000
	MaxFileBytes = 256 << 10
	// MaxTableBytes is the limit of the one file of a table layout, which holds every item (a ledger of a thousand
	// rows is over a megabyte).
	MaxTableBytes = 4 << 20
	MaxReadBytes  = 8 << 20
)

// ErrTooManyFiles is a glob that matched more than MaxFiles files.
var ErrTooManyFiles = fmt.Errorf("more than %d files match", MaxFiles)

// ErrTooManyBytes is a read whose files hold more than MaxReadBytes, which the tracker reports as too_many_files.
var ErrTooManyBytes = fmt.Errorf("the files of a read hold more than %d MiB", MaxReadBytes>>20)

// ErrCheckout is a checkout that is no directory.
var ErrCheckout = errors.New("the checkout is not a directory")

// Entry is one file a glob matched and the checks let through, with what lstat said of it.
type Entry struct {
	// Rel is the path relative to the checkout, with / separators.
	Rel string
	// Real is the path with every link resolved, inside the checkout's real path.
	Real    string
	Size    int64
	ModTime time.Time
	limit   int64
}

// Refused is a match the checks refused, and why.
type Refused struct {
	Rel, Why string
}

// Reader reads below one checkout.
type Reader struct {
	root, realRoot string
	rules          attachpath.Rules
	budget         int64
}

// New returns a reader of the checkout at root, an absolute path, refusing what rules refuse. A root that is no
// directory is ErrCheckout.
func New(root string, rules attachpath.Rules) (*Reader, error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, ErrCheckout
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return nil, ErrCheckout
	}
	return &Reader{root: filepath.Clean(root), realRoot: resolved, rules: rules, budget: MaxReadBytes}, nil
}

// Reset gives the reader a new byte budget: one per read of the tracker.
func (r *Reader) Reset() { r.budget = MaxReadBytes }

// Glob expands a pattern relative to the checkout (filepath.Glob's syntax; no **), and checks each match: its real
// path is inside the checkout's, ends in .md, has no .git element, passes the attachment path check, and has a
// name the wire carries (protocol.ValidBrowsePath: no control character, valid UTF-8). It answers the matches that
// passed, sorted by path, and those it refused. Matches whose sizes add up to more than MaxReadBytes are
// ErrTooManyBytes, before anything is read, so the limit holds whatever a caller serves from a cache.
func (r *Reader) Glob(pattern string) ([]Entry, []Refused, error) {
	if filepath.IsAbs(pattern) || slices.Contains(strings.Split(filepath.ToSlash(pattern), "/"), "..") {
		return nil, nil, fmt.Errorf("%s is not relative to the checkout", pattern)
	}
	matches, err := filepath.Glob(filepath.Join(r.root, filepath.FromSlash(pattern)))
	if err != nil {
		return nil, nil, err
	}
	if len(matches) > MaxFiles {
		return nil, nil, ErrTooManyFiles
	}
	slices.Sort(matches)
	var entries []Entry
	var refused []Refused
	var total int64
	for _, m := range matches {
		entry, why := r.check(m, MaxFileBytes)
		if why != "" {
			refused = append(refused, Refused{Rel: r.rel(m), Why: why})
			continue
		}
		entries = append(entries, entry)
		total += entry.Size
	}
	if total > MaxReadBytes {
		return nil, nil, ErrTooManyBytes
	}
	return entries, refused, nil
}

func (r *Reader) rel(p string) string {
	rel, err := filepath.Rel(r.root, p)
	if err != nil {
		return filepath.Base(p)
	}
	return filepath.ToSlash(rel)
}

// check decides whether one match may be read, at most limit bytes.
func (r *Reader) check(p string, limit int64) (Entry, string) {
	rel := r.rel(p)
	if hasGit(rel) {
		return Entry{}, "it is under .git"
	}
	if len(rel) > protocol.MaxBrowsePath {
		return Entry{}, fmt.Sprintf("its path is longer than %d bytes", protocol.MaxBrowsePath)
	}
	if protocol.ValidBrowsePath(rel) != nil {
		return Entry{}, "its name holds a control character or is not UTF-8"
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return Entry{}, "it cannot be read"
	}
	inside, err := filepath.Rel(r.realRoot, resolved)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return Entry{}, "it leads out of the checkout"
	}
	if hasGit(filepath.ToSlash(inside)) {
		return Entry{}, "it is under .git"
	}
	if !strings.HasSuffix(resolved, ".md") || !strings.HasSuffix(p, ".md") {
		return Entry{}, "it is no .md file"
	}
	if _, err := r.rules.Check(p, false); err != nil {
		return Entry{}, "it is a place or a name that holds credentials"
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return Entry{}, "it cannot be read"
	}
	if !info.Mode().IsRegular() {
		return Entry{}, "it is not a regular file"
	}
	if info.Size() > limit {
		return Entry{}, fmt.Sprintf("it is larger than %d KiB", limit>>10)
	}
	return Entry{Rel: rel, Real: resolved, Size: info.Size(), ModTime: info.ModTime(), limit: limit}, ""
}

// hasGit says whether a relative path has a .git element, in any case: on macOS .GIT is the same directory.
func hasGit(rel string) bool {
	return slices.ContainsFunc(strings.Split(rel, "/"), protocol.IsGitName)
}

// Read reads one entry, without following a link at the last step and only when the open file is the one checked,
// within the read's byte budget.
func (r *Reader) Read(e Entry) ([]byte, error) {
	if e.Size > r.budget {
		return nil, ErrTooManyBytes
	}
	limit := e.limit
	if limit == 0 {
		limit = MaxFileBytes
	}
	data, _, err := attachpath.ReadRegular(e.Real, limit)
	if err != nil {
		return nil, err
	}
	r.budget -= int64(len(data))
	return data, nil
}

// File checks and reads the one file of a table layout, named relative to the checkout, at most MaxTableBytes.
func (r *Reader) File(rel string) (Entry, []byte, error) {
	if filepath.IsAbs(rel) || slices.Contains(strings.Split(filepath.ToSlash(rel), "/"), "..") {
		return Entry{}, nil, fmt.Errorf("%s is not relative to the checkout", rel)
	}
	p := filepath.Join(r.root, filepath.FromSlash(rel))
	if _, err := os.Lstat(p); err != nil {
		return Entry{}, nil, fs.ErrNotExist
	}
	entry, why := r.check(p, MaxTableBytes)
	if why != "" {
		return Entry{}, nil, fmt.Errorf("%s is refused: %s", rel, why)
	}
	data, err := r.Read(entry)
	return entry, data, err
}
