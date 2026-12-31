package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// FileDelivery is one row of file_deliveries (data-model.md, "File deliveries"): the owner's upload from the
// terminal page to a session's or a machine terminal's pane, whose paths atcd types.
type FileDelivery struct {
	ID          string  `db:"id" json:"id"`
	MachineID   string  `db:"machine_id" json:"machine_id"`
	Machine     string  `db:"machine" json:"machine"`
	LaneID      *string `db:"lane_id" json:"lane_id"`
	Generation  *int    `db:"generation" json:"generation"`
	TerminalID  *string `db:"terminal_id" json:"terminal_id"`
	State       string  `db:"state" json:"state"`
	Code        *string `db:"code" json:"code"`
	FileCount   int     `db:"file_count" json:"file_count"`
	TotalBytes  int64   `db:"total_bytes" json:"total_bytes"`
	RequestedBy string  `db:"requested_by" json:"requested_by"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	ExpiresAt   int64   `db:"expires_at" json:"expires_at"`
	SettledAt   *int64  `db:"settled_at" json:"settled_at"`
}

// FileDeliveryKeep is how long a delivery's row is kept, with its attachment rows.
const FileDeliveryKeep = AttachmentKeep

const fileDeliverySelect = `SELECT d.id, d.machine_id, m.name AS machine, d.lane_id, d.generation, d.terminal_id, d.state, d.code,
 d.file_count, d.total_bytes, d.requested_by, d.created_at, d.expires_at, d.settled_at
 FROM file_deliveries d JOIN machines m ON m.id = d.machine_id WHERE `

// NewFileDelivery is the owner's request: the pane of a session (LaneID with its Generation) or of a machine
// terminal (TerminalID), and the IDs of the owner's uploads, in order.
type NewFileDelivery struct {
	ID          string
	MachineID   string
	LaneID      string
	Generation  int
	TerminalID  string
	Attachments []string
	RequestedBy string // the owner's login
}

// GetFileDelivery returns one delivery.
func (q *Queries) GetFileDelivery(ctx context.Context, id string) (FileDelivery, error) {
	return queryOne[FileDelivery](ctx, q.db, fileDeliverySelect+"d.id = $1", id)
}

// CreateFileDelivery stores a pending delivery, claims its uploads and writes terminal.files_requested, raising the
// machine's revision, in one transaction under the machine's lock. The same ID again answers the stored row and
// false when its target and files are the same, and delivery_id_conflict otherwise. A machine whose atcd lacks
// terminal_files is terminal_files_unsupported; an ID that is not an upload of the owner waiting for its use is
// invalid.
func (q *Queries) CreateFileDelivery(ctx context.Context, n NewFileDelivery) (FileDelivery, bool, error) {
	if !protocol.ValidULID(n.ID) {
		return FileDelivery{}, false, invalid("a file delivery's id is a ULID")
	}
	if len(n.Attachments) < 1 || len(n.Attachments) > protocol.MaxAttachments {
		return FileDelivery{}, false, invalid("a file delivery carries 1 to %d files", protocol.MaxAttachments)
	}
	if (n.LaneID == "") == (n.TerminalID == "") {
		return FileDelivery{}, false, invalid("a file delivery is to a session or to a terminal")
	}
	var out FileDelivery
	var created bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		m, err := q.lockLiveMachine(ctx, n.MachineID)
		if errors.Is(err, ErrMachineRevoked) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if old, err := q.GetFileDelivery(ctx, n.ID); err == nil {
			same, err := q.sameDelivery(ctx, old, n)
			if err != nil {
				return err
			}
			if !same {
				return protocol.NewError(protocol.CodeDeliveryIDConflict, "this delivery ID names another delivery: make a new one")
			}
			out = old
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if !protocol.HasFeature(protocol.ManifestFeatures(m.Manifest), protocol.FeatureTerminalFiles) {
			return protocol.NewError(protocol.CodeTerminalFilesUnsupported, "this machine's atcd cannot take files from the terminal page: upgrade it")
		}
		files, err := q.waitingUploads(ctx, n.Attachments, n.RequestedBy)
		if err != nil {
			return err
		}
		var total int64
		for _, a := range files {
			total += a.SizeBytes
		}
		now := q.nowMs()
		var generation *int
		if n.LaneID != "" {
			generation = &n.Generation
		}
		if _, err := q.db.Exec(ctx, `INSERT INTO file_deliveries (id, machine_id, lane_id, generation, terminal_id, state, file_count,
 total_bytes, requested_by, created_at, expires_at) VALUES ($1, $2, $3, $4, $5, 'pending', $6, $7, $8, $9, $10)`,
			n.ID, n.MachineID, nullString(n.LaneID), generation, nullString(n.TerminalID), len(files), total, n.RequestedBy,
			now, now+protocol.FileDeliveryExpiry.Milliseconds()); err != nil {
			return fmt.Errorf("store: create file delivery: %w", err)
		}
		if _, err := q.db.Exec(ctx, `UPDATE attachments SET delivery_id = $1, expires_at = created_at + $3 WHERE id = ANY($2::text[])`,
			n.ID, n.Attachments, AttachmentKeep.Milliseconds()); err != nil {
			return fmt.Errorf("store: claim file delivery's files: %w", err)
		}
		subject := Subject{SubjectSession, n.LaneID}
		if n.TerminalID != "" {
			subject = Subject{SubjectTerminal, n.TerminalID}
		}
		if err := q.emit(ctx, OwnerActor(n.RequestedBy), protocol.EventTerminalFilesRequested, subject, protocol.TerminalFilesRequested{
			DeliveryID: n.ID, MachineID: n.MachineID, LaneID: n.LaneID, Generation: n.Generation, TerminalID: n.TerminalID,
			FileCount: len(files), TotalBytes: total,
		}); err != nil {
			return err
		}
		if _, err := q.bumpDesiredRev(ctx, n.MachineID); err != nil {
			return err
		}
		created = true
		out, err = q.GetFileDelivery(ctx, n.ID)
		return err
	})
	return out, created, err
}

// waitingUploads reads the uploads a delivery names, each locked: uploads of the owner that no message, request or
// delivery has claimed and that have not expired, each named once.
func (q *Queries) waitingUploads(ctx context.Context, ids []string, owner string) ([]Attachment, error) {
	now := q.nowMs()
	out := make([]Attachment, 0, len(ids))
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return nil, invalid("attachment %s is named twice", id)
		}
		a, err := queryOne[Attachment](ctx, q.db, "SELECT "+attachmentCols+" FROM attachments WHERE id = $1 FOR UPDATE", id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("store: file delivery's files: %w", err)
		}
		if err != nil || a.MessageID != nil || a.RequestID != nil || a.DeliveryID != nil || a.UploadedByKind != FromOwner ||
			a.UploadedByID != owner || a.ExpiresAt <= now {
			return nil, invalid("attachment %s is no upload of the owner that waits to be used: upload the file again", id)
		}
		out = append(out, a)
	}
	return out, nil
}

// sameDelivery says whether a stored delivery is the one a repeated request asks for: the same pane and files.
func (q *Queries) sameDelivery(ctx context.Context, d FileDelivery, n NewFileDelivery) (bool, error) {
	if d.MachineID != n.MachineID || deref(d.LaneID) != n.LaneID || deref(d.TerminalID) != n.TerminalID {
		return false, nil
	}
	files, err := q.deliveryFiles(ctx, d.ID)
	if err != nil {
		return false, err
	}
	ids := make([]string, 0, len(files))
	for _, a := range files {
		ids = append(ids, a.ID)
	}
	want := slices.Clone(n.Attachments)
	slices.Sort(ids)
	slices.Sort(want)
	return slices.Equal(ids, want), nil
}

// deliveryFiles returns a delivery's attachments in the order they were uploaded.
func (q *Queries) deliveryFiles(ctx context.Context, id string) ([]Attachment, error) {
	return queryAll[Attachment](ctx, q.db, "SELECT "+attachmentCols+" FROM attachments WHERE delivery_id = $1 ORDER BY created_at, id", id)
}

// deliveryPane is a pending delivery with the pane of its live session or open terminal, as desired state names it.
type deliveryPane struct {
	ID             string  `db:"id"`
	LaneID         *string `db:"lane_id"`
	TerminalID     *string `db:"terminal_id"`
	ExpiresAt      int64   `db:"expires_at"`
	Generation     *int    `db:"session_generation"`
	TmuxSocket     *string `db:"tmux_socket"`
	TmuxConsole    *bool   `db:"tmux_console"`
	TmuxTarget     *string `db:"tmux_target"`
	OpenTerminal   *string `db:"open_terminal"`
	TerminalTarget *string `db:"terminal_target"`
}

// DesiredFileDeliveries adds the machine's pending deliveries that have not expired to a snapshot, with the pane of
// their live session or open terminal and their files. A delivery whose pane is gone is left out, and expires.
func (q *Queries) DesiredFileDeliveries(ctx context.Context, machine string, d *protocol.DesiredState) error {
	rows, err := queryAll[deliveryPane](ctx, q.db, `
SELECT d.id, d.lane_id, d.terminal_id, d.expires_at, s.generation AS session_generation, s.tmux_socket, s.tmux_console,
       s.tmux_target, t.id AS open_terminal, t.tmux_target AS terminal_target
FROM file_deliveries d
LEFT JOIN sessions s ON s.lane_id = d.lane_id AND s.state <> 'ended'
LEFT JOIN terminals t ON t.id = d.terminal_id AND t.state = 'open'
WHERE d.machine_id = $1 AND d.state = 'pending' AND d.expires_at > $2
ORDER BY d.created_at, d.id`, machine, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: desired file deliveries: %w", err)
	}
	for _, r := range rows {
		item := protocol.FileDeliveryItem{DeliveryID: r.ID, ExpiresAt: r.ExpiresAt}
		switch {
		case r.OpenTerminal != nil:
			// atcd finds a terminal by its @lab_terminal on the console's server, as a relay does.
			item.TerminalID, item.TmuxConsole, item.TmuxSocket, item.TmuxTarget = *r.OpenTerminal, true, "codeatc", deref(r.TerminalTarget)
		case r.LaneID != nil && r.Generation != nil:
			item.LaneID, item.Generation = *r.LaneID, *r.Generation
			item.TmuxSocket, item.TmuxConsole, item.TmuxTarget = deref(r.TmuxSocket), r.TmuxConsole != nil && *r.TmuxConsole, deref(r.TmuxTarget)
		default:
			continue
		}
		files, err := q.deliveryFiles(ctx, r.ID)
		if err != nil {
			return err
		}
		for _, a := range files {
			item.Files = append(item.Files, protocol.Attachment{ID: a.ID, Filename: a.Filename, MediaType: a.MediaType, SizeBytes: a.SizeBytes, SHA256: a.SHA256})
		}
		if item.Validate() != nil {
			continue
		}
		d.FileDeliveries = append(d.FileDeliveries, item)
	}
	return nil
}

// ApplyFileDeliveryFact settles a pending delivery of the machine on terminal.files_delivered or
// terminal.files_failed, inside the upload's transaction, and raises the machine's revision. The event's lane, or
// else its terminal, must be the delivery's; a delivery settled before changes nothing.
func (q *Queries) ApplyFileDeliveryFact(ctx context.Context, machine, laneID string, fact protocol.FileDeliveryEvent) error {
	id, terminal := fact.DeliveryRef()
	d, err := q.GetFileDelivery(ctx, id)
	if err != nil {
		return err
	}
	if d.MachineID != machine || deref(d.LaneID) != laneID || deref(d.TerminalID) != terminal {
		return ErrNotFound
	}
	if d.State != protocol.DeliveryPending {
		return nil
	}
	state, code := protocol.DeliveryDelivered, (*string)(nil)
	if failed, ok := fact.(*protocol.TerminalFilesFailed); ok {
		state, code = protocol.DeliveryFailed, &failed.Code
	}
	if _, err := q.exec(ctx, "UPDATE file_deliveries SET state = $2, code = $3, settled_at = $4 WHERE id = $1 AND state = 'pending'",
		id, state, code, q.nowMs()); err != nil {
		return fmt.Errorf("store: settle file delivery: %w", err)
	}
	_, err = q.bumpDesiredRev(ctx, machine)
	return err
}
