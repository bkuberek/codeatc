package work

import (
	"strings"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// defaultStates is the state table of task files (work.md, "The state table"): a declared word, normalized, to
// its category.
var defaultStates = func() map[string]string {
	table := map[string][]string{
		protocol.WorkTodo:       {"todo", "to do", "open", "ready", "next", "up next"},
		protocol.WorkBacklog:    {"backlog", "queued", "proposed", "planned", "not started", "new", "pending", "paused", "deferred", "icebox", "later"},
		protocol.WorkInProgress: {"in progress", "building", "doing", "started", "fix round", "wip", "active"},
		protocol.WorkInReview:   {"in review", "review", "approved", "approved on condition"},
		protocol.WorkBlocked:    {"blocked", "waiting", "hold", "on hold"},
		protocol.WorkDone:       {"done", "landed", "merged", "closed", "complete", "completed", "shipped", "finished"},
		protocol.WorkCanceled:   {"canceled", "cancelled", "retired", "dropped", "won't do", "wont do", "obsolete"},
	}
	out := map[string]string{}
	for state, words := range table {
		for _, w := range words {
			out[w] = state
		}
	}
	return out
}()

// states maps a tracker's own state names to categories: the owner's state_map over a kind's defaults.
type states struct {
	defaults map[string]string
	owner    map[string]string
}

// category is a label's category, or unknown.
func (s states) category(label string) string {
	word := protocol.NormalizeStateWord(label)
	if c, ok := s.owner[word]; ok {
		return c
	}
	if c, ok := s.defaults[word]; ok {
		return c
	}
	return protocol.WorkUnknown
}

// clip cuts s to at most n bytes on a rune boundary, and makes it one line.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")), " ")
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// clipBody cuts a body to the item's limit on a rune boundary, keeping its lines.
func clipBody(s string) string {
	if len(s) <= protocol.MaxWorkBody {
		return s
	}
	s = s[:protocol.MaxWorkBody]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
