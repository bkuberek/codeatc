package messaging_test

import (
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// While notices_in_inbox is off, the inbox's unread count (the Inbox tab's badge) leaves the console's notices out,
// though the inbox still lists them unread; on again, they count (messaging.md, "Owner inbox").
func TestTheInboxCountLeavesHiddenNoticesOut(t *testing.T) {
	r := newRig(t, messaging.WithAttachmentSweepEvery(0))
	alpha := r.machine("alpha")
	worker := r.claude(alpha, "worker")
	if _, err := alpha.as(worker.LaneID, to("owner", "Loading state v2 is ready.")); err != nil {
		t.Fatal(err)
	}
	r.notice("", "", "A queued launch expired.")
	r.notice("", "", "A schedule missed a run.")
	if _, _, unread := r.inbox(); unread != 3 {
		t.Fatalf("unread = %d, want 3 with the notices shown", unread)
	}
	if _, err := r.st.ChangeSettings(r.ctx(), map[string]any{store.SettingNoticesInInbox: false}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	views, _, unread := r.inbox()
	if unread != 1 {
		t.Fatalf("unread = %d, want 1 with the notices hidden", unread)
	}
	still := 0
	for _, v := range views {
		if v.From.Kind == "system" && v.Unread {
			still++
		}
	}
	if still != 2 {
		t.Fatalf("the hidden notices are listed unread %d times, want 2: %+v", still, views)
	}
	marked := r.owner.send(http.MethodPost, protocol.PathInboxRead, map[string]any{"ids": []string{}})
	var after struct{ Unread int }
	marked.json(t, &after)
	if after.Unread != 1 {
		t.Fatalf("a read's answer = %s, want unread 1", marked.Body)
	}
	if _, err := r.st.ChangeSettings(r.ctx(), map[string]any{store.SettingNoticesInInbox: true}, "owner", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, unread := r.inbox(); unread != 3 {
		t.Fatalf("unread = %d, want 3 once the notices show again", unread)
	}
}
