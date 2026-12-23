package link

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Schedules reads the owner's schedules for `atc schedule list` and atc_schedules (schedules.md, "Reading from a
// shell or an agent"). The route acts as no one and answers each action without its body and prompt.
func (c *Client) Schedules(ctx context.Context, epoch int64) (protocol.ScheduleList, error) {
	var out protocol.ScheduleList
	err := c.do(ctx, call{method: http.MethodGet, path: c.machinePath("schedules"), epoch: epoch, out: &out})
	return out, err
}

// Schedule reads one schedule, by ID or name, with its newest runs: runs of the route's default when it is not
// positive.
func (c *Client) Schedule(ctx context.Context, epoch int64, schedule string, runs int) (protocol.ScheduleDetail, error) {
	path := c.machinePath("schedules", url.PathEscape(schedule))
	if runs > 0 {
		path += "?" + url.Values{"runs": {strconv.Itoa(runs)}}.Encode()
	}
	var out protocol.ScheduleDetail
	err := c.do(ctx, call{method: http.MethodGet, path: path, epoch: epoch, out: &out})
	return out, err
}
