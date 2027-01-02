package requests_test

import (
	"bytes"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// team is a project with a coordinator and a worker it launched, on one machine.
type team struct {
	m                   *machine
	p                   store.Project
	coordinator, worker store.Session
}

func newTeam(r *rig) team {
	m := r.machine("alpha")
	p := r.project("lab")
	coordinator := r.launched(m, p.ID, store.RoleCoordinator, "")
	worker := r.launched(m, p.ID, store.RoleWorker, coordinator.LaneID)
	return team{m: m, p: p, coordinator: coordinator, worker: worker}
}

func TestRoutingForEachKindOfAsker(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	ownersWorker := r.launched(tm.m, tm.p.ID, store.RoleWorker, "")
	driven := r.observed(tm.m, tm.p.ID, store.RoleDriven)
	observedWithout := r.observed(tm.m, "", "")
	for _, c := range []struct {
		name  string
		asker store.Session
		to    string
		state string
	}{
		{"a coordinator's worker", tm.worker, "coordinator:lab", protocol.RequestStateAtCoordinator},
		{"the owner's worker", ownersWorker, "owner", protocol.RequestStateAtOwner},
		{"a coordinator", tm.coordinator, "owner", protocol.RequestStateAtOwner},
		{"a driven session", driven, "owner", protocol.RequestStateAtOwner},
		{"an observed session with no project", observedWithout, "owner", protocol.RequestStateAtOwner},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := tm.m.ask(tm.m.from(c.asker), ask("Which store?"))
			if err != nil {
				t.Fatal(err)
			}
			if got.To != c.to || got.State != c.state || got.ThreadID != got.RequestID {
				t.Fatalf("answer = %+v", got)
			}
		})
	}
}

func TestAWorkerWhoseCoordinatorCannotReceiveAsksTheOwner(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha")
	p := r.project("lab")
	// The coordinator has no pane and no socket: nothing can reach it.
	coordinator := r.observedIn(m, p.ID, store.RoleCoordinator, false)
	worker := r.launched(m, p.ID, store.RoleWorker, coordinator.LaneID)
	got, err := m.ask(m.from(worker), ask("Which store?"))
	if err != nil || got.To != "owner" {
		t.Fatalf("answer = %+v, %v", got, err)
	}
}

func TestTheOwnerAtAShellIsRefusedOnEveryRoute(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	asked, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	refused := refusedWith(t, func() error { _, err := tm.m.ask(owner, ask("x?")); return err }(), protocol.CodeForbidden)
	if !strings.Contains(refused.Detail.Message, "asks none") {
		t.Fatalf("ask = %q", refused.Detail.Message)
	}
	for name, call := range map[string]func() error{
		"answer":   func() error { _, err := tm.m.answer(owner, asked.RequestID, "SQLite", ""); return err },
		"escalate": func() error { _, err := tm.m.escalate(owner, asked.RequestID, ""); return err },
		"cancel":   func() error { _, err := tm.m.cancel(owner, asked.RequestID); return err },
	} {
		refused := refusedWith(t, call(), protocol.CodeForbidden)
		if refused.Detail.Message != "answer requests on the console's Approvals page: an agent can pass for the owner here" {
			t.Fatalf("%s = %q", name, refused.Detail.Message)
		}
	}
}

