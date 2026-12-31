package store_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

const owner = "owner@example.com"

// sameJSON reports whether two JSON texts hold the same value: Postgres's JSONB spaces its text, SQLite keeps it as
// written.
func sameJSON(a json.RawMessage, b string) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// machine registers a machine through the join grant flow.
func (f *fixture) machine(t *testing.T, name string) store.Machine {
	t.Helper()
	grant, err := f.CreateJoinGrant(f.ctx, store.JoinGrant{
		ID: f.NewID(), SecretDigest: "secret-" + name, MachineName: name, CreatedBy: owner,
		ExpiresAt: f.ms() + time.Hour.Milliseconds(),
	})
	if err != nil {
		t.Fatalf("create join grant for %s: %v", name, err)
	}
	m, err := f.RegisterMachine(f.ctx, store.Registration{
		GrantID: grant.ID, SecretDigest: "secret-" + name, MachineID: f.NewID(), Name: name,
		OS: "linux", Arch: "amd64", LabdVersion: "0.1.0", CredentialDigest: "credential-" + name,
	})
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	return m
}

// zone stores the console's time zone, which the rollup reads, without the event that settling it writes.
func (f *fixture) zone(t *testing.T, zone string) {
	t.Helper()
	if err := f.SetSetting(f.ctx, store.SettingTimeZone, zone, owner); err != nil {
		t.Fatalf("settle time zone %s: %v", zone, err)
	}
}

// project creates a project with the given slug.
func (f *fixture) project(t *testing.T, slug string) store.Project {
	t.Helper()
	p, err := f.CreateProject(f.ctx, store.NewProject{
		Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: slug, RepoURL: "git@github.com:example/" + slug + ".git"}},
	}, owner)
	if err != nil {
		t.Fatalf("create project %s: %v", slug, err)
	}
	return p
}

// launch accepts a managed launch of a worker on a machine.
func (f *fixture) launch(t *testing.T, machineID, projectID string) store.Session {
	t.Helper()
	s, created, err := f.CreateLaunch(f.ctx, store.LaunchRequest{
		LaunchID: f.NewID(), MachineID: machineID, ProjectID: projectID, Provider: store.ProviderCodex,
		Role: store.RoleWorker, Spec: json.RawMessage(`{"prompt":"hi"}`), RequestedBy: store.OwnerActor(owner),
	})
	if err != nil || !created {
		t.Fatalf("create launch: created=%v err=%v", created, err)
	}
	return s
}

// started launches a worker and reports its process, leaving it starting.
func (f *fixture) started(t *testing.T, machineID, projectID string, pid int) store.Session {
	t.Helper()
	s := f.launch(t, machineID, projectID)
	out, changed, err := f.ApplyLaunchStarted(f.ctx, store.LaunchStarted{
		LaunchID: *s.LaunchID, PID: pid, ProcessStartedAt: f.ms(), TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: "lab-x:@1.%1",
	})
	if err != nil || !changed {
		t.Fatalf("apply launch started: changed=%v err=%v", changed, err)
	}
	return out
}

// observed records a discovered session on a machine.
func (f *fixture) observed(t *testing.T, machineID string, pid int) store.Session {
	t.Helper()
	started := f.ms()
	s, created, err := f.DiscoverSession(f.ctx, store.Discovered{
		MachineID: machineID, Provider: store.ProviderClaude, State: store.StateIdle,
		StateSource: store.StateSourceRegistry, ProviderSessionID: "prov-" + f.NewID(),
		PID: &pid, ProcessStartedAt: &started, CWD: "/home/user/repo",
	})
	if err != nil || !created {
		t.Fatalf("discover session: created=%v err=%v", created, err)
	}
	return s
}

// eventTypes lists the types of the events about a subject, oldest first.
func (f *fixture) eventTypes(t *testing.T, kind, id string) []string {
	t.Helper()
	evs, err := f.EventsForSubject(f.ctx, store.Subject{Kind: kind, ID: id}, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	types := make([]string, len(evs))
	for i, e := range evs {
		types[i] = e.Type
	}
	return types
}

// hasEvents fails unless the subject's events contain want, in order.
func (f *fixture) hasEvents(t *testing.T, kind, id string, want ...string) {
	t.Helper()
	got := f.eventTypes(t, kind, id)
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("events of %s %s = %v, want %v in order", kind, id, got, want)
	}
}

func (f *fixture) countEvents(t *testing.T, typ string) int {
	t.Helper()
	evs, err := f.EventsOfType(f.ctx, typ, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return len(evs)
}

func ptr[T any](v T) *T { return &v }

func jsonField(t *testing.T, raw json.RawMessage, key string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	return m[key]
}

// jsonFieldOK reads one top-level field of a JSON object and says whether it is there.
func jsonFieldOK(t *testing.T, raw json.RawMessage, key string) (any, bool) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	v, ok := m[key]
	return v, ok
}

// newestMigration is the version of the newest embedded migration of the run's backend.
func newestMigration(t *testing.T) int {
	t.Helper()
	migrations, err := store.EmbeddedMigrations()
	if storetest.Backend() == "sqlite" {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil || len(migrations) == 0 {
		t.Fatalf("embedded migrations: %d, %v", len(migrations), err)
	}
	return migrations[len(migrations)-1].Version()
}
