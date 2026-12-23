package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fetchTries is how many times the files of a message are fetched before the message is refused, the waits between
// the tries doubling from retryEvery.
const fetchTries = 5

// LocalFile is a file of a message as the recipient reads it: where atcd keeps it on this machine.
type LocalFile struct {
	Path      string
	MediaType string
	SizeBytes int64
}

// fetch brings the files of a message to this machine (messaging.md, "Attachments"): each into
// <attachments>/<message id>/<file name>, mode 0600 in directories of mode 0700, checked against its size and hash.
// A file that is there already and checks is kept, so a message tried again, or after a restart, fetches nothing
// twice.
func (d *Delivery) fetch(ctx context.Context, item protocol.MessageItem) ([]LocalFile, error) {
	if len(item.Attachments) == 0 {
		return nil, nil
	}
	host, ok := d.host.(daemon.AttachmentHost)
	if !ok {
		return nil, errors.New("this atcd cannot fetch the files of messages")
	}
	root := host.AttachmentsDir()
	dir := filepath.Join(root, item.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make the directory of the message's files: %w", err)
	}
	for _, p := range []string{root, dir} {
		if err := os.Chmod(p, 0o700); err != nil {
			return nil, err
		}
	}
	names := localNames(item.Attachments)
	out := make([]LocalFile, 0, len(item.Attachments))
	for i, a := range item.Attachments {
		path := filepath.Join(dir, names[i])
		if !matches(path, a) {
			if err := d.download(ctx, host, dir, path, a); err != nil {
				return nil, fmt.Errorf("%s: %w", a.Filename, err)
			}
		}
		out = append(out, LocalFile{Path: path, MediaType: a.MediaType, SizeBytes: a.SizeBytes})
	}
	return out, nil
}

// download fetches one file to a temporary name, checks it, and gives it its name.
func (d *Delivery) download(ctx context.Context, host daemon.AttachmentHost, dir, path string, a protocol.Attachment) error {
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
	if err := host.FetchAttachment(ctx, a.ID, io.MultiWriter(tmp, hash, counter)); err != nil {
		return err
	}
	if counter.n != a.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		return errors.New("the bytes fetched are not the file the message names: its size or its SHA-256 differs")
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

// localNames gives the files of a message the names they have on this machine: their own, with a number in front
// of a name that an earlier file of the message has.
func localNames(files []protocol.Attachment) []string {
	seen := map[string]bool{}
	out := make([]string, len(files))
	for i, a := range files {
		name := protocol.SanitizeFilename(a.Filename)
		for n := 2; seen[name]; n++ {
			name = strconv.Itoa(n) + "-" + protocol.SanitizeFilename(a.Filename)
		}
		seen[name] = true
		out[i] = name
	}
	return out
}

// pruneFiles deletes the directories of messages whose files are older than protocol.AttachmentRetention.
func (d *Delivery) pruneFiles(now time.Time) {
	host, ok := d.host.(daemon.AttachmentHost)
	if !ok {
		return
	}
	root := host.AttachmentsDir()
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
			d.log.Warn("the files of an old message could not be deleted", "message", e.Name(), "error", err)
		}
	}
}

// humanSize writes a size for a reader: bytes, KiB or MiB.
func humanSize(n int64) string {
	switch {
	case n < 1<<10:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KiB"
	}
	return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
}
