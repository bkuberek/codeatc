package requests_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestOwnerAttachmentNoteDrafts(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"review.txt": []byte("hello\n")})
	a := ask("Review?")
	a.Attachments = []string{up[0].ID}
	if _, err := tm.m.ask(tm.m.from(tm.worker), a); err != nil {
		t.Fatal(err)
	}
	path := protocol.PathOwnerAttachments + "/" + up[0].ID + "/notes"
	got := r.owner.send(http.MethodPost, path, map[string]any{"anchor": "file", "text": "Change the heading"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("create note = %d %s", got.StatusCode, got.Body)
	}
	var made struct{ Note struct{ ID string } }
	got.json(t, &made)
	if made.Note.ID == "" {
		t.Fatal("note has no ID")
	}
	var listed struct {
		Notes []struct{ Text, State string }
	}
	r.owner.get(path).json(t, &listed)
	if len(listed.Notes) != 1 || listed.Notes[0].Text != "Change the heading" || listed.Notes[0].State != "draft" {
		t.Fatalf("drafts = %+v", listed)
	}
	got = r.owner.send(http.MethodPut, path+"/"+made.Note.ID, map[string]any{"anchor": "line", "line": 1, "text": "Use a title"})
	if got.StatusCode != http.StatusOK {
		t.Fatalf("update note = %d %s", got.StatusCode, got.Body)
	}
	got = r.owner.send(http.MethodDelete, path+"/"+made.Note.ID, nil)
	if got.StatusCode != http.StatusNoContent {
		t.Fatalf("delete note = %d %s", got.StatusCode, got.Body)
	}
}

func TestOwnerAnswerCarriesNotesOnlyToAsker(t *testing.T) {
	for _, inbox := range []bool{false, true} {
		t.Run(fmt.Sprintf("inbox=%t", inbox), func(t *testing.T) {
			ownerAnswerCarriesNotesOnlyToAsker(t, inbox)
		})
	}
}

func ownerAnswerCarriesNotesOnlyToAsker(t *testing.T, inbox bool) {
	t.Helper()
	r := newRig(t)
	r.approvalsInInbox(inbox)
	tm := newTeam(r)
	up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"review.txt": []byte("hello\n")})
	a := ask("Review?")
	a.Attachments = []string{up[0].ID}
	asked, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tm.m.escalate(tm.m.from(tm.coordinator), asked.RequestID, "Owner review"); err != nil {
		t.Fatal(err)
	}
	if ids, _, _ := r.inboxOf(t); !inbox && len(ids) != 0 {
		t.Fatalf("unexpected inbox copies: %v", ids)
	}
	path := protocol.PathOwnerAttachments + "/" + up[0].ID + "/notes"
	got := r.owner.send(http.MethodPost, path, map[string]any{"anchor": "file", "text": "Use a heading"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", got.StatusCode, got.Body)
	}
	var note struct{ Note struct{ ID string } }
	got.json(t, &note)
	got = r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]any{"include_notes": true, "option": "SQLite", "comment": "Looks good"})
	if got.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}
	answer := r.sent(asked.RequestID, tm.worker.LaneID, "[answer ")
	if !strings.Contains(answer.Body, "1 notes; 1 shown here, all in notes.md:") || !strings.Contains(answer.Body, "review.txt, whole file: Use a heading") {
		t.Fatalf("answer lacks notes: %q", answer.Body)
	}
	coordinator := r.sent(asked.RequestID, tm.coordinator.LaneID, "[answer ")
	if strings.Contains(coordinator.Body, "heading") {
		t.Fatal("notes leaked to coordinator")
	}
	files, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID, coordinator.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(files[answer.ID]) != 1 || files[answer.ID][0].Filename != "notes.md" || len(files[coordinator.ID]) != 0 {
		t.Fatalf("files = %+v", files)
	}
	var body bytes.Buffer
	if err := tm.m.client.DownloadAttachment(r.ctx(), tm.m.epoch, files[answer.ID][0].ID, &body, protocol.MaxAttachmentBytes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body.String(), "Use a heading") {
		t.Fatalf("notes.md = %q", body.String())
	}
	var listed struct {
		Notes []struct {
			State         string
			SentMessageID string `json:"sent_message_id"`
		}
	}
	r.owner.get(path).json(t, &listed)
	if len(listed.Notes) != 1 || listed.Notes[0].State != "sent" || listed.Notes[0].SentMessageID != answer.ID {
		t.Fatalf("notes = %+v", listed)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		got = r.owner.send(method, path+"/"+note.Note.ID, map[string]any{"anchor": "file", "text": "Changed"})
		if got.StatusCode != http.StatusBadRequest {
			t.Fatalf("sent note %s = %d", method, got.StatusCode)
		}
	}
}

