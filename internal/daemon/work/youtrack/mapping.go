package youtrack

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type issue struct {
	ID          string `json:"idReadable"`
	Summary     string `json:"summary"`
	Description string `json:"description"`
	Created     int64  `json:"created"`
	Updated     int64  `json:"updated"`
	Resolved    *int64 `json:"resolved"`
	Project     struct {
		ShortName string `json:"shortName"`
	} `json:"project"`
	CustomFields []customField `json:"customFields"`
	Tags         []struct {
		Name string `json:"name"`
	} `json:"tags"`
	Links []issueLink `json:"links"`
}

type customField struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
}
type fieldValue struct {
	Name       string `json:"name"`
	Login      string `json:"login"`
	IsResolved bool   `json:"isResolved"`
}
type issueLink struct {
	Direction string `json:"direction"`
	Type      struct {
		SourceToTarget string `json:"sourceToTarget"`
		TargetToSource string `json:"targetToSource"`
		Directed       bool   `json:"directed"`
	} `json:"linkType"`
	Issues []struct {
		ID       string `json:"idReadable"`
		Resolved *int64 `json:"resolved"`
	} `json:"issues"`
}

func (r *Reader) mapIssue(source issue, detail bool) protocol.WorkItem {
	item := protocol.WorkItem{ID: source.ID, Title: clip(source.Summary, protocol.MaxWorkTitle, true), State: protocol.WorkUnknown, CreatedAt: source.Created, UpdatedAt: source.Updated}
	if source.Resolved != nil {
		item.ClosedAt = *source.Resolved
	}
	for _, field := range source.CustomFields {
		var value fieldValue
		if json.Unmarshal(field.Value, &value) != nil {
			continue
		}
		switch field.Name {
		case "State":
			item.StateLabel = clip(value.Name, protocol.MaxWorkLabel*2, true)
			item.State = r.state(value)
		case "Type":
			item.Type = clip(value.Name, protocol.MaxWorkLabel, true)
		case "Assignee":
			item.Assignee = clip(value.Login, protocol.MaxWorkAssignee, true)
			if item.Assignee == "" {
				item.Assignee = clip(value.Name, protocol.MaxWorkAssignee, true)
			}
		case "Priority":
			if p, ok := map[string]int{"show stopper": 0, "critical": 1, "major": 2, "normal": 3, "minor": 4}[protocol.NormalizeStateWord(value.Name)]; ok {
				item.Priority = &p
			}
		}
	}
	for _, tag := range source.Tags {
		if len(item.Labels) < protocol.MaxWorkLabels {
			item.Labels = append(item.Labels, clip(tag.Name, protocol.MaxWorkLabel, true))
		}
	}
	for _, link := range source.Links {
		if !link.Type.Directed {
			continue
		}
		label := link.Type.SourceToTarget
		if link.Direction == "INWARD" {
			label = link.Type.TargetToSource
		} else if link.Direction != "OUTWARD" {
			continue
		}
		for _, target := range link.Issues {
			kind := strings.ToLower(strings.TrimSpace(label))
			if !IssuePattern.MatchString(target.ID) {
				// An open dependency the reader cannot place still holds the item back.
				if kind == "depends on" && target.Resolved == nil {
					text := clip(target.ID, 200, true)
					if text == "" {
						text = "an issue with no readable ID"
					}
					if len(item.Unresolved) < protocol.MaxWorkUnresolved && !slices.Contains(item.Unresolved, text) {
						item.Unresolved = append(item.Unresolved, text)
					}
				}
				continue
			}
			switch kind {
			case "depends on":
				if target.Resolved == nil && len(item.BlockedBy) < protocol.MaxWorkBlockers && !slices.Contains(item.BlockedBy, target.ID) {
					item.BlockedBy = append(item.BlockedBy, target.ID)
				}
			case "subtask of":
				if item.Parent == "" {
					item.Parent = target.ID
				}
			}
		}
	}
	item.Ready = item.State == protocol.WorkTodo && len(item.BlockedBy) == 0 && len(item.Unresolved) == 0
	if detail {
		item.Body = clip(source.Description, protocol.MaxWorkBody, false)
	}
	return item
}

func (r *Reader) state(value fieldValue) string {
	word := protocol.NormalizeStateWord(value.Name)
	if state, ok := r.config.StateMap[word]; ok {
		return state
	}
	if value.IsResolved {
		switch word {
		case "won't fix", "duplicate", "obsolete", "canceled", "cancelled":
			return protocol.WorkCanceled
		}
		return protocol.WorkDone
	}
	switch word {
	case "submitted", "open":
		return protocol.WorkTodo
	case "in progress":
		return protocol.WorkInProgress
	}
	if strings.Contains(word, "review") || strings.Contains(word, "verif") {
		return protocol.WorkInReview
	}
	if strings.Contains(word, "block") || strings.Contains(word, "wait") {
		return protocol.WorkBlocked
	}
	return protocol.WorkUnknown
}

func clip(text string, limit int, oneLine bool) string {
	if oneLine {
		text = strings.Join(strings.Fields(text), " ")
	}
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}
