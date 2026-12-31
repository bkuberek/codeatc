package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// capFake serves `open` open issues (keys 1..open) for the open query and `closed` resolved issues (keys after the
// open ones) for the closed query, newest resolution first, the way Jira answers the two JQL queries.
func capFake(t *testing.T, deployment string, open, closed int, jqls *[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		jql := q.Get("jql")
		*jqls = append(*jqls, jql)
		first, total, category := 1, open, "new"
		if strings.Contains(jql, "statusCategory = Done") {
			first, total, category = open+1, closed, "done"
		}
		start := 0
		if deployment == "data_center" {
			start, _ = strconv.Atoi(q.Get("startAt"))
		} else if token := q.Get("nextPageToken"); token != "" {
			start, _ = strconv.Atoi(token)
		}
		limit, _ := strconv.Atoi(q.Get("maxResults"))
		end := min(start+limit, total)
		issues := []map[string]any{}
		for n := start; n < end; n++ {
			issues = append(issues, map[string]any{"key": fmt.Sprintf("PRJ-%d", first+n), "fields": map[string]any{
				"summary": "Example", "status": map[string]any{"name": "S", "statusCategory": map[string]any{"key": category}}}})
		}
		next := ""
		if end < total {
			next = strconv.Itoa(end)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issues": issues, "nextPageToken": next, "isLast": end >= total, "startAt": start, "total": total})
	}
}

func TestOpenIssuesComeBeforeClosedAtTheCap(t *testing.T) {
	for _, deployment := range []string{"cloud", "data_center"} {
		for _, tc := range []struct {
			name                 string
			open, closed         int
			items, dropped       int
			lowerBound, wantOpen bool
		}{
			{"closed_fill_the_rest", 3, 600, 500, 103, false, true},
			{"open_exactly_cap_closed_dropped", 500, 4, 500, 4, false, true},
			{"open_over_cap", 650, 10, 500, 150 + 10, false, true},
			{"everything_fits", 20, 30, 50, 0, false, true},
		} {
			t.Run(deployment+"/"+tc.name, func(t *testing.T) {
				var jqls []string
				reader, _ := newTestReader(t, deployment, capFake(t, deployment, tc.open, tc.closed, &jqls))
				frame, err := reader.Snapshot(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				wantDropped, wantLower := tc.dropped, tc.lowerBound
				if deployment == "cloud" && wantDropped > 0 {
					// Cloud counts only a minimum: one for the first pass that stopped short, else one for the closed probe.
					wantDropped, wantLower = 1, true
					if tc.open+tc.closed > 500 && tc.open < 500 {
						wantDropped = 1
					}
				}
				if len(frame.Items) != tc.items || frame.Dropped != wantDropped || frame.DroppedLowerBound != wantLower {
					t.Fatalf("items=%d dropped=%d lower_bound=%t; want %d %d %t", len(frame.Items), frame.Dropped, frame.DroppedLowerBound, tc.items, wantDropped, wantLower)
				}
				for n := 1; n <= min(tc.open, 500); n++ {
					id := fmt.Sprintf("PRJ-%d", n)
					if slices.IndexFunc(frame.Items, func(item protocol.WorkItem) bool { return item.ID == id }) < 0 {
						t.Fatalf("open issue %s missing from the snapshot", id)
					}
				}
				if !strings.Contains(jqls[0], "statusCategory != Done") || strings.Contains(jqls[0], "resolved") {
					t.Fatalf("the first query is not the open one: %q", jqls[0])
				}
				if closed := jqls[len(jqls)-1]; !(deployment == "cloud" && tc.open > 500) && !strings.Contains(closed, "statusCategory = Done AND resolved >= -14d ORDER BY resolved DESC") {
					t.Fatalf("the last query is not the closed one: %q", closed)
				}
			})
		}
	}
}

// The hunt's case: PRJ-1..500 resolved, PRJ-501 open.
func TestOpenIssueKeptWhenManyClosed(t *testing.T) {
	var jqls []string
	reader, _ := newTestReader(t, "cloud", capFake(t, "cloud", 1, 700, &jqls))
	frame, err := reader.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(frame.Items) != 500 || frame.Items[0].ID != "PRJ-1" || frame.Items[0].State == protocol.WorkDone {
		t.Fatalf("items=%d first=%+v", len(frame.Items), frame.Items[0])
	}
}
