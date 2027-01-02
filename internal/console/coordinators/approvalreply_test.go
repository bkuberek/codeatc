package coordinators_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's plain reply to a pending approval's request reaches the coordinator as a message and leaves the
// request waiting for the decision; the decision then answers the request and tells the coordinator.
func TestAReplyToAPendingApprovalReachesTheCoordinatorAndTheDecisionStillDoes(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "do it"})
	if err != nil || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}

	sent := r.do(http.MethodPost, "/v1/messages", map[string]any{"reply_to": reply.ApprovalID, "body": "use beta, not alpha"})
	if sent.status != http.StatusCreated {
		t.Fatalf("reply = %d %s", sent.status, sent.body)
	}
	toCoordinator := func(text string) bool {
		open, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range open {
			if strings.Contains(m.Body, text) {
				return true
			}
		}
		return false
	}
	if !toCoordinator("use beta, not alpha") {
		t.Fatal("the reply did not reach the coordinator")
	}
	desired, err := alpha.client.Desired(t.Context(), alpha.epoch, 0)
	if err != nil || !slicesContainsBody(desired.Messages, "use beta, not alpha") {
		t.Errorf("the reply is not in the coordinator's desired state: %v", err)
	}
	request, err := r.st.GetMessage(t.Context(), reply.ApprovalID)
	if err != nil || request.State != store.MsgAdmitted {
		t.Fatalf("the request after a reply is %s, want admitted until the decision (%v)", request.State, err)
	}
	var inbox struct {
		Messages []struct {
			ID              string `json:"id"`
			ApprovalPending bool   `json:"approval_pending"`
		} `json:"messages"`
	}
	r.do(http.MethodGet, "/v1/inbox", nil).json(t, &inbox)
	for _, m := range inbox.Messages {
		if m.ID == reply.ApprovalID && !m.ApprovalPending {
			t.Error("the inbox no longer shows the request as a pending approval")
		}
	}

	if got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/deny", map[string]string{"note": "not now"}); got.status != http.StatusOK {
		t.Fatalf("deny = %d %s", got.status, got.body)
	}
	eventually(t, "the coordinator to be told the decision", func() bool { return toCoordinator("denied by the owner") })
	if request, _ = r.st.GetMessage(t.Context(), reply.ApprovalID); request.State != store.MsgReplied || !strings.Contains(deref(request.Reply), "denied") {
		t.Errorf("the request after the decision = %s %q", request.State, deref(request.Reply))
	}
	if awaiting, err := r.st.ApprovalsAwaitingNotice(t.Context(), 100); err != nil || len(awaiting) != 0 {
		t.Errorf("approvals awaiting notice = %+v, %v", awaiting, err)
	}
}

func slicesContainsBody(items []protocol.MessageItem, text string) bool {
	for _, m := range items {
		if strings.Contains(m.Body, text) {
			return true
		}
	}
	return false
}
