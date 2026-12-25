package work

import (
	"context"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type cappedAPIReader struct{}

func (cappedAPIReader) Snapshot(context.Context) (protocol.WorkSnapshot, error) {
	frame := protocol.NewWorkSnapshot(1, []protocol.WorkItem{{ID: "PRJ-1", Title: "Example", State: protocol.WorkTodo, StateLabel: "Open"}}, 1, nil)
	frame.DroppedLowerBound = true
	return frame, nil
}

func (cappedAPIReader) Item(context.Context, string) (protocol.WorkItem, error) {
	return protocol.WorkItem{}, nil
}

func TestAPITruncationSurvivesFraming(t *testing.T) {
	reader := AdaptAPIReader(cappedAPIReader{})
	snap, err := reader.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Further relay size truncation adds to the minimum without making it exact.
	snap.items = make([]protocol.WorkItem, protocol.MaxWorkItems+1)
	for i := range snap.items {
		snap.items[i] = protocol.WorkItem{ID: "PRJ-1", Title: "Example", State: protocol.WorkTodo, StateLabel: "Open"}
	}
	frame := snap.frame(1)
	if frame.Dropped != 2 || !frame.DroppedLowerBound || len(frame.Items) != protocol.MaxWorkItems {
		t.Fatalf("framed snapshot: dropped=%d lower_bound=%t items=%d", frame.Dropped, frame.DroppedLowerBound, len(frame.Items))
	}
}
