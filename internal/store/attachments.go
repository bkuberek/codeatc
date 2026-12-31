package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Attachment lifetimes (messaging.md, "Attachments"): an upload waits AttachmentStagedFor for the send that names
// it, and a file of a message is kept AttachmentKeep after its upload.
const (
	AttachmentStagedFor = time.Hour
	AttachmentKeep      = 7 * 24 * time.Hour
	// MaxAttachmentsPerMessage is the most files one message carries.
	MaxAttachmentsPerMessage = 5
)

// Attachment is one row of attachments: what a file is. Its bytes are in the console's data directory under the ID.
type Attachment struct {
	ID             string  `db:"id"`
	SourcePath     *string `db:"source_path"`
	MessageID      *string `db:"message_id"` // nil while the upload waits for its send
	Filename       string  `db:"filename"`
	MediaType      string  `db:"media_type"`
	SizeBytes      int64   `db:"size_bytes"`
	SHA256         string  `db:"sha256"`
	UploadedByKind string  `db:"uploaded_by_kind"`
	UploadedByID   string  `db:"uploaded_by_id"`
	CreatedAt      int64   `db:"created_at"`
	ExpiresAt      int64   `db:"expires_at"`
	// RequestID is the owner request whose own file this is (owner-requests.md, "Files"), nil for none.
	RequestID *string `db:"request_id"`
	// DeliveryID is the file delivery from the terminal page this file belongs to (data-model.md, "File
	// deliveries"), nil for none.
	DeliveryID *string `db:"delivery_id"`
}

const attachmentCols = `id, message_id, filename, media_type, size_bytes, sha256, uploaded_by_kind, uploaded_by_id,
  created_at, expires_at, request_id, delivery_id, source_path`

// NewAttachment is an upload to store. The caller has written the bytes, sniffed the type and hashed them.
type NewAttachment struct {
	SourcePath     *string
	ID             string // generated when empty
	Filename       string
	MediaType      string
	SizeBytes      int64
	SHA256         string
	UploadedByKind string // session or owner
	UploadedByID   string // the lane, or the owner's login
}

