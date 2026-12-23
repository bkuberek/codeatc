package daemon_test

import (
	"context"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// atc_progress is forwarded as the session of the caller, in the open session's epoch; a body of no shape never
// leaves atcd.
func TestLocalProgressForwardsAsTheSession(t *testing.T) {
	lane := protocol.NewULID()
	rr := startRequests(t, true, lane, "work")
	body := protocol.ProgressBody{Item: "bd-42", State: protocol.WorkInReview, Note: "PR #41 open"}
	got, err := rr.client.Progress(context.Background(), body)
	if err != nil || !got.Changed || got.Item != "bd-42" {
		t.Fatalf("progress = %+v, %v", got, err)
	}
	rr.stub.mu.Lock()
	forwarded := append([]protocol.ProgressRequest(nil), rr.stub.progress...)
	rr.stub.mu.Unlock()
	if len(forwarded) != 1 || forwarded[0].Epoch != 1 || forwarded[0].From != (protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 3}) ||
		forwarded[0].ProgressBody != body {
		t.Fatalf("forwarded = %+v", forwarded)
	}
	if _, err := rr.client.Progress(context.Background(), protocol.ProgressBody{State: "todo"}); refusalOf(t, err).Code() != protocol.CodeInvalid {
		t.Fatalf("a state of no shape = %v", err)
	}
	rr.stub.mu.Lock()
	defer rr.stub.mu.Unlock()
	if len(rr.stub.progress) != 1 {
		t.Fatalf("atcd forwarded %d calls", len(rr.stub.progress))
	}
}
