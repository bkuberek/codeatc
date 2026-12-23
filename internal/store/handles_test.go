package store_test

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// launchNamed accepts a launch with a role and a name, "" for the default handle.
func (f *fixture) launchNamed(t *testing.T, machineID, projectID, role, name string) store.Session {
	t.Helper()
	s, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: machineID, ProjectID: projectID, Provider: store.ProviderClaude, Role: role,
		Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(owner), Title: name,
		Handle: store.HandleSource{Name: name},
	})
	if err != nil || !created {
		t.Fatalf("create launch: created=%v err=%v", created, err)
	}
	return s
}

func TestDefaultHandlesCountPerPrefixAndRole(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	p := f.project(t, "codeatc")
	q := f.project(t, "lab")
	got := []string{
		f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "").Handle,
		f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "").Handle,
		f.launchNamed(t, m.ID, p.ID, store.RoleCoordinator, "").Handle,
		f.launchNamed(t, m.ID, q.ID, store.RoleWorker, "").Handle,
		f.observed(t, m.ID, 100).Handle,
		f.observed(t, m.ID, 101).Handle,
	}
	want := []string{"codeatc-worker-1", "codeatc-worker-2", "codeatc-coordinator-1", "lab-worker-1", "gamma-driven-1", "gamma-driven-2"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("handles = %v, want %v", got, want)
	}
	// A launch with no name takes its handle as its title, and its events name the handle.
	s := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "")
	if deref(s.Title) != "codeatc-worker-3" {
		t.Errorf("title = %q", deref(s.Title))
	}
	evs, err := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectSession, ID: s.LaneID}, 0, 10)
	if err != nil || len(evs) == 0 || jsonField(t, evs[0].Data, "handle") != "codeatc-worker-3" {
		t.Errorf("launch_requested = %v, %v", evs, err)
	}
	o := f.observed(t, m.ID, 102)
	evs, _ = f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectSession, ID: o.LaneID}, 0, 10)
	if len(evs) != 1 || jsonField(t, evs[0].Data, "handle") != o.Handle {
		t.Errorf("session.discovered = %v", evs)
	}
	// A repeat of a launch spends no handle.
	again, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: *s.LaunchID, MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker,
		RequestedBy: store.OwnerActor(owner),
	})
	if err != nil || created || again.Handle != s.Handle {
		t.Fatalf("repeat = %q created %v, %v", again.Handle, created, err)
	}
	if next := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "").Handle; next != "codeatc-worker-4" {
		t.Errorf("after a repeat, the next handle is %q", next)
	}
}

func TestHandlesFromNamesTakeTheSmallestFreeSuffix(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	p := f.project(t, "codeatc")
	got := []string{
		f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "Review Bot").Handle,
		f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "review bot").Handle,
		f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "review--bot").Handle,
		f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "Owner").Handle,
		f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "!!!").Handle,
	}
	want := []string{"review-bot", "review-bot-2", "review-bot-3", "codeatc-worker-1", "codeatc-worker-2"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("handles = %v, want %v", got, want)
	}
	long := strings.Repeat("x", 64)
	first := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, long)
	second := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, long)
	if first.Handle != long || second.Handle != strings.Repeat("x", 62)+"-2" {
		t.Errorf("long handles = %q, %q", first.Handle, second.Handle)
	}
}

func TestADefaultHandleTheOwnerTookRetriesTheCounter(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	p := f.project(t, "codeatc")
	a := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "a")
	b := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "b")
	if _, _, err := f.SetHandle(f.ctx, a.LaneID, "codeatc-worker-1", store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.SetHandle(f.ctx, b.LaneID, "codeatc-worker-2", store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if got := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "").Handle; got != "codeatc-worker-3" {
		t.Errorf("handle = %q, want codeatc-worker-3", got)
	}
}

func TestADefaultHandleFallsBackToTheLaneAfterAHundredTries(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	p := f.project(t, "codeatc")
	// Every handle the counter would give next is taken: the owner renamed sessions to them.
	for n := 1; n <= protocol.MaxHandleCounterTries; n++ {
		s := f.launchNamed(t, m.ID, p.ID, store.RoleCoordinator, "taken-"+protocol.DefaultHandleN("x", "y", int64(n)))
		if _, _, err := f.SetHandle(f.ctx, s.LaneID, protocol.DefaultHandleN("codeatc", store.RoleWorker, int64(n)), store.OwnerActor(owner)); err != nil {
			t.Fatal(err)
		}
	}
	s := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "")
	if want := "codeatc-worker-" + protocol.LaneSuffix(s.LaneID); s.Handle != want {
		t.Errorf("handle = %q, want %q", s.Handle, want)
	}
}

