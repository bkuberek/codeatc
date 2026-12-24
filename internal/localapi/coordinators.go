package localapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The routes of the coordinator tools and the owner's kill switches on the local socket (coordinators.md, "Tools").
// atcd forwards each to the console as the caller it identifies at the socket.
const (
	// PathHosts answers GET with the protocol.Hosts: the machines with their state and headroom.
	PathHosts = "/v1/hosts"
	// PathLaunch answers POST of a protocol.LabLaunch with the protocol.LabLaunchReply.
	PathLaunch = "/v1/launch"
	// PathStop answers POST of a protocol.LabStop with the protocol.LabStopReply.
	PathStop = "/v1/stop"
	// PathCommand answers POST of a protocol.LabCommand with the protocol.LabCommandReply.
	PathCommand = "/v1/command"
	// PathScreen answers POST of a protocol.LabScreen with the protocol.LabScreenReply.
	PathScreen = "/v1/screen"
	// PathAnswer answers POST of a protocol.LabAnswer with the protocol.LabAnswerReply.
	PathAnswer = "/v1/answer"
	// PathProject answers GET, with an optional ?project=<slug>, with the protocol.ProjectSettings.
	PathProject = "/v1/project"
	// PathSwitch answers POST of a protocol.LabSwitch with the protocol.Switches; only the owner flips one.
	PathSwitch = "/v1/switch"
)

// Hosts reads the machines a coordinator can launch on.
func (c *Client) Hosts(ctx context.Context) (protocol.Hosts, error) {
	var out protocol.Hosts
	err := c.Call(ctx, http.MethodGet, PathHosts, nil, &out)
	return out, err
}

// Launch asks for a worker as whoever atcd takes this process to be: a project's coordinator, or the owner. A
// refusal comes back as *protocol.Error: forbidden, paused, limit_reached, not_found or invalid.
func (c *Client) Launch(ctx context.Context, in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
	var out protocol.LabLaunchReply
	err := c.Call(ctx, http.MethodPost, PathLaunch, in.WithIssueAliases(), &out)
	return out, err
}

// Stop asks for a session to stop.
func (c *Client) Stop(ctx context.Context, in protocol.LabStop) (protocol.LabStopReply, error) {
	var out protocol.LabStopReply
	err := c.Call(ctx, http.MethodPost, PathStop, in, &out)
	return out, err
}

// Command types a slash command at the prompt of a worker of the caller's project; only a coordinator may. A
// refusal comes back as *protocol.Error: forbidden, paused, busy, no_pane, lane_ended, not_found or invalid.
func (c *Client) Command(ctx context.Context, in protocol.LabCommand) (protocol.LabCommandReply, error) {
	var out protocol.LabCommandReply
	err := c.Call(ctx, http.MethodPost, PathCommand, in, &out)
	return out, err
}

// Screen reads the bottom of the screen of a worker of the caller's project; only a coordinator may. A refusal
// comes back as *protocol.Error: forbidden, not_found, lane_ended, no_pane or invalid.
func (c *Client) Screen(ctx context.Context, in protocol.LabScreen) (protocol.LabScreenReply, error) {
	var out protocol.LabScreenReply
	err := c.Call(ctx, http.MethodPost, PathScreen, in, &out)
	return out, err
}

// Answer types an answer at a worker of the caller's project that waits on input; only a coordinator may. A refusal
// comes back as *protocol.Error: forbidden, paused, busy, no_pane, lane_ended, not_found or invalid.
func (c *Client) Answer(ctx context.Context, in protocol.LabAnswer) (protocol.LabAnswerReply, error) {
	var out protocol.LabAnswerReply
	err := c.Call(ctx, http.MethodPost, PathAnswer, in, &out)
	return out, err
}

// Project reads a project's settings and limits: the caller's own project when project is empty.
func (c *Client) Project(ctx context.Context, project string) (protocol.ProjectSettings, error) {
	path := PathProject
	if project != "" {
		path += "?" + url.Values{"project": {project}}.Encode()
	}
	var out protocol.ProjectSettings
	err := c.Call(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// Switch flips one of the owner's kill switches.
func (c *Client) Switch(ctx context.Context, in protocol.LabSwitch) (protocol.Switches, error) {
	var out protocol.Switches
	err := c.Call(ctx, http.MethodPost, PathSwitch, in, &out)
	return out, err
}

// PathQueue lists or cancels launches through the authenticated local daemon.
const PathQueue = "/launch-queue"

// Queue lists launches; ID selects cancellation instead.
func (c *Client) Queue(ctx context.Context, in protocol.LabQueue) (protocol.QueueReply, error) {
	var out protocol.QueueReply
	err := c.Call(ctx, http.MethodPost, PathQueue, in, &out)
	return out, err
}
