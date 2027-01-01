package work

import (
	"sort"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// How a session came to be on an item (work.md, "Sessions on an item").
const (
	ViaIssue    = "issue"
	ViaAssignee = "assignee"
	ViaBranch   = "branch"
)

// SessionOnItem is a session as the Work view shows it, with what it reported with atc_progress.
type SessionOnItem struct {
	LaneID      string `json:"lane_id"`
	Handle      string `json:"handle"`
	Title       string `json:"title,omitempty"`
	Provider    string `json:"provider"`
	Role        string `json:"role"`
	State       string `json:"state"`
	MachineID   string `json:"machine_id"`
	MachineName string `json:"machine_name,omitempty"`
	Branch      string `json:"branch,omitempty"`
	IssueRef    string `json:"issue_ref,omitempty"`
	Via         string `json:"via,omitempty"`
	WorkState   string `json:"work_state,omitempty"`
	WorkNote    string `json:"work_note,omitempty"`
	WorkAt      int64  `json:"work_at,omitempty"`
	WorkDone    *int   `json:"work_done,omitempty"`
	WorkTotal   *int   `json:"work_total,omitempty"`
	EndedAt     int64  `json:"ended_at,omitempty"`
}

// ItemView is an item with the sessions on it and the open owner requests about it.
type ItemView struct {
	protocol.WorkItem
	Sessions []SessionOnItem `json:"sessions"`
	Requests []RequestOnItem `json:"requests,omitempty"`
	// Stream is the slug of the first stream whose scope claims the item, absent for none (work.md, "Streams").
	Stream string `json:"stream,omitempty"`
}

// RequestOnItem is an open owner request attached to an item (work.md, "Owner requests on an item"): what the card
// shows before the owner opens it.
type RequestOnItem struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Question  string   `json:"question"`
	Options   []string `json:"options"`
	ExpiresAt int64    `json:"expires_at"`
	State     string   `json:"state"`
}

// attachRequests gives each item the open requests whose item names it, or names one of the owner items it waits
// on, oldest first. A request's item names an item when their keys meet: equal ignoring case and spacing.
func attachRequests(views []ItemView, requests []store.Request) {
	if len(requests) == 0 {
		return
	}
	byKey := map[string][]RequestOnItem{}
	for _, r := range requests {
		if r.Item == nil || !r.Open() {
			continue
		}
		key := protocol.ItemKey(*r.Item)
		byKey[key] = append(byKey[key], RequestOnItem{ID: r.ID, Kind: r.Kind, Question: r.Question, Options: r.Options, ExpiresAt: r.ExpiresAt, State: r.State})
	}
	for i := range views {
		seen := map[string]bool{}
		add := func(id string) {
			for _, r := range byKey[protocol.ItemKey(id)] {
				if !seen[r.ID] {
					seen[r.ID] = true
					views[i].Requests = append(views[i].Requests, r)
				}
			}
		}
		add(views[i].ID)
		for _, owner := range views[i].WaitsOnOwner {
			add(owner)
		}
	}
}

func sessionView(s store.Session, names map[string]string) SessionOnItem {
	return SessionOnItem{
		LaneID: s.LaneID, Handle: s.Handle, Title: deref(s.Title), Provider: s.Provider, Role: s.Role, State: s.State,
		MachineID: s.MachineID, MachineName: names[s.MachineID], Branch: deref(s.Branch), IssueRef: deref(s.IssueRef),
		WorkState: deref(s.WorkState), WorkNote: deref(s.WorkNote), WorkAt: deref(s.WorkAt), EndedAt: deref(s.EndedAt),
		WorkDone: s.WorkDone, WorkTotal: s.WorkTotal,
	}
}

// join puts the sessions onto the items: by issue_ref, then by the item's assignee naming the session's handle, then
// by the session's branch. A session is on one item at most: the first rule that matches, and within it the longest
// ID. It answers the items with their sessions and the live sessions on no item.
func join(items []protocol.WorkItem, sessions []store.Session, names map[string]string) ([]ItemView, []SessionOnItem) {
	views := make([]ItemView, len(items))
	byID := make(map[string]int, len(items))
	byLower := make(map[string]int, len(items))
	assignees := map[string][]int{}
	for i, item := range items {
		views[i] = ItemView{WorkItem: item, Sessions: []SessionOnItem{}}
		if _, dup := byID[item.ID]; !dup {
			byID[item.ID] = i
			byLower[strings.ToLower(item.ID)] = i
		}
		if item.Assignee != "" {
			assignees[item.Assignee] = append(assignees[item.Assignee], i)
		}
	}
	// IDs by length, longest first, for the branch rule.
	ids := make([]string, 0, len(byLower))
	for id := range byLower {
		if len(id) >= 3 || protocol.GitHubIssuePattern.MatchString(id) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(a, b int) bool {
		if len(ids[a]) != len(ids[b]) {
			return len(ids[a]) > len(ids[b])
		}
		return ids[a] < ids[b]
	})
	free := []SessionOnItem{}
	for _, s := range sessions {
		v := sessionView(s, names)
		at, via := -1, ""
		if i, ok := byID[v.IssueRef]; ok && v.IssueRef != "" {
			at, via = i, ViaIssue
		} else if list := assignees[s.Handle]; len(list) > 0 {
			at, via = longestID(list, items), ViaAssignee
		} else if i, ok := branchItem(v.Branch, ids, byLower); ok {
			at, via = i, ViaBranch
		}
		if at < 0 {
			if s.State != store.StateEnded {
				free = append(free, v)
			}
			continue
		}
		v.Via = via
		views[at].Sessions = append(views[at].Sessions, v)
	}
	return views, free
}

// longestID picks, among item indexes, the one with the longest ID; a tie goes to the smaller ID.
func longestID(list []int, items []protocol.WorkItem) int {
	best := list[0]
	for _, i := range list[1:] {
		a, b := items[i].ID, items[best].ID
		if len(a) > len(b) || len(a) == len(b) && a < b {
			best = i
		}
	}
	return best
}

// branchItem finds the item a branch is for: lab/<id>, <id>, or <id>-<slug>, case ignored.
func branchItem(branch string, ids []string, byLower map[string]int) (int, bool) {
	b := strings.ToLower(strings.TrimPrefix(branch, "lab/"))
	if strings.HasPrefix(b, "issue-") {
		number, _, _ := strings.Cut(strings.TrimPrefix(b, "issue-"), "-")
		candidate := -1
		for id, index := range byLower {
			if protocol.GitHubIssuePattern.MatchString(id) && strings.HasSuffix(id, "#"+number) {
				if candidate >= 0 {
					return 0, false
				}
				candidate = index
			}
		}
		if candidate >= 0 {
			return candidate, true
		}
	}

	if b == "" {
		return 0, false
	}
	if i, ok := byLower[b]; ok && len(b) >= 3 {
		return i, true
	}
	for _, id := range ids {
		if strings.HasPrefix(b, id+"-") {
			return byLower[id], true
		}
	}
	return 0, false
}
