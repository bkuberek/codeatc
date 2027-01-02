package store

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Annotation is an owner's note on an attachment. Only drafts can change.
type Annotation struct {
	ID            string   `db:"id" json:"id"`
	AttachmentID  string   `db:"attachment_id" json:"attachment_id"`
	Anchor        string   `db:"anchor" json:"anchor"`
	X             *float64 `db:"x" json:"x,omitempty"`
	Y             *float64 `db:"y" json:"y,omitempty"`
	Page          *int     `db:"page" json:"page,omitempty"`
	Line          *int     `db:"line" json:"line,omitempty"`
	Quote         *string  `db:"quote" json:"quote,omitempty"`
	Text          string   `db:"text" json:"text"`
	State         string   `db:"state" json:"state"`
	CreatedAt     int64    `db:"created_at" json:"created_at"`
	UpdatedAt     int64    `db:"updated_at" json:"updated_at"`
	SentMessageID *string  `db:"sent_message_id" json:"sent_message_id,omitempty"`
}

const annotationCols = `id, attachment_id, anchor, x, y, page, line, quote, text, state, created_at, updated_at, sent_message_id`

// NoteAttachment excludes uploads and private agent conversations.
func (q *Queries) NoteAttachment(ctx context.Context, id string) (Attachment, error) {
	return queryOne[Attachment](ctx, q.db, `SELECT `+prefixed("a", attachmentCols)+` FROM attachments a
 LEFT JOIN messages m ON m.id=a.message_id
 WHERE a.id=$1 AND a.expires_at>$2 AND (a.request_id IS NOT NULL OR
 (m.from_kind='owner' OR (m.address='owner' AND m.from_kind='session')))`, id, q.nowMs())
}

// ValidateAnnotation checks the anchor against the file type and bounds owner text.
func ValidateAnnotation(n Annotation, media string) error {
	textOK := func(s string) bool {
		return utf8.ValidString(s) && len(s) <= 2000 && strings.TrimSpace(s) != "" && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' })
	}
	if !textOK(n.Text) {
		return invalid("note text must be 1 to 2000 UTF-8 bytes without control characters")
	}
	point := n.Anchor == "point"
	pdf := media == "application/pdf"
	if (n.X != nil) != point || (n.Y != nil) != point || (n.Page != nil) != (n.Anchor == "page" || point && pdf) || (n.Line != nil) != (n.Anchor == "line") || (n.Quote != nil) != (n.Anchor == "quote") {
		return invalid("note fields do not match its anchor")
	}
	switch n.Anchor {
	case "file":
	case "point":
		if !strings.HasPrefix(media, "image/") && !pdf && media != "text/html" {
			return invalid("point notes need an image, PDF or HTML file")
		}
		for _, v := range []float64{*n.X, *n.Y} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
				return invalid("note coordinates must be between 0 and 1")
			}
		}
	case "page":
		if !pdf {
			return invalid("page notes need a PDF")
		}
	case "line":
		if media != "text/plain" || *n.Line < 1 {
			return invalid("line notes need a positive line of plain text")
		}
	case "quote":
		if (media != "text/plain" && media != "text/markdown") || !textOK(*n.Quote) {
			return invalid("quote notes need 1 to 2000 bytes of markdown or plain text")
		}
	default:
		return invalid("unknown note anchor")
	}
	if n.Page != nil && *n.Page < 1 {
		return invalid("PDF pages start at 1")
	}
	return nil
}

// ListAnnotations returns notes in stable creation order.
func (q *Queries) ListAnnotations(ctx context.Context, attachment string) ([]Annotation, error) {
	if _, err := q.NoteAttachment(ctx, attachment); err != nil {
		return nil, err
	}
	out, err := queryAll[Annotation](ctx, q.db, `SELECT `+annotationCols+` FROM annotations WHERE attachment_id=$1 ORDER BY created_at,id`, attachment)
	if out == nil {
		out = []Annotation{}
	}
	return out, err
}

