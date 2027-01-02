package messaging_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestOwnerReplyNotesStayWithOneLane(t *testing.T) {
	r := newRig(t, messaging.WithReleaseEvery(0), messaging.WithAttachmentSweepEvery(0))
	alpha, beta := r.machine("alpha"), r.machine("beta")
	asker := r.claude(alpha, "asker")
	other := r.claude(beta, "other")
	upload, err := alpha.client.UploadAttachments(r.ctx(), alpha.epoch, protocol.SendFrom{Kind: protocol.FromSession, LaneID: asker.LaneID, Generation: 1}, []link.Upload{{Name: "review.txt", Body: strings.NewReader("hello\n")}})
	if err != nil {
		t.Fatal(err)
	}
	send := to("owner", "Review this")
	send.Attachments = []string{upload.Attachments[0].ID}
	send.Item = "TASK-1"
	incoming, err := alpha.as(asker.LaneID, send)
	if err != nil {
		t.Fatal(err)
	}
	parent := incoming.Messages[0].ID
	path := protocol.PathOwnerAttachments + "/" + upload.Attachments[0].ID + "/notes"
	got := r.owner.send(http.MethodPost, path, map[string]any{"anchor": "line", "line": 1, "text": "Owner-only feedback"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", got.StatusCode, got.Body)
	}
	// An explicit recipient override must not send this asker's drafts to another lane.
	wrong := protocol.SendBody{IncludeNotes: true, ID: protocol.NewULID(), ReplyTo: parent, To: "lane:" + other.LaneID, Body: "Separate reply"}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, wrong)
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("other reply = %d %s", got.StatusCode, got.Body)
	}
	var sent protocol.SendReply
	got.json(t, &sent)
	if strings.Contains(r.stored(sent.Messages[0].ID).Body, "feedback") {
		t.Fatal("notes leaked to another lane")
	}
	// Shell-owner routes cannot consume browser-owned drafts either.
	shell, err := alpha.asOwner(protocol.SendBody{IncludeNotes: true, ID: protocol.NewULID(), ReplyTo: parent, Body: "Shell reply"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.stored(shell.Messages[0].ID).Body, "feedback") {
		t.Fatal("shell-owner route included notes")
	}
	// A failed send rolls back generated rows, bytes and draft state.
	bad := protocol.SendBody{IncludeNotes: true, ID: protocol.NewULID(), ReplyTo: parent, Body: "Try", Attachments: []string{protocol.NewULID()}}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, bad)
	if got.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad send = %d %s", got.StatusCode, got.Body)
	}
	notes := r.noteStates(upload.Attachments[0].ID)
	if len(notes) != 1 || notes[0].State != "draft" {
		t.Fatalf("draft after rollback = %+v %v", notes, err)
	}
	files, err := os.ReadDir(r.attachmentsDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("rollback left %d files, want original only", len(files))
	}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: parent, Body: "Without notes"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("default reply = %d %s", got.StatusCode, got.Body)
	}
	got.json(t, &sent)
	if strings.Contains(r.stored(sent.Messages[0].ID).Body, "feedback") || r.noteStates(upload.Attachments[0].ID)[0].State != "draft" {
		t.Fatal("default reply consumed notes")
	}
	// The browser's real reply carries text and an ordinary notes.md attachment.
	body := protocol.SendBody{Item: "TASK-2", IncludeNotes: true, ID: protocol.NewULID(), ReplyTo: parent, Body: "Use these notes"}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, body)
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("reply = %d %s", got.StatusCode, got.Body)
	}
	got.json(t, &sent)
	answer := r.stored(sent.Messages[0].ID)
	if answer.Item == nil || *answer.Item != "TASK-2" {
		t.Fatalf("reply item = %v", answer.Item)
	}
	if answer.ToLaneID == nil || *answer.ToLaneID != asker.LaneID || !strings.Contains(answer.Body, "review.txt, line 1: Owner-only feedback") {
		t.Fatalf("answer = %+v", answer)
	}
	attached, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID})
	if err != nil || len(attached[answer.ID]) != 1 {
		t.Fatalf("files = %+v %v", attached, err)
	}
	file := attached[answer.ID][0]
	if file.Filename != "notes.md" {
		t.Fatalf("file = %+v", file)
	}
	var raw bytes.Buffer
	if err := alpha.client.DownloadAttachment(r.ctx(), alpha.epoch, file.ID, &raw, protocol.MaxAttachmentBytes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw.String(), "Owner-only feedback") {
		t.Fatalf("notes.md = %q", raw.String())
	}
	raw.Reset()
	if err := beta.client.DownloadAttachment(r.ctx(), beta.epoch, file.ID, &raw, protocol.MaxAttachmentBytes); err == nil {
		t.Fatal("other machine downloaded owner notes")
	}
	// Retrying the same send neither regenerates files nor consumes newer drafts.
	got = r.owner.send(http.MethodPost, path, map[string]any{"anchor": "file", "text": "Next review"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("next draft = %d", got.StatusCode)
	}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, body)
	if got.StatusCode != http.StatusOK {
		t.Fatalf("retry = %d %s", got.StatusCode, got.Body)
	}
	notes = r.noteStates(upload.Attachments[0].ID)
	if len(notes) != 2 {
		t.Fatalf("notes = %+v %v", notes, err)
	}
	drafts := 0
	for _, n := range notes {
		if n.State == "draft" {
			drafts++
		}
	}
	if drafts != 1 {
		t.Fatalf("retry consumed drafts: %+v", notes)
	}
}