// CreateAttachment stores an upload that no message names yet. It expires AttachmentStagedFor after now unless a
// send attaches it.
func (q *Queries) CreateAttachment(ctx context.Context, a NewAttachment) (Attachment, error) {
	if !sha256Pattern.MatchString(a.SHA256) {
		return Attachment{}, invalid("sha256 %q is not 64 lowercase hexadecimal digits", a.SHA256)
	}
	id := a.ID
	if id == "" {
		id = q.newID()
	}
	now := q.nowMs()
	out, err := writeOne[Attachment](ctx, q, `
INSERT INTO attachments (id, filename, media_type, size_bytes, sha256, uploaded_by_kind, uploaded_by_id, created_at, expires_at, source_path)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+attachmentCols,
		id, a.Filename, a.MediaType, a.SizeBytes, a.SHA256, a.UploadedByKind, a.UploadedByID, now, now+AttachmentStagedFor.Milliseconds(), a.SourcePath)
	if err != nil {
		return Attachment{}, fmt.Errorf("store: create attachment: %w", err)
	}
	return out, nil
}

// GetAttachment returns one attachment.
func (q *Queries) GetAttachment(ctx context.Context, id string) (Attachment, error) {
	return queryOne[Attachment](ctx, q.db, "SELECT "+attachmentCols+" FROM attachments WHERE id = $1", id)
}

// AttachToMessage gives a message the uploads that the IDs name, in their order, and keeps them AttachmentKeep
// after their upload. Each must be an upload of the same uploader that no message has and that has not expired;
// otherwise nothing changes and the error is ErrInvalid.
func (q *Queries) AttachToMessage(ctx context.Context, ids []string, uploaderKind, uploaderID, messageID string) ([]Attachment, error) {
	if len(ids) > MaxAttachmentsPerMessage {
		return nil, invalid("a message carries at most %d attachments", MaxAttachmentsPerMessage)
	}
	out := make([]Attachment, 0, len(ids))
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		now := q.nowMs()
		for _, id := range ids {
			a, err := queryOne[Attachment](ctx, q.db, "SELECT "+attachmentCols+" FROM attachments WHERE id = $1 FOR UPDATE", id)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("store: attach: %w", err)
			}
			if err != nil || a.MessageID != nil || a.RequestID != nil || a.DeliveryID != nil || a.UploadedByKind != uploaderKind || a.UploadedByID != uploaderID || a.ExpiresAt <= now {
				return invalid("attachment %s is no upload of this sender that waits for its message: upload the file again", id)
			}
			a, err = queryOne[Attachment](ctx, q.db, `UPDATE attachments SET message_id = $2, expires_at = created_at + $3
				WHERE id = $1 RETURNING `+attachmentCols, id, messageID, AttachmentKeep.Milliseconds())
			if err != nil {
				return fmt.Errorf("store: attach: %w", err)
			}
			out = append(out, a)
		}
		return nil
	})
	return out, err
}

// CopyAttachments gives another message rows of its own for the same files, with new IDs, for the recipients of
// a broadcast after the first: each row's file is its own, and goes with it.
func (q *Queries) CopyAttachments(ctx context.Context, from []Attachment, messageID string) ([]Attachment, error) {
	out := make([]Attachment, 0, len(from))
	for _, a := range from {
		c, err := writeOne[Attachment](ctx, q, `
INSERT INTO attachments (id, message_id, filename, media_type, size_bytes, sha256, uploaded_by_kind, uploaded_by_id, created_at, expires_at, source_path)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING `+attachmentCols,
			q.newID(), messageID, a.Filename, a.MediaType, a.SizeBytes, a.SHA256, a.UploadedByKind, a.UploadedByID, a.CreatedAt, a.ExpiresAt, a.SourcePath)
		if err != nil {
			return nil, fmt.Errorf("store: copy attachment: %w", err)
		}
		out = append(out, c)
	}
	return out, nil
}

// MessageAttachments returns the attachments of messages, by message, each message's in the order they were
// attached.
func (q *Queries) MessageAttachments(ctx context.Context, messageIDs []string) (map[string][]Attachment, error) {
	out := map[string][]Attachment{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	rows, err := queryAll[Attachment](ctx, q.db, "SELECT "+attachmentCols+
		" FROM attachments WHERE message_id = ANY($1::text[]) ORDER BY message_id, created_at, id", messageIDs)
	if err != nil {
		return nil, fmt.Errorf("store: message attachments: %w", err)
	}
	for _, a := range rows {
		out[*a.MessageID] = append(out[*a.MessageID], a)
	}
	return out, nil
}

// MachineAttachment returns an attachment of a message to a session of the machine, or of a file delivery to a
// session or a terminal of the machine, and ErrNotFound for any other: a machine fetches the files of its own
// sessions' messages and its own deliveries only.
func (q *Queries) MachineAttachment(ctx context.Context, id, machineID string) (Attachment, error) {
	return queryOne[Attachment](ctx, q.db, `
SELECT `+prefixed("a", attachmentCols)+` FROM attachments a
LEFT JOIN messages m ON m.id = a.message_id LEFT JOIN sessions s ON s.lane_id = m.to_lane_id
LEFT JOIN file_deliveries d ON d.id = a.delivery_id
WHERE a.id = $1 AND (s.machine_id = $2 OR d.machine_id = $2)`, id, machineID)
}

// DeleteExpiredAttachments deletes the attachments whose time is up (uploads that no send named within
// AttachmentStagedFor, and files AttachmentKeep after their upload), at most RetentionBatch, and returns their IDs
// so that the caller deletes their files.
func (q *Queries) DeleteExpiredAttachments(ctx context.Context) ([]string, error) {
	rows, err := writeAll[idRef](ctx, q, `
DELETE FROM attachments WHERE id IN (SELECT id FROM attachments WHERE expires_at <= $1 ORDER BY expires_at LIMIT $2)
RETURNING id`, q.nowMs(), RetentionBatch)
	if err != nil {
		return nil, fmt.Errorf("store: delete expired attachments: %w", err)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// ExistingAttachments says which of the IDs name an attachment row, for the sweep of files that no row has.
func (q *Queries) ExistingAttachments(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll[idRef](ctx, q.db, "SELECT id FROM attachments WHERE id = ANY($1::text[])", ids)
	if err != nil {
		return nil, fmt.Errorf("store: existing attachments: %w", err)
	}
	for _, r := range rows {
		out[r.ID] = true
	}
	return out, nil
}
