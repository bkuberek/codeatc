package console

import (
	"cmp"
	"slices"
	"sync"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// laneBook remembers the lane assignments the console made for observed sessions and that their daemon has not
// confirmed yet. The console returns them in every heartbeat and upload reply until a row from the daemon carries
// the lane ID (worker-protocol.md, "Heartbeat"). It holds one assignment per process: a newer assignment for the
// same process replaces the older, and an assignment leaves the book when its lane is confirmed or ends. It lives
// in memory: after a console restart a daemon still sends the row without a lane, and the console assigns the same
// lane again from the stored session of that process.
type laneBook struct {
	mu      sync.Mutex
	pending map[string]map[protocol.ProcessKey]protocol.LaneAssignment // machine ID, then process key
}

func newLaneBook() *laneBook {
	return &laneBook{pending: map[string]map[protocol.ProcessKey]protocol.LaneAssignment{}}
}

// record adds the assignments a committed change made, then removes the lanes a row confirmed and the lanes the
// change ended.
func (b *laneBook) record(machineID string, assigned []protocol.LaneAssignment, confirmed, ended []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	processes := b.pending[machineID]
	if processes == nil {
		processes = map[protocol.ProcessKey]protocol.LaneAssignment{}
		b.pending[machineID] = processes
	}
	for _, a := range assigned {
		processes[protocol.ProcessKey{PID: a.PID, ProcessStartedAt: a.ProcessStartedAt}] = a
	}
	b.drop(machineID, confirmed)
	b.drop(machineID, ended)
}

// drop removes the assignments of the given lanes. The caller holds the lock.
func (b *laneBook) drop(machineID string, laneIDs []string) {
	if len(laneIDs) == 0 {
		return
	}
	for key, a := range b.pending[machineID] {
		if slices.Contains(laneIDs, a.LaneID) {
			delete(b.pending[machineID], key)
		}
	}
}

// list returns the unconfirmed assignments of a machine, in lane order.
func (b *laneBook) list(machineID string) []protocol.LaneAssignment {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]protocol.LaneAssignment, 0, len(b.pending[machineID]))
	for _, a := range b.pending[machineID] {
		out = append(out, a)
	}
	slices.SortFunc(out, func(x, y protocol.LaneAssignment) int {
		return cmp.Or(cmp.Compare(x.LaneID, y.LaneID), cmp.Compare(x.PID, y.PID), cmp.Compare(x.ProcessStartedAt, y.ProcessStartedAt))
	})
	return out
}

// retain forgets the assignments of lanes a snapshot no longer lists, so a session that ended unconfirmed does
// not stay in the book.
func (b *laneBook) retain(machineID string, live map[string]bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, a := range b.pending[machineID] {
		if !live[a.LaneID] {
			delete(b.pending[machineID], key)
		}
	}
}

// forget drops everything about a machine, when it is revoked.
func (b *laneBook) forget(machineID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, machineID)
}
