package store_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The tracker projects of the tests: invented Linear project UUIDs.
const (
	billingUUID = "0b6f3c1e-1111-4a2b-9c3d-000000000001"
	searchUUID  = "0b6f3c1e-2222-4a2b-9c3d-000000000002"
)

// linearProject is a project whose tracker is Linear, so tracker project streams validate.
func (f *fixture) linearProject(t *testing.T, slug string) store.Project {
	t.Helper()
	p := f.project(t, slug)
	kind, config := protocol.TrackerLinear, json.RawMessage(`{"scope":"mine","token_file":"/home/user/.config/atcd/trackers/linear.toml"}`)
	p, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{TrackerKind: &kind, TrackerConfig: &config}, owner)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func invalidErr(t *testing.T, err error, what string) {
	t.Helper()
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code() != protocol.CodeInvalid {
		t.Fatalf("%s: err = %v, want invalid", what, err)
	}
}

func TestAStreamIsWrittenOnlyOnAChange(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.linearProject(t, "demo")
	rev := f.rev(t, alpha.ID)

	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: " Billing ", ScopeKind: protocol.StreamScopeTrackerProject,
		ScopeRef: "0B6F3C1E-1111-4A2B-9C3D-000000000001", Paths: []string{"services/api/billing/"}}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	if s.Slug != "billing" || s.Name != "Billing" || s.Position != 0 || deref(s.ScopeRef) != billingUUID || s.Lead != "none" ||
		s.MaxWorkers != nil || s.NotesRoot != nil || !slices.Equal(s.Paths, []string{"services/api/billing/"}) {
		t.Fatalf("stream = %+v", s)
	}
	if f.countEvents(t, protocol.EventStreamCreated) != 1 {
		t.Fatal("no stream.created")
	}
	if f.rev(t, alpha.ID) != rev {
		t.Fatal("a stream moved a desired revision")
	}

	same := "Billing"
	if _, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{Name: &same}, owner); err != nil {
		t.Fatal(err)
	}
	if f.countEvents(t, protocol.EventStreamUpdated) != 0 {
		t.Fatal("an unchanged stream was written")
	}
	three, root, notes := 3, "demo", "docs/streams/billing.md"
	updated, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{MaxWorkers: &three, NotesRoot: &root, NotesPath: &notes}, owner)
	if err != nil || deref(updated.MaxWorkers) != 3 || deref(updated.NotesPath) != notes {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	if f.countEvents(t, protocol.EventStreamUpdated) != 1 {
		t.Fatal("no stream.updated")
	}
	cleared, err := f.UpdateStream(f.ctx, s.ID, store.StreamUpdate{ClearMaxWorkers: true}, owner)
	if err != nil || cleared.MaxWorkers != nil {
		t.Fatalf("clear = %+v, %v", cleared, err)
	}
	got, err := f.FindStream(f.ctx, p.ID, "billing")
	if err != nil || got.ID != s.ID {
		t.Fatalf("find by slug = %+v, %v", got, err)
	}
}