func TestAskChecksTheCallerTheIDAndTheFiles(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	other := r.machine("beta")
	refusedWith(t, func() error { _, err := other.ask(other.from(tm.worker), ask("x?")); return err }(), protocol.CodeForbidden)

	a := ask("Which store?")
	a.ID = protocol.NewULID()
	first, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil || first.Duplicate {
		t.Fatalf("first = %+v, %v", first, err)
	}
	again, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil || !again.Duplicate || again.RequestID != first.RequestID {
		t.Fatalf("a retry = %+v, %v", again, err)
	}
	refusedWith(t, func() error { _, err := tm.m.ask(tm.m.from(tm.coordinator), a); return err }(), protocol.CodeInvalid)

	theirs := tm.m.upload(tm.m.from(tm.coordinator), map[string][]byte{"a.txt": []byte("hello\n")})
	withTheirs := ask("And this?")
	withTheirs.Attachments = []string{theirs[0].ID}
	refusedWith(t, func() error { _, err := tm.m.ask(tm.m.from(tm.worker), withTheirs); return err }(), protocol.CodeInvalid)

	big := bytes.Repeat([]byte("x"), 9<<20)
	var ids []string
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		ids = append(ids, tm.m.upload(tm.m.from(tm.worker), map[string][]byte{name: big})[0].ID)
	}
	tooMuch := ask("And these?")
	tooMuch.Attachments = ids
	refusedWith(t, func() error { _, err := tm.m.ask(tm.m.from(tm.worker), tooMuch); return err }(), protocol.CodeTooLarge)

	if _, _, err := r.st.EndSession(r.ctx(), tm.worker.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, func() error { _, err := tm.m.ask(tm.m.from(tm.worker), ask("late?")); return err }(), protocol.CodeLaneEnded)
}

func TestTheFilesAreClaimedAndCopiedToTheCoordinatorsMessage(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	up := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"notes.md": []byte("# Notes\n\nplain\n")})
	if up[0].MediaType != protocol.MediaMarkdown {
		t.Fatalf("type = %s", up[0].MediaType)
	}
	a := ask("Look at this?")
	a.Attachments = []string{up[0].ID}
	got, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil {
		t.Fatal(err)
	}
	desired, err := tm.m.client.Desired(r.ctx(), tm.m.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	var files []protocol.Attachment
	for _, item := range desired.Messages {
		if item.ID == got.RequestID {
			files = item.Attachments
		}
	}
	if len(files) != 1 || files[0].ID == up[0].ID || files[0].SHA256 != up[0].SHA256 {
		t.Fatalf("the coordinator's message carries %+v", files)
	}
	var body bytes.Buffer
	if err := tm.m.client.DownloadAttachment(r.ctx(), tm.m.epoch, files[0].ID, &body, protocol.MaxAttachmentBytes); err != nil || body.String() != "# Notes\n\nplain\n" {
		t.Fatalf("the copy's bytes = %q, %v", body.String(), err)
	}
	stored, err := r.st.GetAttachment(r.ctx(), files[0].ID)
	want := r.request(got.RequestID).ExpiresAt + protocol.RequestFilesKeep.Milliseconds()
	if err != nil || stored.ExpiresAt != want {
		t.Fatalf("the copy expires at %d, want %d (%v)", stored.ExpiresAt, want, err)
	}
	var view struct {
		Request struct {
			Attachments []struct {
				ID, URL string
			}
		}
	}
	r.owner.get(protocol.PathRequests+"/"+got.RequestID).json(t, &view)
	if len(view.Request.Attachments) != 1 || view.Request.Attachments[0].ID != up[0].ID {
		t.Fatalf("the owner's view = %+v", view)
	}
}

func TestTheCoordinatorAnswersAndTheWorkerGetsTheLine(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	asked, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	refused := refusedWith(t, func() error {
		_, err := tm.m.answer(tm.m.from(tm.coordinator), asked.RequestID, "MySQL", "")
		return err
	}(), protocol.CodeInvalid)
	if !strings.Contains(refused.Detail.Message, `"Postgres", "SQLite"`) {
		t.Fatalf("refusal = %q", refused.Detail.Message)
	}
	refusedWith(t, func() error { _, err := tm.m.answer(tm.m.from(tm.worker), asked.RequestID, "SQLite", ""); return err }(), protocol.CodeForbidden)
	got, err := tm.m.answer(tm.m.from(tm.coordinator), asked.RequestID, "sqlite", "fits")
	if err != nil || got.Option != "SQLite" || got.State != protocol.RequestStateAnswered {
		t.Fatalf("answer = %+v, %v", got, err)
	}
	line := r.sent(asked.RequestID, tm.worker.LaneID, "[answer ")
	if !strings.HasPrefix(line.Body, "[answer "+asked.RequestID+"] SQLite\nAnswered by coordinator:lab.\nComment: fits\n") {
		t.Fatalf("answer = %q", line.Body)
	}
	late := refusedWith(t, func() error {
		_, err := tm.m.answer(tm.m.from(tm.coordinator), asked.RequestID, "Postgres", "")
		return err
	}(), protocol.CodeRequestClosed)
	if !strings.Contains(late.Detail.Message, `answered "SQLite"`) {
		t.Fatalf("late = %q", late.Detail.Message)
	}
}

