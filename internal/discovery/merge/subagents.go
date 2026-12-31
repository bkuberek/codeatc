package merge

import (
	"cmp"
	"slices"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// SubagentLinger is how long a finished subagent stays in its session's subagent_list after its last activity, and
// SubagentQuiet how long a Claude subagent without a finished sidecar may go unwritten and still count as active
// (session-discovery.md, "Subagents").
const (
	SubagentLinger = 10 * time.Minute
	SubagentQuiet  = 10 * time.Minute
)

// ListSubagents is the subagent_list of a session: the active subagents and those that finished within
// SubagentLinger, active first, then by last activity (newest first) and ID, at most protocol.MaxSubagents. Each entry
// is kept within what a row's Validate accepts: its type and task become one short line, a time before 1970 none,
// and an entry whose ID is empty or too long is left out, so one odd file never costs the machine its snapshot.
func ListSubagents(now time.Time, all []protocol.Subagent) []protocol.Subagent {
	var out []protocol.Subagent
	for _, s := range all {
		s.Type, s.Task = protocol.SubagentTask(s.Type), protocol.SubagentTask(s.Task)
		s.StartedAt, s.LastActivityAt = max(s.StartedAt, 0), max(s.LastActivityAt, 0)
		if s.Validate() != nil {
			continue
		}
		if s.Active || now.Sub(time.UnixMilli(s.LastActivityAt)) < SubagentLinger {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b protocol.Subagent) int {
		switch {
		case a.Active != b.Active:
			if a.Active {
				return -1
			}
			return 1
		case a.LastActivityAt != b.LastActivityAt:
			if a.LastActivityAt > b.LastActivityAt {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(out) > protocol.MaxSubagents {
		out = out[:protocol.MaxSubagents]
	}
	return out
}

// FinishedSubagents is the list of a session that ended: the same subagents, none of them active.
func FinishedSubagents(list []protocol.Subagent) []protocol.Subagent {
	if len(list) == 0 {
		return nil
	}
	out := slices.Clone(list)
	for i := range out {
		out[i].Active = false
	}
	return out
}

// SubagentsQuiet is a copy of the list without the subagents' last activity, which a row compares apart from the
// rest, as it does its own last_activity_at.
func SubagentsQuiet(list []protocol.Subagent) []protocol.Subagent {
	if len(list) == 0 {
		return nil
	}
	out := slices.Clone(list)
	for i := range out {
		out[i].LastActivityAt = 0
	}
	return out
}

// codexSubagents lists the subagent threads of a parent thread.
func codexSubagents(now time.Time, threads []Thread, ids []string) []protocol.Subagent {
	if len(ids) == 0 {
		return nil
	}
	var all []protocol.Subagent
	for _, t := range threads {
		if !slices.Contains(ids, t.ID) {
			continue
		}
		s := protocol.Subagent{ID: t.ID, Type: "subagent"}
		if t.Meta != nil {
			if t.Meta.Source.Role != "" {
				s.Type = t.Meta.Source.Role
			}
			s.Task = t.Meta.Source.Nickname
			if !t.Meta.StartedAt.IsZero() {
				s.StartedAt = t.Meta.StartedAt.UnixMilli()
			}
		}
		if t.Name != "" {
			s.Task = t.Name
		}
		if t.Tail != nil {
			if !t.Tail.LastAt.IsZero() {
				s.LastActivityAt = t.Tail.LastAt.UnixMilli()
			}
			s.Active = Codex(t.Tail).State == protocol.StateWorking
		}
		all = append(all, s)
	}
	return ListSubagents(now, all)
}