func TestOwnerAnswerWithFivePinnedImagesKeepsAllNotes(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	image := image.NewRGBA(image.Rect(0, 0, 64, 64))
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image); err != nil {
		t.Fatal(err)
	}
	names := []string{"a.png", "b.png", "c.png", "d.png", "e.png"}
	a := ask("Review these?")
	var paths []string
	for _, name := range names {
		up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{name: pngData.Bytes()})
		a.Attachments = append(a.Attachments, up[0].ID)
		paths = append(paths, protocol.PathOwnerAttachments+"/"+up[0].ID+"/notes")
	}
	asked, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range paths {
		got := r.owner.send(http.MethodPost, path, map[string]any{"anchor": "point", "x": 0.5, "y": 0.5, "text": fmt.Sprintf("Note %d", i+1)})
		if got.StatusCode != http.StatusCreated {
			t.Fatalf("pin = %d %s", got.StatusCode, got.Body)
		}
		r.clock.Advance(time.Millisecond)
	}
	got := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]any{"include_notes": true, "option": "SQLite"})
	if got.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}
	answer := r.sent(asked.RequestID, tm.worker.LaneID, "[answer ")
	attached, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID})
	if err != nil {
		t.Fatal(err)
	}
	files := attached[answer.ID]
	if len(files) != 5 {
		t.Fatalf("files = %+v", files)
	}
	seen := map[string]bool{}
	for _, file := range files {
		seen[file.Filename] = true
		var body bytes.Buffer
		if err := tm.m.client.DownloadAttachment(r.ctx(), tm.m.epoch, file.ID, &body, protocol.MaxAttachmentBytes); err != nil {
			t.Fatal(err)
		}
		if file.Filename == "notes.md" {
			text := body.String()
			if !strings.Contains(text, "e.png, pinned at 0.5000, 0.5000: Note 5") || !strings.HasSuffix(text, "Images not attached as annotated copies: e.png (attachment slots full).\n") {
				t.Fatalf("notes.md = %q", text)
			}
		} else {
			img, err := jpeg.Decode(bytes.NewReader(body.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			red, green, _, _ := img.At(23, 31).RGBA()
			if red < green*2 {
				t.Fatal("annotated JPEG lacks pin")
			}
		}
	}
	for _, name := range []string{"notes.md", "a-annotated.jpg", "b-annotated.jpg", "c-annotated.jpg", "d-annotated.jpg"} {
		if !seen[name] {
			t.Fatalf("missing %s: %v", name, seen)
		}
	}
}

func TestOwnerAnswerWithHEICAndPDFNotes(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"photo.heic": []byte("\x00\x00\x00\x18ftypheic0000"), "report.pdf": []byte("%PDF-1.4\nplaceholder\n")})
	a := ask("Review?")
	for _, file := range up {
		a.Attachments = append(a.Attachments, file.ID)
	}
	asked, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range up {
		note := map[string]any{"anchor": "point", "x": 0.25, "y": 0.75, "text": "Move this label"}
		if file.MediaType == protocol.MediaPDF {
			note = map[string]any{"anchor": "page", "page": 2, "text": "Page needs a heading"}
		}
		got := r.owner.send(http.MethodPost, protocol.PathOwnerAttachments+"/"+file.ID+"/notes", note)
		if got.StatusCode != http.StatusCreated {
			t.Fatalf("note = %d %s", got.StatusCode, got.Body)
		}
	}
	got := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]any{"include_notes": true, "option": "SQLite"})
	if got.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}
	answer := r.sent(asked.RequestID, tm.worker.LaneID, "[answer ")
	attached, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID})
	if err != nil || len(attached[answer.ID]) != 1 {
		t.Fatalf("files = %+v %v", attached, err)
	}
	var raw bytes.Buffer
	if err := tm.m.client.DownloadAttachment(r.ctx(), tm.m.epoch, attached[answer.ID][0].ID, &raw, protocol.MaxAttachmentBytes); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"photo.heic, pinned at 0.2500, 0.7500", "report.pdf, page 2", "photo.heic (HEIC: text-only notes)"} {
		if !strings.Contains(raw.String(), want) {
			t.Fatalf("notes.md lacks %q: %q", want, raw.String())
		}
	}
}

