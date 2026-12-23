package delivery

import (
	"context"
	"errors"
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
type LocalFile = daemon.LocalFile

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
	return daemon.FetchFiles(ctx, host, root, filepath.Join(root, item.ID), item.Attachments)
}

// pruneFiles deletes the directories of messages, and of the owner's file deliveries, whose files are older than
// protocol.AttachmentRetention: the hourly upkeep of both (terminal.md, "Files from the browser").
func (d *Delivery) pruneFiles(now time.Time) {
	host, ok := d.host.(daemon.AttachmentHost)
	if !ok {
		return
	}
	daemon.PruneFiles(host.AttachmentsDir(), now, d.log)
	daemon.PruneFiles(host.UploadsDir(), now, d.log)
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
