package files

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The browse mode of the reader (files.md, "Confinement"): the file browser of release F2 lists directories and
// reads files of any type below a root, within the limit of the call, by the same checks as the task files: the
// real path inside the root's, no .git element, and the attachment path check on the path as given and its real
// path. It never writes.

// BrowseError is a refusal of the browse mode, with the code of the files relay (protocol.FilesErr*, not_found,
// invalid, too_large).
type BrowseError struct {
	Code    string
	Message string
}

func (e *BrowseError) Error() string { return e.Code + ": " + e.Message }

func browseErr(code, format string, args ...any) *BrowseError {
	return &BrowseError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Root says what the reader's root is: the path it was given and its real path.
func (r *Reader) Root() (given, resolved string) { return r.root, r.realRoot }

// resolve checks a path relative to the root and answers the path joined to the root and its real path.
func (r *Reader) resolve(rel string) (string, string, error) {
	if err := protocol.ValidBrowsePath(rel); err != nil {
		return "", "", browseErr(protocol.CodeInvalid, "%s", err.Error())
	}
	joined := r.root
	if rel != "" {
		joined = filepath.Join(r.root, filepath.FromSlash(rel))
	}
	if _, err := os.Lstat(joined); err != nil {
		return "", "", browseErr(protocol.CodeNotFound, "nothing is at %s", show(rel))
	}
	realPath, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", "", browseErr(protocol.CodeNotFound, "%s leads to nothing", show(rel))
	}
	inside, ok := below(r.realRoot, realPath)
	if !ok {
		return "", "", browseErr(protocol.FilesErrOutsideRoot, "%s leads out of the root", show(rel))
	}
	if hasGit(filepath.ToSlash(inside)) {
		return "", "", browseErr(protocol.FilesErrRefused, "%s is under .git, which the browser never shows", show(rel))
	}
	for _, p := range []string{joined, realPath} {
		if rule, ok := r.rules.NameRule(filepath.Base(p)); ok && p != r.root && p != r.realRoot {
			return "", "", browseErr(protocol.FilesErrRefused, "%s is never shown: it is a file named %s", show(rel), rule)
		}
		if why := r.rules.Refusal(p); why != "" {
			return "", "", browseErr(protocol.FilesErrRefused, "%s is never shown: %s", show(rel), why)
		}
	}
	return joined, realPath, nil
}

// show names a relative path in a message, the root itself included.
func show(rel string) string {
	if rel == "" {
		return "the root"
	}
	return rel
}

