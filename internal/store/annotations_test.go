package store_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestAnnotationAnchorValidation(t *testing.T) {
	number := func(v int) *int { return &v }
	point := func(v float64) *float64 { return &v }
	quote := "Selected text"
	for _, tc := range []struct {
		name, media string
		n           store.Annotation
		valid       bool
	}{
		{"file", protocol.MediaPNG, store.Annotation{Anchor: "file", Text: "Note"}, true},
		{"image point", protocol.MediaPNG, store.Annotation{Anchor: "point", Text: "Note", X: point(0), Y: point(1)}, true},
		{"pdf page", protocol.MediaPDF, store.Annotation{Anchor: "page", Text: "Note", Page: number(2)}, true},
		{"pdf point", protocol.MediaPDF, store.Annotation{Anchor: "point", Text: "Note", Page: number(2), X: point(.2), Y: point(.3)}, true},
		{"quote", protocol.MediaMarkdown, store.Annotation{Anchor: "quote", Text: "Note", Quote: &quote}, true},
		{"line", "text/plain", store.Annotation{Anchor: "line", Text: "Note", Line: number(1)}, true},
		{"nan", protocol.MediaPNG, store.Annotation{Anchor: "point", Text: "Note", X: point(math.NaN()), Y: point(0)}, false},
		{"outside", protocol.MediaPNG, store.Annotation{Anchor: "point", Text: "Note", X: point(1.1), Y: point(0)}, false},
		{"missing y", protocol.MediaPNG, store.Annotation{Anchor: "point", Text: "Note", X: point(.1)}, false},
		{"wrong media", protocol.MediaPNG, store.Annotation{Anchor: "page", Text: "Note", Page: number(2)}, false},
		{"page zero", protocol.MediaPDF, store.Annotation{Anchor: "page", Text: "Note", Page: number(0)}, false},
		{"extra field", "text/plain", store.Annotation{Anchor: "file", Text: "Note", Line: number(1)}, false},
		{"empty", "text/plain", store.Annotation{Anchor: "file", Text: " "}, false},
		{"utf8", "text/plain", store.Annotation{Anchor: "file", Text: "\xff"}, false},
		{"control", "text/plain", store.Annotation{Anchor: "file", Text: "hello\x01"}, false},
		{"long", "text/plain", store.Annotation{Anchor: "file", Text: strings.Repeat("x", 2001)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := store.ValidateAnnotation(tc.n, tc.media)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v: %v", tc.valid, err)
			}
		})
	}
}

func TestAnnotationStoreRetentionAndAtomicSend(t *testing.T) {
	f := newFixture(t)
	rig := newRequestRig(t, f)
	upload := f.upload(t, store.FromSession, rig.worker.LaneID, "review.png", 100)
	request, err := f.CreateRequest(f.ctx, store.NewRequest{ID: f.NewID(), AskerLaneID: rig.worker.LaneID, AskerGeneration: 1, ProjectID: rig.p.ID, Kind: protocol.RequestDecision, Question: "Review?", Options: []string{"Yes", "No"}, ExpiresAt: f.ms() + time.Hour.Milliseconds(), Attachments: []string{upload.ID}})
	if err != nil {
		t.Fatal(err)
	}
	// A request need not have an inbox copy; sent notes reference a real delivery.
	message, _, err := f.CreateMessage(f.ctx, store.NewMessage{
		FromKind: store.FromOwner, FromID: owner, Address: protocol.AddressLane + rig.worker.LaneID,
		ToLaneID: rig.worker.LaneID, Kind: store.MsgAnswer, Body: "Owner answer", RequestID: request.Request.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := f.SaveAnnotation(f.ctx, store.Annotation{AttachmentID: upload.ID, Anchor: "file", Text: "Owner feedback"}, owner)
	if err != nil {
		t.Fatal(err)
	}
	n.Text = "Edited feedback"
	n, err = f.SaveAnnotation(f.ctx, n, owner)
	if err != nil {
		t.Fatal(err)
	}
	// The snapshot includes every anchor field: changing an anchor at the same clock tick invalidates it.
	old := n
	n.Text = "Another edit"
	if _, err = f.SaveAnnotation(f.ctx, n, owner); err != nil {
		t.Fatal(err)
	}
	err = f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SendAnnotations(ctx, []store.Annotation{old}, message.ID, owner)
	})
	if !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("stale send = %v", err)
	}
	listed, err := f.ListAnnotations(f.ctx, upload.ID)
	if err != nil || len(listed) != 1 || listed[0].State != "draft" {
		t.Fatalf("notes = %+v %v", listed, err)
	}
	// A downstream error rolls back sent state and audit events.
	rollback := errors.New("rollback")
	err = f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SendAnnotations(ctx, listed, message.ID, owner); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("rollback = %v", err)
	}
	listed, err = f.ListAnnotations(f.ctx, upload.ID)
	if err != nil || listed[0].State != "draft" {
		t.Fatalf("rollback notes = %+v %v", listed, err)
	}
	if err := f.SendAnnotations(f.ctx, listed, message.ID, owner); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteAnnotation(f.ctx, upload.ID, n.ID, owner); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("delete sent = %v", err)
	}
	events, err := f.EventsOfType(f.ctx, "annotation.sent", 0, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %+v %v", events, err)
	}
	if strings.Contains(string(events[0].Data), "feedback") {
		t.Fatal("note text leaked into audit")
	}
	lite := storetest.NewSQLite(t, store.WithClock(f.clock.Now))
	counts, err := store.Copy(f.ctx, f.Store, lite)
	if err != nil || counts["annotations"] != 1 {
		t.Fatalf("copy annotations: %v %v", counts, err)
	}
	copied, err := lite.ListAnnotations(f.ctx, upload.ID)
	if err != nil || len(copied) != 1 || copied[0].State != "sent" || copied[0].Text != listed[0].Text {
		t.Fatalf("copied annotations: %+v %v", copied, err)
	}
	f.clock.Advance(9 * 24 * time.Hour)
	if _, err := f.DeleteExpiredAttachments(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListAnnotations(f.ctx, upload.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired notes = %v", err)
	}
	if count, err := f.RawCount(f.ctx, "annotations", ""); err != nil || count != 0 {
		t.Fatalf("retained orphan annotations = %d %v", count, err)
	}
}
