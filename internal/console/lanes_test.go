package console

import (
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func assignmentOf(pid int, lane string) protocol.LaneAssignment {
	return protocol.LaneAssignment{PID: pid, ProcessStartedAt: 1000 + int64(pid), LaneID: lane, Generation: 1}
}

func lanesOf(list []protocol.LaneAssignment) []string {
	var out []string
	for _, a := range list {
		out = append(out, a.LaneID)
	}
	return out
}

func TestTheLaneBookHoldsOneAssignmentPerProcess(t *testing.T) {
	book := newLaneBook()
	first, second, other := protocol.NewULID(), protocol.NewULID(), protocol.NewULID()

	book.record("m1", []protocol.LaneAssignment{assignmentOf(10, first), assignmentOf(11, other)}, nil, nil)
	// A newer assignment of the same process replaces the older one, whatever the order of the lane IDs.
	book.record("m1", []protocol.LaneAssignment{assignmentOf(10, second)}, nil, nil)
	got := book.list("m1")
	if len(got) != 2 || !slices.Contains(lanesOf(got), second) || !slices.Contains(lanesOf(got), other) || slices.Contains(lanesOf(got), first) {
		t.Fatalf("one assignment per process, the newer one: %+v", got)
	}

	// The same process on another machine is another process.
	book.record("m2", []protocol.LaneAssignment{assignmentOf(10, first)}, nil, nil)
	if got := book.list("m2"); len(got) != 1 || got[0].LaneID != first || len(book.list("m1")) != 2 {
		t.Errorf("machines share nothing: m2 %+v", got)
	}

	// A start time tells two processes of one PID apart.
	reused := assignmentOf(10, first)
	reused.ProcessStartedAt++
	book.record("m1", []protocol.LaneAssignment{reused}, nil, nil)
	if got := book.list("m1"); len(got) != 3 {
		t.Errorf("a reused PID is another process: %+v", got)
	}
}

func TestTheLaneBookDropsTheLanesThatAreConfirmedOrEnded(t *testing.T) {
	book := newLaneBook()
	confirmed, ended, kept := protocol.NewULID(), protocol.NewULID(), protocol.NewULID()
	book.record("m1", []protocol.LaneAssignment{assignmentOf(10, confirmed), assignmentOf(11, ended), assignmentOf(12, kept)}, nil, nil)

	book.record("m1", nil, []string{confirmed}, nil)
	if got := lanesOf(book.list("m1")); slices.Contains(got, confirmed) || len(got) != 2 {
		t.Errorf("a confirmed lane stays: %v", got)
	}
	book.record("m1", nil, nil, []string{ended})
	if got := lanesOf(book.list("m1")); !slices.Equal(got, []string{kept}) {
		t.Errorf("a lane that ended stays: %v", got)
	}

	// A lane that ended in the batch that assigned it is not handed out at all, and a lane the book never held is no
	// error.
	late := protocol.NewULID()
	book.record("m1", []protocol.LaneAssignment{assignmentOf(13, late)}, nil, []string{late, protocol.NewULID()})
	if got := lanesOf(book.list("m1")); !slices.Equal(got, []string{kept}) {
		t.Errorf("after a lane ended in its own batch: %v", got)
	}
	// Ending a lane never touches another lane of the machine, or the same lane's number on another machine.
	book.record("m2", []protocol.LaneAssignment{assignmentOf(10, kept)}, nil, nil)
	book.record("m1", nil, nil, []string{kept})
	if len(book.list("m1")) != 0 || len(book.list("m2")) != 1 {
		t.Errorf("m1 %+v, m2 %+v", book.list("m1"), book.list("m2"))
	}
}

func TestTheLaneBookListsInALaneOrderThatNeverChanges(t *testing.T) {
	book := newLaneBook()
	var all []protocol.LaneAssignment
	for pid := 1; pid <= 20; pid++ {
		all = append(all, assignmentOf(pid, protocol.NewULID()))
	}
	book.record("m1", all, nil, nil)
	want := lanesOf(book.list("m1"))
	if !slices.IsSorted(want) {
		t.Fatalf("the list is in lane order: %v", want)
	}
	for range 20 {
		if got := lanesOf(book.list("m1")); !slices.Equal(got, want) {
			t.Fatalf("the order changed: %v then %v", want, got)
		}
	}
}

func TestTheLaneBookRetainsTheLanesASnapshotStillNames(t *testing.T) {
	book := newLaneBook()
	named, gone := protocol.NewULID(), protocol.NewULID()
	book.record("m1", []protocol.LaneAssignment{assignmentOf(10, named), assignmentOf(11, gone)}, nil, nil)
	book.retain("m1", map[string]bool{named: true})
	if got := lanesOf(book.list("m1")); !slices.Equal(got, []string{named}) {
		t.Errorf("retained %v", got)
	}
	book.forget("m1")
	if len(book.list("m1")) != 0 {
		t.Error("a forgotten machine keeps assignments")
	}
}
