package work

import (
	"regexp"
	"sort"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// tableRow is one item of a ledger (work.md, "One table"), with the row as its detail: its unit's name, and the
// text of its Waits on cell, which resolveWaits reads once every name of the file is known.
type tableRow struct {
	record
	name, waits string
}

var (
	anyHeading = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	delimiter  = regexp.MustCompile(`^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$`)
	firstBold  = regexp.MustCompile(`\*\*(.+?)\*\*`)
)

// parseTable reads every item table of a file: a table whose header has a state column.
func parseTable(data []byte, cols protocol.TrackerColumns, st states) []tableRow {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	// headings[n] is the text of the current heading of level n+1.
	var headings [6]string
	var rows []tableRow
	for i := 0; i < len(lines); i++ {
		if m := anyHeading.FindStringSubmatch(lines[i]); m != nil {
			level := len(m[1])
			headings[level-1] = stripEmphasis(m[2])
			for j := level; j < len(headings); j++ {
				headings[j] = ""
			}
			continue
		}
		if !isTableLine(lines[i]) || i+1 >= len(lines) || !delimiter.MatchString(lines[i+1]) {
			continue
		}
		header := splitRow(lines[i])
		at := columnsOf(header, cols)
		i += 2
		for ; i < len(lines) && isTableLine(lines[i]); i++ {
			if at.state < 0 {
				continue
			}
			if row, ok := parseRow(header, splitRow(lines[i]), at, headings, cols, st); ok {
				rows = append(rows, row)
			}
		}
		i--
	}
	resolveWaits(rows)
	return rows
}

// resolveWaits reads each row's Waits on cell against the names of every unit of the file (work.md, "One table"):
// a unit's name, or its ID, wherever it stands in the text, the longest first and whole words only, with
// "(approved)" after it relaxing the dependency. Names hold commas and notes in parentheses, so the cell is not cut
// on commas first. What is left (a person such as "the owner: Apple signing", a unit no row names) is unresolved.
func resolveWaits(rows []tableRow) {
	type name struct{ text, id string }
	var names []name
	for _, r := range rows {
		names = append(names, name{strings.ToLower(r.name), r.item.ID})
		if !strings.EqualFold(r.name, r.item.ID) {
			names = append(names, name{strings.ToLower(r.item.ID), r.item.ID})
		}
	}
	sort.SliceStable(names, func(a, b int) bool { return len(names[a].text) > len(names[b].text) })
	for i := range rows {
		text := approvedMark.ReplaceAllString(rows[i].waits, "\x00")
		lower := strings.ToLower(text)
		taken := make([]bool, len(text))
		seen := map[string]bool{}
		for _, n := range names {
			if n.text == "" {
				continue
			}
			for from := 0; from < len(lower); {
				at := strings.Index(lower[from:], n.text)
				if at < 0 {
					break
				}
				start, end := from+at, from+at+len(n.text)
				from = start + 1
				if !wordEdge(lower, start-1) || !wordEdge(lower, end) || anyTaken(taken, start, end) {
					continue
				}
				for k := start; k < end; k++ {
					taken[k] = true
				}
				rest := strings.TrimLeft(text[end:], " ")
				approved := strings.HasPrefix(rest, "\x00")
				if !seen[n.id] && n.id != rows[i].item.ID {
					seen[n.id] = true
					rows[i].deps = append(rows[i].deps, dep{id: n.id, approved: approved})
				}
			}
		}
		var left strings.Builder
		for k := 0; k < len(text); k++ {
			switch {
			case taken[k]:
				left.WriteByte(';')
			case text[k] == 0:
			default:
				left.WriteByte(text[k])
			}
		}
		for _, part := range splitOutside(left.String()) {
			part = strings.TrimSpace(strings.Trim(stripEmphasis(part), " .;:—–-"))
			part = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(part, "and "), "or "))
			switch strings.ToLower(part) {
			case "", "none", "n/a", "and", "or":
				continue
			}
			if strings.HasPrefix(part, "(") && strings.HasSuffix(part, ")") {
				continue // a note in parentheses after a unit's name
			}
			if len(rows[i].unresolved) < 10 {
				rows[i].unresolved = append(rows[i].unresolved, clip(part, 200))
			}
		}
	}
}