func TestEscalateThenTheOwnerAnswersInTheBrowser(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	other := r.launched(tm.m, r.project("other").ID, store.RoleCoordinator, "")
	asked, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	refusedWith(t, func() error { _, err := tm.m.escalate(tm.m.from(other), asked.RequestID, ""); return err }(), protocol.CodeForbidden)
	if _, err := tm.m.escalate(tm.m.from(tm.coordinator), asked.RequestID, "the owner knows"); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, func() error {
		_, err := tm.m.answer(tm.m.from(tm.coordinator), asked.RequestID, "SQLite", "")
		return err
	}(), protocol.CodeRequestEscalated)
	if !strings.HasPrefix(r.sent(asked.RequestID, tm.worker.LaneID, "[escalated ").Body, "[escalated "+asked.RequestID+"]\n") {
		t.Fatal("the worker's notice")
	}

	var list struct {
		Requests []struct {
			ID         string
			State      string
			Escalation struct{ Note string }
			Asker      struct{ Handle string }
		}
		AtOwner       int `json:"at_owner"`
		AtCoordinator int `json:"at_coordinator"`
	}
	r.owner.get(protocol.PathRequests).json(t, &list)
	if list.AtOwner != 1 || len(list.Requests) != 1 || list.Requests[0].Escalation.Note != "the owner knows" || list.Requests[0].Asker.Handle == "" {
		t.Fatalf("list = %+v", list)
	}
	bad := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "MySQL"})
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("a wrong option = %d", bad.StatusCode)
	}
	ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "Postgres", "comment": "boring"})
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("the owner's answer = %d %s", ok.StatusCode, ok.Body)
	}
	if !strings.HasPrefix(r.sent(asked.RequestID, tm.worker.LaneID, "[answer ").Body, "[answer "+asked.RequestID+"] Postgres\nAnswered by the owner.\nComment: boring\n") {
		t.Fatal("the worker's answer")
	}
	again := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "SQLite"})
	if again.StatusCode != http.StatusConflict || again.code() != protocol.CodeRequestClosed {
		t.Fatalf("a second answer = %d %s", again.StatusCode, again.Body)
	}
	if missing := r.owner.get(protocol.PathRequests + "/" + protocol.NewULID()); missing.StatusCode != http.StatusNotFound {
		t.Fatalf("a missing request = %d", missing.StatusCode)
	}
}

func TestTheOwnerAnswersInTheCoordinatorsPlace(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	asked, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "SQLite"})
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d %s", ok.StatusCode, ok.Body)
	}
	copyLine := r.sent(asked.RequestID, tm.coordinator.LaneID, "[answer ")
	if copyLine.FromKind != store.FromSystem || !strings.HasPrefix(copyLine.Body, "[answer "+asked.RequestID+"] SQLite\n") {
		t.Fatalf("the coordinator's copy = %+v", copyLine)
	}
}

