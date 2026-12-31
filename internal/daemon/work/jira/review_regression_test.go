package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestReviewJiraCapReportsDropped(t *testing.T) {
	for _, deployment := range []string{"cloud", "data_center"} {
		t.Run(deployment, func(t *testing.T) {
			calls := 0
			reader, _ := newTestReader(t, deployment, func(w http.ResponseWriter, req *http.Request) {
				if strings.Contains(req.URL.Query().Get("jql"), "statusCategory = Done") {
					_, _ = w.Write([]byte(`{"issues":[],"isLast":true,"startAt":0,"total":0}`))
					return
				}
				start := calls * 100
				calls++
				if deployment == "data_center" {
					start, _ = strconv.Atoi(req.URL.Query().Get("startAt"))
				}
				var issues []map[string]any
				for n := start; n < start+100 && n < 501; n++ {
					issues = append(issues, map[string]any{"key": fmt.Sprintf("PRJ-%d", n+1), "fields": map[string]any{"summary": "Example", "status": map[string]any{"name": "Open", "statusCategory": map[string]any{"key": "new"}}}})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"issues": issues, "nextPageToken": fmt.Sprint(calls), "isLast": false, "startAt": start, "total": 501})
			})
			snap, err := reader.Snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Items) != 500 || snap.Dropped < 1 {
				t.Fatalf("501 eligible issues: returned=%d dropped=%d calls=%d", len(snap.Items), snap.Dropped, calls)
			}
		})
	}
}
