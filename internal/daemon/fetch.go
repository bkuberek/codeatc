package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The files the console hands this machine: the files of a message (messaging.md, "Attachments") and of the owner's
// file delivery from the terminal page (terminal.md, "Files from the browser"). Both are fetched the same way, into a
// directory of their own below the state directory, and deleted 7 days later.

// FileFetcher fetches the bytes of a file the console gave this machine, at most protocol.MaxAttachmentBytes, over
// the session that is open with the console. The daemon's hosts implement it.
type FileFetcher interface {
	FetchAttachment(ctx context.Context, id string, w io.Writer) error
}

// LocalFile is a fetched file as a reader on this machine finds it.
type LocalFile struct {
	Path      string
	MediaType string
	SizeBytes int64
}

// FetchFiles brings files into dir, a directory of root (one per message or delivery): each into dir/<file name>,
// mode 0600 in directories of mode 0700, checked against its size and SHA-256. A file that is there already and
// checks is kept, so a try again, or after a restart, fetches nothing twice. It answers the files in their order.
func FetchFiles(ctx context.Context, fetcher FileFetcher, root, dir string, files []protocol.Attachment) ([]LocalFile, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make the directory of the files: %w", err)
	}
	for _, p := range []string{root, dir} {
		if err := os.Chmod(p, 0o700); err != nil {
			return nil, err
		}
	}
	names := LocalNames(files)
	out := make([]LocalFile, 0, len(files))
	for i, a := range files {
		path := filepath.Join(dir, names[i])
		if !matches(path, a) {
			if err := download(ctx, fetcher, dir, path, a); err != nil {
				return nil, fmt.Errorf("%s: %w", a.Filename, err)
			}
		}
		out = append(out, LocalFile{Path: path, MediaType: a.MediaType, SizeBytes: a.SizeBytes})
	}
	return out, nil
}

// download fetches one file to a temporary name, checks it, and gives it its name.
func download(ctx context.Context, fetcher FileFetcher, dir, path string, a protocol.Attachment) error {
	tmp, err := os.CreateTemp(dir, ".fetch-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	hash := sha256.New()
	counter := &countWriter{}
	if err := fetcher.FetchAttachment(ctx, a.ID, io.MultiWriter(tmp, hash, counter)); err != nil {
		return err
	}
	if counter.n != a.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		return errors.New("the bytes fetched are not the file named: its size or its SHA-256 differs")
	}
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

type countWriter struct{ n int64 }

func (c *countWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// matches says whether the file at path is the attachment already.
func matches(path string, a protocol.Attachment) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != a.SizeBytes {
		return false
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return false
	}
	return hex.EncodeToString(hash.Sum(nil)) == a.SHA256
}

// LocalNames gives files the names they have on this machine: their own, with a number in front of a name that an
// earlier file of the same message or delivery has. Names compare ignoring case (protocol.FoldCase) on every OS: on
// macOS Notes.txt and notes.txt are one file, and a message gets the same names wherever it lands.
func LocalNames(files []protocol.Attachment) []string {
	seen := map[string]bool{}
	out := make([]string, len(files))
	for i, a := range files {
		name := protocol.SanitizeFilename(a.Filename)
		for n := 2; seen[protocol.FoldCase(name)]; n++ {
			name = strconv.Itoa(n) + "-" + protocol.SanitizeFilename(a.Filename)
		}
		seen[protocol.FoldCase(name)] = true
		out[i] = name
	}
	return out
}

// PruneFiles deletes the directories of root, each named by a ULID, whose files are older than
// protocol.AttachmentRetention.
func PruneFiles(root string, now time.Time, log *slog.Logger) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := now.Add(-protocol.AttachmentRetention)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() || !protocol.ValidULID(e.Name()) || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			log.Warn("old fetched files could not be deleted", "directory", e.Name(), "error", err)
		}
	}
}
