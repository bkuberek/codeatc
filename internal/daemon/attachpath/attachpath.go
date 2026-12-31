// Package attachpath is the one check of the files a session may attach (messaging.md, "Attachment paths";
// security.md, "Attachments"; owner-requests.md, "Files"): `atc send --attach`, `atc_send`'s attachments and
// `atc_ask`'s files all pass through it. It refuses the places and names that hold credentials, then opens a
// regular file safely and checks that the file it opened is the file it checked.
//
// The rules are against a mistake, not a boundary against an agent, which the trust model rules out.
package attachpath

import (
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Rules are what a machine refuses: its home directory, atcd's own state, and whether its file system compares
// names ignoring case.
type Rules struct {
	// Home is the home directory whose credential directories are refused. Empty leaves only the root and the
	// state directory to refuse.
	Home string
	// StateDir is atcd's configured state directory, refused as well as ~/.local/state/atcd.
	StateDir string
	// AttachmentsDir is where atcd keeps the files of the messages it delivered, below StateDir. A send may
	// attach a file from it; nothing else may.
	AttachmentsDir string
	// GOOS names the operating system: "darwin" compares names and places ignoring case.
	GOOS string
}

// File is a snapshot of one file: its bytes as they were when they were read, with their type and hash.
type File struct {
	// Name is the file's name as the console will keep it.
	Name string
	// Media is the type the content has (protocol.MediaTypeOf).
	Media string
	Data  []byte
	// SHA256 is the hash of Data.
	SHA256 [sha256.Size]byte
}

// Opened is a file that passed the check, open for reading at its start. The caller closes it.
type Opened struct {
	File  *os.File
	Name  string
	Media string
	Size  int64
}

// afterCheck runs between the check of a file and its lstat, and beforeOpen between the lstat and the open, for the
// tests that swap the file or a directory above it there.
var afterCheck, beforeOpen func(target string)

// Check decides whether a path may be attached, and answers its real path (every symbolic link resolved). given is
// an absolute path. It refuses with 403 forbidden, naming the path and the rule, when the path as given or its real
// path is inside a refused directory or has a secret-looking name; allowDelivered lets a send attach a file atcd
// itself delivered. A path that does not exist is 400 invalid.
func (r Rules) Check(given string, allowDelivered bool) (string, error) {
	if !filepath.IsAbs(given) {
		return "", protocol.Invalid("%s is relative: name a file by its absolute path", given)
	}
	target, err := filepath.EvalSymlinks(given)
	if err != nil {
		return "", protocol.Invalid("%s cannot be read: %s", given, Reason(err))
	}
	for _, p := range []string{filepath.Clean(given), target} {
		if why := r.refusal(p, allowDelivered); why != "" {
			return "", protocol.NewError(protocol.CodeForbidden, "%s is not attached: %s", given, why)
		}
	}
	return target, nil
}

// secretName says whether a file name looks like a secret, and names the rule it breaks, for the refusal's message.
func secretName(name string, fold bool) (string, bool) {
	if fold {
		name = protocol.FoldCase(name)
	}
	switch {
	case name == ".env" || strings.HasPrefix(name, ".env."):
		return ".env and .env.*", true
	case strings.HasSuffix(name, ".key"):
		return "*.key", true
	case strings.HasSuffix(name, ".pem"):
		return "*.pem", true
	case name == "auth.json":
		return "auth.json", true
	case name == ".credentials.json":
		return ".credentials.json", true
	case strings.HasPrefix(name, "id_"):
		return "id_*", true
	}
	return "", false
}

// NameRule says whether a file name looks like a secret, by the rules of the machine's operating system, and names
// the rule it breaks: the file browser lists such a name and never opens it (files.md, "Confinement").
func (r Rules) NameRule(name string) (string, bool) {
	return secretName(name, protocol.FoldsCase(r.GOOS))
}

// Refusal says why a path may never be read, or "" when it may: a secret-looking name, a place that holds
// credentials, or atcd's state directory. The file browser asks it of the path as given and of its real path.
func (r Rules) Refusal(p string) string { return r.refusal(filepath.Clean(p), false) }

// refusal says why one path may not be attached, or "" when it may.
func (r Rules) refusal(p string, allowDelivered bool) string {
	fold := protocol.FoldsCase(r.GOOS)
	if rule, ok := secretName(filepath.Base(p), fold); ok {
		return "a file named " + rule + " is never attached"
	}
	// The exception for a send: a file atcd delivered. It lifts the refusal of atcd's state directory and nothing
	// else.
	delivered := allowDelivered && r.inDelivered(p, fold)
	for _, home := range r.homes() {
		rule, ok := protocol.RefusedPlace(filepath.ToSlash(p), filepath.ToSlash(home), fold)
		lifted := delivered && within(p, filepath.Join(home, defaultStateDir), fold)
		if ok && !lifted {
			return "it is in " + rule
		}
	}
	for _, state := range r.states() {
		if within(p, state, fold) && !delivered {
			return stateRefusal
		}
	}
	return ""
}

// defaultStateDir is atcd's state directory below the home, one of protocol.RefusedDirectories.
const defaultStateDir = ".local/state/atcd"

// stateRefusal is the reason a file in atcd's state directory is refused.
const stateRefusal = "it is in atcd's state directory, which holds its credential"

// inDelivered says whether p is a file atcd delivered: <attachments>/<message id>/<name>, and nothing deeper or
// shallower. The attachments directory must be a directory of its own, not a link: links on the way to it are
// resolved, its own never.
func (r Rules) inDelivered(p string, fold bool) bool {
	message := filepath.Dir(p)
	if !protocol.ValidULID(filepath.Base(message)) {
		return false
	}
	for _, dir := range r.attachmentsDirs() {
		if sameSpelling(filepath.Dir(message), dir, fold) {
			return true
		}
	}
	return false
}

// attachmentsDirs are the forms of the attachments directory, as configured and with the links of its parents
// resolved, when it is a directory and not a link; none otherwise.
func (r Rules) attachmentsDirs() []string {
	if r.AttachmentsDir == "" {
		return nil
	}
	if info, err := os.Lstat(r.AttachmentsDir); err != nil || !info.IsDir() {
		return nil
	}
	return resolved(r.AttachmentsDir)
}

// sameSpelling says whether two clean paths are spelled the same, ignoring case with fold.
func sameSpelling(a, b string, fold bool) bool {
	if fold {
		return protocol.FoldCase(a) == protocol.FoldCase(b)
	}
	return a == b
}

// homes are the forms of the home directory a path may be below: as configured, and with its links resolved.
func (r Rules) homes() []string { return resolved(r.Home) }

// states are the forms of atcd's state directory.
func (r Rules) states() []string { return resolved(r.StateDir) }

// resolved is a directory as given and, when it differs, with its symbolic links resolved, so that a path below
// either form is below it.
func resolved(dir string) []string {
	if dir == "" {
		return nil
	}
	dir = filepath.Clean(dir)
	out := []string{dir}
	if target, err := filepath.EvalSymlinks(dir); err == nil && target != dir {
		out = append(out, target)
	}
	return out
}

// within says whether path is dir or below it.
func within(path, dir string, fold bool) bool {
	if dir == "" {
		return false
	}
	if fold {
		path, dir = protocol.FoldCase(path), protocol.FoldCase(dir)
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Open checks a path (Check), then opens its real path for reading, in the order of owner-requests.md, "Files":
// lstat the real path (a regular file of 1 byte to 10 MiB), open it without following a link, fstat the open file
// and require the device and inode of the lstat, then sniff the type from the first bytes. The file comes back
// open at its start.
func (r Rules) Open(given string, allowDelivered bool) (*Opened, error) {
	target, err := r.Check(given, allowDelivered)
	if err != nil {
		return nil, err
	}
	if afterCheck != nil {
		afterCheck(target)
	}
	before, err := os.Lstat(target)
	switch {
	case err != nil:
		return nil, protocol.Invalid("%s cannot be read: %s", given, Reason(err))
	case !before.Mode().IsRegular():
		return nil, protocol.Invalid("%s is not a regular file", given)
	case before.Size() == 0:
		return nil, protocol.Invalid("%s is empty", given)
	case before.Size() > protocol.MaxAttachmentBytes:
		return nil, tooLarge(given)
	}
	if beforeOpen != nil {
		beforeOpen(target)
	}
	f, steps, err := openNoLinks(target)
	switch {
	case errors.Is(err, errLinked):
		return nil, protocol.Invalid("%s: the file changed while it was read", given)
	case err != nil:
		return nil, protocol.Invalid("%s cannot be read: %s", given, Reason(err))
	}
	fail := func(e *protocol.Error) (*Opened, error) {
		_ = f.Close()
		return nil, e
	}
	if why := r.placeRefusal(steps, allowDelivered); why != "" {
		return fail(protocol.NewError(protocol.CodeForbidden, "%s is not attached: %s", given, why))
	}
	after, err := f.Stat()
	switch {
	case err != nil:
		return fail(protocol.Invalid("%s cannot be read: %s", given, Reason(err)))
	case !os.SameFile(before, after):
		return fail(protocol.Invalid("%s: the file changed while it was read", given))
	case !after.Mode().IsRegular():
		return fail(protocol.Invalid("%s is not a regular file", given))
	case after.Size() == 0:
		return fail(protocol.Invalid("%s is empty", given))
	case after.Size() > protocol.MaxAttachmentBytes:
		return fail(tooLarge(given))
	}
	name := protocol.SanitizeFilename(filepath.Base(given))
	head := make([]byte, 512)
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return fail(protocol.Invalid("%s cannot be read: %s", given, Reason(err)))
	}
	media, ok := protocol.MediaTypeOf(head[:n], name)
	if !ok {
		return fail(protocol.Invalid("%s is not %s", given, protocol.AttachmentTypesText))
	}
	return &Opened{File: f, Name: name, Media: media, Size: after.Size()}, nil
}

func tooLarge(given string) *protocol.Error {
	return protocol.NewError(protocol.CodeTooLarge, "%s is larger than %d MiB", given, protocol.MaxAttachmentBytes>>20)
}

// Snapshot is Open, then the whole file read into memory once, with its SHA-256: what a request attaches, so that
// the reader sees exactly what was asked about whatever happens to the file afterwards. atcd keeps no copy.
func (r Rules) Snapshot(given string, allowDelivered bool) (File, error) {
	opened, err := r.Open(given, allowDelivered)
	if err != nil {
		return File{}, err
	}
	defer opened.File.Close()
	data, err := io.ReadAll(io.LimitReader(opened.File, protocol.MaxAttachmentBytes+1))
	switch {
	case err != nil:
		return File{}, protocol.Invalid("%s cannot be read: %s", given, Reason(err))
	case len(data) > protocol.MaxAttachmentBytes:
		return File{}, tooLarge(given)
	case len(data) == 0:
		return File{}, protocol.Invalid("%s is empty", given)
	}
	// The type is the content's: the bytes read now, which are the ones that are kept.
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	media, ok := protocol.MediaTypeOf(head, opened.Name)
	if !ok {
		return File{}, protocol.Invalid("%s is not %s", given, protocol.AttachmentTypesText)
	}
	return File{Name: opened.Name, Media: media, Data: data, SHA256: sha256.Sum256(data)}, nil
}

// Reason is the reason of a file error without the path, which a refusal names already.
func Reason(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "it does not exist"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return err.Error()
}

// ErrNotRegular, ErrTooLarge and ErrChanged are why ReadRegular refuses a file.
var (
	ErrNotRegular = errors.New("not a regular file")
	ErrTooLarge   = errors.New("larger than the limit")
	ErrChanged    = errors.New("the file changed while it was read")
)

// ReadRegular reads a real path (every link resolved, as Check answers it) the way Open does, for a reader with its
// own size limit, such as the task files of a project (work.md, "The file reader"): lstat it (a regular file of at
// most max bytes; an empty one is read), open it without following a link, require the device and inode of the
// lstat from the open file, and read it whole. It answers the bytes and the file's information.
func ReadRegular(target string, limit int64) ([]byte, os.FileInfo, error) {
	before, err := os.Lstat(target)
	switch {
	case err != nil:
		return nil, nil, err
	case !before.Mode().IsRegular():
		return nil, nil, ErrNotRegular
	case before.Size() > limit:
		return nil, nil, ErrTooLarge
	}
	if beforeOpen != nil {
		beforeOpen(target)
	}
	f, _, err := openNoLinks(target)
	switch {
	case errors.Is(err, errLinked):
		return nil, nil, ErrChanged
	case err != nil:
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	after, err := f.Stat()
	switch {
	case err != nil:
		return nil, nil, err
	case !os.SameFile(before, after):
		return nil, nil, ErrChanged
	case !after.Mode().IsRegular():
		return nil, nil, ErrNotRegular
	case after.Size() > limit:
		return nil, nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, ErrTooLarge
	}
	return data, after, nil
}
