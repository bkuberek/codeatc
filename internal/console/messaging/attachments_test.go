package messaging_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// pngBytes is the start of a PNG file, which is all the console sniffs.
var pngBytes = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{7}, 300)...)

// part is one file of an upload, with the type the client claims for it.
type part struct {
	name, claimed string
	data          []byte
}

// upload posts files as the owner's browser does, and answers what the console said.
func (b *browser) upload(files ...part) reply {
	b.r.t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", `form-data; name="file"; filename="`+f.name+`"`)
		h.Set("Content-Type", f.claimed)
		w, err := form.CreatePart(h)
		if err != nil {
			b.r.t.Fatal(err)
		}
		_, _ = w.Write(f.data)
	}
	_ = form.Close()
	req, err := http.NewRequestWithContext(b.r.ctx(), http.MethodPost, b.r.srv.URL+protocol.PathOwnerAttachments, &buf)
	if err != nil {
		b.r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Tailscale-User-Login", ownerLogin)
	req.Header.Set("Origin", baseURL)
	req.AddCookie(b.cookie)
	resp, err := b.client.Do(req)
	if err != nil {
		b.r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return reply{Response: resp, Body: raw}
}

func (r *rig) attachmentsDir() string { return filepath.Join(r.con.Config().DataDir, "attachments") }

// The owner uploads a file, sends it to a session, and the session's machine finds it in desired state and fetches
// it; no other machine can. The type is the content's, whatever the browser claimed.
func TestAnAttachmentOfTheOwnerReachesTheMachineOfItsRecipient(t *testing.T) {
	r := newRig(t, messaging.WithAttachmentSweepEvery(0))
	gamma, beta := r.machine("gamma"), r.machine("beta")
	worker := r.claude(gamma, "worker")

	up := r.owner.upload(part{name: "../shot.png", claimed: "text/plain", data: pngBytes})
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d %s", up.StatusCode, up.Body)
	}
	var got protocol.Attachments
	up.json(t, &got)
	sum := sha256.Sum256(pngBytes)
	a := got.Attachments[0]
	if len(got.Attachments) != 1 || a.MediaType != protocol.MediaPNG || a.Filename != "shot.png" || a.SHA256 != hex.EncodeToString(sum[:]) ||
		a.SizeBytes != int64(len(pngBytes)) {
		t.Fatalf("uploaded = %+v", got)
	}
	if info, err := os.Stat(filepath.Join(r.attachmentsDir(), a.ID)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the stored file: %v %v", info, err)
	}

	body := to("lane:"+worker.LaneID, "see the screenshot")
	body.Attachments = []string{a.ID}
	sent := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, body)
	if sent.StatusCode != http.StatusCreated {
		t.Fatalf("send = %d %s", sent.StatusCode, sent.Body)
	}
	items := gamma.desired().Messages
	if len(items) != 1 || len(items[0].Attachments) != 1 || items[0].Attachments[0] != a {
		t.Fatalf("desired messages = %+v", items)
	}

	var fetched bytes.Buffer
	if err := gamma.client.DownloadAttachment(r.ctx(), gamma.epoch, a.ID, &fetched, protocol.MaxAttachmentBytes); err != nil || !bytes.Equal(fetched.Bytes(), pngBytes) {
		t.Fatalf("gamma fetched %d bytes: %v", fetched.Len(), err)
	}
	refusedWith(t, beta.client.DownloadAttachment(r.ctx(), beta.epoch, a.ID, io.Discard, protocol.MaxAttachmentBytes), protocol.CodeNotFound)

	served := r.owner.get(protocol.PathOwnerAttachments + "/" + a.ID)
	if served.StatusCode != http.StatusOK || !bytes.Equal(served.Body, pngBytes) || served.Header.Get("Content-Type") != protocol.MediaPNG ||
		!strings.HasPrefix(served.Header.Get("Content-Disposition"), "inline") || served.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(served.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("served = %d %v", served.StatusCode, served.Header)
	}
	var view messaging.MessageView
	r.owner.get(protocol.PathOwnerMessages+"/"+items[0].ID).json(t, &view)
	if len(view.Attachments) != 1 || view.Attachments[0].URL != protocol.PathOwnerAttachments+"/"+a.ID {
		t.Fatalf("view = %+v", view.Attachments)
	}
}

