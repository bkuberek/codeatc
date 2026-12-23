package work

import (
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A ledger in the widget form: one table per session, bold unit IDs, Waits on with (approved), and a Landed
// section whose rows are done whatever they say.
const ledger = `# Work ledger

The only place that says where the work stands.

## design-session

| Unit | Contract | Waits on | State | Head | Next |
|---|---|---|---|---|---|
| **U1** Parse the feed. Then more. | c1 | — | ` + "`landed`" + ` | abc | — |
| **U2** Render the feed | c2 | U1 | building | def | review |
| **U3** Ship it | c3 | U1; U2 (approved) | queued | — | — |
| **U4** Wait on review | c4 | U2 | queued | — | — |
| **U5** Retired row | c5 | — | retired (2026-11-02, superseded by U6) | — | — |
| **U6** Pipes \| in a cell | c6 | U9 | fix round | — | — |
| **U7** Ready by the ledger | c7 | U2 | ready | — | — |
| **Listening core: the prompt, and choose (listening F)** Eight | c8 | U1, the owner: Apple signing | | — | — |
| **U9b** No status | c9 | Listening core: the prompt, and choose (listening F) (approved); U1 (a note) | | — | — |

### Landed

| Unit | Contract | Waits on | State | Head | Next |
|---|---|---|---|---|---|
| **U0** Old unit | c0 | — | approved | 000 | — |

## Notes

| Name | Value |
|---|---|
| not | an item table |
`

func TestALedgersRowsAreItems(t *testing.T) {
	rows := parseTable([]byte(ledger), protocol.TrackerColumns{}, fileStates)
	var snap snapshot
	for _, r := range rows {
		snap.addRecord(r.record)
	}
	snap.blockers(true)
	got := map[string]protocol.WorkItem{}
	var ids []string
	for _, it := range snap.items {
		got[it.ID] = it
		ids = append(ids, it.ID)
	}
	if !slices.Equal(ids, []string{"U1", "U2", "U3", "U4", "U5", "U6", "U7", "Listening-core-the-prompt-and-choose-listening-F", "U9b", "U0"}) {
		t.Fatalf("ids = %v", ids)
	}
	check := func(id, state, label, title, assignee string, ready bool) {
		t.Helper()
		it := got[id]
		if it.State != state || it.StateLabel != label || it.Title != title || it.Assignee != assignee || it.Ready != ready {
			t.Errorf("%s = %+v", id, it)
		}
	}
	check("U1", protocol.WorkDone, "landed", "Parse the feed", "design-session", false)
	check("U2", protocol.WorkInProgress, "building", "Render the feed", "design-session", false)
	check("U3", protocol.WorkBacklog, "queued", "Ship it", "design-session", false) // queued is not ready, whatever it waits on
	check("U4", protocol.WorkBacklog, "queued", "Wait on review", "design-session", false)
	check("U5", protocol.WorkCanceled, "retired", "Retired row", "design-session", false)
	check("U6", protocol.WorkInProgress, "fix round", "Pipes | in a cell", "design-session", false)
	check("U0", protocol.WorkDone, "approved", "Old unit", "design-session", false)        // a Landed heading names no owner
	check("U7", protocol.WorkTodo, "ready", "Ready by the ledger", "design-session", true) // the ledger says so, U2 or not
	listening := got["Listening-core-the-prompt-and-choose-listening-F"]
	if listening.State != protocol.WorkBacklog || listening.Ready || !slices.Equal(listening.Unresolved, []string{"the owner: Apple signing"}) {
		t.Errorf("a unit waiting on the owner = %+v", listening)
	}
	// A name with commas and a note, (approved) after it, and a unit with a note: all resolve; no status, so the
	// dependencies decide, and the first is not approved.
	if u := got["U9b"]; len(u.Unresolved) != 0 || u.Ready || u.State != protocol.WorkBacklog || !slices.Equal(u.BlockedBy, []string{"Listening-core-the-prompt-and-choose-listening-F"}) {
		t.Errorf("U9b = %+v", u)
	}
	if !slices.Equal(got["U3"].BlockedBy, []string{"U2"}) || len(got["U6"].BlockedBy) != 0 || !slices.Equal(got["U6"].Unresolved, []string{"U9"}) {
		t.Errorf("blocked by: U3 %v, U6 %v %v", got["U3"].BlockedBy, got["U6"].BlockedBy, got["U6"].Unresolved)
	}
	if !strings.Contains(rows[0].body, "| Contract | c1 |") {
		t.Errorf("the detail is the row: %q", rows[0].body)
	}

}

func TestATablesColumnsCanBeNamed(t *testing.T) {
	text := "| Task | Owner | Stage | After |\n|---|---|---|---|\n| T1 First task | worker-a1 | doing | |\n| T2 Second | | todo | T1 |\n"
	rows := parseTable([]byte(text), protocol.TrackerColumns{State: "Stage", DependsOn: "After", Owner: "Owner"}, fileStates)
	if len(rows) != 2 || rows[0].item.Assignee != "worker-a1" || rows[0].item.State != protocol.WorkInProgress ||
		rows[1].item.Assignee != "" || len(rows[1].deps) != 1 || rows[0].item.Title != "First task" {
		t.Fatalf("rows = %+v", rows)
	}
	// Without the names, no column is a state column: nothing is an item.
	if rows := parseTable([]byte(text), protocol.TrackerColumns{}, fileStates); len(rows) != 0 {
		t.Errorf("rows without a state column = %+v", rows)
	}
}

func TestAUnitsNameBecomesItsID(t *testing.T) {
	for name, want := range map[string]string{
		"U12": "U12", "AB9 (a)": "AB9-a", "C4.1 chunk": "C4.1-chunk", "Parser rewrite": "Parser-rewrite",
		"Feed · cache (v2)": "Feed-cache-v2", "Ünïcode name": "n-code-name", "—": "",
	} {
		if got := itemID(name); got != want {
			t.Errorf("itemID(%q) = %q, want %q", name, got, want)
		}
	}
	text := "| Unit | Waits on | State |\n|---|---|---|\n| **Parser rewrite** — one | — | landed |\n| **AB9 (a)** two | Parser rewrite | |\n| **AB9 (b)** three | AB9 (a) | |\n"
	var snap snapshot
	for _, r := range parseTable([]byte(text), protocol.TrackerColumns{}, fileStates) {
		snap.addRecord(r.record)
	}
	snap.blockers(true)
	if len(snap.items) != 3 || snap.items[0].ID != "Parser-rewrite" || snap.items[1].ID != "AB9-a" || !snap.items[1].Ready || snap.items[1].Title != "two" ||
		snap.items[2].ID != "AB9-b" || snap.items[2].Ready || snap.items[2].BlockedBy[0] != "AB9-a" {
		t.Fatalf("items = %+v", snap.items)
	}
}

// A ledger whose unit cells are a bold title and then a long description, as a design session writes them, gives
// titles and not fragments of the description; a Title column wins over the unit cell; an ID alone takes the first
// free column; and long running text is cut at a clause.
func TestLedgerTitles(t *testing.T) {
	text := "## `app-shell`\n\n| Unit | Contract | Waits on | State | Head | Next |\n|---|---|---|---|---|---|\n" +
		"| **Resume a failed import from its kept point** A retry after a failed run sends the whole part again from its start and pays twice for what it heard; the kept mark is written but never read. Resume from it, as the pause does | the import plan | — | `landed` | `abc123` | done |\n" +
		"| **Shell robustness from the review** from the release review: files are flushed before the swap, a damaged install can be put back, and the log that fails to open is shown | the review | — | in progress | | the owner's check |\n" +
		"| **Cache keys** for the feed | — | — | todo | | |\n" +
		"| **PH1 (a)** Split the phrase table by level and keep the old table readable until every pack has moved over to the new one | — | — | todo | | |\n" +
		"| **B7** | Read the archive in pages, keeping the cursor between calls so that a restart goes on where it stopped, and never twice | — | todo | | |\n"
	rows := parseTable([]byte(text), protocol.TrackerColumns{}, fileStates)
	got := map[string]string{}
	for _, r := range rows {
		got[r.item.ID] = r.item.Title
	}
	want := map[string]string{
		"Resume-a-failed-import-from-its-kept-point": "Resume a failed import from its kept point",
		"Shell-robustness-from-the-review":           "Shell robustness from the review",
		"Cache-keys":                                 "for the feed",
		"PH1-a":                                      "Split the phrase table by level and keep the old table readable until every pack has…",
		"B7":                                         "Read the archive in pages, keeping the cursor between calls so that a restart goes on…",
	}
	for id, title := range want {
		if got[id] != title {
			t.Errorf("%s: title %q, want %q", id, got[id], title)
		}
	}
	titled := "| Unit | Title | State |\n|---|---|---|\n| **U1** long words here | A clean title | todo |\n"
	if rows := parseTable([]byte(titled), protocol.TrackerColumns{}, fileStates); len(rows) != 1 || rows[0].item.Title != "A clean title" {
		t.Errorf("a Title column = %+v", rows)
	}
	for in, want := range map[string]string{
		"Short one. Then more.": "Short one",
		"The import reads every part again and pays twice for it; the kept mark is written but never read by anything at all": "The import reads every part again and pays twice for it…",
		"A long run of words without any clause mark at all that goes on and on past the limit of a title for sure":           "A long run of words without any clause mark at all that goes on and on past the limit of…",
	} {
		if got := shortTitle(in); got != want {
			t.Errorf("shortTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
