package messaging_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// a reply that atcd reports with message.report (worker-protocol.md, "message.report") goes to the message row,
// and is text a session wrote, as a reply through POST /v1/send is. The console redacts the one and must redact the
// other before it stores it (security.md, "Secrets in data"), as it redacts the pane lines of a report again "for an
// atcd that did not". The token is fake and built from parts.
func TestAReplyReportedByAtcdIsRedactedBeforeStoring(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	sender := r.claude(alpha, "sender")
	target := r.claude(alpha, "target")
	sent, err := alpha.as(sender.LaneID, to("lane:"+target.LaneID, "which token did the deploy use?"))
	if err != nil {
		t.Fatal(err)
	}
	id := sent.Messages[0].ID
	token := "gh" + "p_" + strings.Repeat("Q6fk", 9)
	alpha.report(
		protocol.MessageReport{MessageID: id, State: protocol.MessageAtWorker},
		protocol.MessageReport{MessageID: id, State: protocol.MessageReplied, Reply: "it used " + token, DeliveredVia: protocol.ViaClaudeSocket},
	)
	m := r.stored(id)
	if m.Reply == nil {
		t.Fatalf("the reply was not stored: %+v", m)
	}
	if strings.Contains(*m.Reply, token) {
		t.Errorf("the stored reply holds the token: %q", *m.Reply)
	}
}
