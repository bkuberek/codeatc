package localapi

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The routes of owner requests on the local socket (owner-requests.md, "Tools and commands"). atcd forwards each to
// the console as the caller it identifies at the socket.
const (
	// PathRequests answers POST of an AskRequest with the protocol.AskReply: 201, or 200 for a repeat of the same
	// request ID.
	PathRequests = "/v1/requests"
	// PathRequestAnswer, PathRequestEscalate and PathRequestCancel follow PathRequests + "/{request_id}": they answer
	// POST of a protocol.RequestAnswerBody, a protocol.RequestEscalateBody and no body with a
	// protocol.RequestActionReply.
	PathRequestAnswer   = "/answer"
	PathRequestEscalate = "/escalate"
	PathRequestCancel   = "/cancel"
)

// RequestPath is the route of an action on a request: PathRequests, the request's ID and the action's suffix.
func RequestPath(requestID, action string) string { return PathRequests + "/" + requestID + action }

// AskRequest is the body of PathRequests: the request as atc_ask makes it, and the files to attach to it by path
// (owner-requests.md, "Files"). atcd reads each file as a snapshot, uploads the snapshots and forwards the ask with
// the IDs the console gives, so a request through the socket never names attachment IDs itself. A relative path is
// read against the asking session's working directory, not the caller's.
type AskRequest struct {
	protocol.RequestAsk
	Files []string `json:"files,omitempty"`
}

// Ask asks an owner request as the session atcd takes this process to be. A refusal comes back as *protocol.Error:
// forbidden (the owner at a shell, or a file that may not be attached), invalid, too_large, limit_reached (with the
// time to wait for the hourly limit), lane_ended or unavailable.
func (c *Client) Ask(ctx context.Context, req AskRequest) (protocol.AskReply, error) {
	var reply protocol.AskReply
	client := c.http
	if len(req.Files) > 0 {
		client = c.long
	}
	err := c.call(ctx, client, http.MethodPost, PathRequests, req, &reply)
	return reply, err
}

// AnswerRequest answers a request that waits on the caller, its coordinator. A refusal comes back as
// *protocol.Error: forbidden, not_found, request_closed, request_escalated or invalid.
func (c *Client) AnswerRequest(ctx context.Context, requestID string, body protocol.RequestAnswerBody) (protocol.RequestActionReply, error) {
	var reply protocol.RequestActionReply
	err := c.Call(ctx, http.MethodPost, RequestPath(requestID, PathRequestAnswer), body, &reply)
	return reply, err
}

// EscalateRequest passes a request that waits on the caller, its coordinator, to the owner.
func (c *Client) EscalateRequest(ctx context.Context, requestID string, body protocol.RequestEscalateBody) (protocol.RequestActionReply, error) {
	var reply protocol.RequestActionReply
	err := c.Call(ctx, http.MethodPost, RequestPath(requestID, PathRequestEscalate), body, &reply)
	return reply, err
}

// CancelRequest cancels the caller's own open request.
func (c *Client) CancelRequest(ctx context.Context, requestID string) (protocol.RequestActionReply, error) {
	var reply protocol.RequestActionReply
	err := c.Call(ctx, http.MethodPost, RequestPath(requestID, PathRequestCancel), struct{}{}, &reply)
	return reply, err
}
