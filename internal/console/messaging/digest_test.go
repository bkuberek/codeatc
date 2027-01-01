package messaging_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// digestRig is a project that holds its coordinator's notices for 30 minutes, with a coordinator and a worker on alpha.
func digestRig(t *testing.T) (*rig, *machine, store.Session, store.Session) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	economy := json.RawMessage(`{"digest_hold_minutes": 30}`)
	if _, err := r.st.UpdateProject(r.ctx(), p.ID, store.ProjectUpdate{Economy: &economy}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	coord := r.session(alpha, seat{provider: store.ProviderCodex, name: "lead", role: store.RoleCoordinator, project: p.ID})
	worker := r.session(alpha, seat{provider: store.ProviderCodex, name: "w1", role: store.RoleWorker, project: p.ID})
	return r, alpha, coord, worker
}

var digestSeq int64

func (r *rig) fromWorker(worker, coord store.Session, kind, body string) store.Message {
	r.t.Helper()
	digestSeq++
	m, _, err := r.st.CreateMessage(r.ctx(), store.NewMessage{Address: "lane:" + coord.LaneID, ToLaneID: coord.LaneID,
		FromKind: store.FromSession, FromID: worker.LaneID, SenderSeq: digestSeq, Kind: kind, Body: body})
	if err != nil {
		r.t.Fatal(err)
	}
	return m
}

func (m *machine) item(id string) (protocol.MessageItem, bool) {
	for _, item := range m.desired().Messages {
		if item.ID == id {
			return item, true
		}
	}
	return protocol.MessageItem{}, false
}

// A held notice is not offered; the next report carries it in its body, after its own text (messaging.md, "Digest").
func TestADigestRidesAlongWithTheNextWakingMessage(t *testing.T) {
	r, alpha, coord, worker := digestRig(t)
	held := r.fromWorker(worker, coord, store.MsgNotice, "rebased on main, FYI")
	if _, ok := alpha.item(held.ID); ok {
		t.Fatal("a held notice was offered to the machine")
	}
	report := r.fromWorker(worker, coord, store.MsgAnswer, "done: pushed feat/x")
	item, ok := alpha.item(report.ID)
	if !ok {
		t.Fatal("the report was not offered")
	}
	want := "done: pushed feat/x\n\n[atc digest: 1 held message rides along]\n--- " + held.ID + " from "
	if !strings.HasPrefix(item.Body, want) || !strings.HasSuffix(item.Body, " · kind notice\nrebased on main, FYI") {
		t.Fatalf("the report's body = %q", item.Body)
	}
	if len(item.Body) > protocol.MaxMessageBody {
		t.Fatalf("the body is %d bytes", len(item.Body))
	}
	if _, ok := alpha.item(held.ID); ok {
		t.Fatal("a carried notice is offered on its own as well")
	}
}

// Deliver now sends what is held as one digest of the console; the session's JSON counts what is held.
func TestDeliverNowSendsTheHeldMessagesAsOneDigest(t *testing.T) {
	r, alpha, coord, worker := digestRig(t)
	a := r.fromWorker(worker, coord, store.MsgNotice, "first")
	b := r.fromWorker(worker, coord, store.MsgNotice, "second")
	var view struct {
		Session struct {
			Held int `json:"held"`
		} `json:"session"`
	}
	r.owner.get("/v1/sessions/"+coord.LaneID).json(t, &view)
	if view.Session.Held != 2 {
		t.Fatalf("held = %d, want 2", view.Session.Held)
	}
	got := r.owner.send(http.MethodPost, "/v1/sessions/"+coord.LaneID+"/digest", nil)
	if got.StatusCode != http.StatusOK {
		t.Fatalf("deliver now = %d %s", got.StatusCode, got.Body)
	}
	var out struct {
		DigestID *string `json:"digest_id"`
		Held     int     `json:"held"`
	}
	got.json(t, &out)
	if out.DigestID == nil {
		t.Fatal("deliver now made no digest")
	}
	item, ok := alpha.item(*out.DigestID)
	if !ok || item.From.Kind != protocol.FromSystem || !strings.HasPrefix(item.Body, "[atc digest] 2 held messages") ||
		!strings.Contains(item.Body, a.ID) || !strings.Contains(item.Body, b.ID) {
		t.Fatalf("digest item = %+v (offered %v)", item, ok)
	}
	// Nothing held is no digest.
	got = r.owner.send(http.MethodPost, "/v1/sessions/"+coord.LaneID+"/digest", nil)
	got.json(t, &out)
	if got.StatusCode != http.StatusOK || out.DigestID != nil {
		t.Fatalf("deliver now with nothing held = %d %+v", got.StatusCode, out)
	}
	if got := r.owner.send(http.MethodPost, "/v1/sessions/"+store.SystemActor.ID+"x/digest", nil); got.StatusCode != http.StatusNotFound {
		t.Fatalf("deliver now for no session = %d", got.StatusCode)
	}
}

// The console's job flushes a digest once its oldest message has waited the hold.
func TestTheHoldEndsInADigest(t *testing.T) {
	r, alpha, coord, worker := digestRig(t)
	held := r.fromWorker(worker, coord, store.MsgNotice, "waiting on CI")
	r.clock.Advance(30 * time.Minute)
	if !testwait.Until(10*time.Second, 10*time.Millisecond, func() bool {
		m, err := r.st.GetMessage(r.ctx(), held.ID)
		return err == nil && m.DigestID != nil
	}) {
		t.Fatal("the hold passed and no digest carried the notice")
	}
	m := r.stored(held.ID)
	if item, ok := alpha.item(*m.DigestID); !ok || !strings.Contains(item.Body, "waiting on CI") {
		t.Fatalf("the digest = %+v (offered %v)", item, ok)
	}
}

// The carried text stays within the 8 KiB body of desired state: what does not fit whole is named by its ID.
func TestCarriedTextFitsTheBodyLimit(t *testing.T) {
	r, alpha, coord, worker := digestRig(t)
	long := strings.Repeat("x", 3000)
	var ids []string
	for range 5 {
		ids = append(ids, r.fromWorker(worker, coord, store.MsgNotice, long).ID)
	}
	report := r.fromWorker(worker, coord, store.MsgAnswer, "done")
	item, ok := alpha.item(report.ID)
	if !ok {
		t.Fatal("the report was not offered")
	}
	if len(item.Body) > protocol.MaxMessageBody {
		t.Fatalf("the body is %d bytes, over the limit", len(item.Body))
	}
	for _, id := range ids {
		if !strings.Contains(item.Body, id) {
			t.Errorf("carried %s is not named in the body", id)
		}
	}
	if !strings.Contains(item.Body, "more by ID: ") {
		t.Errorf("the body does not name what did not fit: %q", item.Body[len(item.Body)-300:])
	}
}
