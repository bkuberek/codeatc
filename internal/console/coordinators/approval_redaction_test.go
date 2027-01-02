package coordinators_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// security.md, "Secrets in data": no secrets go into messages or events, and the console redacts text with the
// shape of a credential before it stores a body. The owner's note on an approval is free text like an owner
// request's comment (which owner-requests.md redacts), yet it is stored, put in approval.decided, and sent to the
// coordinator in a console notice as it was typed. The token is fake and built from parts.
func TestAnApprovalNoteIsRedactedBeforeItReachesEventsAndTheCoordinator(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "do it"})
	if err != nil || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	token := "gh" + "p_" + strings.Repeat("Q6fk", 9)
	if got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/deny", map[string]string{"note": "not now, and rotate " + token}); got.status != http.StatusOK {
		t.Fatalf("deny = %d %s", got.status, got.body)
	}

	evs, err := r.st.EventsOfType(t.Context(), "approval.decided", 0, 10)
	if err != nil || len(evs) != 1 {
		t.Fatalf("approval.decided = %+v, %v", evs, err)
	}
	if strings.Contains(string(evs[0].Data), token) {
		t.Errorf("approval.decided holds the token: %s", evs[0].Data)
	}
	eventually(t, "the coordinator to be told the decision", func() bool {
		open, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range open {
			if strings.Contains(m.Body, "denied by the owner") {
				if strings.Contains(m.Body, token) {
					t.Errorf("the coordinator's notice holds the token: %q", m.Body)
				}
				return true
			}
		}
		return false
	})
}

// the inbox message of a launch approval is a message of the coordinator session to the owner (from_kind
// session), and its body quotes the opening prompt the coordinator wrote. The console stores it without the
// redaction every other session message gets (security.md, "Secrets in data").
func TestAnApprovalsInboxMessageIsRedactedBeforeStoring(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	token := "gh" + "p_" + strings.Repeat("Q6fk", 9)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: "push with GH_TOKEN " + token})
	if err != nil || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	m, err := r.st.GetMessage(t.Context(), reply.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	if m.FromKind != "session" {
		t.Fatalf("the approval's message is from %s", m.FromKind)
	}
	if strings.Contains(m.Body, token) {
		t.Errorf("the stored inbox message holds the token:\n%s", m.Body)
	}
}

// the inbox message quotes at most 1500 bytes of the prompt. A token that starts before that cut and ends after it
// must not leave its first part behind: the prompt is redacted before it is cut, not after.
func TestAPromptTokenAcrossTheExcerptCutLeavesNoPiece(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "eta", "name": "Eta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/eta"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	token := "gh" + "p_" + strings.Repeat("Q6fk", 9)
	prompt := strings.Repeat("x ", 745) + token + " and then more text to pass the cut"
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "claude", Prompt: prompt})
	if err != nil || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	m, err := r.st.GetMessage(t.Context(), reply.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.Body, "Q6fk") || strings.Contains(m.Body, "ghp_") {
		t.Errorf("the stored inbox message holds a piece of the token:\n%s", m.Body)
	}
	if !strings.Contains(m.Body, "[redacted:") {
		t.Errorf("the stored inbox message has no redaction marker:\n%s", m.Body)
	}
}
