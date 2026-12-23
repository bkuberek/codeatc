package link

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// AskRequest forwards atc_ask (owner-requests.md, "Checks"; worker-protocol.md, "Owner requests"). The console
// answers the request it stored, with 200 and Duplicate for a repeat of the same ID by the same asker, or a refusal
// the asker can act on: forbidden, lane_ended, invalid, too_large or limit_reached (with the time to wait).
func (c *Client) AskRequest(ctx context.Context, req protocol.AskRequest) (protocol.AskReply, error) {
	if err := protocol.CheckEpochFrom(req.Epoch, req.From); err != nil {
		return protocol.AskReply{}, err
	}
	if err := protocol.CheckRequest(req.RequestAsk); err != nil {
		return protocol.AskReply{}, err
	}
	var out protocol.AskReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("requests"), in: req, out: &out})
	return out, err
}

// AnswerRequest forwards atc_answer_request. The console answers the request's new state, or a refusal: forbidden,
// not_found, request_closed, request_escalated or invalid.
func (c *Client) AnswerRequest(ctx context.Context, requestID string, req protocol.AnswerRequestRequest) (protocol.RequestActionReply, error) {
	if err := checkRequestCall(requestID, req.Epoch, req.From); err != nil {
		return protocol.RequestActionReply{}, err
	}
	if err := req.Check(); err != nil {
		return protocol.RequestActionReply{}, err
	}
	var out protocol.RequestActionReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("requests", requestID, "answer"), in: req, out: &out})
	return out, err
}

// EscalateRequest forwards atc_escalate, with the refusals of AnswerRequest.
func (c *Client) EscalateRequest(ctx context.Context, requestID string, req protocol.EscalateRequestRequest) (protocol.RequestActionReply, error) {
	if err := checkRequestCall(requestID, req.Epoch, req.From); err != nil {
		return protocol.RequestActionReply{}, err
	}
	if err := protocol.CheckNote(req.Note); err != nil {
		return protocol.RequestActionReply{}, err
	}
	var out protocol.RequestActionReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("requests", requestID, "escalate"), in: req, out: &out})
	return out, err
}

// CancelRequest forwards atc_cancel_request, with the refusals of AnswerRequest.
func (c *Client) CancelRequest(ctx context.Context, requestID string, req protocol.CancelRequestRequest) (protocol.RequestActionReply, error) {
	if err := checkRequestCall(requestID, req.Epoch, req.From); err != nil {
		return protocol.RequestActionReply{}, err
	}
	var out protocol.RequestActionReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("requests", requestID, "cancel"), in: req, out: &out})
	return out, err
}

// checkRequestCall checks what every machine route of a request carries: the request's ID, which is a path
// element and so must be a ULID, the epoch and the sender.
func checkRequestCall(requestID string, epoch int64, from protocol.SendFrom) *protocol.Error {
	if !protocol.ValidULID(requestID) {
		return protocol.Invalid("a request is named by its ID, a ULID")
	}
	return protocol.CheckEpochFrom(epoch, from)
}