func TestCancelByTheAskerOnly(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	asked, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	refusedWith(t, func() error { _, err := tm.m.cancel(tm.m.from(tm.coordinator), asked.RequestID); return err }(), protocol.CodeForbidden)
	refusedWith(t, func() error { _, err := tm.m.cancel(tm.m.from(tm.worker), protocol.NewULID()); return err }(), protocol.CodeNotFound)
	got, err := tm.m.cancel(tm.m.from(tm.worker), asked.RequestID)
	if err != nil || got.State != protocol.RequestStateCanceled {
		t.Fatalf("cancel = %+v, %v", got, err)
	}
	if !strings.HasPrefix(r.sent(asked.RequestID, tm.coordinator.LaneID, "[canceled ").Body, "[canceled "+asked.RequestID+"]\nThe asker canceled it.\n") {
		t.Fatal("the coordinator's notice")
	}
	refusedWith(t, func() error { _, err := tm.m.cancel(tm.m.from(tm.worker), asked.RequestID); return err }(), protocol.CodeRequestClosed)
}

func TestTheLimitsOfALaneAndTheirNotice(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	from := tm.m.from(tm.coordinator)
	var ids []string
	for range 3 {
		got, err := tm.m.ask(from, ask("Which store?"))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, got.RequestID)
	}
	refused := refusedWith(t, func() error { _, err := tm.m.ask(from, ask("A fourth?")); return err }(), protocol.CodeLimitReached)
	if !strings.Contains(refused.Detail.Message, "3 requests wait for an answer") {
		t.Fatalf("open limit = %q", refused.Detail.Message)
	}
	refusedWith(t, func() error { _, err := tm.m.ask(from, ask("A fifth?")); return err }(), protocol.CodeLimitReached)
	if n := strings.Count(string(r.owner.get(protocol.PathInbox).Body), "limit of owner requests"); n != 1 {
		t.Fatalf("owner notices = %d, want 1", n)
	}
	inbox, err := r.st.ListInbox(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range inbox {
		if m.FromKind == store.FromSystem && (m.AboutLaneID == nil || *m.AboutLaneID != tm.coordinator.LaneID) {
			t.Errorf("the limit's notice is about %v, want the asker %s", m.AboutLaneID, tm.coordinator.LaneID)
		}
	}
	for _, id := range ids {
		if _, err := tm.m.cancel(from, id); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 7 {
		r.clock.Advance(time.Minute)
		got, err := tm.m.ask(from, ask("Again?"))
		if err != nil {
			t.Fatalf("ask %d: %v", i, err)
		}
		if _, err := tm.m.cancel(from, got.RequestID); err != nil {
			t.Fatal(err)
		}
	}
	hourly := refusedWith(t, func() error { _, err := tm.m.ask(from, ask("The eleventh?")); return err }(), protocol.CodeLimitReached)
	if hourly.RetryAfter <= 0 || hourly.RetryAfter > time.Hour {
		t.Fatalf("retry after = %s", hourly.RetryAfter)
	}
}

func TestRedactionAndTheSizeAfterIt(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	a := ask("Is token=abcdefghijklmnop0123 the right one?")
	a.Detail = "the key is sk-ant-api03-" + strings.Repeat("x", 40)
	got, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil || !got.Redacted {
		t.Fatalf("ask = %+v, %v", got, err)
	}
	stored := r.request(got.RequestID)
	if strings.Contains(stored.Question, "abcdefghijklmnop0123") || strings.Contains(*stored.Detail, "sk-ant-") {
		t.Fatalf("stored = %q / %q", stored.Question, *stored.Detail)
	}
}

func TestInboxRulesOfAnOpenRequestsMessage(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	asked, err := tm.m.ask(tm.m.from(tm.coordinator), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	var inbox struct{ Awaiting int }
	raw := r.owner.get(protocol.PathInbox)
	raw.json(t, &inbox)
	if inbox.Awaiting != 1 || !strings.Contains(string(raw.Body), `"request_state":"at_owner"`) || !strings.Contains(string(raw.Body), `"needs_answer":true`) {
		t.Fatalf("inbox = %s", raw.Body)
	}
	mark := r.owner.send(http.MethodPost, protocol.PathInboxMark, protocol.InboxMark{IDs: []string{asked.RequestID}, As: protocol.InboxDismissed})
	if !strings.Contains(string(mark.Body), `"result":"skipped"`) {
		t.Fatalf("mark = %s", mark.Body)
	}
	reply := r.owner.send(http.MethodPost, protocol.PathInboxReply, protocol.InboxReply{IDs: []string{asked.RequestID}, Body: "SQLite"})
	if reply.StatusCode != http.StatusBadRequest || reply.code() != protocol.CodeInvalid {
		t.Fatalf("answer together = %d %s", reply.StatusCode, reply.Body)
	}
	if ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "SQLite"}); ok.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d", ok.StatusCode)
	}
	mark = r.owner.send(http.MethodPost, protocol.PathInboxMark, protocol.InboxMark{IDs: []string{asked.RequestID}, As: protocol.InboxDismissed})
	if !strings.Contains(string(mark.Body), `"result":"unchanged"`) {
		t.Fatalf("mark after the answer = %s", mark.Body)
	}
}