func TestAStreamRefusesWhatTheSpecDoesNotTake(t *testing.T) {
	f := newFixture(t)
	p := f.linearProject(t, "demo")
	plain := f.project(t, "plain")
	by := store.OwnerActor(owner)
	cases := map[string]struct {
		project string
		n       store.NewStream
	}{
		"no scope and no paths":        {p.ID, store.NewStream{Name: "Empty"}},
		"a reserved slug":              {p.ID, store.NewStream{Slug: "owner", Name: "Owner", Paths: []string{"a/"}}},
		"a slug of the wrong shape":    {p.ID, store.NewStream{Slug: "Billing", Name: "Billing", Paths: []string{"a/"}}},
		"an unknown lead":              {p.ID, store.NewStream{Name: "Lead", Paths: []string{"a/"}, Lead: "sometimes"}},
		"a name on two lines":          {p.ID, store.NewStream{Name: "a\nb", Paths: []string{"a/"}}},
		"a tracker project not UUID":   {p.ID, store.NewStream{Name: "X", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: "billing"}},
		"a tracker project, no Linear": {plain.ID, store.NewStream{Name: "X", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}},
		"a label with no tracker":      {plain.ID, store.NewStream{Name: "X", ScopeKind: protocol.StreamScopeLabel, ScopeRef: "search"}},
		"an absolute path":             {p.ID, store.NewStream{Name: "X", Paths: []string{"/etc/"}}},
		"a path with ..":               {p.ID, store.NewStream{Name: "X", Paths: []string{"services/../secrets"}}},
		"a path with a backslash":      {p.ID, store.NewStream{Name: "X", Paths: []string{`services\api`}}},
		"a path of another repo":       {p.ID, store.NewStream{Name: "X", Paths: []string{"elsewhere:services/"}}},
		"notes that are not markdown":  {p.ID, store.NewStream{Name: "X", Paths: []string{"a/"}, NotesRoot: "demo", NotesPath: "notes.txt"}},
		"notes as a glob":              {p.ID, store.NewStream{Name: "X", Paths: []string{"a/"}, NotesRoot: "demo", NotesPath: "notes/*.md"}},
		"notes in no root":             {p.ID, store.NewStream{Name: "X", Paths: []string{"a/"}, NotesRoot: "nowhere", NotesPath: "notes.md"}},
		"a cap past the ceiling":       {p.ID, store.NewStream{Name: "X", Paths: []string{"a/"}, MaxWorkers: ptr(21)}},
		"a negative cap":               {p.ID, store.NewStream{Name: "X", Paths: []string{"a/"}, MaxWorkers: ptr(-1)}},
	}
	for what, c := range cases {
		_, err := f.CreateStream(f.ctx, c.project, c.n, by)
		invalidErr(t, err, what)
	}
	if _, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Web", Paths: []string{"demo:services/web/"}}, by); err != nil {
		t.Fatalf("a path of the project's repository: %v", err)
	}
	if _, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, by); err != nil {
		t.Fatal(err)
	}
	_, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing again", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, by)
	invalidErr(t, err, "a tracker project a stream has")
	// A taken slug made from the name gets -2.
	second, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", Paths: []string{"b/"}}, by)
	if err != nil || second.Slug != "billing-2" {
		t.Fatalf("second billing = %+v, %v", second, err)
	}
	for i := len(f.streams(t, p.ID)); i < protocol.MaxStreams; i++ {
		if _, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Area", Paths: []string{"x/"}}, by); err != nil {
			t.Fatal(err)
		}
	}
	_, err = f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "One too many", Paths: []string{"x/"}}, by)
	invalidErr(t, err, "a thirteenth stream")
}

func (f *fixture) streams(t *testing.T, projectID string) []store.Stream {
	t.Helper()
	list, err := f.ListStreams(f.ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func slugsOf(list []store.Stream) []string {
	out := []string{}
	for _, s := range list {
		out = append(out, s.Slug)
	}
	return out
}

func TestStreamsKeepTheOwnersOrder(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	by := store.OwnerActor(owner)
	for _, name := range []string{"api", "jobs", "web"} {
		if _, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: name, Paths: []string{"services/" + name + "/"}}, by); err != nil {
			t.Fatal(err)
		}
	}
	first := 0
	if _, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "infra", Paths: []string{"deploy/"}, Position: &first}, by); err != nil {
		t.Fatal(err)
	}
	if got := slugsOf(f.streams(t, p.ID)); !slices.Equal(got, []string{"infra", "api", "jobs", "web"}) {
		t.Fatalf("order = %v", got)
	}
	web, _ := f.FindStream(f.ctx, p.ID, "web")
	one := 1
	if _, err := f.UpdateStream(f.ctx, web.ID, store.StreamUpdate{Position: &one}, owner); err != nil {
		t.Fatal(err)
	}
	list := f.streams(t, p.ID)
	if got := slugsOf(list); !slices.Equal(got, []string{"infra", "web", "api", "jobs"}) {
		t.Fatalf("order after a move = %v", got)
	}
	for i, s := range list {
		if s.Position != i {
			t.Fatalf("positions = %+v", list)
		}
	}
	api, _ := f.FindStream(f.ctx, p.ID, "api")
	if err := f.DeleteStream(f.ctx, api.ID, owner); err != nil {
		t.Fatal(err)
	}
	list = f.streams(t, p.ID)
	if got := slugsOf(list); !slices.Equal(got, []string{"infra", "web", "jobs"}) || list[2].Position != 2 {
		t.Fatalf("order after a delete = %+v", list)
	}
}

