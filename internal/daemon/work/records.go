package work

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// record is one task file parsed (work.md, "One file per item"): its item without body, its dependencies, and its
// body and checklist for a detail.
type record struct {
	item      protocol.WorkItem
	deps      []dep
	body      string
	checklist []protocol.ChecklistEntry
	// explicit says the item declares its own state (front matter, a status line, a State cell), which readiness
	// honours (work.md, "Ready").
	explicit bool
	// unresolved are what the item waits on that the reader cannot place: a unit it cannot find.
	unresolved []string
	// outside are what the item waits on outside the tracker: "the <who>: <what>" naming no owner item.
	outside []protocol.WorkOutside
	// undeclared marks a ledger row whose State cell is empty: ready once nothing it waits on is open.
	undeclared bool
}

// checklistLabel is the state label of a task file whose state comes from its checkboxes.
const checklistLabel = "checklist"

// dep is one ID an item depends on; approved relaxes it to an approved item.
type dep struct {
	id       string
	approved bool
}

var (
	heading      = regexp.MustCompile(`^#\s+(.+?)\s*#*\s*$`)
	statusLine   = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?[*_]{0,2}status[*_]{0,2}\s*:\s*[*_]{0,2}\s*(.*)$`)
	checkbox     = regexp.MustCompile(`^\s*[-*+]\s+\[([ xX])\]\s*(.*)$`)
	approvedMark = regexp.MustCompile(`(?i)\(approved\)`)
	stateCutter  = regexp.MustCompile(`(?i)[.,;(]|\s(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\b|\s\d|\s+[—–]\s`)
)

// parseRecord parses one task file named rel (its stem is the default ID).
func parseRecord(rel string, data []byte, st states) record {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	front, body := splitFrontMatter(text)
	stem := strings.TrimSuffix(path.Base(rel), ".md")
	r := record{item: protocol.WorkItem{ID: stem, Path: rel}, body: clipBody(strings.TrimLeft(body, "\n"))}
	lines := strings.Split(body, "\n")
	for _, line := range lines {
		if m := heading.FindStringSubmatch(line); m != nil {
			r.item.Title = clip(stripEmphasis(m[1]), protocol.MaxWorkTitle)
			break
		}
	}
	done, total := 0, 0
	for _, line := range lines {
		m := checkbox.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		total++
		checked := m[1] != " "
		if checked {
			done++
		}
		if len(r.checklist) < protocol.MaxWorkChecklist {
			r.checklist = append(r.checklist, protocol.ChecklistEntry{Text: clip(m[2], protocol.MaxWorkTitle), Done: checked})
		}
	}
	if total > 0 {
		r.item.Progress = &protocol.WorkProgress{Done: done, Total: total}
	}

	label := ""
	if front != nil {
		applyFront(&r, front)
		label = front.str("status")
	}
	if label == "" {
		limit := min(len(lines), 10)
		for _, line := range lines[:limit] {
			if m := statusLine.FindStringSubmatch(line); m != nil {
				label = declaredState(m[1])
				if label != "" {
					break
				}
			}
		}
	}
	switch {
	case label != "":
		r.explicit = true
		r.item.StateLabel = clip(label, protocol.MaxWorkLabel)
		r.item.State = st.category(label)
	case total > 0:
		r.item.StateLabel = checklistLabel
		switch done {
		case 0:
			r.item.State = protocol.WorkTodo
		case total:
			r.item.State = protocol.WorkDone
		default:
			r.item.State = protocol.WorkInProgress
		}
	default:
		r.item.StateLabel = "no status"
		r.item.State = protocol.WorkUnknown
	}
	if r.item.Title == "" {
		r.item.Title = clip(r.item.ID, protocol.MaxWorkTitle)
	}
	r.item.ID = clip(r.item.ID, 128)
	return r
}

// declaredState is the state of a status line's text: up to a period, a comma, a parenthesis or a date, without
// emphasis.
func declaredState(s string) string {
	s = " " + stripEmphasis(s)
	if loc := stateCutter.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	return strings.TrimSpace(s)
}

// stripEmphasis takes markdown emphasis and code marks off a text.
func stripEmphasis(s string) string {
	return strings.TrimSpace(strings.NewReplacer("**", "", "__", "", "`", "", "*", "", "~~", "").Replace(s))
}

// applyFront takes the item's fields from front matter.
func applyFront(r *record, f frontMatter) {
	if id := f.str("id"); protocol.ItemPattern.MatchString(id) {
		r.item.ID = id
	}
	if title := f.str("title"); title != "" {
		r.item.Title = clip(title, protocol.MaxWorkTitle)
	}
	r.item.Assignee = clip(f.str("owner"), protocol.MaxWorkAssignee)
	r.item.Parent = clip(f.str("parent"), 128)
	r.item.Type = clip(f.str("type"), protocol.MaxWorkLabel)
	if p, ok := priority(f.str("priority")); ok {
		r.item.Priority = &p
	}
	if e, err := strconv.ParseFloat(f.str("estimate"), 64); err == nil && e >= 0 && e <= protocol.MaxWorkEstimate {
		r.item.Estimate = &e
	}
	for _, l := range f.list("labels") {
		if len(r.item.Labels) < protocol.MaxWorkLabels {
			r.item.Labels = append(r.item.Labels, clip(l, protocol.MaxWorkLabel))
		}
	}
	for _, d := range f.list("depends_on") {
		if parsed, ok := parseDep(d); ok {
			r.deps = append(r.deps, parsed)
		}
	}
}

// priority reads 0 to 4, also as P0 to P4.
func priority(s string) (int, bool) {
	s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "P")
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n <= 4
}

// parseDep reads one dependency: an ID, with "(approved)" when an approved item meets it.
func parseDep(s string) (dep, bool) {
	approved := strings.Contains(strings.ToLower(s), "(approved)")
	s = strings.Trim(stripEmphasis(approvedMark.ReplaceAllString(s, "")), " :.")
	switch strings.ToLower(s) {
	case "", "—", "–", "-", "none", "n/a":
		return dep{}, false
	}
	id := itemID(s)
	if id == "" {
		return dep{}, false
	}
	return dep{id: id, approved: approved}, true
}

// frontMatter is the flat keys of a YAML or TOML front matter: strings, numbers and lists of strings.
type frontMatter map[string][]string

func (f frontMatter) str(key string) string {
	if v := f[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// list is a key's values; a single string is split on commas.
func (f frontMatter) list(key string) []string {
	v := f[key]
	if len(v) == 1 && strings.Contains(v[0], ",") {
		var out []string
		for _, part := range strings.Split(v[0], ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	}
	return v
}

// splitFrontMatter separates YAML (---) or TOML (+++) front matter from the body. A byte order mark before it, and
// spaces after a fence, do not hide it: the body never starts with the front matter's text.
func splitFrontMatter(text string) (frontMatter, string) {
	text = strings.TrimPrefix(text, "\ufeff")
	for _, fence := range []string{"---", "+++"} {
		first, rest, ok := strings.Cut(text, "\n")
		if !ok || strings.TrimRight(first, " \t") != fence {
			continue
		}
		end := -1
		lines := strings.SplitAfter(rest, "\n")
		offset := 0
		for _, line := range lines {
			trimmed := strings.TrimRight(line, " \t\n")
			if trimmed == fence || (fence == "---" && trimmed == "...") {
				end = offset
				break
			}
			offset += len(line)
		}
		if end < 0 {
			return nil, text
		}
		head := rest[:end]
		body := rest[end:]
		if nl := strings.IndexByte(body, '\n'); nl >= 0 {
			body = body[nl+1:]
		} else {
			body = ""
		}
		if fence == "---" {
			return parseYAML(head), body
		}
		return parseTOML(head), body
	}
	return nil, text
}

var (
	yamlKey  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*:\s*(.*)$`)
	yamlItem = regexp.MustCompile(`^\s+-\s+(.*)$`)
	tomlKey  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*=\s*(.*)$`)
)

// parseYAML reads top-level `key: value`, `key: [a, b]` and block lists of `- item`.
func parseYAML(head string) frontMatter {
	out := frontMatter{}
	last := ""
	for _, line := range strings.Split(head, "\n") {
		if m := yamlItem.FindStringSubmatch(line); m != nil && last != "" {
			out[last] = append(out[last], scalar(m[1]))
			continue
		}
		m := yamlKey.FindStringSubmatch(line)
		if m == nil {
			if !strings.HasPrefix(line, " ") {
				last = ""
			}
			continue
		}
		key, value := strings.ToLower(m[1]), strings.TrimSpace(stripComment(m[2]))
		last = key
		switch {
		case value == "":
			out[key] = nil
		case strings.HasPrefix(value, "["):
			out[key] = flowList(value)
			last = ""
		default:
			out[key] = []string{scalar(value)}
			last = ""
		}
	}
	return out
}

// parseTOML reads top-level `key = value` and `key = [...]` until the first table header.
func parseTOML(head string) frontMatter {
	out := frontMatter{}
	for _, line := range strings.Split(head, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			break
		}
		m := tomlKey.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		key, value := strings.ToLower(m[1]), strings.TrimSpace(stripComment(m[2]))
		if strings.HasPrefix(value, "[") {
			out[key] = flowList(value)
		} else {
			out[key] = []string{scalar(value)}
		}
	}
	return out
}

func stripComment(s string) string {
	if i := strings.Index(s, " #"); i >= 0 && !strings.ContainsAny(s[:i], `"'`) {
		return s[:i]
	}
	return s
}

// flowList reads [a, "b", 'c'].
func flowList(s string) []string {
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "["), "]")
	var out []string
	for _, part := range strings.Split(s, ",") {
		if v := scalar(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// scalar unquotes a value.
func scalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		s = s[1 : len(s)-1]
	}
	return strings.TrimSpace(s)
}
