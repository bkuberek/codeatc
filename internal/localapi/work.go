package localapi

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// PathProgress is the route of atc_progress on the local socket (work.md, "atc_progress"): POST of a
// protocol.ProgressBody, answered with the protocol.ProgressReply. atcd forwards it as the session at the socket.
const PathProgress = "/v1/progress"

// Progress says which item the calling session is on and how it goes. A refusal comes back as *protocol.Error:
// forbidden (the owner at a shell), invalid, lane_ended or limit_reached.
func (c *Client) Progress(ctx context.Context, body protocol.ProgressBody) (protocol.ProgressReply, error) {
	var reply protocol.ProgressReply
	err := c.Call(ctx, http.MethodPost, PathProgress, body, &reply)
	return reply, err
}