func TestDeletingATrackerStreamSkipsItsProjectAndMakingOneTakesItBack(t *testing.T) {
	f := newFixture(t)
	p := f.linearProject(t, "demo")
	by := store.OwnerActor(owner)
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, by)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteStream(f.ctx, s.ID, owner); err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetProject(f.ctx, p.ID)
	if !slices.Equal(got.StreamSkip, []string{billingUUID}) {
		t.Fatalf("stream_skip = %v", got.StreamSkip)
	}
	if f.countEvents(t, protocol.EventStreamDeleted) != 1 {
		t.Fatal("no stream.deleted")
	}
	if _, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Billing", ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: billingUUID}, by); err != nil {
		t.Fatal(err)
	}
	got, _ = f.GetProject(f.ctx, p.ID)
	if len(got.StreamSkip) != 0 {
		t.Fatalf("Make a stream left stream_skip = %v", got.StreamSkip)
	}
}

func TestDeletingAStreamWithALiveSessionIsStreamInUse(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	p := f.project(t, "demo")
	s, err := f.CreateStream(f.ctx, p.ID, store.NewStream{Name: "Web", Paths: []string{"services/web/"}}, store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	w := f.launch(t, alpha.ID, p.ID)
	if err := f.RawExec(f.ctx, "UPDATE sessions SET stream_id = $1 WHERE lane_id = $2", s.ID, w.LaneID); err != nil {
		t.Fatal(err)
	}
	var pe *protocol.Error
	if err := f.DeleteStream(f.ctx, s.ID, owner); !errors.As(err, &pe) || pe.Code() != protocol.CodeStreamInUse {
		t.Fatalf("delete with a live session: %v", err)
	}
	if err := f.RawExec(f.ctx, "UPDATE sessions SET state = 'ended' WHERE lane_id = $1", w.LaneID); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteStream(f.ctx, s.ID, owner); err != nil {
		t.Fatal(err)
	}
	ended, err := f.GetSession(f.ctx, w.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	var stream *string
	if err := f.RawQueryRow(f.ctx, "SELECT stream_id FROM sessions WHERE lane_id = $1", ended.LaneID).Scan(&stream); err != nil || stream != nil {
		t.Fatalf("an ended session kept the deleted stream: %v, %v", stream, err)
	}
}

func TestCreateTrackerStreamsMakesOnlyWhatTheSettingAllows(t *testing.T) {
	f := newFixture(t)
	p := f.linearProject(t, "demo")
	projects := []store.TrackerProject{{ID: billingUUID, Name: "Billing"}, {ID: searchUUID, Name: "9 Search!"}}

	// propose, the default, makes nothing.
	made, err := f.CreateTrackerStreams(f.ctx, p.ID, projects)
	if err != nil || len(made) != 0 {
		t.Fatalf("propose made %+v, %v", made, err)
	}
	create, skip := protocol.StreamsCreate, []string{searchUUID}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StreamsFromTracker: &create, StreamSkip: &skip}, owner); err != nil {
		t.Fatal(err)
	}
	made, err = f.CreateTrackerStreams(f.ctx, p.ID, projects)
	if err != nil || len(made) != 1 || made[0].Slug != "billing" || deref(made[0].ScopeRef) != billingUUID {
		t.Fatalf("create made %+v, %v", made, err)
	}
	evs, err := f.EventsOfType(f.ctx, protocol.EventStreamCreated, 0, 10)
	if err != nil || len(evs) != 1 || evs[0].ActorKind != store.ActorSystem {
		t.Fatalf("stream.created by the console: %+v, %v", evs, err)
	}
	// Again: Billing has its stream, Search is skipped.
	if made, err = f.CreateTrackerStreams(f.ctx, p.ID, projects); err != nil || len(made) != 0 {
		t.Fatalf("a second read made %+v, %v", made, err)
	}
	none := []string{}
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StreamSkip: &none}, owner); err != nil {
		t.Fatal(err)
	}
	if made, err = f.CreateTrackerStreams(f.ctx, p.ID, projects); err != nil || len(made) != 1 || made[0].Slug != "s-9-search" {
		t.Fatalf("a name starting with a digit: %+v, %v", made, err)
	}
}