// Uploads over the size or the count, and of a type no attachment may have, are refused and leave nothing; a send
// may only name the sender's own uploads.
func TestUploadsAreRefusedByTheLimitsAndTheirContent(t *testing.T) {
	r := newRig(t, messaging.WithAttachmentSweepEvery(0))
	gamma := r.machine("gamma")
	worker, other := r.claude(gamma, "worker"), r.claude(gamma, "other")

	big := append(append([]byte{}, pngBytes...), make([]byte, protocol.MaxAttachmentBytes)...)
	if got := r.owner.upload(part{name: "big.png", claimed: "image/png", data: big}); got.StatusCode != http.StatusRequestEntityTooLarge || got.code() != protocol.CodeTooLarge {
		t.Errorf("a file over 10 MiB = %d %s", got.StatusCode, got.Body)
	}
	if got := r.owner.upload(part{name: "bundle.png", claimed: "image/png", data: []byte("PK\x03\x04\x14\x00\x00\x00\x08\x00")}); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
		t.Errorf("an archive that claims to be a PNG = %d %s", got.StatusCode, got.Body)
	}
	six := make([]part, 6)
	for i := range six {
		six[i] = part{name: "a.txt", claimed: "text/plain", data: []byte("notes")}
	}
	if got := r.owner.upload(six...); got.StatusCode != http.StatusBadRequest {
		t.Errorf("six files = %d %s", got.StatusCode, got.Body)
	}
	if entries, _ := os.ReadDir(r.attachmentsDir()); len(entries) != 0 {
		t.Errorf("refused uploads left %d files", len(entries))
	}
	// HTML is HTML whatever its name and the type a client names: never an image, and run only in its sandbox.
	var page protocol.Attachments
	r.owner.upload(part{name: "page.png", claimed: "image/png", data: []byte("<html><script>alert(1)</script></html>")}).json(t, &page)
	if page.Attachments[0].MediaType != protocol.MediaHTML {
		t.Errorf("HTML that claims to be a PNG is %s", page.Attachments[0].MediaType)
	}

	var owners protocol.Attachments
	r.owner.upload(part{name: "notes.txt", claimed: "application/octet-stream", data: []byte("plain notes\n")}).json(t, &owners)
	if owners.Attachments[0].MediaType != protocol.MediaPlainText {
		t.Fatalf("notes = %+v", owners.Attachments)
	}
	body := to("lane:"+worker.LaneID, "take the owner's file")
	body.Attachments = []string{owners.Attachments[0].ID}
	_, err := gamma.as(other.LaneID, body)
	refusedWith(t, err, protocol.CodeInvalid)
}

