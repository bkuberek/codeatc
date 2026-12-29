package terminal

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type childSource struct {
	*proc.Static
	markers map[int]proc.LaneEnvironment
}

func (s childSource) LaneEnvironment(_ context.Context, pid int) (proc.LaneEnvironment, error) {
	return s.markers[pid], nil
}

func TestOwnedChildrenRequireExactLaunchIdentity(t *testing.T) {
	const started int64 = 2000
	source := childSource{
		Static: &proc.Static{Procs: proc.NewTable([]proc.Proc{
			{PID: 40, PPID: 1, Start: time.UnixMilli(started)},
			{PID: 41, PPID: 40, Start: time.UnixMilli(3000)},
			{PID: 42, PPID: 1, Start: time.UnixMilli(3000)},
			{PID: 43, PPID: 1, Start: time.UnixMilli(3000)},
			{PID: 44, PPID: 1, Start: time.UnixMilli(3000)},
			{PID: 45, PPID: 1, Start: time.UnixMilli(1000)},
			{PID: 46, PPID: 1, Start: time.UnixMilli(3000)},
			{PID: 47, PPID: 1, Start: time.UnixMilli(4000)},
		})},
		markers: map[int]proc.LaneEnvironment{
			42: {LaneID: "alpha", Generation: "2"},
			43: {LaneID: "beta", Generation: "2"},
			44: {LaneID: "alpha", Generation: "1"},
			45: {LaneID: "alpha", Generation: "2"},
		},
	}
	e := entry{LaneID: "alpha", Generation: 2, PID: 40, ProcessStartedAt: started,
		Children: []protocol.ProcessKey{{PID: 46, ProcessStartedAt: 3000}, {PID: 47, ProcessStartedAt: 3000}},
	}
	h := Handler{cfg: Config{Procs: source}}
	if h.childMatches(t.Context(), protocol.ProcessKey{PID: 47, ProcessStartedAt: 3000}) {
		t.Fatal("a reused child PID passed the final identity check")
	}
	got, err := h.ownedChildren(t.Context(), e)
	want := []protocol.ProcessKey{{PID: 41, ProcessStartedAt: 3000}, {PID: 42, ProcessStartedAt: 3000}, {PID: 46, ProcessStartedAt: 3000}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("owned children = %v, %v; want %v", got, err, want)
	}
	e.ProcessStartedAt = 1000
	if got := launchDescendants(source.Procs, e); len(got) != 0 {
		t.Fatalf("reused parent PID adopted children: %v", got)
	}
}