func TestOwnerNotesRejectPrivateFilesAndRequireBrowser(t *testing.T) {
	r := newRig(t, messaging.WithReleaseEvery(0), messaging.WithAttachmentSweepEvery(0))
	alpha := r.machine("alpha")
	asker, other := r.claude(alpha, "asker"), r.claude(alpha, "other")
	up, err := alpha.client.UploadAttachments(r.ctx(), alpha.epoch, protocol.SendFrom{Kind: protocol.FromSession, LaneID: asker.LaneID, Generation: 1}, []link.Upload{{Name: "private.txt", Body: strings.NewReader("private\n")}})
	if err != nil {
		t.Fatal(err)
	}
	path := protocol.PathOwnerAttachments + "/" + up.Attachments[0].ID + "/notes"
	in := map[string]any{"anchor": "file", "text": "Feedback"}
	if got := r.owner.send(http.MethodPost, path, in); got.StatusCode != http.StatusNotFound {
		t.Fatalf("staged note = %d", got.StatusCode)
	}
	send := to("lane:"+other.LaneID, "Private")
	send.Attachments = []string{up.Attachments[0].ID}
	if _, err := alpha.as(asker.LaneID, send); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		got := r.owner.send(method, path, in)
		if got.StatusCode != http.StatusNotFound {
			t.Fatalf("private %s = %d", method, got.StatusCode)
		}
		got = r.newBrowser().send(method, path, in)
		if got.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s = %d", method, got.StatusCode)
		}
	}
}

func TestOwnerReplyWithFiveFilesStillSendsNotes(t *testing.T) {
	r := newRig(t, messaging.WithReleaseEvery(0), messaging.WithAttachmentSweepEvery(0))
	alpha := r.machine("alpha")
	asker := r.claude(alpha, "asker")
	var source protocol.Attachments
	r.owner.upload(part{name: "review.txt", data: []byte("Review\n")}).json(t, &source)
	initial := to("lane:"+asker.LaneID, "Review")
	initial.Attachments = []string{source.Attachments[0].ID}
	var sent protocol.SendReply
	got := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, initial)
	got.json(t, &sent)
	// The session replies to establish an owner-bound message in the same thread.
	incoming, err := alpha.as(asker.LaneID, protocol.SendBody{IncludeNotes: true, ID: protocol.NewULID(), ReplyTo: sent.Messages[0].ID, Body: "Ready"})
	if err != nil {
		t.Fatal(err)
	}
	path := protocol.PathOwnerAttachments + "/" + source.Attachments[0].ID + "/notes"
	for i := range 6 {
		got = r.owner.send(http.MethodPost, path, map[string]any{"anchor": "file", "text": fmt.Sprintf("Keep this feedback %d: ", i) + strings.Repeat("x", 1900)})
		if got.StatusCode != http.StatusCreated {
			t.Fatalf("note = %d %s", got.StatusCode, got.Body)
		}
	}
	var uploads protocol.Attachments
	r.owner.upload(part{name: "a.txt", data: []byte("a")}, part{name: "b.txt", data: []byte("b")}, part{name: "c.txt", data: []byte("c")}, part{name: "d.txt", data: []byte("d")}, part{name: "e.txt", data: []byte("e")}).json(t, &uploads)
	out := protocol.SendBody{IncludeNotes: true, ID: protocol.NewULID(), ReplyTo: incoming.Messages[0].ID, Body: "Done"}
	for _, file := range uploads.Attachments {
		out.Attachments = append(out.Attachments, file.ID)
	}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, out)
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("five-file answer = %d %s", got.StatusCode, got.Body)
	}
	got.json(t, &sent)
	answer := r.stored(sent.Messages[0].ID)
	if !strings.Contains(answer.Body, "notes.md and annotated copies were not attached for lack of room") || !strings.Contains(answer.Body, "Keep this feedback") {
		t.Fatalf("answer = %q", answer.Body)
	}
	files, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID})
	if err != nil || len(files[answer.ID]) != 5 {
		t.Fatalf("files = %+v %v", files, err)
	}
	for _, file := range files[answer.ID] {
		if file.Filename == "notes.md" {
			t.Fatal("owner upload displaced by generated file")
		}
	}
	notes := r.noteStates(source.Attachments[0].ID)
	shown := strings.Count(answer.Body, "Keep this feedback")
	if !strings.Contains(answer.Body, fmt.Sprintf("6 notes; %d shown here", shown)) || shown == 0 || shown == 6 {
		t.Fatalf("overflow count: %q", answer.Body)
	}
	sentCount := 0
	for _, n := range notes {
		if n.State == "sent" {
			sentCount++
		}
	}
	if sentCount != shown {
		t.Fatalf("%d delivered, %d sent: %+v", shown, sentCount, notes)
	}
}

