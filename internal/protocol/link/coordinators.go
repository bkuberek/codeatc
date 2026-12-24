package link

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Hosts reads the machines a coordinator can launch on (coordinators.md, "Tools").
func (c *Client) Hosts(ctx context.Context, epoch int64) (protocol.Hosts, error) {
	var out protocol.Hosts
	err := c.do(ctx, call{method: http.MethodGet, path: c.machinePath("hosts"), epoch: epoch, out: &out})
	return out, err
}

// LabLaunch forwards atc_launch. The console answers the launch it made, the approval it waits on, or a refusal the
// caller can act on: forbidden, paused, limit_reached, not_found or invalid.
func (c *Client) LabLaunch(ctx context.Context, req protocol.LabLaunchRequest) (protocol.LabLaunchReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.LabLaunchReply{}, protocol.Invalid("%s", err.Error())
	}
	req.LabLaunch = req.WithIssueAliases()
	var out protocol.LabLaunchReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("launches"), in: req, out: &out})
	return out, err
}

// LabStop forwards atc_stop.
func (c *Client) LabStop(ctx context.Context, req protocol.LabStopRequest) (protocol.LabStopReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.LabStopReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.LabStopReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("stops"), in: req, out: &out})
	return out, err
}

// LabCommand forwards atc_command. The console answers what it typed, or a refusal: forbidden, paused, busy,
// no_pane, lane_ended, not_found or invalid.
func (c *Client) LabCommand(ctx context.Context, req protocol.LabCommandRequest) (protocol.LabCommandReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.LabCommandReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.LabCommandReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("commands"), in: req, out: &out})
	return out, err
}

// LabScreen forwards atc_screen. The console answers the bottom of the worker's screen, or a refusal: forbidden,
// not_found, lane_ended, no_pane or invalid.
func (c *Client) LabScreen(ctx context.Context, req protocol.LabScreenRequest) (protocol.LabScreenReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.LabScreenReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.LabScreenReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("screen"), in: req, out: &out})
	return out, err
}

// LabAnswer forwards atc_answer. The console answers that the worker's pane took it, or a refusal: forbidden,
// paused, busy, no_pane, lane_ended, not_found or invalid.
func (c *Client) LabAnswer(ctx context.Context, req protocol.LabAnswerRequest) (protocol.LabAnswerReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.LabAnswerReply{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.LabAnswerReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("answers"), in: req, out: &out})
	return out, err
}

// LabProject forwards atc_project.
func (c *Client) LabProject(ctx context.Context, req protocol.LabProjectRequest) (protocol.ProjectSettings, error) {
	if err := req.Validate(); err != nil {
		return protocol.ProjectSettings{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.ProjectSettings
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("project"), in: req, out: &out})
	return out, err
}

// LabSwitch forwards one of the owner's kill switches.
func (c *Client) LabSwitch(ctx context.Context, req protocol.LabSwitchRequest) (protocol.Switches, error) {
	if err := req.Validate(); err != nil {
		return protocol.Switches{}, protocol.Invalid("%s", err.Error())
	}
	var out protocol.Switches
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("switches"), in: req, out: &out})
	return out, err
}

// LabQueue forwards the authenticated launch queue list or cancellation.
func (c *Client) LabQueue(ctx context.Context, req protocol.LabQueueRequest) (protocol.QueueReply, error) {
	if err := req.Validate(); err != nil {
		return protocol.QueueReply{}, protocol.Invalid("%s", err)
	}
	var out protocol.QueueReply
	err := c.do(ctx, call{method: http.MethodPost, path: c.machinePath("launch-queue"), in: req, out: &out})
	return out, err
}
