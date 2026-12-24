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
	if listening.State != protocol.WorkBacklog || listening.Ready || len(listening.Unresolved) != 0 ||
		!slices.Equal(listening.Outside, []protocol.WorkOutside{{Who: "owner", What: "Apple signing"}}) {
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

// A ledger with a "Waiting on the owner" table: its rows are owner items, open or closed each way, and the units name
// them as "the owner: <item>" in their Waits on cells.
const ownerLedger = `# Work ledger

## build-session

| Unit | Waits on | State |
|---|---|---|
| **K1** Print the catalog | the owner: Print budget | blocked |
| **K2** Bind the catalog | K1; the owner: print budget (check) | blocked |
| **K3** Mail it | the owner: Mailing-list consent; the owner: Print budget | blocked |
| **K4** Ship a sample | the courier: pickup window; the owner: restart the press | blocked |
| **K5** Translate it | the owner: Spot check, 12 labels | blocked |
| **K6** Proof it | the owner: Old question | |
| **K7** Sign it | the owner: K8 press setup | blocked |
| **K8** Press setup | — | building |
| **K9** Trim it | Nobody we know | blocked |

## Waiting on the owner

| Owner item | Decides or does | What waits on it |
|------------|-----------------|------------------|
| **Print budget** | Whether to raise the print budget past its cap | K1, K2, K3 |
| **Mailing-list consent** | Approve the consent text | K3 |
| **Spot check, 12 labels** | Judge the 12 labels | K5 |
| ~~**Old question**~~ | Asked and settled | K6 |
| **Paper stock** | Answered: matte | — |
| **K8 press setup** | Book the press | K7 |

### Landed

| Owner item | Decides or does | What waits on it |
|---|---|---|
| **Cover colour** | Pick the cover colour | — |

## Notes
`

func TestOwnerItemsAndTheUnitsThatWaitOnThem(t *testing.T) {
	var snap snapshot
	bodies := map[string]string{}
	for _, r := range parseTable([]byte(ownerLedger), protocol.TrackerColumns{}, fileStates) {
		snap.addRecord(r.record)
		bodies[r.item.ID] = r.body
	}
	snap.blockers(true)
	got := map[string]protocol.WorkItem{}
	for _, it := range snap.items {
		got[it.ID] = it
	}
	owner := func(id, state, title string) {
		t.Helper()
		it, ok := got[id]
		if !ok || it.Kind != protocol.WorkKindOwner || it.State != state || it.Title != title || it.Ready {
			t.Errorf("owner item %s = %+v", id, it)
		}
	}
	owner("Print-budget", protocol.WorkBlocked, "Whether to raise the print budget past its cap")
	owner("Mailing-list-consent", protocol.WorkBlocked, "Approve the consent text")
	owner("Spot-check-12-labels", protocol.WorkBlocked, "Judge the 12 labels")
	owner("Old-question", protocol.WorkDone, "Asked and settled") // struck through
	owner("Paper-stock", protocol.WorkDone, "Answered: matte")    // a cell starts with Answered
	owner("Cover-colour", protocol.WorkDone, "Pick the cover colour")
	if got["Print-budget"].StateLabel != "waiting on the owner" || got["Old-question"].StateLabel != "landed" || !strings.Contains(bodies["Print-budget"], "| Decides or does |") {
		t.Errorf("labels and body: %+v", got["Print-budget"])
	}
	unit := func(id string, owners, blockers []string, outside []protocol.WorkOutside, unresolved []string) {
		t.Helper()
		it := got[id]
		if it.Kind != "" || !slices.Equal(it.WaitsOnOwner, owners) || !slices.Equal(it.BlockedBy, blockers) ||
			!slices.Equal(it.Outside, outside) || !slices.Equal(it.Unresolved, unresolved) {
			t.Errorf("%s = owners %v, blocked by %v, outside %v, unresolved %v", id, it.WaitsOnOwner, it.BlockedBy, it.Outside, it.Unresolved)
		}
	}
	unit("K1", []string{"Print-budget"}, []string{"Print-budget"}, nil, nil)
	// Case ignored, a note in parentheses dropped, and a unit beside it.
	unit("K2", []string{"Print-budget"}, []string{"Print-budget", "K1"}, nil, nil)
	unit("K3", []string{"Mailing-list-consent", "Print-budget"}, []string{"Mailing-list-consent", "Print-budget"}, nil, nil)
	// Another person, and the owner with no owner item: outside reasons, not unresolved.
	unit("K4", nil, nil, []protocol.WorkOutside{{Who: "courier", What: "pickup window"}, {Who: "owner", What: "restart the press"}}, nil)
	// A name with a comma in it.
	unit("K5", []string{"Spot-check-12-labels"}, []string{"Spot-check-12-labels"}, nil, nil)
	// A closed owner item is met: no blocker, and a row with no state of its own is ready.
	unit("K6", nil, nil, nil, nil)
	if k6 := got["K6"]; !k6.Ready || k6.State != protocol.WorkTodo {
		t.Errorf("K6 = %+v", k6)
	}
	// An owner item whose name holds a unit's ID is matched whole, not as the unit K8.
	unit("K7", []string{"K8-press-setup"}, []string{"K8-press-setup"}, nil, nil)
	unit("K9", nil, nil, nil, []string{"Nobody we know"})

	// columns.owner_heading renames the table's heading; the default heading is then an ordinary section.
	renamed := strings.Replace(ownerLedger, "## Waiting on the owner", "## Owner queue", 1)
	var other snapshot
	for _, r := range parseTable([]byte(renamed), protocol.TrackerColumns{OwnerHeading: "owner queue"}, fileStates) {
		other.addRecord(r.record)
	}
	other.blockers(true)
	found := false
	for _, it := range other.items {
		if it.ID == "Print-budget" && it.Kind == protocol.WorkKindOwner {
			found = true
		}
		if it.ID == "K1" && !slices.Equal(it.WaitsOnOwner, []string{"Print-budget"}) {
			t.Errorf("K1 under a renamed heading = %+v", it)
		}
	}
	if !found {
		t.Error("the renamed owner table was not read")
	}
	// Without the table, "the owner: Print budget" is an outside reason.
	var none snapshot
	for _, r := range parseTable([]byte(renamed), protocol.TrackerColumns{}, fileStates) {
		none.addRecord(r.record)
	}
	none.blockers(true)
	for _, it := range none.items {
		if it.Kind == protocol.WorkKindOwner {
			t.Errorf("an owner item with no owner table: %+v", it)
		}
		if it.ID == "K1" && (len(it.WaitsOnOwner) != 0 || !slices.Equal(it.Outside, []protocol.WorkOutside{{Who: "owner", What: "Print budget"}})) {
			t.Errorf("K1 with no owner table = %+v", it)
		}
	}
}
