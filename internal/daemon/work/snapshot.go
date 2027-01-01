package work

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// maxSnapshotBytes keeps a work_snapshot frame within a relay message (protocol.MaxRelayMessageBytes), with room
// for the frame's own fields.
const maxSnapshotBytes = protocol.MaxRelayMessageBytes - 64<<10

// snapshot is one read in progress: the items in the tracker's order and, by ID, what each depends on, whether it
// declares its own state, and what it waits on that names no item.
type snapshot struct {
	items             []protocol.WorkItem
	dropped           int
	droppedLowerBound bool
	states            []protocol.WorkStateSeen
	meta              map[string]itemMeta
	firstDrop         error // the first item the reader itself left out, for the log
}

type itemMeta struct {
	deps       []dep
	explicit   bool
	undeclared bool
	unresolved []string
	outside    []protocol.WorkOutside
}

func (s *snapshot) add(item protocol.WorkItem, deps []dep) {
	s.addRecord(record{item: item, deps: deps})
}

func (s *snapshot) addRecord(r record) {
	if s.meta == nil {
		s.meta = map[string]itemMeta{}
	}
	s.items = append(s.items, r.item)
	if _, dup := s.meta[r.item.ID]; !dup {
		s.meta[r.item.ID] = itemMeta{deps: r.deps, explicit: r.explicit, undeclared: r.undeclared, unresolved: r.unresolved, outside: r.outside}
	}
}

// blockers fills blocked_by with the items an item depends on that are not done or canceled, and, for task files
// (files set), unresolved with what it waits on that names no item of the snapshot, and ready (work.md, "Ready"): an
// item that declares its own state is ready only when that state is the word "ready", since the tracker is the
// coordinator's record; one that declares none (a checklist's to-do, a ledger row with an empty State cell) is ready
// when everything it depends on is done (or approved, with "(approved)") and nothing it waits on is unresolved. A
// task file with no status and no checklist is unknown, and never ready. Beads says which are ready itself,
// and a Beads blocker outside the snapshot closed long ago.
func (s *snapshot) blockers(files bool) {
	byID := make(map[string]protocol.WorkItem, len(s.items))
	for _, item := range s.items {
		if _, dup := byID[item.ID]; !dup {
			byID[item.ID] = item
		}
	}
	for i := range s.items {
		item := &s.items[i]
		meta := s.meta[item.ID]
		met := true
		for _, d := range meta.deps {
			target, ok := byID[d.id]
			if !ok {
				if files {
					met = false
					item.Unresolved = appendLimited(item.Unresolved, d.id)
				}
				continue
			}
			approved := d.approved && protocol.NormalizeStateWord(target.StateLabel) == "approved"
			if target.State != protocol.WorkDone && !approved {
				met = false
			}
			if !protocol.Closed(target.State) && len(item.BlockedBy) < protocol.MaxWorkBlockers && !slices.Contains(item.BlockedBy, d.id) {
				item.BlockedBy = append(item.BlockedBy, d.id)
				if target.Kind == protocol.WorkKindOwner && len(item.WaitsOnOwner) < protocol.MaxWorkOwnerItems {
					item.WaitsOnOwner = append(item.WaitsOnOwner, d.id)
				}
			}
		}
		if !files {
			continue
		}
		for _, u := range meta.unresolved {
			item.Unresolved = appendLimited(item.Unresolved, u)
		}
		item.Outside = meta.outside
		switch {
		case meta.explicit:
			item.Ready = protocol.NormalizeStateWord(item.StateLabel) == "ready"
		case (meta.undeclared && item.State == protocol.WorkUnknown) || (item.State == protocol.WorkTodo && item.StateLabel == checklistLabel):
			// No declared state: to do once ready, backlog while it waits on something (work.md, "Ready").
			item.Ready = met && len(item.Unresolved) == 0 && len(item.Outside) == 0
			item.State = protocol.WorkBacklog
			if item.Ready {
				item.State = protocol.WorkTodo
			}
		}
	}
}

func appendLimited(list []string, s string) []string {
	if len(list) >= protocol.MaxWorkUnresolved || slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// frame finishes a read: at most 2,000 items, the open ones first and then the most recently closed, cut further
// until the frame fits a relay message, with the count dropped and every state label seen.
func (s *snapshot) frame(atMs int64) protocol.WorkSnapshot {
	items := s.items
	dropped := s.dropped
	if len(items) > protocol.MaxWorkItems || encodedSize(items) > maxSnapshotBytes {
		ordered := slices.Clone(items)
		slices.SortStableFunc(ordered, func(a, b protocol.WorkItem) int {
			ca, cb := protocol.Closed(a.State), protocol.Closed(b.State)
			if ca != cb {
				if ca {
					return 1
				}
				return -1
			}
			if ca {
				return cmp.Compare(max(b.ClosedAt, b.UpdatedAt), max(a.ClosedAt, a.UpdatedAt))
			}
			return 0
		})
		keep := min(len(ordered), protocol.MaxWorkItems)
		for keep > 0 && encodedSize(ordered[:keep]) > maxSnapshotBytes {
			keep -= max(1, keep/10)
		}
		dropped += len(items) - keep
		items = ordered[:keep]
	}
	counts := map[[2]string]int{}
	var order [][2]string
	for _, item := range items {
		key := [2]string{item.StateLabel, item.State}
		if _, ok := counts[key]; !ok {
			order = append(order, key)
		}
		counts[key]++
	}
	var states []protocol.WorkStateSeen
	for _, key := range order {
		if len(states) < protocol.MaxWorkStatesSeen {
			states = append(states, protocol.WorkStateSeen{Label: key[0], State: key[1], Count: counts[key]})
		}
	}
	for _, extra := range s.states {
		if !slices.ContainsFunc(states, func(state protocol.WorkStateSeen) bool {
			return state.Label == extra.Label && state.State == extra.State
		}) && len(states) < protocol.MaxWorkStatesSeen {
			extra.Count = 0
			states = append(states, extra)
		}
	}
	frame := protocol.NewWorkSnapshot(atMs, items, dropped, states)
	frame.DroppedLowerBound = s.droppedLowerBound
	return frame
}

func encodedSize(items []protocol.WorkItem) int {
	data, err := json.Marshal(items)
	if err != nil {
		return maxSnapshotBytes + 1
	}
	return len(data)
}

// dropInvalid leaves out every item that does not validate on the wire, counts it in dropped, and answers the first
// item's error, so that one bad item never keeps the rest of the board from the console (work.md, "The work relay").
func (s *snapshot) dropInvalid() error {
	first := s.firstDrop
	kept := s.items[:0]
	for _, item := range s.items {
		if err := item.Validate(); err != nil {
			if first == nil {
				first = err
			}
			s.dropped++
			continue
		}
		kept = append(kept, item)
	}
	s.items = kept
	return first
}
