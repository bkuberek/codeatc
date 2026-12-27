package messaging_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A project message that the owner sends through a machine's route (`atc send --to project:<slug>` at a shell, which
// an agent that passes for the owner can also run) is limited as an owner broadcast: at most 50 recipients, and the
// 30 broadcasts an hour of the browser's route, in one budget (messaging.md, "Why browser only"). The owner's project
// message from the browser's New message dialog is neither limited nor counted.

// crowd records n sessions of a project, each with a way to receive.
func (r *rig) crowd(m *machine, p store.Project, n int) []store.Session {
	r.t.Helper()
	out := make([]store.Session, n)
	for i := range out {
		name := fmt.Sprintf("crowd-%02d", i)
		out[i] = r.session(m, seat{name: name, role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/" + name + ".sock"})
	}
	return out
}

// 50 sessions that receive pass and 51 are invalid, as for a broadcast; a session that cannot receive does not count,
// and is named in the answer and in the event. The same message from the browser's dialog has no cap.
func TestOwnerProjectMessageFromAShellIsCappedAtFiftyRecipients(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("demo")
	crowd := r.crowd(alpha, p, 51)
	noRoute := r.session(alpha, seat{name: "no-route", role: store.RoleWorker, project: p.ID})

	_, err := alpha.asOwner(to("project:demo", "everyone"))
	refused := refusedWith(t, err, protocol.CodeInvalid)
	if refused.Status != http.StatusBadRequest || !strings.Contains(refused.Message, "at most 50") || !strings.Contains(refused.Message, "matches 51") {
		t.Errorf("51 recipients: %+v", refused)
	}
	if n, err := r.st.CountProjectMessages(r.ctx(), p.ID, 0); err != nil || n != 0 {
		t.Errorf("the refusal stored %d messages, %v", n, err)
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 0 {
		t.Errorf("the refusal wrote %d broadcast events", n)
	}

	// The browser's dialog sends the owner's project message to all 51: no cap, no event, not counted.
	web := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: "project:demo", Body: "from the dialog"})
	var webSent protocol.SendReply
	web.json(t, &webSent)
	if web.StatusCode != http.StatusCreated || len(webSent.Messages) != 51 || len(webSent.Skipped) != 1 {
		t.Fatalf("the browser's project message = %d %s", web.StatusCode, web.Body)
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 0 {
		t.Errorf("the browser's project message wrote %d broadcast events", n)
	}
	if rate := r.mustPreview(protocol.BroadcastSelect{}).Rate; rate.Used != 0 {
		t.Errorf("the browser's project message was counted: %+v", rate)
	}

	// With one session ended, 50 receive.
	if _, _, err := r.st.EndSession(r.ctx(), crowd[0].LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	got, err := alpha.asOwner(to("project:demo", "fifty"))
	if err != nil {
		t.Fatalf("50 recipients: %v", err)
	}
	if got.Duplicate || got.BroadcastID == "" || len(got.Messages) != 50 || len(got.Skipped) != 1 || got.Skipped[0].LaneID != noRoute.LaneID {
		t.Fatalf("answer = %+v", got)
	}

	// The console records it as the owner's broadcast: the event is what the rate counts, and the list shows it.
	events := r.eventsOf(protocol.EventMessageBroadcastSent)
	if len(events) != 1 {
		t.Fatalf("broadcast events = %d", len(events))
	}
	ev := events[0]
	var data protocol.BroadcastSent
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		t.Fatal(err)
	}
	rows := r.rows(got.BroadcastID)
	if ev.Actor.Kind != store.ActorOwner || ev.Actor.ID != ownerLogin || ev.Subject.Kind != store.SubjectMessage || ev.Subject.ID != got.BroadcastID ||
		data.Select.Project != "demo" || data.Select.ProjectID != p.ID || data.Select.Role != "" || len(data.Select.Lanes) != 0 ||
		len(data.Recipients) != 50 || len(data.MessageIDs) != 50 || data.Kind != protocol.MessageInstruction || data.BodyBytes != len("fifty") {
		t.Errorf("event = %+v\n%s", ev, ev.Data)
	}
	if len(data.Skipped) != 1 {
		t.Fatalf("skipped = %+v", data.Skipped)
	}
	if skip := data.Skipped[0]; skip.LaneID != noRoute.LaneID || skip.Handle != noRoute.Handle || skip.Code != protocol.SkipNoRoute ||
		!strings.Contains(skip.Reason, "no messaging socket") {
		t.Errorf("skipped = %+v", skip)
	}
	if len(rows) != 50 {
		t.Fatalf("rows = %d", len(rows))
	}
	for i, row := range rows {
		if row.Address != "project:demo" || row.FromKind != store.FromOwner || data.MessageIDs[i] == "" || *row.ToLaneID == noRoute.LaneID {
			t.Fatalf("row %d = %+v", i, row)
		}
	}
	if strings.Contains(string(ev.Data), "fifty") {
		t.Errorf("the event holds the body: %s", ev.Data)
	}
	var list struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
	}
	r.owner.get(protocol.PathBroadcasts).json(t, &list)
	if len(list.Broadcasts) != 1 || list.Broadcasts[0].ID != got.BroadcastID || list.Broadcasts[0].Body != "fifty" || !list.Broadcasts[0].Kept ||
		list.Broadcasts[0].Counts.Recipients != 50 || list.Broadcasts[0].Counts.Skipped != 1 || list.Broadcasts[0].Select.Project != "demo" {
		t.Errorf("list = %+v", list.Broadcasts)
	}
	if v := r.broadcastView(got.BroadcastID); len(v.Recipients) != 50 || len(v.Skipped) != 1 || v.Skipped[0].Handle != noRoute.Handle || v.Counts.Purged != 0 {
		t.Errorf("view = %+v", v)
	}
	if rate := r.mustPreview(protocol.BroadcastSelect{}).Rate; rate.Used != 1 {
		t.Errorf("rate = %+v", rate)
	}
}

// The owner's 30 broadcasts an hour are one budget for the browser's route and a project message from a shell: the
// 31st through either is limit_reached with the time to wait. A retry is no new broadcast; a message of the browser's
// dialog and a message to one session are not broadcasts.
func TestOwnerProjectMessagesFromAShellShareTheBroadcastRate(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("demo")
	a := r.claude(alpha, "a")
	r.session(alpha, seat{name: "b", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/b.sock"})
	r.session(alpha, seat{name: "c", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/c.sock"})
	sel := protocol.BroadcastSelect{Lanes: []string{a.LaneID}}
	preview := r.mustPreview(sel)

	var shell []protocol.SendReply
	for i := range protocol.MaxBroadcastsPerWindow {
		r.clock.Advance(10 * time.Second)
		if i%2 == 0 {
			if got := r.post(confirmed(sel, preview, fmt.Sprintf("browser %d", i))); got.StatusCode != http.StatusCreated {
				t.Fatalf("broadcast %d = %d %s", i, got.StatusCode, got.Body)
			}
			continue
		}
		got, err := alpha.asOwner(to("project:demo", fmt.Sprintf("shell %d", i)))
		if err != nil {
			t.Fatalf("project message %d: %v", i, err)
		}
		shell = append(shell, got)
	}
	oldest := t0.Add(10 * time.Second)
	if rate := r.mustPreview(sel).Rate; rate.Used != 30 || rate.Max != 30 {
		t.Fatalf("rate = %+v", rate)
	}
	stored, err := r.st.CountProjectMessages(r.ctx(), p.ID, 0)
	if err != nil {
		t.Fatal(err)
	}

	r.clock.Advance(10 * time.Second)
	wait := oldest.Add(time.Hour).Sub(r.clock.Now())
	_, err = alpha.asOwner(to("project:demo", "one too many"))
	refused := refusedWith(t, err, protocol.CodeLimitReached)
	if refused.Status != http.StatusTooManyRequests || refused.RetryAfter != wait {
		t.Errorf("the 31st from a shell = %+v, want a wait of %s", refused, wait)
	}
	if got := r.post(confirmed(sel, preview, "one too many")); got.StatusCode != http.StatusTooManyRequests || got.code() != protocol.CodeLimitReached {
		t.Errorf("the 31st from the browser = %d %s", got.StatusCode, got.Body)
	}
	if n, _ := r.st.CountProjectMessages(r.ctx(), p.ID, 0); n != stored {
		t.Errorf("the refusals stored %d messages", n-stored)
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 30 {
		t.Errorf("broadcast events = %d", n)
	}

	// A retry of a stored project message is that message, and is not counted.
	retry, err := alpha.asOwner(protocol.SendBody{ID: shell[0].BroadcastID, To: "project:demo", Body: "retry"})
	if err != nil || !retry.Duplicate || retry.BroadcastID != shell[0].BroadcastID || len(retry.Messages) != 2 || !slices.Equal(retry.Messages, shell[0].Messages) {
		t.Errorf("retry = %+v, %v", retry, err)
	}
	// What is no broadcast is not refused: the browser's dialog, and a message to one session from a shell.
	if got := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: "project:demo", Body: "from the dialog"}); got.StatusCode != http.StatusCreated {
		t.Errorf("the browser's project message at the limit = %d %s", got.StatusCode, got.Body)
	}
	if _, err := alpha.asOwner(to("lane:"+a.LaneID, "to one session")); err != nil {
		t.Errorf("a message to one session at the limit: %v", err)
	}
	if rate := r.mustPreview(sel).Rate; rate.Used != 30 {
		t.Errorf("rate after them = %+v", rate)
	}

	// A millisecond early is refused, and on the dot the shell sends again.
	r.clock.Advance(wait - time.Millisecond)
	_, err = alpha.asOwner(to("project:demo", "not yet"))
	refusedWith(t, err, protocol.CodeLimitReached)
	r.clock.Advance(time.Millisecond)
	if _, err := alpha.asOwner(to("project:demo", "now")); err != nil {
		t.Fatalf("once the oldest is an hour old: %v", err)
	}
	if rate := r.mustPreview(sel).Rate; rate.Used != 30 {
		t.Errorf("rate after the next = %+v", rate)
	}
}
