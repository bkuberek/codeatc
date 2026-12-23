package terminal_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// ownerUpload stores an upload of the owner, as POST /v1/attachments does.
func ownerUpload(t *testing.T, e *env, name string) string {
	t.Helper()
	a, err := e.st.CreateAttachment(e.ctx(), store.NewAttachment{Filename: name, MediaType: protocol.MediaPNG, SizeBytes: 64,
		SHA256: strings.Repeat("cd", 32), UploadedByKind: store.FromOwner, UploadedByID: ownerLogin})
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}

type deliveryAnswer struct {
	Delivery struct {
		store.FileDelivery
		Expired bool `json:"expired"`
	} `json:"delivery"`
}

// The owner's file delivery routes (terminal.md, "Files from the browser"): the refusals in their order, the
// confirmation of an observed session, the item desired state offers, a repeat, and the outcome atcd reports.
func TestTheFileDeliveryRoutes(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	lane := observedLane(t, m, 4242)
	owner := e.owner()
	path := "/v1/sessions/" + lane + "/files"
	files := []string{ownerUpload(t, e, "a.png"), ownerUpload(t, e, "b.png")}
	body := func(id string, ids []string, confirm string) map[string]any {
		return map[string]any{"id": id, "attachments": ids, "confirm": confirm}
	}

	for name, c := range map[string]struct {
		path string
		body map[string]any
		code string
	}{
		"not a ULID":   {path, body("x", files, "observed"), protocol.CodeInvalid},
		"no files":     {path, body(protocol.NewULID(), nil, "observed"), protocol.CodeInvalid},
		"six files":    {path, body(protocol.NewULID(), make([]string, 6), "observed"), protocol.CodeInvalid},
		"unknown lane": {"/v1/sessions/" + protocol.NewULID() + "/files", body(protocol.NewULID(), files, "observed"), protocol.CodeNotFound},
		"unconfirmed":  {path, body(protocol.NewULID(), files, ""), protocol.CodeObservedConfirmationRequired},
		"older atcd":   {path, body(protocol.NewULID(), files, "observed"), protocol.CodeTerminalFilesUnsupported},
	} {
		if r := owner.post(c.path, c.body); r.code() != c.code {
			t.Errorf("%s: %d %s, want %s", name, r.StatusCode, r.Body, c.code)
		}
	}
	m.reopen(protocol.FeatureOwnerOverride, protocol.FeatureTerminals, protocol.FeatureTerminalFiles)
	if r := owner.post(path, body(protocol.NewULID(), []string{protocol.NewULID()}, "observed")); r.code() != protocol.CodeInvalid {
		t.Errorf("an unknown upload: %d %s", r.StatusCode, r.Body)
	}

	id := protocol.NewULID()
	r := owner.post(path, body(id, files, "observed"))
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("the delivery = %d %s", r.StatusCode, r.Body)
	}
	var got deliveryAnswer
	r.json(t, &got)
	if got.Delivery.State != protocol.DeliveryPending || got.Delivery.FileCount != 2 || got.Delivery.Machine != "beta" || got.Delivery.Expired {
		t.Errorf("the delivery = %+v", got.Delivery)
	}
	items := m.desired().FileDeliveries
	if len(items) != 1 || items[0].DeliveryID != id || items[0].LaneID != lane || items[0].TmuxTarget != "main:@1.%1" || len(items[0].Files) != 2 {
		t.Fatalf("desired = %+v", items)
	}
	if r := owner.post(path, body(id, files, "observed")); r.StatusCode != http.StatusOK {
		t.Errorf("a repeat = %d %s", r.StatusCode, r.Body)
	}
	if r := owner.post(path, body(id, files[:1], "observed")); r.code() != protocol.CodeDeliveryIDConflict {
		t.Errorf("another request under the ID = %d %s", r.StatusCode, r.Body)
	}

	// atcd reports the outcome; the delivery settles and leaves desired state.
	m.upload(protocol.EventTerminalFilesDelivered, lane, 1, protocol.TerminalFilesDelivered{DeliveryID: id, FileCount: 2, TotalBytes: 128})
	owner.get("/v1/file-deliveries/"+id).json(t, &got)
	if got.Delivery.State != protocol.DeliveryDelivered || got.Delivery.SettledAt == nil {
		t.Errorf("settled = %+v", got.Delivery)
	}
	if items := m.desired().FileDeliveries; len(items) != 0 {
		t.Errorf("a settled delivery is desired: %+v", items)
	}
	if r := owner.get("/v1/file-deliveries/" + protocol.NewULID()); r.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown delivery = %d", r.StatusCode)
	}

	// A machine terminal: refused while pending, as an attach is.
	var opened struct{ Terminal store.Terminal }
	owner.post("/v1/machines/beta/terminals", struct{}{}).json(t, &opened)
	tpath := "/v1/terminals/" + opened.Terminal.ID + "/files"
	if r := owner.post(tpath, body(protocol.NewULID(), []string{ownerUpload(t, e, "c.png")}, "")); r.code() != protocol.CodeTerminalPending {
		t.Errorf("a pending terminal: %d %s", r.StatusCode, r.Body)
	}

	// An unreachable machine takes no delivery.
	time.Sleep(10 * time.Millisecond)
	if _, err := e.st.MarkUnreachable(e.ctx(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if r := owner.post(path, body(protocol.NewULID(), []string{ownerUpload(t, e, "d.png")}, "observed")); r.code() != protocol.CodeMachineUnreachable {
		t.Errorf("an unreachable machine: %d %s", r.StatusCode, r.Body)
	}
}
