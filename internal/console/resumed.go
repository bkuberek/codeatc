package console

import (
	"context"
	"errors"

	"github.com/bkuberek/codeatc/internal/store"
)

// SessionDetailView is the session of `GET /v1/sessions/{lane_id}`: the view of the lists, with the handle of the
// lane a Resume here lane continues and the lanes resumed from this one, newest first (console-api.md, "Sessions").
type SessionDetailView struct {
	SessionView
	ResumedFromHandle *string             `json:"resumed_from_handle"`
	ResumedAs         []store.ResumedLane `json:"resumed_as"`
}

// sessionDetail reads the links of Resume here both ways: the handle of resumed_from_lane_id by key, and the lanes on
// sessions_resumed_from. The session lists read neither.
func (c *Console) sessionDetail(ctx context.Context, v SessionView) (SessionDetailView, error) {
	out := SessionDetailView{SessionView: v}
	if v.ResumedFromLaneID != nil {
		from, err := c.st.GetSession(ctx, *v.ResumedFromLaneID)
		switch {
		case err == nil:
			out.ResumedFromHandle = &from.Handle
		case !errors.Is(err, store.ErrNotFound):
			return out, err
		}
	}
	as, err := c.st.ResumedAs(ctx, v.LaneID)
	if err != nil {
		return out, err
	}
	out.ResumedAs = as
	return out, nil
}
