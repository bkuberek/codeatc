package requests_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// answeredData is the data of the request's request.answered event.
func answeredData(r *rig, id string) map[string]any {
	r.t.Helper()
	events, err := r.st.EventsForSubject(r.ctx(), store.Subject{Kind: store.SubjectRequest, ID: id}, 0, 100)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, e := range events {
		if e.Type == protocol.EventRequestAnswered {
			var data map[string]any
			if err := json.Unmarshal(e.Data, &data); err != nil {
				r.t.Fatal(err)
			}
			return data
		}
	}
	r.t.Fatalf("request %s has no request.answered", id)
	return nil
}

// approvalAsk is a request of kind approval with the given options.
func approvalAsk(options ...string) protocol.RequestAsk {
	a := ask("Merge the release branch?", options...)
	a.Kind = protocol.RequestApproval
	return a
}

// TestTheOwnerAnswersFromAnAlertsButton proves the answer of an alert's Approve or Deny button (notifications.md,
// "Answering from an alert"): the console maps the choice to the option itself, the worker gets that option, and
// request.answered records the source; a page's answer records none.
func TestTheOwnerAnswersFromAnAlertsButton(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	for _, c := range []struct {
		options []string
		choice  string
		want    string
	}{
		{[]string{"Yes", "No"}, protocol.ChoiceApprove, "Yes"},
		{[]string{"Decline", "Go ahead"}, protocol.ChoiceDeny, "Decline"},
		{[]string{"Reject", "accept"}, protocol.ChoiceApprove, "accept"},
	} {
		asked, err := tm.m.ask(tm.m.from(tm.coordinator), approvalAsk(c.options...))
		if err != nil {
			t.Fatal(err)
		}
		ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"choice": c.choice, "source": "notification"})
		if ok.StatusCode != http.StatusOK {
			t.Fatalf("%q %s = %d %s", c.options, c.choice, ok.StatusCode, ok.Body)
		}
		if line := r.sent(asked.RequestID, tm.coordinator.LaneID, "[answer ").Body; !strings.HasPrefix(line, "[answer "+asked.RequestID+"] "+c.want+"\n") {
			t.Fatalf("%q %s: the asker got %q; want %s", c.options, c.choice, line, c.want)
		}
		if data := answeredData(r, asked.RequestID); data["source"] != "notification" {
			t.Fatalf("request.answered = %v; want source notification", data)
		}
	}
	asked, err := tm.m.ask(tm.m.from(tm.coordinator), approvalAsk("Yes", "No"))
	if err != nil {
		t.Fatal(err)
	}
	if ok := r.owner.send(http.MethodPost, protocol.PathRequests+"/"+asked.RequestID+"/answer", map[string]string{"option": "No"}); ok.StatusCode != http.StatusOK {
		t.Fatalf("a page's answer = %d %s", ok.StatusCode, ok.Body)
	}
	if data := answeredData(r, asked.RequestID); data["source"] != nil {
		t.Fatalf("a page's request.answered = %v; want no source", data)
	}
}

// TestAnAlertsAnswerIsRefusedWhenNothingMapsOrTheSettingIsOff proves that a choice never answers an option nobody
// mapped, a stale alert changes nothing, and the owner's notification_actions setting gates the alert's answer.
func TestAnAlertsAnswerIsRefusedWhenNothingMapsOrTheSettingIsOff(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	path := func(id string) string { return protocol.PathRequests + "/" + id + "/answer" }
	decision, err := tm.m.ask(tm.m.from(tm.coordinator), ask("Approve the plan?", "Yes", "No"))
	if err != nil {
		t.Fatal(err)
	}
	three, err := tm.m.ask(tm.m.from(tm.coordinator), approvalAsk("Yes", "No", "Later"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{decision.RequestID, three.RequestID} {
		bad := r.owner.send(http.MethodPost, path(id), map[string]string{"choice": "approve", "source": "notification"})
		if bad.StatusCode != http.StatusBadRequest || bad.code() != protocol.CodeInvalid {
			t.Fatalf("a choice on %s = %d %s; want 400 invalid", id, bad.StatusCode, bad.Body)
		}
		if got := r.request(id); got.State != store.RequestAtOwner {
			t.Fatalf("a refused choice moved %s to %s", id, got.State)
		}
	}
	for _, body := range []map[string]string{{"choice": "maybe"}, {"choice": "approve", "option": "Yes"}, {"choice": "approve", "source": "page"}} {
		if bad := r.owner.send(http.MethodPost, path(decision.RequestID), body); bad.StatusCode != http.StatusBadRequest {
			t.Fatalf("%v = %d %s; want 400", body, bad.StatusCode, bad.Body)
		}
	}

	stale, err := tm.m.ask(tm.m.from(tm.coordinator), approvalAsk("Approve", "Deny"))
	if err != nil {
		t.Fatal(err)
	}
	if ok := r.owner.send(http.MethodPost, path(stale.RequestID), map[string]string{"option": "Deny"}); ok.StatusCode != http.StatusOK {
		t.Fatalf("the page's answer = %d %s", ok.StatusCode, ok.Body)
	}
	late := r.owner.send(http.MethodPost, path(stale.RequestID), map[string]string{"choice": "approve", "source": "notification"})
	if late.StatusCode != http.StatusConflict || late.code() != protocol.CodeRequestClosed {
		t.Fatalf("a stale alert's answer = %d %s; want 409 request_closed", late.StatusCode, late.Body)
	}
	if got := r.request(stale.RequestID); got.AnswerIndex == nil || *got.AnswerIndex != 1 {
		t.Fatalf("a stale alert changed the answer: %+v", got.AnswerIndex)
	}

	if _, err := r.st.ChangeSettings(r.ctx(), map[string]any{store.SettingNotificationActions: false}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	off, err := tm.m.ask(tm.m.from(tm.coordinator), approvalAsk("Yes", "No"))
	if err != nil {
		t.Fatal(err)
	}
	refused := r.owner.send(http.MethodPost, path(off.RequestID), map[string]string{"choice": "approve", "source": "notification"})
	if refused.StatusCode != http.StatusForbidden || refused.code() != protocol.CodeForbidden {
		t.Fatalf("an alert's answer with the setting off = %d %s; want 403 forbidden", refused.StatusCode, refused.Body)
	}
	if got := r.request(off.RequestID); got.State != store.RequestAtOwner {
		t.Fatalf("a refused alert's answer moved the request to %s", got.State)
	}
	if ok := r.owner.send(http.MethodPost, path(off.RequestID), map[string]string{"option": "Yes"}); ok.StatusCode != http.StatusOK {
		t.Fatalf("the page's answer with the setting off = %d %s", ok.StatusCode, ok.Body)
	}
}