// The sweep deletes an upload that no send named within the hour, and a file of a message seven days after its
// upload, rows and bytes.
func TestTheSweepDeletesAttachmentsWhoseTimeIsUp(t *testing.T) {
	r := newRig(t, messaging.WithAttachmentSweepEvery(0))
	gamma := r.machine("gamma")
	worker := r.claude(gamma, "worker")
	mod := r.mod

	var staged, kept protocol.Attachments
	r.owner.upload(part{name: "a.png", claimed: "image/png", data: pngBytes}).json(t, &staged)
	r.owner.upload(part{name: "b.png", claimed: "image/png", data: pngBytes}).json(t, &kept)
	body := to("lane:"+worker.LaneID, "kept a week")
	body.Attachments = []string{kept.Attachments[0].ID}
	if sent := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, body); sent.StatusCode != http.StatusCreated {
		t.Fatalf("send = %d %s", sent.StatusCode, sent.Body)
	}
	exists := func(id string) bool { _, err := os.Stat(filepath.Join(r.attachmentsDir(), id)); return err == nil }

	r.clock.Advance(2 * time.Hour)
	if n, err := mod.SweepAttachments(r.ctx()); err != nil || n != 1 {
		t.Fatalf("first sweep deleted %d: %v", n, err)
	}
	if exists(staged.Attachments[0].ID) || !exists(kept.Attachments[0].ID) {
		t.Fatal("the sweep kept the unsent upload, or deleted the file of a message")
	}
	r.clock.Advance(7 * 24 * time.Hour)
	if n, err := mod.SweepAttachments(r.ctx()); err != nil || n != 1 {
		t.Fatalf("second sweep deleted %d: %v", n, err)
	}
	if exists(kept.Attachments[0].ID) {
		t.Fatal("the file of a message outlived its seven days")
	}
	if got := r.newBrowser().signIn().get(protocol.PathOwnerAttachments + "/" + kept.Attachments[0].ID); got.StatusCode != http.StatusNotFound {
		t.Errorf("a deleted file = %d", got.StatusCode)
	}
}

// A message to the owner is unread until the owner reads it; the inbox filters by it, by session and by project.
func TestTheInboxCountsUnreadAndFilters(t *testing.T) {
	r := newRig(t, messaging.WithAttachmentSweepEvery(0))
	gamma := r.machine("gamma")
	p := r.project("lab")
	worker := r.session(gamma, seat{name: "w", project: p.ID, socket: "/tmp/cc-socks/w.sock"})
	loner := r.claude(gamma, "loner")
	for _, s := range []string{worker.LaneID, loner.LaneID} {
		if _, err := gamma.as(s, to("owner", "hello from "+s)); err != nil {
			t.Fatal(err)
		}
	}
	type inbox struct {
		Messages []messaging.MessageView `json:"messages"`
		Unread   int                     `json:"unread"`
		Next     string                  `json:"next"`
	}
	var all, byLane, byProject, page inbox
	r.owner.get(protocol.PathInbox+"?unread=1").json(t, &all)
	if all.Unread != 2 || len(all.Messages) != 2 || !all.Messages[0].Unread {
		t.Fatalf("unread inbox = %+v", all)
	}
	r.owner.get(protocol.PathInbox+"?lane="+loner.LaneID).json(t, &byLane)
	r.owner.get(protocol.PathInbox+"?project=lab").json(t, &byProject)
	if len(byLane.Messages) != 1 || byLane.Messages[0].From.ID != loner.LaneID || len(byProject.Messages) != 1 || byProject.Messages[0].From.ID != worker.LaneID {
		t.Fatalf("by lane = %+v, by project = %+v", byLane.Messages, byProject.Messages)
	}
	r.owner.get(protocol.PathInbox+"?limit=1").json(t, &page)
	var rest inbox
	r.owner.get(protocol.PathInbox+"?limit=1&cursor="+page.Next).json(t, &rest)
	if page.Next == "" || len(rest.Messages) != 1 || rest.Messages[0].ID == page.Messages[0].ID {
		t.Fatalf("pages = %+v then %+v", page, rest)
	}

	marked := r.owner.send(http.MethodPost, protocol.PathInboxRead, map[string]any{"ids": []string{all.Messages[0].ID}})
	var after struct {
		Marked, Unread int
	}
	marked.json(t, &after)
	if after.Marked != 1 || after.Unread != 1 {
		t.Fatalf("mark read = %s", marked.Body)
	}
	r.owner.send(http.MethodPost, protocol.PathInboxRead, map[string]any{"all": true})
	var read inbox
	r.owner.get(protocol.PathInbox).json(t, &read)
	if read.Unread != 0 || read.Messages[0].Unread {
		t.Fatalf("after all are read = %+v", read)
	}
}

