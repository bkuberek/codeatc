package protocol

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Subagent is one subagent of a session: a Claude Code Agent tool run or a Codex subagent thread, which runs
// inside the session's process and is never a session (session-discovery.md, "Subagents").
type Subagent struct {
	// ID is the Claude transcript's hex or the Codex thread ID.
	ID string `json:"id"`
	// Type is the agent type (Claude agentType, Codex agent_role).
	Type string `json:"type,omitempty"`
	// Task is the one-line task the agent gave the subagent, at most MaxSubagentTask bytes.
	Task           string `json:"task,omitempty"`
	StartedAt      int64  `json:"started_at,omitempty"`
	LastActivityAt int64  `json:"last_activity_at,omitempty"`
	Active         bool   `json:"active"`
}

// MaxSubagents bounds a row's subagent_list, MaxSubagentTask a subagent's task in bytes, and MaxSubagentID its id and
// type in bytes.
const (
	MaxSubagents    = 16
	MaxSubagentTask = 120
	MaxSubagentID   = 128
)

// SubagentTask makes a task one line of at most MaxSubagentTask bytes: line breaks and tabs become spaces, runs of
// spaces one, and a longer task is cut at a character boundary with an ellipsis.
func SubagentTask(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if len(s) <= MaxSubagentTask {
		return s
	}
	const ellipsis = "…"
	cut := MaxSubagentTask - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " ") + ellipsis
}

func validSubagents(list []Subagent) error {
	if len(list) > MaxSubagents {
		return errors.New("subagent_list holds at most 16 entries")
	}
	for _, s := range list {
		if err := s.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks one entry of a subagent_list as a row's Validate does; discovery drops an entry it refuses.
func (s Subagent) Validate() error {
	switch {
	case s.ID == "" || len(s.ID) > MaxSubagentID:
		return errors.New("a subagent has an id of at most 128 bytes")
	case len(s.Type) > MaxSubagentID:
		return errors.New("a subagent's type is at most 128 bytes")
	case len(s.Task) > MaxSubagentTask || strings.ContainsAny(s.Task, "\r\n"):
		return errors.New("a subagent's task is one line of at most 120 bytes")
	case s.StartedAt < 0 || s.LastActivityAt < 0:
		return errors.New("a subagent's times are epoch milliseconds")
	}
	return nil
}
