package jira

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type status struct {
	Name     string `json:"name"`
	Category struct {
		Key string `json:"key"`
	} `json:"statusCategory"`
}

type issue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary  string `json:"summary"`
		Status   status `json:"status"`
		Assignee *struct {
			DisplayName string `json:"displayName"`
		} `json:"assignee"`
		Parent *struct {
			Key string `json:"key"`
		} `json:"parent"`
		Labels []string `json:"labels"`
		Type   struct {
			Name string `json:"name"`
		} `json:"issuetype"`
		Created    string `json:"created"`
		Updated    string `json:"updated"`
		Resolved   string `json:"resolutiondate"`
		Resolution *struct {
			Name string `json:"name"`
		} `json:"resolution"`
		Description json.RawMessage `json:"description"`
		Links       []struct {
			Type struct {
				Name string `json:"name"`
			} `json:"type"`
			Inward *struct {
				Key    string `json:"key"`
				Fields struct {
					Status status `json:"status"`
				} `json:"fields"`
			} `json:"inwardIssue"`
		} `json:"issuelinks"`
	} `json:"fields"`
	// raw is every field as Jira sent it, for the configured estimate field.
	raw map[string]json.RawMessage
}

// UnmarshalJSON reads the issue, and keeps its fields raw for the one the configuration names.
func (i *issue) UnmarshalJSON(b []byte) error {
	type plain issue
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var raw struct {
		Fields map[string]json.RawMessage `json:"fields"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*i = issue(p)
	i.raw = raw.Fields
	return nil
}

func (i issue) state(overrides map[string]string) string {
	name := protocol.NormalizeStateWord(i.Fields.Status.Name)
	if state, ok := overrides[name]; ok {
		return state
	}
	switch i.Fields.Status.Category.Key {
	case "new":
		if name == "backlog" {
			return protocol.WorkBacklog
		}
		return protocol.WorkTodo
	case "indeterminate":
		if strings.Contains(name, "block") || strings.Contains(name, "wait") {
			return protocol.WorkBlocked
		}
		if strings.Contains(name, "review") {
			return protocol.WorkInReview
		}
		return protocol.WorkInProgress
	case "done":
		if i.Fields.Resolution != nil {
			switch protocol.NormalizeStateWord(i.Fields.Resolution.Name) {
			case "won't do", "duplicate", "cannot reproduce":
				return protocol.WorkCanceled
			}
		}
		return protocol.WorkDone
	}
	return protocol.WorkUnknown
}

func (i issue) item(overrides map[string]string, detail bool, estimateField string) protocol.WorkItem {
	out := protocol.WorkItem{ID: i.Key, Title: oneLine(i.Fields.Summary, protocol.MaxWorkTitle), State: i.state(overrides), StateLabel: oneLine(i.Fields.Status.Name, protocol.MaxWorkLabel*2), Type: oneLine(i.Fields.Type.Name, 64), CreatedAt: timestamp(i.Fields.Created), UpdatedAt: timestamp(i.Fields.Updated), ClosedAt: timestamp(i.Fields.Resolved)}
	if e, ok := i.raw[estimateField]; ok && estimateField != "" {
		// An unset field comes as null: no estimate, not 0.
		var n *float64
		if json.Unmarshal(e, &n) == nil && n != nil && *n >= 0 && *n <= protocol.MaxWorkEstimate {
			out.Estimate = n
		}
	}
	if i.Fields.Assignee != nil {
		out.Assignee = oneLine(i.Fields.Assignee.DisplayName, protocol.MaxWorkAssignee)
	}
	if i.Fields.Parent != nil && issuePattern.MatchString(i.Fields.Parent.Key) {
		out.Parent = oneLine(i.Fields.Parent.Key, 64)
	}
	for _, label := range i.Fields.Labels {
		if len(out.Labels) == protocol.MaxWorkLabels {
			break
		}
		out.Labels = append(out.Labels, oneLine(label, protocol.MaxWorkLabel))
	}
	seen := map[string]bool{}
	for _, link := range i.Fields.Links {
		if !strings.EqualFold(link.Type.Name, "Blocks") || link.Inward == nil || link.Inward.Fields.Status.Category.Key == "done" {
			continue
		}
		key := link.Inward.Key
		if len(key) > 64 || !issuePattern.MatchString(key) || seen[key] {
			continue
		}
		seen[key] = true
		if len(out.BlockedBy) < protocol.MaxWorkBlockers {
			out.BlockedBy = append(out.BlockedBy, key)
		}
	}
	out.Ready = out.State == protocol.WorkTodo && len(out.BlockedBy) == 0
	if detail {
		out.Body = description(i.Fields.Description)
	}
	return out
}

func timestamp(raw string) int64 {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000-0700", "2006-01-02T15:04:05-0700"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func truncate(raw string, limit int) string {
	if len(raw) <= limit {
		return raw
	}
	raw = raw[:limit]
	for !utf8.ValidString(raw) {
		raw = raw[:len(raw)-1]
	}
	return raw
}
func oneLine(raw string, limit int) string {
	return truncate(strings.Join(strings.Fields(raw), " "), limit)
}

type adfNode struct {
	Type    string    `json:"type"`
	Text    string    `json:"text"`
	Content []adfNode `json:"content"`
}

func description(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return truncate(text, protocol.MaxWorkBody)
	}
	var node adfNode
	if json.Unmarshal(raw, &node) != nil {
		return ""
	}
	var b strings.Builder
	adfText(&b, node, 0)
	return strings.TrimSpace(truncate(b.String(), protocol.MaxWorkBody))
}
func adfText(b *strings.Builder, node adfNode, depth int) {
	if depth > 64 || b.Len() >= protocol.MaxWorkBody {
		return
	}
	switch node.Type {
	case "text":
		b.WriteString(truncate(node.Text, protocol.MaxWorkBody-b.Len()))
		return
	case "media", "mediaSingle", "mediaGroup", "inlineCard", "blockCard", "embedCard":
		return
	case "hardBreak":
		b.WriteByte('\n')
		return
	}
	for _, child := range node.Content {
		adfText(b, child, depth+1)
	}
	switch node.Type {
	case "paragraph", "heading", "listItem", "codeBlock":
		if b.Len() < protocol.MaxWorkBody {
			b.WriteByte('\n')
		}
	}
}