// Read drafts through the same owner API as a second browser or phone.
func (r *rig) noteStates(attachment string) []struct{ State string } {
	r.t.Helper()
	var out struct{ Notes []struct{ State string } }
	got := r.owner.get(protocol.PathOwnerAttachments + "/" + attachment + "/notes")
	if got.StatusCode != http.StatusOK {
		r.t.Fatalf("list notes = %d %s", got.StatusCode, got.Body)
	}
	got.json(r.t, &out)
	return out.Notes
}

func TestOwnerNoteRenderDoesNotBlockConsoleWrites(t *testing.T) {
	started, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r := newRig(t, messaging.WithReleaseEvery(0), messaging.WithAttachmentSweepEvery(0), messaging.WithTestImageDecoder(func(reader io.Reader) (image.Image, string, error) {
		close(started)
		<-release
		defer close(ended)
		return image.Decode(reader)
	}))
	alpha := r.machine("alpha")
	asker := r.claude(alpha, "asker")
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	var upload protocol.Attachments
	r.owner.upload(part{name: "review.png", data: raw.Bytes()}).json(t, &upload)
	initial := to("lane:"+asker.LaneID, "Review")
	initial.Attachments = []string{upload.Attachments[0].ID}
	got := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, initial)
	var sent protocol.SendReply
	got.json(t, &sent)
	incoming, err := alpha.as(asker.LaneID, protocol.SendBody{ReplyTo: sent.Messages[0].ID, Body: "Ready"})
	if err != nil {
		t.Fatal(err)
	}
	path := protocol.PathOwnerAttachments + "/" + upload.Attachments[0].ID + "/notes"
	got = r.owner.send(http.MethodPost, path, map[string]any{"anchor": "point", "x": 0.5, "y": 0.5, "text": "Pinned feedback"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("note = %d %s", got.StatusCode, got.Body)
	}
	done := make(chan error, 1)
	go func() {
		response, err := r.owner.do(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{IncludeNotes: true, ReplyTo: incoming.Messages[0].ID, Body: "Answer"})
		if err == nil && response.StatusCode != http.StatusCreated {
			err = fmt.Errorf("answer = %d %s", response.StatusCode, response.Body)
		}
		done <- err
	}()
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("decoder did not start")
	}
	// A real console write must finish while the decoder is still held.
	wrote := make(chan error, 1)
	go func() {
		wrote <- r.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SaveAnnotation(ctx, store.Annotation{AttachmentID: upload.Attachments[0].ID, Anchor: "file", Text: "Concurrent draft"}, ownerLogin)
			return err
		})
	}()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("render blocked console write")
	}
	select {
	case <-ended:
		t.Fatal("decoder ended before concurrent write")
	default:
	}
	close(release)
	released = true
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	<-ended
}

func TestOwnerReplyOmitsRepeatedScanJPEG(t *testing.T) {
	r := newRig(t, messaging.WithReleaseEvery(0), messaging.WithAttachmentSweepEvery(0))
	alpha := r.machine("alpha")
	asker := r.claude(alpha, "asker")
	data := messaging.RepeatedScanJPEGForTest()
	var upload protocol.Attachments
	r.owner.upload(part{name: "review.jpg", data: data}).json(t, &upload)
	initial := to("lane:"+asker.LaneID, "Review")
	initial.Attachments = []string{upload.Attachments[0].ID}
	got := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, initial)
	var sent protocol.SendReply
	got.json(t, &sent)
	incoming, err := alpha.as(asker.LaneID, protocol.SendBody{ReplyTo: sent.Messages[0].ID, Body: "Ready"})
	if err != nil {
		t.Fatal(err)
	}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerAttachments+"/"+upload.Attachments[0].ID+"/notes", map[string]any{"anchor": "point", "x": 0.5, "y": 0.5, "text": "Keep note"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("note = %d %s", got.StatusCode, got.Body)
	}
	got = r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{IncludeNotes: true, ReplyTo: incoming.Messages[0].ID, Body: "Answer"})
	if got.StatusCode != http.StatusCreated {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}
	got.json(t, &sent)
	answer := r.stored(sent.Messages[0].ID)
	if !strings.Contains(answer.Body, "JPEG exceeds 64 scans") || !strings.Contains(answer.Body, "Keep note") {
		t.Fatal(answer.Body)
	}
	files, err := r.st.MessageAttachments(r.ctx(), []string{answer.ID})
	if err != nil || len(files[answer.ID]) != 1 || files[answer.ID][0].Filename != "notes.md" {
		t.Fatalf("files = %+v %v", files, err)
	}
	var notes bytes.Buffer
	if err := alpha.client.DownloadAttachment(r.ctx(), alpha.epoch, files[answer.ID][0].ID, &notes, protocol.MaxAttachmentBytes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notes.String(), "JPEG exceeds 64 scans") || !strings.Contains(notes.String(), "Keep note") {
		t.Fatal(notes.String())
	}
}