func TestOwnerAnswerRendersWebPAndKeepsLongNotesInFile(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	// A 64x64 white WebP generated for this test, independent of provider files.
	webp, err := base64.StdEncoding.DecodeString("UklGRjoAAABXRUJQVlA4IC4AAACQAwCdASpAAEAAPpFIoEwlpCMiIggAsBIJaQAAEDdTUAV4hbkAAP74TQAAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"review.webp": webp})
	a := ask("Review?")
	a.Attachments = []string{up[0].ID}
	asked, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil {
		t.Fatal(err)
	}
	path := protocol.PathOwnerAttachments + "/" + up[0].ID + "/notes"
	for i := range 6 {
		body := map[string]any{"anchor": "point", "x": 0.5, "y": 0.5, "text": fmt.Sprintf("Note %d: ", i) + strings.Repeat("x", 1900)}
		got := r.owner.send(http.MethodPost, path, body)
		if got.StatusCode != http.StatusCreated {
			t.Fatalf("note = %d %s", got.StatusCode, got.Body)
		}
	}
	got := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]any{"include_notes": true, "option": "SQLite"})
	if got.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}
	answer := r.sent(asked.RequestID, tm.worker.LaneID, "[answer ")
	if len(answer.Body) > protocol.MaxMessageBody {
		t.Fatalf("body has %d bytes", len(answer.Body))
	}
	files, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(files[answer.ID]) != 2 {
		t.Fatalf("files = %+v", files)
	}
	for _, file := range files[answer.ID] {
		var raw bytes.Buffer
		if err := tm.m.client.DownloadAttachment(r.ctx(), tm.m.epoch, file.ID, &raw, protocol.MaxAttachmentBytes); err != nil {
			t.Fatal(err)
		}
		switch file.Filename {
		case "notes.md":
			for i := range 6 {
				if !strings.Contains(raw.String(), fmt.Sprintf("Note %d:", i)) {
					t.Fatalf("notes.md lost note %d", i)
				}
			}
		case "review-annotated.jpg":
			if _, err := jpeg.Decode(&raw); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unexpected file %s", file.Filename)
		}
	}
}

func TestOwnerNoteValidationAndAttachmentScope(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"a.txt": []byte("Selected text\n"), "b.txt": []byte("Other\n")})
	a := ask("Review?")
	for _, file := range up {
		a.Attachments = append(a.Attachments, file.ID)
	}
	if _, err := tm.m.ask(tm.m.from(tm.worker), a); err != nil {
		t.Fatal(err)
	}
	path := protocol.PathOwnerAttachments + "/" + up[0].ID + "/notes"
	for _, in := range []map[string]any{
		{"anchor": "file", "text": ""},
		{"anchor": "file", "text": strings.Repeat("x", 2001)},
		{"anchor": "point", "x": 1.1, "y": 0.2, "text": "Invalid"},
		{"anchor": "file", "line": 1, "text": "Invalid"},
		{"anchor": "page", "page": 2, "text": "Not a PDF"},
	} {
		got := r.owner.send(http.MethodPost, path, in)
		if got.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid note = %d %s", got.StatusCode, got.Body)
		}
	}
	got := r.owner.send(http.MethodPost, path, map[string]any{"anchor": "quote", "quote": "Selected text", "text": "Check token=abcdefghijklmnop0123"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("quote = %d %s", got.StatusCode, got.Body)
	}
	var made struct{ Note struct{ ID, Text string } }
	got.json(t, &made)
	if strings.Contains(made.Note.Text, "abcdefghijklmnop0123") {
		t.Fatal("note credential was not redacted")
	}
	other := protocol.PathOwnerAttachments + "/" + up[1].ID + "/notes/" + made.Note.ID
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		got = r.owner.send(method, other, map[string]any{"anchor": "file", "text": "Wrong attachment"})
		if got.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-attachment %s = %d %s", method, got.StatusCode, got.Body)
		}
	}
}

func TestOwnerAnswerLeavesNotesDraftWithoutFlag(t *testing.T) {
	for _, explicitFalse := range []bool{false, true} {
		t.Run(fmt.Sprint(explicitFalse), func(t *testing.T) {
			r := newRig(t)
			tm := newTeam(r)
			up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"review.txt": []byte("Review\n")})
			a := ask("Review?")
			a.Attachments = []string{up[0].ID}
			asked, err := tm.m.ask(tm.m.from(tm.worker), a)
			if err != nil {
				t.Fatal(err)
			}
			path := protocol.PathOwnerAttachments + "/" + up[0].ID + "/notes"
			got := r.owner.send(http.MethodPost, path, map[string]any{"anchor": "file", "text": "Keep draft"})
			if got.StatusCode != http.StatusCreated {
				t.Fatalf("note = %d %s", got.StatusCode, got.Body)
			}
			body := map[string]any{"option": "SQLite"}
			if explicitFalse {
				body["include_notes"] = false
			}
			got = r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", body)
			if got.StatusCode != http.StatusOK {
				t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
			}
			answer := r.sent(asked.RequestID, tm.worker.LaneID, "[answer ")
			if strings.Contains(answer.Body, "Keep draft") {
				t.Fatal("default answer sent draft")
			}
			var notes struct{ Notes []struct{ State string } }
			r.owner.get(path).json(t, &notes)
			if len(notes.Notes) != 1 || notes.Notes[0].State != "draft" {
				t.Fatalf("notes = %+v", notes)
			}
			files, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID})
			if err != nil || len(files[answer.ID]) != 0 {
				t.Fatalf("files = %+v %v", files, err)
			}
		})
	}
}