// SaveAnnotation creates a note, or replaces an existing draft under its attachment.
func (q *Queries) SaveAnnotation(ctx context.Context, n Annotation, owner string) (Annotation, error) {
	var out Annotation
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		a, err := q.NoteAttachment(ctx, n.AttachmentID)
		if err != nil {
			return err
		}
		if err := ValidateAnnotation(n, a.MediaType); err != nil {
			return err
		}
		typ := "annotation.created"
		now := q.nowMs()
		if n.ID == "" {
			out, err = writeOne[Annotation](ctx, q, `INSERT INTO annotations (id,attachment_id,anchor,x,y,page,line,quote,text,state,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'draft',$10,$10) RETURNING `+annotationCols, q.newID(), n.AttachmentID, n.Anchor, n.X, n.Y, n.Page, n.Line, n.Quote, n.Text, now)
		} else {
			old, e := queryOne[Annotation](ctx, q.db, `SELECT `+annotationCols+` FROM annotations WHERE id=$1 AND attachment_id=$2 FOR UPDATE`, n.ID, n.AttachmentID)
			if e != nil {
				return e
			}
			if old.State != "draft" {
				return invalid("sent notes are read-only")
			}
			typ = "annotation.updated"
			out, err = writeOne[Annotation](ctx, q, `UPDATE annotations SET anchor=$3,x=$4,y=$5,page=$6,line=$7,quote=$8,text=$9,updated_at=$10 WHERE id=$1 AND attachment_id=$2 RETURNING `+annotationCols, n.ID, n.AttachmentID, n.Anchor, n.X, n.Y, n.Page, n.Line, n.Quote, n.Text, now)
		}
		if err != nil {
			return fmt.Errorf("store: save annotation: %w", err)
		}
		return q.annotationEvent(ctx, out, owner, typ)
	})
	return out, err
}

// DeleteAnnotation deletes only an owner's draft.
func (q *Queries) DeleteAnnotation(ctx context.Context, attachment, id, owner string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if _, err := q.NoteAttachment(ctx, attachment); err != nil {
			return err
		}
		n, err := queryOne[Annotation](ctx, q.db, `SELECT `+annotationCols+` FROM annotations WHERE id=$1 AND attachment_id=$2 FOR UPDATE`, id, attachment)
		if err != nil {
			return err
		}
		if n.State != "draft" {
			return invalid("sent notes are read-only")
		}
		if _, err := q.db.Exec(ctx, `DELETE FROM annotations WHERE id=$1`, id); err != nil {
			return err
		}
		return q.annotationEvent(ctx, n, owner, "annotation.deleted")
	})
}

func (q *Queries) annotationEvent(ctx context.Context, n Annotation, owner, typ string) error {
	return q.emit(ctx, OwnerActor(owner), typ, Subject{SubjectConsole, ConsoleSubjectID}, map[string]any{"annotation_id": n.ID, "attachment_id": n.AttachmentID, "message_id": n.SentMessageID})
}

// SendAnnotations freezes exactly the drafts delivered by this owner's message.
func (q *Queries) SendAnnotations(ctx context.Context, notes []Annotation, message, owner string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		for _, n := range notes {
			current, err := queryOne[Annotation](ctx, q.db, "SELECT "+annotationCols+" FROM annotations WHERE id=$1 FOR UPDATE", n.ID)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(current, n) {
				return invalid("note changed while sending")
			}
			sent, err := writeOne[Annotation](ctx, q, `UPDATE annotations SET state='sent',sent_message_id=$2,updated_at=$3 WHERE id=$1 AND state='draft' AND updated_at=$4 AND text=$5 RETURNING `+annotationCols, n.ID, message, q.nowMs(), n.UpdatedAt, n.Text)
			if err != nil {
				return fmt.Errorf("store: note changed while sending: %w", err)
			}
			if err := q.annotationEvent(ctx, sent, owner, "annotation.sent"); err != nil {
				return err
			}
		}
		return nil
	})
}

// RequestAnnotationDrafts returns only the request's original attachment drafts.
func (q *Queries) RequestAnnotationDrafts(ctx context.Context, id string) ([]Annotation, error) {
	return queryAll[Annotation](ctx, q.db, `SELECT `+prefixed("n", annotationCols)+` FROM annotations n JOIN attachments a ON a.id=n.attachment_id WHERE a.request_id=$1 AND a.expires_at>$2 AND n.state='draft' ORDER BY n.created_at,n.id`, id, q.nowMs())
}

// ReplyAnnotationDrafts confines owner content to files shared with this one asker.
func (q *Queries) ReplyAnnotationDrafts(ctx context.Context, parent Message, lane string) ([]Annotation, error) {
	return queryAll[Annotation](ctx, q.db, `SELECT `+prefixed("n", annotationCols)+` FROM annotations n JOIN attachments a ON a.id=n.attachment_id JOIN messages m ON m.id=a.message_id
 WHERE m.thread_id=$1 AND a.request_id IS NULL AND m.request_id IS NULL AND a.expires_at>$2 AND n.state='draft'
 AND ((m.address='owner' AND m.from_kind='session' AND m.from_id=$3) OR (m.from_kind='owner' AND m.to_lane_id=$3)) ORDER BY n.created_at,n.id`, parent.ThreadID, q.nowMs(), lane)
}
