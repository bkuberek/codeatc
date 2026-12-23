package localapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// PathSchedules answers GET with the protocol.ScheduleList, and PathSchedules + "/{schedule}" (an ID or a name)
// with the protocol.ScheduleDetail, with an optional ?runs=<n> (schedules.md, "Reading from a shell or an agent").
// The routes only read: atcd forwards them to the console's machine routes, which leave out the actions' bodies and
// prompts, and no route of the socket changes a schedule.
const PathSchedules = "/v1/schedules"

// Schedules reads the owner's schedules.
func (c *Client) Schedules(ctx context.Context) (protocol.ScheduleList, error) {
	var out protocol.ScheduleList
	err := c.Call(ctx, http.MethodGet, PathSchedules, nil, &out)
	return out, err
}

// Schedule reads one schedule, by ID or name, with its newest runs; runs that is not positive asks for the
// default.
func (c *Client) Schedule(ctx context.Context, name string, runs int) (protocol.ScheduleDetail, error) {
	path := PathSchedules + "/" + url.PathEscape(name)
	if runs > 0 {
		path += "?" + url.Values{"runs": {strconv.Itoa(runs)}}.Encode()
	}
	var out protocol.ScheduleDetail
	err := c.Call(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
