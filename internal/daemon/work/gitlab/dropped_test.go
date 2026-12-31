package gitlab

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Without an X-Total header the dropped count is a guess: the snapshot reports it as a lower bound.
func TestDroppedWithoutTotalsIsLowerBound(t *testing.T) {
	r, _ := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, req *http.Request) {
		page, _ := strconv.Atoi(req.URL.Query().Get("page"))
		nodes := []map[string]any{}
		if req.URL.Query().Get("state") == "opened" {
			for i := 0; i < 100; i++ {
				nodes = append(nodes, map[string]any{"iid": (page-1)*100 + i + 1, "title": "Example", "state": "opened"})
			}
			w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
		} else {
			w.Header().Set("X-Next-Page", "")
		}
		_ = json.NewEncoder(w).Encode(nodes)
	})
	snapshot, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Items) != 500 || snapshot.Dropped < 1 {
		t.Fatalf("items=%d dropped=%d", len(snapshot.Items), snapshot.Dropped)
	}
	if !snapshot.DroppedLowerBound {
		t.Fatalf("dropped=%d reported as exact with no total supplied and another page left", snapshot.Dropped)
	}
}

// With X-Total the count is exact.
func TestDroppedWithTotalIsExact(t *testing.T) {
	r, _ := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, req *http.Request) {
		page, _ := strconv.Atoi(req.URL.Query().Get("page"))
		nodes := []map[string]any{}
		if req.URL.Query().Get("state") == "opened" {
			for i := 0; i < 100; i++ {
				nodes = append(nodes, map[string]any{"iid": (page-1)*100 + i + 1, "title": "Example", "state": "opened"})
			}
			w.Header().Set("X-Total", "620")
			w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
		} else {
			w.Header().Set("X-Total", "0")
			w.Header().Set("X-Next-Page", "")
		}
		_ = json.NewEncoder(w).Encode(nodes)
	})
	snapshot, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Dropped != 120 || snapshot.DroppedLowerBound {
		t.Fatalf("dropped=%d lower_bound=%t, want 120 exact", snapshot.Dropped, snapshot.DroppedLowerBound)
	}
}
