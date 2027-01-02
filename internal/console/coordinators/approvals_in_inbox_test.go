package coordinators_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// X172: a launch approval shows on the Approvals page and has no message in the owner's inbox unless the
// approvals_in_inbox setting is on. The owner's decision still settles it and tells the coordinator.
func TestASupervisedLaunchHasNoInboxMessageByDefault(t *testing.T) {
	r := newRig(t)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "vega", "name": "Vega", "repositories": []map[string]any{{"repo_url": "https://github.com/example/vega"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)

	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", BeadsIssue: "g-7", Prompt: "review it"})
	if err != nil || reply.Status != protocol.LabAwaitingApproval || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	if _, err := r.st.GetMessage(t.Context(), reply.ApprovalID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the approval has an inbox message: %v", err)
	}
	var inbox struct {
		Messages []struct{ ID string }
		Awaiting int
		Unread   int
	}
	r.do(http.MethodGet, "/v1/inbox", nil).json(t, &inbox)
	if len(inbox.Messages) != 0 || inbox.Awaiting != 0 || inbox.Unread != 0 {
		t.Fatalf("inbox = %+v", inbox)
	}
	var pending struct {
		Approvals []struct{ ID string }
	}
	r.do(http.MethodGet, "/v1/approvals?state=pending", nil).json(t, &pending)
	if len(pending.Approvals) != 1 || pending.Approvals[0].ID != reply.ApprovalID {
		t.Fatalf("pending approvals = %+v", pending.Approvals)
	}

	// The decision settles it, with no message to move, and the coordinator is told.
	if got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/deny", map[string]string{"note": "not now"}); got.status != http.StatusOK {
		t.Fatalf("deny = %d %s", got.status, got.body)
	}
	told := func() int {
		open, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range open {
			if strings.Contains(m.Body, "(approval "+reply.ApprovalID+"): denied by the owner") {
				n++
			}
		}
		return n
	}
	if !testwait.Until(5*time.Second, time.Millisecond, func() bool { return told() == 1 }) {
		t.Fatalf("the coordinator was told %d times", told())
	}
	coordinators.SuperviseAll(t.Context(), r.coord)
	if told() != 1 {
		t.Fatalf("after another settlement the coordinator was told %d times", told())
	}
	if owed, err := r.st.ApprovalsAwaitingNotice(t.Context(), 10); err != nil || len(owed) != 0 {
		t.Fatalf("a notice is still owed: %+v, %v", owed, err)
	}
}

