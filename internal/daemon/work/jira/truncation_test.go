package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestSnapshotCapMetadata(t *testing.T) {
	for _, deployment := range []string{"cloud", "data_center"} {
		for _, total := range []int{500, 501, 650} {
			t.Run(fmt.Sprintf("%s/%d", deployment, total), func(t *testing.T) {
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
					issues := []map[string]any{}
					end := min(start+100, total)
					for n := start; n < end; n++ {
						issues = append(issues, map[string]any{"key": fmt.Sprintf("PRJ-%d", n+1), "fields": map[string]any{"summary": "Example", "status": map[string]any{"name": "Open", "statusCategory": map[string]any{"key": "new"}}}})
					}
					next := ""
					if end < total {
						next = strconv.Itoa(end)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"issues": issues, "nextPageToken": next, "isLast": end == total, "startAt": start, "total": total})
				})
				frame, err := reader.Snapshot(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				dropped := total - 500
				lowerBound := deployment == "cloud" && dropped > 0
				if lowerBound {
					dropped = 1
				}
				if len(frame.Items) != 500 || frame.Dropped != dropped || frame.DroppedLowerBound != lowerBound || calls != 5 {
					t.Fatalf("items=%d dropped=%d lower_bound=%t calls=%d; want 500 %d %t 5", len(frame.Items), frame.Dropped, frame.DroppedLowerBound, calls, dropped, lowerBound)
				}
			})
		}
	}
}