// wordEdge says whether position k of s is outside a word: the text's ends, or a character that is no letter or digit.
func wordEdge(s string, k int) bool {
	if k < 0 || k >= len(s) {
		return true
	}
	c := s[k]
	word := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 0x80
	return !word
}

func anyTaken(taken []bool, start, end int) bool {
	for k := start; k < end; k++ {
		if taken[k] {
			return true
		}
	}
	return false
}

// splitOutside splits on ; and , outside parentheses.
func splitOutside(s string) []string {
	var parts []string
	depth, from := 0, 0
	for k := 0; k < len(s); k++ {
		switch s[k] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ';', ',':
			if depth == 0 {
				parts = append(parts, s[from:k])
				from = k + 1
			}
		}
	}
	return append(parts, s[from:])
}

func isTableLine(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "|") }

// splitRow splits a table row into its cells, keeping an escaped \| inside a cell.
func splitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = line[:len(line)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			cur.WriteByte('|')
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(line[i])
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

// columnIndexes are where a table's columns are; -1 is none. title is a column named Title, Name or Summary.
type columnIndexes struct{ id, state, deps, owner, title int }

func columnsOf(header []string, cols protocol.TrackerColumns) columnIndexes {
	find := func(named string, defaults ...string) int {
		for i, h := range header {
			name := strings.ToLower(stripEmphasis(h))
			if named != "" {
				if name == strings.ToLower(named) {
					return i
				}
				continue
			}
			for _, d := range defaults {
				if name == d {
					return i
				}
			}
		}
		return -1
	}
	at := columnIndexes{
		id: 0, state: find(cols.State, "state", "status"), deps: find(cols.DependsOn, "waits on", "depends on"), owner: -1,
	}
	if cols.ID != "" {
		at.id = find(cols.ID)
	}
	at.title = find("", "title", "name", "summary")
	if at.title == at.id {
		at.title = -1
	}
	if cols.Owner != "" {
		at.owner = find(cols.Owner)
	}
	return at
}

// parseRow reads one row of an item table.
func parseRow(header, cells []string, at columnIndexes, headings [6]string, cols protocol.TrackerColumns, st states) (tableRow, bool) {
	cell := func(i int) string {
		if i < 0 || i >= len(cells) {
			return ""
		}
		return cells[i]
	}
	name, id, title := idAndTitle(cell(at.id))
	if id == "" {
		return tableRow{}, false
	}
	switch {
	case at.title >= 0 && stripEmphasis(cell(at.title)) != "":
		title = shortTitle(stripEmphasis(cell(at.title)))
	case title == name && protocol.ItemPattern.MatchString(name):
		// An ID with no text after it: the first other column that is not the state, the dependencies or the owner.
		for i := range header {
			if i != at.id && i != at.state && i != at.deps && i != at.owner && stripEmphasis(cell(i)) != "" {
				title = shortTitle(stripEmphasis(cell(i)))
				break
			}
		}
	}
	label := declaredState(cell(at.state))
	row := tableRow{name: name, waits: cell(at.deps)}
	row.item = protocol.WorkItem{ID: id, Title: clip(title, protocol.MaxWorkTitle), StateLabel: clip(label, protocol.MaxWorkLabel), State: st.category(label)}
	row.explicit, row.undeclared = label != "", label == ""
	if label == "" {
		row.item.StateLabel, row.item.State = "no status", protocol.WorkUnknown
	}
	landed := false
	owner := ""
	for level, h := range headings {
		switch strings.ToLower(h) {
		case "landed", "done":
			landed = true
		case "":
		default:
			if level >= 1 {
				owner = h
			}
		}
	}
	if landed {
		row.item.State = protocol.WorkDone
	}
	if at.owner >= 0 {
		owner = stripEmphasis(cell(at.owner))
	} else if cols.Owner != "" {
		owner = ""
	}
	row.item.Assignee = clip(owner, protocol.MaxWorkAssignee)
	var body strings.Builder
	body.WriteString("| Column | Value |\n|---|---|\n")
	for i, h := range header {
		body.WriteString("| " + strings.ReplaceAll(h, "|", `\|`) + " | " + strings.ReplaceAll(cell(i), "|", `\|`) + " |\n")
	}
	row.body = clipBody(body.String())
	return row, true
}

// idAndTitle reads the ID column's cell: the ID is its first bold text, else its first word, as itemID makes it; the
// title is the rest of its first sentence, else the bold text.
func idAndTitle(cell string) (name, id, title string) {
	var rest string
	if m := firstBold.FindStringSubmatchIndex(cell); m != nil {
		name = cell[m[2]:m[3]]
		rest = cell[m[1]:]
	} else {
		fields := strings.Fields(cell)
		if len(fields) == 0 {
			return "", "", ""
		}
		name = fields[0]
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cell), name))
	}
	name = strings.Trim(stripEmphasis(name), ":.,")
	id = itemID(name)
	if id == "" {
		return "", "", ""
	}
	rest = strings.TrimLeft(stripEmphasis(rest), " :—–-")
	// A bold phrase is the unit's title, and what follows it its description: a name of three words or more, or a
	// name with no digit followed by a sentence longer than a title. A bold ID (PH1 (a), B4), a short name or a first
	// word is followed by the title.
	words := len(strings.Fields(name))
	if !protocol.ItemPattern.MatchString(name) &&
		(words >= 3 || (!strings.ContainsAny(name, "0123456789") && len([]rune(firstSentence(rest))) > maxTitle)) {
		return name, id, shortTitle(name)
	}
	rest = shortTitle(rest)
	if rest == "" {
		rest = name
	}
	return name, id, rest
}

