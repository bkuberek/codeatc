package link

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// SendMessage forwards one send. The console answers what it stored, or a refusal the sender can act on: an
// address that names nothing (not_found), a name that names two sessions (ambiguous), a recipient that cannot
// receive (undeliverable) or has ended (lane_ended), and a guard (limit_reached, with the time to wait).
func (c *Client) SendMessage(ctx context.Context, req protocol.SendRequest) (protocol.SendReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.SendReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.SendReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("messages"), in: req, out: &out})
	return out, err
}

// Directory reads the addresses a sender can use now.
func (c *Client) Directory(ctx context.Context, epoch int64) (protocol.Directory, error) {
	var out protocol.Directory
	err := c.do(ctx, call{method: http.MethodGet, path: c.machinePath("directory"), epoch: epoch, out: &out})
	return out, err
}
