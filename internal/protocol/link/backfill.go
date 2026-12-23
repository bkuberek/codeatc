package link

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// UsageBackfill posts the daily rows of one ccusage run (metrics.md, "Backfill with ccusage").
func (c *Client) UsageBackfill(ctx context.Context, req protocol.UsageBackfill) (protocol.UsageBackfillReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.UsageBackfillReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.UsageBackfillReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("usage", "daily"), in: req, out: &out})
	return out, err
}
