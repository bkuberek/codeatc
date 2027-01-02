package work

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestOmissionMetadataInViewAndSummary(t *testing.T) {
	snap := protocol.NewWorkSnapshot(1, nil, 1, nil)
	snap.DroppedLowerBound = true
	h := hub{snapshot: &snap}
	view := h.view()
	if view.Dropped != 1 || !view.DroppedLowerBound {
		t.Fatalf("stream omissions: dropped=%d lower_bound=%t", view.Dropped, view.DroppedLowerBound)
	}
	summary := summarize(snap, streamSet{})
	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	var restored Summary
	if err := json.Unmarshal([]byte(canonical(raw)), &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Dropped != 1 || !restored.DroppedLowerBound || restored.Total != 1 {
		t.Fatalf("stored summary: %+v", restored)
	}
}
