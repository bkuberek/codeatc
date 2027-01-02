package work_test

import (
	"context"
	"net/http"
	"testing"
)

func TestBrowserConnectionRefreshesWorkSummariesWhenEnabled(t *testing.T) {
	r := newRig(t)
	status, body := r.do(http.MethodPost, "/v1/projects", map[string]any{"slug": "alpha", "name": "Alpha", "tracker_kind": "files", "tracker_ref": "odd/tasks/*.md"})
	if status != http.StatusCreated {
		t.Fatalf("create = %d %s", status, body)
	}
	status, body = r.do(http.MethodPatch, "/v1/settings", map[string]any{"work_summaries_auto_refresh": false})
	if status != http.StatusOK {
		t.Fatalf("disable = %d %s", status, body)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resp := r.request(ctx, http.MethodGet, "/v1/events/stream", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream = %d", resp.StatusCode)
	}
	rows, err := r.st.ListProjectWork(t.Context())
	if err != nil || len(rows) != 0 {
		t.Fatalf("disabled schedule read work: %+v %v", rows, err)
	}
	status, body = r.do(http.MethodPatch, "/v1/settings", map[string]any{"work_summaries_auto_refresh": true})
	if status != http.StatusOK {
		t.Fatalf("enable = %d %s", status, body)
	}
	eventually(t, "scheduled summary error without a tracker machine", func() bool {
		rows, err := r.st.ListProjectWork(t.Context())
		return err == nil && len(rows) == 1 && rows[0].ErrorCode != nil && *rows[0].ErrorCode == "no_tracker_machine"
	})
}
