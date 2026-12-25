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
	// owner marks a row of the owner items' table (work.md, "Owner items").
	owner bool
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
	ownerHeading := strings.ToLower(protocol.DefaultOwnerHeading)
	if cols.OwnerHeading != "" {
		ownerHeading = strings.ToLower(stripEmphasis(cols.OwnerHeading))
	}
	// ownerLevel is the level of the owner items' heading while its section lasts, 0 outside it.
	ownerLevel := 0
	for i := 0; i < len(lines); i++ {
		if m := anyHeading.FindStringSubmatch(lines[i]); m != nil {
			level := len(m[1])
			headings[level-1] = stripEmphasis(m[2])
			for j := level; j < len(headings); j++ {
				headings[j] = ""
			}
			switch {
			case strings.ToLower(headings[level-1]) == ownerHeading:
				ownerLevel = level
			case level <= ownerLevel:
				ownerLevel = 0
			}
			continue
		}
		if !isTableLine(lines[i]) || i+1 >= len(lines) || !delimiter.MatchString(lines[i+1]) {
			continue
		}
		header := splitRow(lines[i])
		at := columnsOf(header, cols)
		owners := ownerLevel > 0
		i += 2
		for ; i < len(lines) && isTableLine(lines[i]); i++ {
			if owners {
				if row, ok := parseOwnerRow(header, splitRow(lines[i]), headings); ok {
					rows = append(rows, row)
				}
				continue
			}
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

// The labels of an owner item's states.
const (
	ownerOpenLabel   = "waiting on the owner"
	ownerClosedLabel = "landed"
)

var (
	struckBold  = regexp.MustCompile(`~~\s*\*\*.+?\*\*\s*~~|\*\*\s*~~.+?~~\s*\*\*`)
	closedCell  = regexp.MustCompile(`(?i)^(landed|done|answered)\b`)
	outsideItem = regexp.MustCompile(`(?i)^the\s+([a-z][a-z'’-]*(?:\s+[a-z][a-z'’-]*){0,4})\s*:\s*(.*\S)\s*$`)
	trailNote   = regexp.MustCompile(`\s*\([^()]*\)\s*$`)
)

// parseOwnerRow reads one row of the owner items' table (work.md, "Owner items"): its ID is the first column's bold
// text, its title the Decides or does column (else the second), and it is blocked until it is closed.
func parseOwnerRow(header, cells []string, headings [6]string) (tableRow, bool) {
	cell := func(i int) string {
		if i < 0 || i >= len(cells) {
			return ""
		}
		return cells[i]
	}
	first := strings.ReplaceAll(cell(0), "~~", "")
	name := ""
	if m := firstBold.FindStringSubmatch(first); m != nil {
		name = m[1]
	} else if fields := strings.Fields(first); len(fields) > 0 {
		name = strings.Join(fields, " ")
	}
	name = strings.Trim(stripEmphasis(name), ":.,")
	id := itemID(name)
	if id == "" {
		return tableRow{}, false
	}
	titleAt := 1
	for i, h := range header {
		if i > 0 && strings.EqualFold(stripEmphasis(h), "decides or does") {
			titleAt = i
		}
	}
	title := shortTitle(stripEmphasis(cell(titleAt)))
	if title == "" {
		title = name
	}
	closed := struckBold.MatchString(cell(0)) || strings.HasPrefix(strings.TrimSpace(cell(0)), "~~")
	for i := 1; i < len(cells) && !closed; i++ {
		closed = closedCell.MatchString(stripEmphasis(cells[i]))
	}
	for _, h := range headings {
		switch strings.ToLower(h) {
		case "landed", "done":
			closed = true
		}
	}
	row := tableRow{name: name, owner: true}
	row.item = protocol.WorkItem{ID: id, Kind: protocol.WorkKindOwner, Title: clip(title, protocol.MaxWorkTitle),
		State: protocol.WorkBlocked, StateLabel: ownerOpenLabel}
	if closed {
		row.item.State, row.item.StateLabel = protocol.WorkDone, ownerClosedLabel
	}
	row.explicit = true
	row.body = rowBody(header, cell)
	return row, true
}

// rowBody is a row's detail: the row as a two-column table of header and cell.
func rowBody(header []string, cell func(int) string) string {
	var body strings.Builder
	body.WriteString("| Column | Value |\n|---|---|\n")
	for i, h := range header {
		body.WriteString("| " + strings.ReplaceAll(h, "|", `\|`) + " | " + strings.ReplaceAll(cell(i), "|", `\|`) + " |\n")
	}
	return clipBody(body.String())
}

// resolveWaits reads each row's Waits on cell (work.md, "One table", "Owner items"). The cell is first split into
// entries on ; outside parentheses: an entry "the <who>: <what>" is an owner link when it names an owner item of the
// file, whole and ignoring case, and an outside reason otherwise, and is not read for unit names. The rest is read
// against the names of every unit of the file: a unit's name, or its ID, wherever it stands in the text, the longest
// first and whole words only, with "(approved)" after it relaxing the dependency. Names hold commas and notes in
// parentheses, so the rest is not cut on commas first. What is left (a unit no row names) is unresolved.
func resolveWaits(rows []tableRow) {
	type name struct{ text, id string }
	var names []name
	owners := map[string]string{} // an owner item's name and ID, in lowercase, to its ID
	for _, r := range rows {
		if r.owner {
			owners[strings.ToLower(r.name)] = r.item.ID
			owners[strings.ToLower(r.item.ID)] = r.item.ID
			continue
		}
		names = append(names, name{strings.ToLower(r.name), r.item.ID})
		if !strings.EqualFold(r.name, r.item.ID) {
			names = append(names, name{strings.ToLower(r.item.ID), r.item.ID})
		}
	}
	sort.SliceStable(names, func(a, b int) bool { return len(names[a].text) > len(names[b].text) })
	for i := range rows {
		if rows[i].owner {
			continue
		}
		var rest []string
		for _, entry := range splitOn(rows[i].waits, ';') {
			if !rows[i].person(entry, owners) {
				rest = append(rest, entry)
			}
		}
		text := approvedMark.ReplaceAllString(strings.Join(rest, ";"), "\x00")
		lower := strings.ToLower(text)
		taken := make([]bool, len(text))
		seen := map[string]bool{}
		for _, d := range rows[i].deps {
			seen[d.id] = true
		}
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
			if rows[i].person(part, owners) {
				continue // "the <who>: <what>" after a comma
			}
			if len(rows[i].unresolved) < 10 {
				rows[i].unresolved = append(rows[i].unresolved, clip(part, 200))
			}
		}
	}
}

// person reads an entry of the form "the <who>: <what>" (work.md, "Owner items"): an owner link when who is the
// owner and what names an owner item, else an outside reason. It says whether the entry had that form.
func (r *tableRow) person(entry string, owners map[string]string) bool {
	m := outsideItem.FindStringSubmatch(stripEmphasis(strings.TrimSpace(entry)))
	if m == nil {
		return false
	}
	who, what := strings.Join(strings.Fields(m[1]), " "), strings.TrimSpace(m[2])
	if strings.EqualFold(who, "owner") {
		if id, ok := ownerItem(owners, what); ok {
			if !hasDep(r.deps, id) {
				r.deps = append(r.deps, dep{id: id})
			}
			return true
		}
	}
	if len(r.outside) < protocol.MaxWorkOutside {
		r.outside = append(r.outside, protocol.WorkOutside{Who: clip(who, protocol.MaxWorkOutsideWho), What: clip(what, protocol.MaxWorkOutsideWhat)})
	}
	return true
}

// ownerItem finds the owner item an owner link names: its name or its ID, whole and ignoring case, without a
// trailing note in parentheses or a full stop, directly or made an item ID.
func ownerItem(owners map[string]string, what string) (string, bool) {
	for {
		trimmed := trailNote.ReplaceAllString(what, "")
		if trimmed == what {
			break
		}
		what = trimmed
	}
	what = strings.ToLower(strings.TrimSpace(strings.Trim(stripEmphasis(what), " .;:")))
	if id, ok := owners[what]; ok {
		return id, true
	}
	if id, ok := owners[strings.ToLower(itemID(what))]; ok && what != "" {
		return id, true
	}
	return "", false
}

func hasDep(deps []dep, id string) bool {
	for _, d := range deps {
		if d.id == id {
			return true
		}
	}
	return false
}

// splitOn splits on sep outside parentheses.
func splitOn(s string, sep byte) []string {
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
		case sep:
			if depth == 0 {
				parts = append(parts, s[from:k])
				from = k + 1
			}
		}
	}
	return append(parts, s[from:])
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
	var head protocol.WorkHead
	var branchColumn string
	for i, h := range header {
		value := strings.TrimSpace(stripEmphasis(cell(i)))
		switch strings.ToLower(stripEmphasis(h)) {
		case "head":
			branch, commit, found := strings.Cut(value, "@")
			if !found {
				commit, branch = value, ""
			}
			if protocol.WorkCommitID(commit) {
				head.Commit, head.Source = strings.ToLower(commit), "ledger"
				if branch != "" {
					head.Branch = branch
				}
			}
		case "branch":
			branchColumn = value
		case "base":
			head.Base = value
		}
	}
	if head.Branch == "" {
		head.Branch = branchColumn
	}
	if head.Validate() == nil && (head.Commit != "" || head.Branch != "") {
		row.item.Head = &head
	}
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
	row.body = rowBody(header, cell)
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

// itemID makes an item ID of a unit's name, as protocol.ItemIDOf does.
func itemID(name string) string { return protocol.ItemIDOf(name) }