// With the setting on a launch approval has its inbox message, as before; turning the setting off then settles the
// copy of an approval that still waits and marks it read, the approval stays pending, and its decision still tells the
// coordinator.
func TestTurningTheSettingOffSettlesAnApprovalsInboxMessage(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "vega", "name": "Vega", "repositories": []map[string]any{{"repo_url": "https://github.com/example/vega"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", BeadsIssue: "g-7", Prompt: "review it"})
	if err != nil || reply.ApprovalID == "" {
		t.Fatalf("launch = %+v, %v", reply, err)
	}
	if m, err := r.st.GetMessage(t.Context(), reply.ApprovalID); err != nil || m.State != store.MsgAdmitted || m.ReadAt != nil {
		t.Fatalf("the copy with the setting on = %+v, %v", m, err)
	}

	if got := r.do(http.MethodPatch, "/v1/settings", map[string]bool{"approvals_in_inbox": false}); got.status != http.StatusOK {
		t.Fatalf("PATCH = %d %s", got.status, got.body)
	}
	m, err := r.st.GetMessage(t.Context(), reply.ApprovalID)
	if err != nil || m.State != store.MsgReplied || m.ReadAt == nil {
		t.Fatalf("the copy after turning it off = %+v, %v", m, err)
	}
	if a, err := r.st.GetApproval(t.Context(), reply.ApprovalID); err != nil || a.State != store.ApprovalPending {
		t.Fatalf("approval = %+v, %v", a, err)
	}
	if got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/deny", nil); got.status != http.StatusOK {
		t.Fatalf("deny = %d %s", got.status, got.body)
	}
	if !testwait.Until(5*time.Second, time.Millisecond, func() bool {
		open, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, om := range open {
			if strings.Contains(om.Body, "(approval "+reply.ApprovalID+"): denied by the owner") {
				count++
			}
		}
		return count == 1
	}) {
		t.Fatal("the coordinator was not told exactly once")
	}
	coordinators.SuperviseAll(t.Context(), r.coord)
	open, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, om := range open {
		if strings.Contains(om.Body, "(approval "+reply.ApprovalID+"): denied by the owner") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("outcome notices = %d, want 1", count)
	}
}

// Both the decision handler and a supervisor tick read the same notice owed before either claims it.
func TestConcurrentDecisionAndSupervisorSendOneApprovalNotice(t *testing.T) {
	var armed atomic.Bool
	read := make(chan struct{}, 2)
	release := make(chan struct{})
	r := newRig(t, coordinators.WithTick(time.Hour), coordinators.WithNoticesRead(func() {
		if armed.Load() {
			read <- struct{}{}
			<-release
		}
	}))
	coordinators.StopSupervisor(r.coord)
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	handler := make(chan answer, 1)
	go func() { handler <- r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/deny", nil) }()
	waitRead := func() {
		t.Helper()
		select {
		case <-read:
		case <-time.After(10 * time.Second):
			t.Fatal("settlement never read its snapshot")
		}
	}
	waitRead()
	done := make(chan struct{})
	go func() { defer close(done); coordinators.SuperviseAll(context.Background(), r.coord) }()
	waitRead()
	unblock()
	if got := <-handler; got.status != http.StatusOK {
		t.Fatalf("deny = %d %s", got.status, got.body)
	}
	<-done
	messages, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range messages {
		if strings.Contains(m.Body, "(approval "+reply.ApprovalID+"): denied by the owner") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("outcome notices = %d, want 1", count)
	}
}

// The handler holds its snapshot while the supervisor commits, then pauses before its delivery poke.
func TestSupervisorApprovalNoticeIsVisibleWhenClaimCommits(t *testing.T) {
	var armed atomic.Bool
	var reads atomic.Int32
	handlerRead := make(chan struct{})
	releaseHandler := make(chan struct{})
	committed := make(chan struct{})
	releaseWinner := make(chan struct{})
	var handlerOnce, winnerOnce sync.Once
	unblockHandler := func() { handlerOnce.Do(func() { close(releaseHandler) }) }
	unblockWinner := func() { winnerOnce.Do(func() { close(releaseWinner) }) }
	r := newRig(t, coordinators.WithTick(time.Hour), coordinators.WithNoticesRead(func() {
		if armed.Load() && reads.Add(1) == 1 {
			close(handlerRead)
			<-releaseHandler
		}
	}), coordinators.WithNoticeCommitted(func() {
		if armed.Load() {
			close(committed)
			<-releaseWinner
		}
	}))
	coordinators.StopSupervisor(r.coord)
	t.Cleanup(unblockWinner)
	t.Cleanup(unblockHandler)
	alpha, _ := r.machine("alpha"), r.machine("beta")
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	handler := make(chan answer, 1)
	go func() { handler <- r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/deny", nil) }()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatal("settlement did not reach the barrier")
		}
	}
	wait(handlerRead)
	done := make(chan struct{})
	go func() { defer close(done); coordinators.SuperviseAll(context.Background(), r.coord) }()
	wait(committed)
	assertNotice := func() {
		t.Helper()
		messages, err := r.st.ListOpenMessages(t.Context(), coord.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, msg := range messages {
			if strings.Contains(msg.Body, "(approval "+reply.ApprovalID+"): denied by the owner") {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("committed outcome notices = %d, want 1", count)
		}
		if owed, err := r.st.ApprovalsAwaitingNotice(t.Context(), 10); err != nil || len(owed) != 0 {
			t.Fatalf("claim not committed: %+v, %v", owed, err)
		}
	}
	assertNotice()
	unblockHandler()
	if got := <-handler; got.status != http.StatusOK {
		t.Fatalf("deny = %d %s", got.status, got.body)
	}
	assertNotice()
	unblockWinner()
	wait(done)
	coordinators.SuperviseAll(t.Context(), r.coord)
	assertNotice()
}