func TestAPausedProjectHoldsTheMessagesAndCancelsNothing(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	if _, err := r.st.SetPaused(r.ctx(), tm.p.ID, true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	asked, err := tm.m.ask(tm.m.from(tm.worker), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	desired, err := tm.m.client.Desired(r.ctx(), tm.m.epoch, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range desired.Messages {
		if item.ID == asked.RequestID {
			t.Fatal("a paused project's worker's request reached its coordinator")
		}
	}
	if got := r.request(asked.RequestID); got.State != protocol.RequestStateAtCoordinator {
		t.Fatalf("state = %s", got.State)
	}
}

func TestTheArtifactRoute(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	page := []byte("<!DOCTYPE html><html><body><script>document.title='x'</script></body></html>")
	files := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"proto.html": page})
	text := tm.m.upload(tm.m.from(tm.worker), map[string][]byte{"notes.txt": []byte("plain\n")})
	if files[0].MediaType != protocol.MediaHTML {
		t.Fatalf("type = %s", files[0].MediaType)
	}
	got := r.owner.get(protocol.PathOwnerAttachments + "/" + files[0].ID + protocol.PathArtifactSuffix)
	if got.StatusCode != http.StatusOK || !bytes.Equal(got.Body, page) {
		t.Fatalf("artifact = %d", got.StatusCode)
	}
	want := map[string]string{
		"Content-Type": "text/html; charset=utf-8",
		"Content-Security-Policy": "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' data: blob:; " +
			"style-src 'unsafe-inline' data: blob:; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; " +
			"frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'",
		"Content-Disposition":          `inline; filename=proto.html`,
		"X-Content-Type-Options":       "nosniff",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Referrer-Policy":              "no-referrer",
		"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), usb=(), serial=(), hid=(), payment=(), clipboard-read=()",
		"Cache-Control":                "private, max-age=86400, immutable",
	}
	for k, v := range want {
		if got.Header.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, got.Header.Get(k), v)
		}
	}
	if other := r.owner.get(protocol.PathOwnerAttachments + "/" + text[0].ID + protocol.PathArtifactSuffix); other.StatusCode != http.StatusNotFound {
		t.Fatalf("a text file's artifact = %d", other.StatusCode)
	}
	download := r.owner.get(protocol.PathOwnerAttachments + "/" + files[0].ID)
	if !strings.HasPrefix(download.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(download.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("the download's headers = %v", download.Header)
	}
}