func TestAttachmentSourcePathIsOwnerOnly(t *testing.T) {
	r := newRig(t, messaging.WithAttachmentSweepEvery(0))
	alpha := r.machine("alpha")
	sender, recipient := r.claude(alpha, "sender"), r.claude(alpha, "recipient")
	source := "/home/user/repo/docs/proposals/plan.md"
	up, err := alpha.client.UploadAttachments(r.ctx(), alpha.epoch, protocol.SendFrom{Kind: protocol.FromSession, LaneID: sender.LaneID},
		[]link.Upload{{Name: "plan.md", SourcePath: source, Body: strings.NewReader("# Plan")}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(up)
	if err != nil || bytes.Contains(raw, []byte("source_path")) || bytes.Contains(raw, []byte(source)) {
		t.Fatal("machine upload response leaked source path")
	}
	body := to("lane:"+recipient.LaneID, "Plan")
	body.Attachments = []string{up.Attachments[0].ID}
	sent, err := alpha.as(sender.LaneID, body)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(alpha.desired())
	if err != nil || bytes.Contains(raw, []byte("source_path")) || bytes.Contains(raw, []byte(source)) {
		t.Fatal("desired state leaked source path")
	}
	var view messaging.MessageView
	r.owner.get(protocol.PathOwnerMessages+"/"+sent.Messages[0].ID).json(t, &view)
	if len(view.Attachments) != 1 || view.Attachments[0].SourcePath == nil || *view.Attachments[0].SourcePath != source {
		t.Fatal("owner view lost source path")
	}
	_, err = alpha.client.UploadAttachments(r.ctx(), alpha.epoch, protocol.SendFrom{Kind: protocol.FromSession, LaneID: sender.LaneID},
		[]link.Upload{{Name: "plan.md", SourcePath: "relative/plan.md", Body: strings.NewReader("# Plan")}})
	refusedWith(t, err, protocol.CodeInvalid)
}

func TestLegacyUploadDropsOverlongSourcePathWithoutRejectingFile(t *testing.T) {
	r := newRig(t, messaging.WithAttachmentSweepEvery(0))
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	for _, source := range []string{"/" + strings.Repeat("a", protocol.MaxAttachmentSourcePathBytes-1), "/" + strings.Repeat("a", protocol.MaxAttachmentSourcePathBytes), "/home/user/\tplan.md"} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		from, _ := json.Marshal(protocol.SendFrom{Kind: protocol.FromSession, LaneID: sender.LaneID})
		if err := form.WriteField(protocol.FormFrom, string(from)); err != nil {
			t.Fatal(err)
		}
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", `form-data; name="file"; filename="plan.md"`)
		header.Set("Content-Type", "application/octet-stream")
		header.Set("Atc-Source-Path", source)
		part, err := form.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte("# Plan")); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(r.ctx(), http.MethodPost, r.srv.URL+"/v1/machines/"+alpha.id+"/attachments", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+alpha.credential)
		req.Header.Set(protocol.HeaderEpoch, strconv.FormatInt(alpha.epoch, 10))
		res, err := r.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var uploaded protocol.Attachments
		if strings.Contains(source, "\t") {
			_ = res.Body.Close()
			if res.StatusCode != http.StatusBadRequest {
				t.Fatal("legacy control character accepted")
			}
			continue
		}
		err = json.NewDecoder(res.Body).Decode(&uploaded)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != http.StatusCreated || len(uploaded.Attachments) != 1 {
			t.Fatal("source metadata rejected upload")
		}
		saved, err := r.st.GetAttachment(r.ctx(), uploaded.Attachments[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(source) > protocol.MaxAttachmentSourcePathBytes {
			if saved.SourcePath != nil {
				t.Fatal("overlong source metadata retained")
			}
		} else if saved.SourcePath == nil || *saved.SourcePath != source {
			t.Fatal("valid boundary source path lost")
		}
		bytes, err := os.ReadFile(filepath.Join(r.attachmentsDir(), saved.ID))
		if err != nil || string(bytes) != "# Plan" {
			t.Fatal("upload content changed")
		}
	}
}
