package localapi

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// PathRelaunch answers POST of a protocol.LabRelaunch with the protocol.LabLaunchReply: atc_relaunch, a coordinator's
// relaunch of an ended worker it launched. An atcd older than release A2 answers 404.
const PathRelaunch = "/v1/relaunch"

// Relaunch asks for the next generation of an ended worker as whoever atcd takes this process to be. Only a
// coordinator may; the owner at a shell is refused 403 forbidden.
func (c *Client) Relaunch(ctx context.Context, in protocol.LabRelaunch) (protocol.LabLaunchReply, error) {
	var out protocol.LabLaunchReply
	err := c.Call(ctx, http.MethodPost, PathRelaunch, in, &out)
	return out, err
}
