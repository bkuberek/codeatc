package requests_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// inboxOf reads the owner's inbox: its messages' IDs and states, and the counts of the badge.
func (r *rig) inboxOf(t *testing.T) (ids []string, awaiting, unread int) {
	t.Helper()
	var inbox struct {
		Messages []struct {
			ID    string
			State string
		}
		Awaiting int
		Unread   int
	}
	r.owner.get(protocol.PathInbox).json(t, &inbox)
	for _, m := range inbox.Messages {
		ids = append(ids, m.ID+":"+m.State)
	}
	return ids, inbox.Awaiting, inbox.Unread
}

func TestRequestsAtTheOwnerStayOutOfTheInboxByDefault(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)

	// A coordinator's own request goes to the owner at once; a worker's escalates to the owner.
	direct, err := tm.m.ask(tm.m.from(tm.coordinator), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	asked, err := tm.m.ask(tm.m.from(tm.worker), ask("Which queue?"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tm.m.escalate(tm.m.from(tm.coordinator), asked.RequestID, "the owner knows"); err != nil {
		t.Fatal(err)
	}

	if ids, awaiting, unread := r.inboxOf(t); len(ids) != 0 || awaiting != 0 || unread != 0 {
		t.Fatalf("inbox = %v, %d awaiting, %d unread", ids, awaiting, unread)
	}
	var list struct {
		Requests []struct{ ID, State string }
		AtOwner  int `json:"at_owner"`
	}
	r.owner.get(protocol.PathRequests).json(t, &list)
	if list.AtOwner != 2 || len(list.Requests) != 2 {
		t.Fatalf("the Approvals page's requests = %+v", list)
	}

	// The answers still come back to the askers.
	for _, id := range []string{direct.RequestID, asked.RequestID} {
		ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+id+"/answer", map[string]string{"option": "Postgres"})
		if ok.StatusCode != http.StatusOK {
			t.Fatalf("the owner's answer = %d %s", ok.StatusCode, ok.Body)
		}
	}
	if !strings.HasPrefix(r.sent(asked.RequestID, tm.worker.LaneID, "[answer ").Body, "[answer "+asked.RequestID+"] Postgres") {
		t.Fatal("the worker's answer")
	}
	if !strings.HasPrefix(r.sent(direct.RequestID, tm.coordinator.LaneID, "[answer ").Body, "[answer "+direct.RequestID+"] Postgres") {
		t.Fatal("the coordinator's answer")
	}
	if ids, _, _ := r.inboxOf(t); len(ids) != 0 {
		t.Fatalf("the inbox after the answers = %v", ids)
	}
}

func TestTurningTheSettingOffMovesOpenRequestsOffTheInbox(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	tm := newTeam(r)
	asked, err := tm.m.ask(tm.m.from(tm.coordinator), ask("Which store?"))
	if err != nil {
		t.Fatal(err)
	}
	if ids, awaiting, unread := r.inboxOf(t); len(ids) != 1 || awaiting != 1 || unread != 1 {
		t.Fatalf("inbox with the setting on = %v, %d awaiting, %d unread", ids, awaiting, unread)
	}

	off := r.owner.send(http.MethodPatch, "/v1/settings", map[string]bool{"approvals_in_inbox": false})
	if off.StatusCode != http.StatusOK {
		t.Fatalf("PATCH = %d %s", off.StatusCode, off.Body)
	}
	ids, awaiting, unread := r.inboxOf(t)
	if awaiting != 0 || unread != 0 || len(ids) != 1 || ids[0] != asked.RequestID+":replied" {
		t.Fatalf("inbox after turning it off = %v, %d awaiting, %d unread: the copy is settled, not deleted", ids, awaiting, unread)
	}
	// The request waits on the Approvals page and the owner still answers it.
	if got := r.request(asked.RequestID); got.State != protocol.RequestStateAtOwner {
		t.Fatalf("request = %s", got.State)
	}
	if ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "SQLite"}); ok.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d %s", ok.StatusCode, ok.Body)
	}

	// Turned on again, a new request has its copy.
	on := r.owner.send(http.MethodPatch, "/v1/settings", map[string]bool{"approvals_in_inbox": true})
	if on.StatusCode != http.StatusOK {
		t.Fatalf("PATCH = %d %s", on.StatusCode, on.Body)
	}
	if _, err := tm.m.ask(tm.m.from(tm.coordinator), ask("Which queue?")); err != nil {
		t.Fatal(err)
	}
	if _, awaiting, unread := r.inboxOf(t); awaiting != 1 || unread != 1 {
		t.Fatalf("inbox with the setting on again = %d awaiting, %d unread", awaiting, unread)
	}
}