// maxTitle is how long a title taken from running text may be before it is cut.
const maxTitle = 90

// firstSentence is running text up to its first sentence's end, without the full stop.
func firstSentence(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if end := strings.Index(text, ". "); end >= 0 {
		text = text[:end]
	}
	return strings.TrimSuffix(text, ".")
}

// shortTitle makes a title of running text: its first sentence, and when that is longer than maxTitle, cut at the
// last clause boundary (a semicolon, colon, dash, comma or parenthesis) inside it, else at a word, with an ellipsis.
func shortTitle(text string) string {
	text = firstSentence(text)
	if len([]rune(text)) <= maxTitle {
		return text
	}
	head := string([]rune(text)[:maxTitle])
	cut := -1
	for _, mark := range []string{"; ", ": ", " — ", " – ", " - ", ", ", " ("} {
		if i := strings.LastIndex(head, mark); i > cut {
			cut = i
		}
	}
	if cut >= maxTitle/3 {
		return strings.TrimSpace(head[:cut]) + "…"
	}
	if i := strings.LastIndex(head, " "); i > 0 {
		head = head[:i]
	}
	return strings.TrimRight(head, " ,;:") + "…"
}

// itemID makes an item ID of a unit's name (work.md, "One table"): the name when it is one already, else the name
// with every run of other characters as one hyphen, at most 64 bytes (`AB9 (a)` is AB9-a). A dependency names its unit the same way, so the two meet.
func itemID(name string) string {
	name = strings.TrimSpace(name)
	if protocol.ItemPattern.MatchString(name) {
		return name
	}
	var b strings.Builder
	dash := false
	for _, r := range name {
		ok := r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_')
		switch {
		case ok:
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	id := strings.Trim(b.String(), "-.")
	if len(id) > 64 {
		id = strings.TrimRight(id[:64], "-.")
	}
	if !protocol.ItemPattern.MatchString(id) {
		return ""
	}
	return id
}
