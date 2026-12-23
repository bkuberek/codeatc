package link

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// LabRelaunch forwards atc_relaunch: a coordinator starts the next generation of an ended worker it launched. The
// console answers as for atc_launch, or a refusal: forbidden, paused, limit_reached, not_found, invalid,
// conversation_in_use or launch_options_unsupported.
func (c *Client) LabRelaunch(ctx context.Context, req protocol.LabRelaunchRequest) (protocol.LabLaunchReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.LabLaunchReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.LabLaunchReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("relaunches"), in: req, out: &out})
	return out, err
}