func TestSetHandle(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	p := f.project(t, "codeatc")
	live := f.started(t, m.ID, p.ID, 300)
	other := f.launchNamed(t, m.ID, p.ID, store.RoleWorker, "other")
	before, _ := f.GetMachine(f.ctx, m.ID)

	out, changed, err := f.SetHandle(f.ctx, live.LaneID, "review-bot", store.OwnerActor(owner))
	if err != nil || !changed || out.Handle != "review-bot" {
		t.Fatalf("SetHandle = %q %v, %v", out.Handle, changed, err)
	}
	after, _ := f.GetMachine(f.ctx, m.ID)
	if after.DesiredRev <= before.DesiredRev {
		t.Error("a live managed session's rename does not raise the machine's revision")
	}
	evs, _ := f.EventsForSubject(f.ctx, store.Subject{Kind: store.SubjectSession, ID: live.LaneID}, 0, 100)
	last := evs[len(evs)-1]
	if last.Type != protocol.EventSessionHandleChanged || last.ActorKind != store.ActorOwner ||
		jsonField(t, last.Data, "from") != live.Handle || jsonField(t, last.Data, "to") != "review-bot" {
		t.Errorf("event = %+v %s", last, last.Data)
	}
	if out.HandleSetAt <= live.HandleSetAt {
		t.Errorf("handle_set_at %d did not grow from %d", out.HandleSetAt, live.HandleSetAt)
	}
	// Two renames in one millisecond (the fixture's clock stands still) are two requests all the same.
	back, _, err := f.SetHandle(f.ctx, live.LaneID, "review-bot-2", store.OwnerActor(owner))
	if err != nil || back.HandleSetAt <= out.HandleSetAt {
		t.Fatalf("a second rename in the same millisecond: %d after %d, %v", back.HandleSetAt, out.HandleSetAt, err)
	}
	if out, _, err = f.SetHandle(f.ctx, live.LaneID, "review-bot", store.OwnerActor(owner)); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := f.SetHandle(f.ctx, live.LaneID, "review-bot", store.OwnerActor(owner)); err != nil || changed {
		t.Errorf("the same handle: changed %v, %v", changed, err)
	}
	if _, _, err := f.SetHandle(f.ctx, other.LaneID, "review-bot", store.OwnerActor(owner)); !errors.Is(err, store.ErrHandleTaken) {
		t.Errorf("a taken handle: %v", err)
	}
	for _, bad := range []string{"Review", "owner", strings.ToLower(protocol.NewULID()), "", "-x"} {
		if _, _, err := f.SetHandle(f.ctx, other.LaneID, bad, store.OwnerActor(owner)); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("handle %q: %v", bad, err)
		}
	}
	// An ended session can be renamed, which frees its handle.
	if _, _, err := f.EndSession(f.ctx, live.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := f.SetHandle(f.ctx, live.LaneID, "old-review-bot", store.OwnerActor(owner)); err != nil || !changed {
		t.Fatalf("renaming an ended session: %v %v", changed, err)
	}
	if _, _, err := f.SetHandle(f.ctx, other.LaneID, "review-bot", store.OwnerActor(owner)); err != nil {
		t.Errorf("the freed handle: %v", err)
	}
	// Resolving by lane, lane:, handle and handle:.
	for _, ref := range []string{other.LaneID, strings.ToLower(other.LaneID), "lane:" + other.LaneID, "review-bot", "handle:review-bot"} {
		s, err := f.ResolveSession(f.ctx, ref)
		if err != nil || s.LaneID != other.LaneID {
			t.Errorf("ResolveSession(%q) = %s, %v", ref, s.LaneID, err)
		}
		lane, err := f.ResolveLaneID(f.ctx, ref)
		if err != nil || lane != other.LaneID {
			t.Errorf("ResolveLaneID(%q) = %s, %v", ref, lane, err)
		}
	}
	for _, ref := range []string{"nobody", "handle:nobody", "Bad Handle", protocol.NewULID()} {
		if _, err := f.ResolveSession(f.ctx, ref); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveSession(%q): %v", ref, err)
		}
	}
	handles, err := f.SessionHandles(f.ctx, []string{other.LaneID, live.LaneID, protocol.NewULID()})
	if err != nil || len(handles) != 2 || handles[other.LaneID] != "review-bot" || handles[live.LaneID] != "old-review-bot" {
		t.Errorf("SessionHandles = %v, %v", handles, err)
	}
}

// Two launches of one prefix and role at once take two handles; neither fails on the unique index.
func TestConcurrentLaunchesTakeDistinctHandles(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "gamma")
	p := f.project(t, "codeatc")
	const n = 8
	handles := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			name := ""
			if i%2 == 1 {
				name = "same name"
			}
			s, _, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
				LaunchID: protocol.NewULID(), MachineID: m.ID, ProjectID: p.ID, Provider: store.ProviderClaude,
				Role: store.RoleWorker, RequestedBy: store.OwnerActor(owner), Handle: store.HandleSource{Name: name},
			})
			handles[i], errs[i] = s.Handle, err
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("launch %d: %v", i, errs[i])
		}
		if seen[handles[i]] {
			t.Errorf("handle %s taken twice: %v", handles[i], handles)
		}
		seen[handles[i]] = true
	}
}
