package store_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestTheTrackerColumnsOfAProject(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	p, err := f.CreateProject(f.ctx, store.NewProject{Slug: "tasks", Name: "Tasks", TrackerKind: "files", TrackerRef: "odd/tasks/*.md",
		TrackerConfig: json.RawMessage(`{"layout":"files"}`), TrackerMachineID: m.ID}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if p.TrackerKind != "files" || *p.TrackerRef != "odd/tasks/*.md" || !sameJSON(p.TrackerConfig, `{"layout":"files"}`) || *p.TrackerMachineID != m.ID {
		t.Fatalf("project = %s %v %s %v", p.TrackerKind, p.TrackerRef, p.TrackerConfig, p.TrackerMachineID)
	}
	plain := f.project(t, "plain")
	if string(plain.TrackerConfig) != `{}` || plain.TrackerMachineID != nil {
		t.Fatalf("a new project's tracker config = %s, machine %v", plain.TrackerConfig, plain.TrackerMachineID)
	}

	// The same config in another spelling is no change: nothing is written.
	before := f.countEvents(t, "project.updated")
	same := json.RawMessage(`{ "layout" : "files" }`)
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{TrackerConfig: &same, TrackerMachineID: &m.ID}, owner); err != nil {
		t.Fatal(err)
	}
	if got := f.countEvents(t, "project.updated"); got != before {
		t.Fatalf("an unchanged config wrote project.updated (%d events, %d before)", got, before)
	}
	table := json.RawMessage(`{"layout":"table","columns":{"state":"Stage"}}`)
	ref, none := "docs/ledger.md", ""
	if p, err = f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{TrackerRef: &ref, TrackerConfig: &table, TrackerMachineID: &none}, owner); err != nil {
		t.Fatal(err)
	}
	if *p.TrackerRef != ref || p.TrackerMachineID != nil || jsonField(t, p.TrackerConfig, "layout") != "table" {
		t.Fatalf("updated project = %v %s %v", p.TrackerRef, p.TrackerConfig, p.TrackerMachineID)
	}
	// The kind's CHECK takes files and nothing unknown.
	bad := "unsupported"
	if _, err := f.UpdateProject(f.ctx, p.ID, store.ProjectUpdate{TrackerKind: &bad}, owner); err == nil {
		t.Fatal("unsupported tracker_kind was stored")
	}
}

