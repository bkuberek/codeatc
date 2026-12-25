package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// AttachmentHost is what the delivery needs of the daemon for the files of a message (messaging.md, "Attachments"):
// where to keep them, and the link to fetch them over. The daemon's host implements it; a delivery whose host does
// not refuses a message with files.
type AttachmentHost interface {
	// AttachmentsDir is the directory the files of messages are kept in, one directory per message.
	AttachmentsDir() string
	// UploadsDir is the directory the owner's files from the terminal page are kept in, one directory per delivery
	// (terminal.md, "Files from the browser"); the delivery's hourly upkeep prunes it with AttachmentsDir.
	UploadsDir() string
	// FetchAttachment writes the bytes of a file of a message to a session of this machine, or of a file delivery to
	// one of its sessions or terminals, at most protocol.MaxAttachmentBytes, over the session that is open with the
	// console.
	FileFetcher
}

var _ AttachmentHost = hostOf{}

// AttachmentsDir is the attachments directory of the state directory.
func (h hostOf) AttachmentsDir() string { return h.d.cfg.Paths.Attachments() }

// UploadsDir is the uploads directory of the state directory.
func (h hostOf) UploadsDir() string { return h.d.cfg.Paths.Uploads() }

// FetchAttachment fetches a file over the link, with the epoch of the session that is open now.
func (h hostOf) FetchAttachment(ctx context.Context, id string, w io.Writer) error {
	epoch := h.d.state.currentEpoch()
	if epoch == 0 {
		return errors.New("atcd has no session with the console yet")
	}
	return h.d.loop.link.DownloadAttachment(ctx, epoch, id, w, protocol.MaxAttachmentBytes)
}

// Attachments is the directory of the files of messages that atcd delivered, below the state directory.
func (p Paths) Attachments() string { return filepath.Join(p.Dir, "attachments") }

// Uploads is the directory of the files the owner sent from the terminal page, one directory per delivery
// (terminal.md, "Files from the browser").
func (p Paths) Uploads() string { return filepath.Join(p.Dir, "uploads") }

// attachment is a file a caller attached to a send, open and checked.
type attachment struct {
	file       *os.File
	name       string
	sourcePath string
}

// attachRules are the places and names this machine refuses to attach (messaging.md, "Attachment paths").
func (d *daemon) attachRules() attachpath.Rules {
	return attachpath.Rules{
		Home: d.cfg.Home, StateDir: d.cfg.Paths.Dir, AttachmentsDir: d.cfg.Paths.Attachments(), GOOS: runtime.GOOS,
	}
}

// openAttachments opens the files a send names and checks each against what may leave the machine
// (security.md, "Attachments"; attachpath.Rules.Open): at most protocol.MaxAttachments regular files the caller can
// read, of 1 byte to 10 MiB, of an allowed type by their content, and none of the places and names that hold
// credentials. A refusal says which file and why, and nothing has left the machine. The caller closes the files.
func (d *daemon) openAttachments(paths []string) ([]attachment, error) {
	if len(paths) > protocol.MaxAttachments {
		return nil, protocol.Invalid("a message carries at most %d attachments", protocol.MaxAttachments)
	}
	var out []attachment
	for _, path := range paths {
		a, err := d.openAttachment(path)
		if err != nil {
			closeAttachments(out)
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func closeAttachments(files []attachment) {
	for _, a := range files {
		_ = a.file.Close()
	}
}

// openAttachment opens one file of a send. A send may attach a file atcd delivered for a message.
func (d *daemon) openAttachment(path string) (attachment, error) {
	if !filepath.IsAbs(path) {
		return attachment{}, protocol.Invalid("attach a file by its absolute path: %s is relative", path)
	}
	opened, err := d.attachRules().Open(path, true)
	if err != nil {
		return attachment{}, err
	}
	return attachment{file: opened.File, name: opened.Name, sourcePath: protocol.AttachmentSourcePathForHeader(path)}, nil
}

// uploadAttachments sends the files of a send to the console, and answers their IDs.
func (d *daemon) uploadAttachments(ctx context.Context, epoch int64, from protocol.SendFrom, files []attachment) ([]string, error) {
	uploads := make([]link.Upload, 0, len(files))
	for _, a := range files {
		uploads = append(uploads, link.Upload{Name: a.name, Body: a.file, SourcePath: protocol.AttachmentSourcePathForHeader(a.sourcePath)})
	}
	return d.upload(ctx, epoch, from, uploads)
}

// upload sends files to the console as their sender, in one call, and answers the IDs it gave, in order.
func (d *daemon) upload(ctx context.Context, epoch int64, from protocol.SendFrom, uploads []link.Upload) ([]string, error) {
	got, err := d.loop.link.UploadAttachments(ctx, epoch, from, uploads)
	if err != nil {
		return nil, err
	}
	if len(got.Attachments) != len(uploads) {
		return nil, fmt.Errorf("the console kept %d of %d files", len(got.Attachments), len(uploads))
	}
	ids := make([]string, 0, len(got.Attachments))
	for _, a := range got.Attachments {
		ids = append(ids, a.ID)
	}
	return ids, nil
}