// The view route shows a PDF or an image inline under the view policy, which no page may frame, and nothing else:
// text, markdown and HTML are 404, whatever the file's name, and a request's view carries view_url for exactly those
// files (messaging.md, "The artifact viewer"). A file that starts as a PDF and holds a page is a PDF, sent as one.
func TestTheViewRoute(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	pdf := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")
	polyglot := []byte("%PDF-1.4\n%<html><body><script>document.title='ran'</script></body></html>\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89")
	files := map[string][]protocol.Attachment{}
	for name, body := range map[string][]byte{
		"report.pdf": pdf, "polyglot.pdf": polyglot, "shot.png": png, "notes.txt": []byte("plain\n"), "spec.md": []byte("# Spec\n"),
		"proto.html": []byte("<!DOCTYPE html><html><body>x</body></html>"), "disguised.pdf": []byte("<html><script>document.title='ran'</script></html>"),
	} {
		files[name] = tm.m.upload(tm.m.from(tm.worker), map[string][]byte{name: body})
	}
	want := map[string]string{
		"Content-Security-Policy":      "sandbox; default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'",
		"X-Content-Type-Options":       "nosniff",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Referrer-Policy":              "no-referrer",
		"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), usb=(), serial=(), hid=(), payment=(), clipboard-read=()",
		"Cache-Control":                "private, max-age=86400, immutable",
	}
	for name, media := range map[string]string{"report.pdf": protocol.MediaPDF, "polyglot.pdf": protocol.MediaPDF, "shot.png": protocol.MediaPNG} {
		a := files[name][0]
		got := r.owner.get(protocol.PathOwnerAttachments + "/" + a.ID + protocol.PathViewSuffix)
		if got.StatusCode != http.StatusOK || got.Header.Get("Content-Type") != media {
			t.Fatalf("%s view = %d %q", name, got.StatusCode, got.Header.Get("Content-Type"))
		}
		if cd := got.Header.Get("Content-Disposition"); cd != "inline; filename="+name {
			t.Errorf("%s Content-Disposition = %q", name, cd)
		}
		for k, v := range want {
			if got.Header.Get(k) != v {
				t.Errorf("%s %s = %q, want %q", name, k, got.Header.Get(k), v)
			}
		}
	}
	if got := files["disguised.pdf"][0].MediaType; got != protocol.MediaHTML {
		t.Fatalf("a page named .pdf is stored as %q, want %q", got, protocol.MediaHTML)
	}
	for _, name := range []string{"notes.txt", "spec.md", "proto.html", "disguised.pdf"} {
		if got := r.owner.get(protocol.PathOwnerAttachments + "/" + files[name][0].ID + protocol.PathViewSuffix); got.StatusCode != http.StatusNotFound {
			t.Errorf("%s view = %d, want 404", name, got.StatusCode)
		}
	}
	// A PDF still downloads from its own route, under the policy that frames nothing.
	download := r.owner.get(protocol.PathOwnerAttachments + "/" + files["report.pdf"][0].ID)
	if !strings.HasPrefix(download.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(download.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("the download's headers = %v", download.Header)
	}
	// Without the owner's session the route is refused like every file's.
	anon, err := http.Get(r.srv.URL + protocol.PathOwnerAttachments + "/" + files["report.pdf"][0].ID + protocol.PathViewSuffix)
	if err != nil {
		t.Fatal(err)
	}
	_ = anon.Body.Close()
	if anon.StatusCode != http.StatusUnauthorized && anon.StatusCode != http.StatusForbidden {
		t.Errorf("anonymous view = %d, want a refusal", anon.StatusCode)
	}

	// The request that carries them names the view route of the PDF and the image only.
	a := ask("Which report?")
	for _, name := range []string{"report.pdf", "shot.png", "notes.txt", "proto.html"} {
		a.Attachments = append(a.Attachments, files[name][0].ID)
	}
	asked, err := tm.m.ask(tm.m.from(tm.worker), a)
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		Request struct {
			Attachments []struct {
				Filename    string `json:"filename"`
				URL         string `json:"url"`
				ViewURL     string `json:"view_url"`
				ArtifactURL string `json:"artifact_url"`
			} `json:"attachments"`
		} `json:"request"`
	}
	r.owner.get(protocol.PathRequests+"/"+asked.RequestID).json(t, &view)
	if len(view.Request.Attachments) != 4 {
		t.Fatalf("attachments = %+v", view.Request.Attachments)
	}
	for _, f := range view.Request.Attachments {
		wantView := ""
		if f.Filename == "report.pdf" || f.Filename == "shot.png" {
			wantView = f.URL + protocol.PathViewSuffix
		}
		if f.ViewURL != wantView {
			t.Errorf("%s view_url = %q, want %q", f.Filename, f.ViewURL, wantView)
		}
	}
}

