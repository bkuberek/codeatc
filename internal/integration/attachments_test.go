package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// photo is the start of a PNG file, which is what the console and atcd sniff.
var photo = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{42}, 300)...)

// upload posts one file as the owner's browser does, and answers what the console keeps.
func (o *owner) upload(name string, data []byte) protocol.Attachment {
	o.t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	w, err := form.CreateFormFile(protocol.FormFile, name)
	if err != nil {
		o.t.Fatal(err)
	}
	_, _ = w.Write(data)
	_ = form.Close()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, o.base+protocol.PathOwnerAttachments, &buf)
	if err != nil {
		o.t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	req.Header.Set("Origin", o.base)
	req.AddCookie(o.cookie)
	resp, err := o.client.Do(req)
	if err != nil {
		o.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var got protocol.Attachments
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(raw, &got) != nil || len(got.Attachments) != 1 {
		o.t.Fatalf("upload = %d %s", resp.StatusCode, raw)
	}
	return got.Attachments[0]
}

// attachmentLine finds the line of the wrapper that names a file on the recipient's machine.
var attachmentLine = regexp.MustCompile(`(?m)^Attachment: (\S+) \(([^,]+), ([^)]+)\)$`)

// The owner sends a photo from the phone to a Claude Code session: atcd fetches it over its link before it delivers,
// keeps it privately under its state directory, and the session reads its path in the message.
func TestAPhotoOfTheOwnerReachesAClaudeSessionAsAFileOnItsMachine(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{})
	_, charlieLane, _ := s.lanes()

	a := s.owner.upload("IMG_0042.png", photo)
	var sent protocol.SendReply
	s.owner.do(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{
		To: "lane:" + charlieLane, Body: "what is wrong on this screen?", Attachments: []string{a.ID},
	}, &sent)
	id := sent.Messages[0].ID

	eventually(t, "the line at charlie's socket", func() bool { return len(s.charlieSk.contents(t)) == 1 })
	text := s.charlieSk.contents(t)[0]
	match := attachmentLine.FindStringSubmatch(text)
	if match == nil || !strings.Contains(text, "what is wrong on this screen?\n\nAttachment: ") {
		t.Fatalf("what charlie reads:\n%s", text)
	}
	path := match[1]
	if want := filepath.Join(s.paths.Dir, "attachments", id, "IMG_0042.png"); path != want || match[2] != protocol.MediaPNG || match[3] != "316 B" {
		t.Fatalf("the attachment line = %q, want the file at %s", match[0], want)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, photo) {
		t.Fatalf("the file on the machine: %v", err)
	}
	for p, mode := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700, filepath.Dir(filepath.Dir(path)): 0o700} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want mode %o", p, info.Mode(), err, mode)
		}
	}
	if view := s.waitState(id, protocol.MessageHandedOff); view.DeliveredVia != protocol.ViaClaudeSocket || len(view.Attachments) != 1 {
		t.Errorf("message = %+v", view)
	}
}

// A session attaches a file with `atc send --attach`: atcd checks it, uploads it over its link, and the owner sees it
// in the inbox, unread, and opens it. A key file never leaves the machine, and neither does a file of another type.
func TestLabSendAttachReachesTheOwnerAndRefusesWhatMayNotLeave(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{})
	alphaLane, _, _ := s.lanes()

	dir := t.TempDir()
	report := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(report, []byte("all 42 tests pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := s.alphaCtl.run(s.env(), s.atc, "send", "--to", "owner", "--attach", report, "the report is attached")
	id := sentID(t, r)
	if !strings.Contains(r.output, "attached 1 file") {
		t.Errorf("atc send printed:\n%s", r.output)
	}

	var inbox struct {
		Messages []messaging.MessageView `json:"messages"`
		Unread   int                     `json:"unread"`
	}
	s.owner.do(http.MethodGet, protocol.PathInbox, nil, &inbox)
	if inbox.Unread != 1 || len(inbox.Messages) != 1 || inbox.Messages[0].ID != id || !inbox.Messages[0].Unread ||
		inbox.Messages[0].From.ID != alphaLane || len(inbox.Messages[0].Attachments) != 1 {
		t.Fatalf("inbox = %+v", inbox)
	}
	file := inbox.Messages[0].Attachments[0]
	if file.SourcePath == nil || *file.SourcePath != report {
		t.Fatalf("source path was not preserved")
	}
	if file.Filename != "report.txt" || file.MediaType != protocol.MediaPlainText {
		t.Fatalf("attachment = %+v", file)
	}
	served, err := s.owner.try(http.MethodGet, file.URL, nil)
	if err != nil || served.status != http.StatusOK || string(served.body) != "all 42 tests pass\n" {
		t.Fatalf("the owner opens it: %d %q %v", served.status, served.body, err)
	}

	key := filepath.Join(dir, "deploy.key")
	// HTML and markdown are attachments since release A2; an archive is still no attachment's type.
	page := filepath.Join(dir, "bundle.zip")
	if err := os.WriteFile(key, []byte("not really a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(page, []byte("PK\x03\x04\x14\x00\x00\x00\x08\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, want string }{{key, "forbidden"}, {page, "invalid"}} {
		refused := s.alphaCtl.run(s.env(), s.atc, "send", "--to", "owner", "--attach", c.file, "this should not go")
		if refused.status != 1 || !strings.Contains(refused.output, c.want) {
			t.Errorf("atc send --attach %s: status %d\n%s", filepath.Base(c.file), refused.status, refused.output)
		}
	}
	s.owner.do(http.MethodGet, protocol.PathInbox, nil, &inbox)
	if len(inbox.Messages) != 1 {
		t.Errorf("a refused send reached the inbox: %d messages", len(inbox.Messages))
	}
}