// below answers the path of realPath relative to root when realPath is root or lies below it.
func below(root, realPath string) (string, bool) {
	rel, err := filepath.Rel(root, realPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

// List lists a directory below the root: directories first, then files, by name, at most protocol.MaxListEntries,
// and how many more there were. prefix keeps the names that start with it, ignoring case. .git is never listed; a
// name the attachment check refuses is listed with its rule and nothing else; a link has the kind of its target when
// that lies inside the root, and is refused otherwise. It opens no file.
func (r *Reader) List(rel, prefix string) ([]protocol.Entry, int, error) {
	_, realPath, err := r.resolve(rel)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return nil, 0, browseErr(protocol.CodeNotFound, "nothing is at %s", show(rel))
	}
	if !info.IsDir() {
		return nil, 0, browseErr(protocol.CodeInvalid, "%s is not a directory", show(rel))
	}
	dirents, err := os.ReadDir(realPath)
	if err != nil {
		return nil, 0, browseErr(protocol.CodeInvalid, "%s cannot be listed: %s", show(rel), attachpath.Reason(err))
	}
	prefix = strings.ToLower(prefix)
	kept := dirents[:0]
	for _, d := range dirents {
		if protocol.IsGitName(d.Name()) || (prefix != "" && !strings.HasPrefix(strings.ToLower(d.Name()), prefix)) {
			continue
		}
		kept = append(kept, d)
	}
	slices.SortStableFunc(kept, func(a, b fs.DirEntry) int {
		if da, db := a.IsDir(), b.IsDir(); da != db {
			if da {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name(), b.Name())
	})
	more := 0
	if len(kept) > protocol.MaxListEntries {
		more = len(kept) - protocol.MaxListEntries
		kept = kept[:protocol.MaxListEntries]
	}
	entries := make([]protocol.Entry, 0, len(kept))
	for _, d := range kept {
		entries = append(entries, r.entry(realPath, d))
	}
	return entries, more, nil
}

// entry describes one directory entry, lstat-ing it and, for a link, its target.
func (r *Reader) entry(dir string, d fs.DirEntry) protocol.Entry {
	e := protocol.Entry{Name: d.Name(), Kind: protocol.EntryFile}
	if d.IsDir() {
		e.Kind = protocol.EntryDir
	}
	if rule, ok := r.rules.NameRule(d.Name()); ok {
		e.Refused = "a file named " + rule + " is never shown"
		return e
	}
	p := filepath.Join(dir, d.Name())
	info, err := os.Lstat(p)
	if err != nil {
		e.Kind, e.Refused = protocol.EntryOther, "it cannot be read"
		return e
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		e.Link = true
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			e.Kind, e.Refused = protocol.EntryOther, "it leads to nothing"
			return e
		}
		inside, ok := below(r.realRoot, target)
		if !ok {
			e.Kind, e.Refused = protocol.EntryOther, "it leads out of the root"
			return e
		}
		if hasGit(filepath.ToSlash(inside)) || r.rules.Refusal(target) != "" {
			e.Kind, e.Refused = protocol.EntryOther, "it leads to a place that is never shown"
			return e
		}
		if info, err = os.Stat(target); err != nil {
			e.Kind, e.Refused = protocol.EntryOther, "it cannot be read"
			return e
		}
	} else if why := r.rules.Refusal(p); why != "" {
		e.Refused = why
		return e
	}
	switch {
	case info.IsDir():
		e.Kind = protocol.EntryDir
	case info.Mode().IsRegular():
		e.Kind, e.Size = protocol.EntryFile, info.Size()
	default:
		e.Kind = protocol.EntryOther
	}
	e.MtimeMs = info.ModTime().UnixMilli()
	return e
}

// Open reads a file below the root, at most limit bytes: its checks (resolve), then attachpath.ReadRegular on its
// real path, which opens it with O_NOFOLLOW and requires the device and inode it checked. It answers the bytes and
// the file's information.
func (r *Reader) Open(rel string, limit int64) ([]byte, os.FileInfo, error) {
	if rel == "" {
		return nil, nil, browseErr(protocol.CodeInvalid, "a read names a file")
	}
	_, realPath, err := r.resolve(rel)
	if err != nil {
		return nil, nil, err
	}
	data, info, err := attachpath.ReadRegular(realPath, limit)
	switch {
	case err == nil:
		return data, info, nil
	case errors.Is(err, attachpath.ErrNotRegular):
		if st, serr := os.Stat(realPath); serr == nil && st.IsDir() {
			return nil, nil, browseErr(protocol.CodeInvalid, "%s is a directory", rel)
		}
		return nil, nil, browseErr(protocol.FilesErrNotRegular, "%s is not a regular file", rel)
	case errors.Is(err, attachpath.ErrTooLarge):
		return nil, nil, browseErr(protocol.CodeTooLarge, "%s is larger than %s", rel, sizeText(limit))
	case errors.Is(err, attachpath.ErrChanged):
		return nil, nil, browseErr(protocol.FilesErrChanged, "%s changed while it was read", rel)
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, browseErr(protocol.CodeNotFound, "nothing is at %s", rel)
	}
	return nil, nil, browseErr(protocol.CodeInvalid, "%s cannot be read: %s", rel, attachpath.Reason(err))
}

// sizeText says a size in MiB, KiB or bytes.
func sizeText(n int64) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<10 && n%(1<<10) == 0:
		return fmt.Sprintf("%d KiB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}