// The owner's plain Reply to an open request's message reaches the asker as a message, and leaves the message
// waiting: only one of the request's options answers it (owner-requests.md, "Settling the request's messages"). The
// request is then answered as before, its asker and coordinator are told, and the outcome settles the message.
func TestAReplyToAnOpenRequestsMessageLeavesItToTheRequest(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	asked, err := tm.m.ask(tm.m.from(tm.coordinator), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	sent := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, map[string]string{"reply_to": asked.RequestID, "body": "let me think"})
	if sent.StatusCode != http.StatusCreated {
		t.Fatalf("reply = %d %s", sent.StatusCode, sent.Body)
	}
	open, err := r.st.ListOpenMessages(r.ctx(), tm.coordinator.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(open, func(m store.Message) bool { return m.Body == "let me think" }) {
		t.Fatal("the reply did not reach the asker")
	}
	msg, err := r.st.GetMessage(r.ctx(), asked.RequestID)
	if err != nil || msg.State != store.MsgAdmitted || r.request(asked.RequestID).State != protocol.RequestStateAtOwner {
		t.Fatalf("after a reply the message is %s and the request %s, want admitted and at_owner (%v)", msg.State, r.request(asked.RequestID).State, err)
	}
	var inbox struct{ Awaiting int }
	r.owner.get(protocol.PathInbox).json(t, &inbox)
	if inbox.Awaiting != 1 {
		t.Errorf("the inbox counts %d awaiting, want the open request's message", inbox.Awaiting)
	}

	if ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "SQLite"}); ok.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d %s", ok.StatusCode, ok.Body)
	}
	if !strings.HasPrefix(r.sent(asked.RequestID, tm.coordinator.LaneID, "[answer ").Body, "[answer "+asked.RequestID+"] SQLite\n") {
		t.Fatal("the asker's answer")
	}
	if msg, err = r.st.GetMessage(r.ctx(), asked.RequestID); err != nil || msg.State != store.MsgReplied || msg.Reply == nil || !strings.HasPrefix(*msg.Reply, "Request answered") {
		t.Errorf("after the answer the message is %s with reply %v (%v)", msg.State, msg.Reply, err)
	}
}

// An ask may name the tracker item it is about: stored as asked, shown in the owner's view, and refused past 200
// bytes or on two lines before anything is stored.
func TestAnAskNamesItsItem(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	a := ask("Raise the print budget?")
	a.Item = "Print budget"
	got, err := tm.m.ask(tm.m.from(tm.coordinator), a)
	if err != nil {
		t.Fatal(err)
	}
	if stored := r.request(got.RequestID); stored.Item == nil || *stored.Item != "Print budget" {
		t.Fatalf("stored item = %v", stored.Item)
	}
	var view struct {
		Request struct {
			Item string `json:"item"`
		} `json:"request"`
	}
	r.owner.get(protocol.PathRequests+"/"+got.RequestID).json(t, &view)
	if view.Request.Item != "Print budget" {
		t.Fatalf("view = %+v", view.Request)
	}
	long := ask("Too long?")
	long.Item = strings.Repeat("x", protocol.MaxRequestItem+1)
	refusedWith(t, func() error { _, err := tm.m.ask(tm.m.from(tm.coordinator), long); return err }(), protocol.CodeTooLarge)
	lines := ask("Two lines?")
	lines.Item = "K1\nK2"
	refusedWith(t, func() error { _, err := tm.m.ask(tm.m.from(tm.coordinator), lines); return err }(), protocol.CodeInvalid)
	atLimit := ask("At the limit?")
	atLimit.Item = strings.Repeat("x", protocol.MaxRequestItem)
	if _, err := tm.m.ask(tm.m.from(tm.coordinator), atLimit); err != nil {
		t.Fatalf("an item of 200 bytes: %v", err)
	}
}

