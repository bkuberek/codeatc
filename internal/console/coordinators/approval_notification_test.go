package coordinators_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// TestAnApprovalIsDecidedFromAnAlertsButton proves the decision of an alert's Approve or Deny button (notifications.md,
// "Answering from an alert"): the owner's route decides with "source": "notification", approval.decided records it, a
// stale alert changes nothing, the owner's notification_actions setting gates it, and any other source is refused.
func TestAnApprovalIsDecidedFromAnAlertsButton(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	pending := func() string {
		t.Helper()
		reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "do it"})
		if err != nil || reply.ApprovalID == "" {
			t.Fatalf("launch = %+v, %v", reply, err)
		}
		return reply.ApprovalID
	}
	decided := func(id string) map[string]any {
		t.Helper()
		evs, err := r.st.EventsForSubject(t.Context(), store.Subject{Kind: store.SubjectApproval, ID: id}, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.Type == "approval.decided" {
				var data map[string]any
				if err := json.Unmarshal(e.Data, &data); err != nil {
					t.Fatal(err)
				}
				return data
			}
		}
		t.Fatalf("approval %s has no approval.decided", id)
		return nil
	}
	alert := map[string]string{"source": "notification"}

	approved := pending()
	if got := r.do(http.MethodPost, "/v1/approvals/"+approved+"/approve", alert); got.status != http.StatusOK && got.status != http.StatusAccepted {
		t.Fatalf("approve from an alert = %d %s", got.status, got.body)
	}
	if data := decided(approved); data["state"] != store.ApprovalApproved || data["source"] != "notification" {
		t.Fatalf("approval.decided = %v; want approved from a notification", data)
	}
	denied := pending()
	if got := r.do(http.MethodPost, "/v1/approvals/"+denied+"/deny", alert); got.status != http.StatusOK {
		t.Fatalf("deny from an alert = %d %s", got.status, got.body)
	}
	if data := decided(denied); data["state"] != store.ApprovalDenied || data["source"] != "notification" {
		t.Fatalf("approval.decided = %v; want denied from a notification", data)
	}
	if got := r.do(http.MethodPost, "/v1/approvals/"+denied+"/approve", alert); got.status != http.StatusConflict || !hasCode(got, protocol.CodeApprovalClosed) {
		t.Fatalf("a stale alert's approve = %d %s; want 409 approval_closed", got.status, got.body)
	}
	if a, err := r.st.GetApproval(t.Context(), denied); err != nil || a.State != store.ApprovalDenied {
		t.Fatalf("a stale alert changed the approval: %+v, %v", a.State, err)
	}

	other := pending()
	if got := r.do(http.MethodPost, "/v1/approvals/"+other+"/deny", map[string]string{"source": "page"}); got.status != http.StatusBadRequest {
		t.Fatalf("another source = %d %s; want 400", got.status, got.body)
	}
	if _, err := r.st.ChangeSettings(t.Context(), map[string]any{store.SettingNotificationActions: false}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPost, "/v1/approvals/"+other+"/approve", alert); got.status != http.StatusForbidden || !hasCode(got, protocol.CodeForbidden) {
		t.Fatalf("an alert's approve with the setting off = %d %s; want 403 forbidden", got.status, got.body)
	}
	if a, err := r.st.GetApproval(t.Context(), other); err != nil || a.State != store.ApprovalPending {
		t.Fatalf("a refused alert's approve moved the approval to %+v, %v", a.State, err)
	}
	if got := r.do(http.MethodPost, "/v1/approvals/"+other+"/deny", nil); got.status != http.StatusOK {
		t.Fatalf("the page's deny with the setting off = %d %s", got.status, got.body)
	}
	if data := decided(other); data["source"] != nil {
		t.Fatalf("a page's approval.decided = %v; want no source", data)
	}
}

// hasCode says whether an answer is the console's refusal with code.
func hasCode(a answer, code string) bool {
	var body struct {
		Error struct{ Code string } `json:"error"`
	}
	return json.Unmarshal(a.body, &body) == nil && body.Error.Code == code
}