func TestStreamSettingsAreValidated(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	if p.StreamsFromTracker != protocol.StreamsPropose || !p.LeadsAllowed || p.LeadDepth != 2 || p.MaxLeads != 3 ||
		p.MaxLeadsPerStream != 1 || !p.StandingLeadsAllowed || len(p.StreamSkip) != 0 {
		t.Fatalf("defaults = %+v", p)
	}
	bad := []store.ProjectUpdate{
		{StreamsFromTracker: ptr("always")}, {LeadDepth: ptr(4)}, {MaxLeads: ptr(0)}, {MaxLeadsPerStream: ptr(5)},
		{StreamSkip: &[]string{"billing"}},
	}
	for _, u := range bad {
		_, err := f.UpdateProject(f.ctx, p.ID, u, owner)
		invalidErr(t, err, "a stream setting")
	}
	got, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{StreamSkip: &[]string{"0B6F3C1E-1111-4A2B-9C3D-000000000001", billingUUID},
		LeadDepth: ptr(3), LeadsAllowed: ptr(false)}, owner)
	if err != nil || !slices.Equal(got.StreamSkip, []string{billingUUID}) || got.LeadDepth != 3 || got.LeadsAllowed {
		t.Fatalf("update = %+v, %v", got, err)
	}
}

// streamColumns are the columns migration 0055 adds that the store's queries read, the project's settings and
// sessions.stream_id: a test that runs the store on an older schema adds them first and drops them before it migrates on.
func streamColumns(st *store.Store, add bool) []string {
	skip := "TEXT[] NOT NULL DEFAULT '{}'"
	if st.Backend() == "sqlite" {
		skip = "TEXT NOT NULL DEFAULT '[]'"
	}
	cols := [][2]string{
		{"streams_from_tracker", "TEXT NOT NULL DEFAULT 'propose'"}, {"stream_skip", skip}, {"leads_allowed", "BOOLEAN NOT NULL DEFAULT TRUE"},
		{"lead_depth", "INT NOT NULL DEFAULT 2"}, {"max_leads", "INT NOT NULL DEFAULT 3"}, {"max_leads_per_stream", "INT NOT NULL DEFAULT 1"},
		{"standing_leads_allowed", "BOOLEAN NOT NULL DEFAULT TRUE"},
	}
	out := make([]string, 0, len(cols))
	for _, c := range cols {
		if add {
			out = append(out, "ALTER TABLE projects ADD COLUMN "+c[0]+" "+c[1])
		} else {
			out = append(out, "ALTER TABLE projects DROP COLUMN "+c[0])
		}
	}
	// The session queries read sessions.stream_id, which launches write from slice W2.
	// They read sessions.lead too, which launches write from slice W4 (migration 0060).
	if add {
		out = append(out, "ALTER TABLE sessions ADD COLUMN stream_id TEXT", "ALTER TABLE sessions ADD COLUMN lead SMALLINT NOT NULL DEFAULT 0")
	} else {
		out = append(out, "ALTER TABLE sessions DROP COLUMN stream_id", "ALTER TABLE sessions DROP COLUMN lead")
	}
	return out
}

// laterStreamColumns adds or drops streamColumns.
func laterStreamColumns(t *testing.T, st *store.Store, add bool) {
	t.Helper()
	for _, q := range streamColumns(st, add) {
		if err := st.RawExec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
}

// columnsAfterStreams are the columns that migrations after 0056 add, which the store's queries read. The migration
// tests that stop before 0055 (beside streamColumns) or at 0056 add them, and drop them before they migrate.
var columnsAfterStreams = []struct{ table, name, def string }{
	{"projects", "economy", "JSONB NOT NULL DEFAULT '{}'"},  // 0057: JSONB on Postgres, NUMERIC affinity on SQLite, which keeps text as text
	{"sessions", "tier_reason", "TEXT NOT NULL DEFAULT ''"}, // 0058
	{"project_roles", "tier", "TEXT NOT NULL DEFAULT ''"},   // 0058
	{"sessions", "escalated_from_lane_id", "TEXT"},          // 0059: no foreign key, so it drops on SQLite
	{"sessions", "work_item_project_id", "TEXT"},            // 0063
	{"sessions", "work_item_generation", "INTEGER"},         // 0063
	{"sessions", "work_item_ref", "TEXT"},                   // 0063
}

// laterColumnsAfterStreams adds or drops columnsAfterStreams.
func laterColumnsAfterStreams(t *testing.T, st *store.Store, add bool) {
	t.Helper()
	for _, c := range columnsAfterStreams {
		q := "ALTER TABLE " + c.table + " DROP COLUMN " + c.name
		if add {
			q = "ALTER TABLE " + c.table + " ADD COLUMN " + c.name + " " + c.def
		}
		if err := st.RawExec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
}