// A worker of a stream asks the stream's live coordinator, else the project's, else the owner; a worker without a
// stream never asks a stream's coordinator, and a stream's coordinator asks the owner (owner-requests.md, "Who asks,
// and where it goes").
func TestAStreamsWorkerAsksItsStreamsCoordinator(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha")
	p := r.project("shop")
	stream := func(name string) store.Stream {
		t.Helper()
		s, err := r.st.CreateStream(r.ctx(), p.ID, store.NewStream{Name: name, Paths: []string{"services/" + strings.ToLower(name) + "/"}}, store.OwnerActor(ownerLogin))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	billing, web, search := stream("Billing"), stream("Web"), stream("Search")
	project := r.launched(m, p.ID, store.RoleCoordinator, "")
	billingCoord := r.launchedIn(m, p.ID, store.RoleCoordinator, project.LaneID, billing.ID)
	// Search's coordinator has no pane and no socket: nothing can reach it.
	nextPID++
	pid, started := nextPID, r.clock.Now().UnixMilli()
	searchCoord, _, err := r.st.DiscoverSession(r.ctx(), store.Discovered{
		MachineID: m.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator, State: store.StateIdle, StreamID: search.ID,
		StateSource: store.StateSourceRegistry, PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/repo", ProviderSessionID: "psid-" + r.st.NewID(),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name  string
		asker store.Session
		to    string
		lane  string
	}{
		{"a worker of a stream with its own coordinator", r.launchedIn(m, p.ID, store.RoleWorker, project.LaneID, billing.ID), "coordinator:shop/billing", billingCoord.LaneID},
		{"the stream coordinator's own worker", r.launchedIn(m, p.ID, store.RoleWorker, billingCoord.LaneID, billing.ID), "coordinator:shop/billing", billingCoord.LaneID},
		{"a worker of a stream without a coordinator", r.launchedIn(m, p.ID, store.RoleWorker, project.LaneID, web.ID), "coordinator:shop", project.LaneID},
		{"a worker of a stream whose coordinator cannot receive", r.launchedIn(m, p.ID, store.RoleWorker, searchCoord.LaneID, search.ID), "coordinator:shop", project.LaneID},
		{"a worker without a stream", r.launched(m, p.ID, store.RoleWorker, billingCoord.LaneID), "coordinator:shop", project.LaneID},
		{"a stream's coordinator", billingCoord, "owner", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := m.ask(m.from(c.asker), ask("Which store?"))
			if err != nil {
				t.Fatal(err)
			}
			if got.To != c.to {
				t.Fatalf("to = %s, want %s", got.To, c.to)
			}
			if req := r.request(got.RequestID); req.CoordinatorLaneID == nil && c.lane != "" || req.CoordinatorLaneID != nil && *req.CoordinatorLaneID != c.lane {
				t.Fatalf("request's coordinator = %v, want %q", req.CoordinatorLaneID, c.lane)
			}
		})
	}

	// Without the project's coordinator, a stream's worker still asks its stream's coordinator, and a worker without
	// a stream asks the owner: a stream's coordinator is never the project's.
	if _, _, err := r.st.EndSession(r.ctx(), project.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		asker store.Session
		to    string
	}{
		{r.launchedIn(m, p.ID, store.RoleWorker, billingCoord.LaneID, billing.ID), "coordinator:shop/billing"},
		{r.launchedIn(m, p.ID, store.RoleWorker, billingCoord.LaneID, web.ID), "owner"},
		{r.launched(m, p.ID, store.RoleWorker, billingCoord.LaneID), "owner"},
	} {
		if got, err := m.ask(m.from(c.asker), ask("Which store?")); err != nil || got.To != c.to {
			t.Errorf("ask = %+v, %v; want to %s", got, err, c.to)
		}
	}
}
