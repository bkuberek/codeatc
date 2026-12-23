package link

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Progress forwards atc_progress (work.md, "atc_progress"). The console answers what the session's report holds now
// and whether the call changed it, or a refusal: forbidden, lane_ended, invalid or limit_reached.
func (c *Client) Progress(ctx context.Context, req protocol.ProgressRequest) (protocol.ProgressReply, error) {
	if err := protocol.CheckEpochFrom(req.Epoch, req.From); err != nil {
		return protocol.ProgressReply{}, err
	}
	if err := req.Check(); err != nil {
		return protocol.ProgressReply{}, err
	}
	var out protocol.ProgressReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("progress"), in: req, out: &out})
	return out, err
}
