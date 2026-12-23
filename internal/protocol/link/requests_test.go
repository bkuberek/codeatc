package link_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// The four request calls go to the machine routes of the spec, with the bearer credential and the body of the
// protocol, and what the console answers comes back; a call of no shape never leaves.
func TestRequestCallsUseTheMachineRoutes(t *testing.T) {
	id := protocol.NewULID()
	from := protocol.SendFrom{Kind: protocol.FromSession, LaneID: protocol.NewULID(), Generation: 2}
	console := newFakeConsole()
	var asked protocol.AskRequest
	console.handle(protocol.PatternAskRequest, func(w http.ResponseWriter, r *http.Request) {
		if err := protocol.DecodeBody(w, r, &asked); err != nil {
			protocol.WriteError(w, err)
			return
		}
		protocol.WriteJSON(w, http.StatusCreated, protocol.AskReply{RequestID: asked.ID, ThreadID: asked.ID, State: protocol.RequestStateAtOwner, To: "owner"})
	})
	var answered protocol.AnswerRequestRequest
	console.handle(protocol.PatternAnswerRequest, func(w http.ResponseWriter, r *http.Request) {
		if err := protocol.DecodeBody(w, r, &answered); err != nil {
			protocol.WriteError(w, err)
			return
		}
		protocol.WriteJSON(w, http.StatusOK, protocol.RequestActionReply{RequestID: r.PathValue("request_id"), State: protocol.RequestStateAnswered, Option: answered.Option})
	})
	console.handle(protocol.PatternEscalateRequest, func(w http.ResponseWriter, r *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.RequestActionReply{RequestID: r.PathValue("request_id"), State: protocol.RequestStateAtOwner})
	})
	console.handle(protocol.PatternCancelRequest, func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteError(w, protocol.NewError(protocol.CodeRequestClosed, "the request was answered"))
	})
	client := newClient(t, console.serve(t).URL)
	ctx := context.Background()

	ask := protocol.RequestAsk{ID: id, Question: "Which?", Options: []string{"A", "B"}, Kind: protocol.RequestDecision}
	got, err := client.AskRequest(ctx, protocol.AskRequest{Epoch: 3, From: from, RequestAsk: ask})
	if err != nil || got.RequestID != id || got.To != "owner" {
		t.Fatalf("ask: %+v, %v", got, err)
	}
	if seen := console.last(t); seen.Path != "/v1/machines/"+testMachine+"/requests" || seen.Authorization != "Bearer "+testCredential {
		t.Errorf("ask went to %+v", seen)
	}
	if asked.Epoch != 3 || asked.From != from || asked.Question != "Which?" {
		t.Errorf("the console got %+v", asked)
	}

	reply, err := client.AnswerRequest(ctx, id, protocol.AnswerRequestRequest{Epoch: 3, From: from, RequestAnswerBody: protocol.RequestAnswerBody{Option: "A", Comment: "ok"}})
	if err != nil || reply.State != protocol.RequestStateAnswered || reply.Option != "A" || answered.Comment != "ok" {
		t.Fatalf("answer: %+v, %v", reply, err)
	}
	if seen := console.last(t); seen.Path != "/v1/machines/"+testMachine+"/requests/"+id+"/answer" {
		t.Errorf("answer went to %+v", seen)
	}
	reply, err = client.EscalateRequest(ctx, id, protocol.EscalateRequestRequest{Epoch: 3, From: from})
	if err != nil || reply.State != protocol.RequestStateAtOwner {
		t.Fatalf("escalate: %+v, %v", reply, err)
	}
	if seen := console.last(t); seen.Path != "/v1/machines/"+testMachine+"/requests/"+id+"/escalate" {
		t.Errorf("escalate went to %+v", seen)
	}
	// A refusal of the console comes back with its code.
	if _, err := client.CancelRequest(ctx, id, protocol.CancelRequestRequest{Epoch: 3, From: from}); !protocol.IsCode(err, protocol.CodeRequestClosed) {
		t.Fatalf("cancel: %v", err)
	}

	before := console.count()
	bad := ask
	bad.Options = []string{"only one"}
	for name, err := range map[string]error{
		"an ask of no shape":       second(client.AskRequest(ctx, protocol.AskRequest{Epoch: 3, From: from, RequestAsk: bad})),
		"an ask with no epoch":     second(client.AskRequest(ctx, protocol.AskRequest{From: from, RequestAsk: ask})),
		"an ask from no one":       second(client.AskRequest(ctx, protocol.AskRequest{Epoch: 3, RequestAsk: ask})),
		"an answer with no option": second(client.AnswerRequest(ctx, id, protocol.AnswerRequestRequest{Epoch: 3, From: from})),
		"an answer of a bad ID":    second(client.AnswerRequest(ctx, "../x", protocol.AnswerRequestRequest{Epoch: 3, From: from, RequestAnswerBody: protocol.RequestAnswerBody{Option: "A"}})),
		"a note that is too long":  second(client.EscalateRequest(ctx, id, protocol.EscalateRequestRequest{Epoch: 3, From: from, RequestEscalateBody: protocol.RequestEscalateBody{Note: string(make([]byte, 801))}})),
		"a cancel with no epoch":   second(client.CancelRequest(ctx, id, protocol.CancelRequestRequest{From: from})),
	} {
		if err == nil {
			t.Errorf("%s was sent", name)
		}
	}
	if console.count() != before {
		t.Error("a call of no shape reached the console")
	}
}

func second[T any](_ T, err error) error { return err }

var _ link.Link = (*link.Client)(nil)