// project_work is written when its summary or its error code changes, and an unchanged put neither writes nor
// locks the row.
func TestProjectWorkIsWrittenOnlyOnAChange(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	m := f.machine(t, "alpha")
	sum := json.RawMessage(`{"counts":{"todo":2},"ready":1,"unknown":0,"dropped":0,"total":2}`)
	w, wrote, err := f.PutProjectWork(f.ctx, store.ProjectWork{ProjectID: p.ID, MachineID: &m.ID, Summary: sum})
	if err != nil || !wrote || w.ChangedAt == 0 {
		t.Fatalf("first put = %+v, %v, %v", w, wrote, err)
	}
	version, err := f.RowVersion(f.ctx, "project_work", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	respelled := json.RawMessage(`{"total":2,"counts":{"todo":2},"ready":1,"unknown":0,"dropped":0}`)
	if _, wrote, err := f.PutProjectWork(f.ctx, store.ProjectWork{ProjectID: p.ID, MachineID: &m.ID, Summary: respelled}); err != nil || wrote {
		t.Fatalf("an unchanged put wrote: %v, %v", wrote, err)
	}
	if again, _ := f.RowVersion(f.ctx, "project_work", p.ID); again != version {
		t.Fatalf("an unchanged put touched the row: %s, then %s", version, again)
	}
	code := "bd_failed"
	if w, wrote, err = f.PutProjectWork(f.ctx, store.ProjectWork{ProjectID: p.ID, MachineID: &m.ID, Summary: sum, ErrorCode: &code}); err != nil || !wrote {
		t.Fatalf("a new error code = %v, %v", wrote, err)
	}
	all, err := f.ListProjectWork(f.ctx)
	if err != nil || len(all) != 1 || *all[0].ErrorCode != code || all[0].ChangedAt != w.ChangedAt {
		t.Fatalf("summaries = %+v, %v", all, err)
	}
}

// atc_progress writes only a change, with one event that counts the note and never holds it.
func TestReportProgressWritesOnlyAChange(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	m := f.machine(t, "alpha")
	s := f.started(t, m.ID, p.ID, 4242)

	got, changed, err := f.ReportProgress(f.ctx, s.LaneID, store.Progress{Item: "tst-1", State: "in_progress", Note: "secret-free note"})
	if err != nil || !changed || *got.IssueRef != "tst-1" || *got.WorkState != "in_progress" || *got.WorkNote != "secret-free note" || got.WorkAt == nil {
		t.Fatalf("first report = %+v, %v, %v", got, changed, err)
	}
	version, _ := f.RowVersion(f.ctx, "sessions", s.LaneID)
	if _, changed, err := f.ReportProgress(f.ctx, s.LaneID, store.Progress{Note: "secret-free note"}); err != nil || changed {
		t.Fatalf("a repeat changed: %v, %v", changed, err)
	}
	if again, _ := f.RowVersion(f.ctx, "sessions", s.LaneID); again != version {
		t.Fatalf("a repeat touched the session: %s, then %s", version, again)
	}
	// No note clears the note and keeps the item and the state.
	got, changed, err = f.ReportProgress(f.ctx, s.LaneID, store.Progress{State: "in_review"})
	if err != nil || !changed || *got.IssueRef != "tst-1" || *got.WorkState != "in_review" || got.WorkNote != nil {
		t.Fatalf("second report = %+v, %v, %v", got, changed, err)
	}
	f.hasEvents(t, store.SubjectSession, s.LaneID, "session.work_changed", "session.work_changed")
	if n := f.countEvents(t, "session.work_changed"); n != 2 {
		t.Fatalf("work_changed events = %d", n)
	}

	sessions, err := f.ListWorkSessions(f.ctx, p.ID, f.ms()-int64(7*24*time.Hour/time.Millisecond))
	if err != nil || len(sessions) != 1 || sessions[0].LaneID != s.LaneID {
		t.Fatalf("work sessions = %v, %v", sessions, err)
	}
}

// atc_progress's steps are kept by a call without them, written only when they change, cleared by another item, and
// refused unless 0 <= done <= total with total >= 1, given together.
func TestReportProgressSteps(t *testing.T) {
	f := newFixture(t)
	p := f.project(t, "demo")
	m := f.machine(t, "alpha")
	s := f.started(t, m.ID, p.ID, 4242)
	n := func(v int) *int { return &v }

	got, changed, err := f.ReportProgress(f.ctx, s.LaneID, store.Progress{Item: "tst-1", State: "in_progress", Done: n(2), Total: n(5)})
	if err != nil || !changed || got.WorkDone == nil || *got.WorkDone != 2 || got.WorkTotal == nil || *got.WorkTotal != 5 {
		t.Fatalf("first report = %+v, %v, %v", got, changed, err)
	}
	// A call without steps keeps them; the same steps again change nothing.
	got, changed, err = f.ReportProgress(f.ctx, s.LaneID, store.Progress{Note: "tests green"})
	if err != nil || !changed || *got.WorkDone != 2 || *got.WorkTotal != 5 {
		t.Fatalf("a note = %+v, %v, %v", got, changed, err)
	}
	version, _ := f.RowVersion(f.ctx, "sessions", s.LaneID)
	if _, changed, err := f.ReportProgress(f.ctx, s.LaneID, store.Progress{Note: "tests green", Done: n(2), Total: n(5)}); err != nil || changed {
		t.Fatalf("a repeat changed: %v, %v", changed, err)
	}
	if again, _ := f.RowVersion(f.ctx, "sessions", s.LaneID); again != version {
		t.Fatalf("a repeat touched the session: %s, then %s", version, again)
	}
	got, changed, err = f.ReportProgress(f.ctx, s.LaneID, store.Progress{Done: n(5), Total: n(5), State: "done"})
	if err != nil || !changed || *got.WorkDone != 5 || *got.WorkState != "done" {
		t.Fatalf("done = %+v, %v, %v", got, changed, err)
	}
	// Another item clears the steps of the last one.
	got, changed, err = f.ReportProgress(f.ctx, s.LaneID, store.Progress{Item: "tst-2", State: "in_progress"})
	if err != nil || !changed || got.WorkDone != nil || got.WorkTotal != nil || *got.IssueRef != "tst-2" {
		t.Fatalf("another item = %+v, %v, %v", got, changed, err)
	}
	for _, bad := range []store.Progress{{Done: n(1)}, {Total: n(1)}, {Done: n(0), Total: n(0)}, {Done: n(3), Total: n(2)}, {Done: n(-1), Total: n(2)}} {
		if _, _, err := f.ReportProgress(f.ctx, s.LaneID, bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	if n := f.countEvents(t, "session.work_changed"); n != 4 {
		t.Fatalf("work_changed events = %d, want 4", n)
	}
}
