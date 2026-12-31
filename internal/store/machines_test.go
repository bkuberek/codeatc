package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestJoinGrantLifecycle(t *testing.T) {
	f := newFixture(t)
	g, err := f.CreateJoinGrant(f.ctx, store.JoinGrant{
		ID: "grant1", SecretDigest: "sd", MachineName: "beta", CreatedBy: owner, ExpiresAt: f.ms() + 60_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if g.CreatedAt != f.ms() || g.UsedBy != nil {
		t.Fatalf("grant = %+v", g)
	}
	open, err := f.ListOpenJoinGrants(f.ctx)
	if err != nil || len(open) != 1 {
		t.Fatalf("open grants = %v, %v", open, err)
	}
	if err := f.RevokeJoinGrant(f.ctx, "grant1", owner); err != nil {
		t.Fatal(err)
	}
	if err := f.RevokeJoinGrant(f.ctx, "grant1", owner); err != nil {
		t.Fatalf("second revoke should be a no-op: %v", err)
	}
	if open, _ := f.ListOpenJoinGrants(f.ctx); len(open) != 0 {
		t.Fatalf("open grants after revoke = %v", open)
	}
	f.hasEvents(t, store.SubjectJoinGrant, "grant1", "join_grant.created", "join_grant.revoked")
	if n := len(f.eventTypes(t, store.SubjectJoinGrant, "grant1")); n != 2 {
		t.Fatalf("revoking twice wrote %d events, want 2 in all", n)
	}
}

func TestCreateJoinGrantValidates(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name  string
		grant store.JoinGrant
	}{
		{"bad name", store.JoinGrant{ID: "g", SecretDigest: "s", MachineName: "Bad_Name", ExpiresAt: f.ms() + 1000}},
		{"reserved name auto", store.JoinGrant{ID: "g", SecretDigest: "s", MachineName: "auto", ExpiresAt: f.ms() + 1000}},
		{"reserved name any", store.JoinGrant{ID: "g", SecretDigest: "s", MachineName: "any", ExpiresAt: f.ms() + 1000}},
		{"expired", store.JoinGrant{ID: "g", SecretDigest: "s", MachineName: "alpha", ExpiresAt: f.ms() - 1}},
		{"no digest", store.JoinGrant{ID: "g", MachineName: "alpha", ExpiresAt: f.ms() + 1000}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := f.CreateJoinGrant(f.ctx, tt.grant); !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestRegisterMachine(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	if m.Name != "alpha" || m.Epoch != 0 || m.Revoked() || m.CredentialDigest == nil || *m.CredentialDigest != "credential-alpha" {
		t.Fatalf("machine = %+v", m)
	}
	f.hasEvents(t, store.SubjectMachine, m.ID, "machine.registered")
	g, err := f.GetJoinGrant(f.ctx, "missing")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetJoinGrant of nothing = %+v, %v, want ErrNotFound", g, err)
	}
}

func TestRegisterMachineRefusals(t *testing.T) {
	f := newFixture(t)
	newGrant := func(id, name string) {
		t.Helper()
		if _, err := f.CreateJoinGrant(f.ctx, store.JoinGrant{ID: id, SecretDigest: "sd-" + id, MachineName: name,
			CreatedBy: owner, ExpiresAt: f.ms() + 60_000}); err != nil {
			t.Fatal(err)
		}
	}
	reg := func(grant, name string) store.Registration {
		return store.Registration{GrantID: grant, SecretDigest: "sd-" + grant, MachineID: f.NewID(), Name: name,
			CredentialDigest: "cred-" + f.NewID()}
	}
	newGrant("g-ok", "alpha")
	if _, err := f.RegisterMachine(f.ctx, reg("g-ok", "alpha")); err != nil {
		t.Fatal(err)
	}

	t.Run("unknown grant", func(t *testing.T) {
		if _, err := f.RegisterMachine(f.ctx, reg("nope", "alpha")); !errors.Is(err, store.ErrBadJoinToken) {
			t.Fatalf("err = %v, want ErrBadJoinToken", err)
		}
	})
	t.Run("wrong secret", func(t *testing.T) {
		newGrant("g-secret", "beta")
		r := reg("g-secret", "beta")
		r.SecretDigest = "other"
		if _, err := f.RegisterMachine(f.ctx, r); !errors.Is(err, store.ErrBadJoinToken) {
			t.Fatalf("err = %v, want ErrBadJoinToken", err)
		}
	})
	t.Run("used by another machine", func(t *testing.T) {
		if _, err := f.RegisterMachine(f.ctx, reg("g-ok", "alpha")); !errors.Is(err, store.ErrJoinTokenUsed) {
			t.Fatalf("err = %v, want ErrJoinTokenUsed", err)
		}
	})
	t.Run("name mismatch", func(t *testing.T) {
		newGrant("g-mismatch", "gamma")
		if _, err := f.RegisterMachine(f.ctx, reg("g-mismatch", "delta")); !errors.Is(err, store.ErrNameMismatch) {
			t.Fatalf("err = %v, want ErrNameMismatch", err)
		}
	})
	t.Run("name taken by a live machine", func(t *testing.T) {
		newGrant("g-taken", "alpha")
		if _, err := f.RegisterMachine(f.ctx, reg("g-taken", "alpha")); !errors.Is(err, store.ErrNameTaken) {
			t.Fatalf("err = %v, want ErrNameTaken", err)
		}
	})
	t.Run("revoked grant", func(t *testing.T) {
		newGrant("g-revoked", "gamma")
		if err := f.RevokeJoinGrant(f.ctx, "g-revoked", owner); err != nil {
			t.Fatal(err)
		}
		if _, err := f.RegisterMachine(f.ctx, reg("g-revoked", "gamma")); !errors.Is(err, store.ErrJoinTokenRevoked) {
			t.Fatalf("err = %v, want ErrJoinTokenRevoked", err)
		}
	})
	t.Run("expired grant", func(t *testing.T) {
		newGrant("g-expired", "delta")
		f.clock.Advance(2 * time.Minute)
		if _, err := f.RegisterMachine(f.ctx, reg("g-expired", "delta")); !errors.Is(err, store.ErrJoinTokenExpired) {
			t.Fatalf("err = %v, want ErrJoinTokenExpired", err)
		}
	})
	t.Run("invalid name", func(t *testing.T) {
		if _, err := f.RegisterMachine(f.ctx, reg("g-ok", "Bad Name")); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("err = %v, want ErrInvalid", err)
		}
	})
	t.Run("revoke of a used grant", func(t *testing.T) {
		if err := f.RevokeJoinGrant(f.ctx, "g-ok", owner); !errors.Is(err, store.ErrJoinTokenUsed) {
			t.Fatalf("err = %v, want ErrJoinTokenUsed", err)
		}
	})
}

func TestRegisterMachineRetryReissuesCredentialUntilFirstSession(t *testing.T) {
	f := newFixture(t)
	if _, err := f.CreateJoinGrant(f.ctx, store.JoinGrant{ID: "g", SecretDigest: "sd", MachineName: "beta",
		CreatedBy: owner, ExpiresAt: f.ms() + 600_000}); err != nil {
		t.Fatal(err)
	}
	reg := store.Registration{GrantID: "g", SecretDigest: "sd", MachineID: "machine-1", Name: "beta", CredentialDigest: "first"}
	if _, err := f.RegisterMachine(f.ctx, reg); err != nil {
		t.Fatal(err)
	}
	reg.CredentialDigest = "second" // the answer was lost; the same machine retries
	m, err := f.RegisterMachine(f.ctx, reg)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if *m.CredentialDigest != "second" {
		t.Fatalf("credential = %s, want the reissued one", *m.CredentialDigest)
	}
	if _, err := f.AuthenticateMachine(f.ctx, "first"); !errors.Is(err, store.ErrBadCredential) {
		t.Fatalf("old credential still works: %v", err)
	}
	if _, err := f.OpenMachineSession(f.ctx, "machine-1", store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"}); err != nil {
		t.Fatal(err)
	}
	reg.CredentialDigest = "third"
	if _, err := f.RegisterMachine(f.ctx, reg); !errors.Is(err, store.ErrJoinTokenUsed) {
		t.Fatalf("retry after the first session = %v, want ErrJoinTokenUsed", err)
	}
}

func TestAuthenticateMachine(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	got, err := f.AuthenticateMachine(f.ctx, "credential-alpha")
	if err != nil || got.ID != m.ID {
		t.Fatalf("AuthenticateMachine = %v, %v", got.ID, err)
	}
	for _, digest := range []string{"", "wrong"} {
		if _, err := f.AuthenticateMachine(f.ctx, digest); !errors.Is(err, store.ErrBadCredential) {
			t.Fatalf("digest %q: err = %v, want ErrBadCredential", digest, err)
		}
	}
	if err := f.RevokeMachine(f.ctx, m.ID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AuthenticateMachine(f.ctx, "credential-alpha"); !errors.Is(err, store.ErrBadCredential) {
		t.Fatalf("revoked credential = %v, want ErrBadCredential", err)
	}
}

func TestOpenSessionIncrementsEpochAndStalesTheOldOne(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	open := func() store.Machine {
		t.Helper()
		got, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{
			Protocol: 1, LabdVersion: "0.1.0", Manifest: json.RawMessage(`{"hostname":"alpha"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first, second := open(), open()
	if first.Epoch != 1 || second.Epoch != 2 {
		t.Fatalf("epochs = %d, %d, want 1, 2", first.Epoch, second.Epoch)
	}
	if jsonField(t, second.Manifest, "hostname") != "alpha" {
		t.Fatalf("manifest = %s", second.Manifest)
	}
	if err := f.RequireEpoch(f.ctx, m.ID, 1); !errors.Is(err, store.ErrStaleEpoch) {
		t.Fatalf("old epoch = %v, want ErrStaleEpoch", err)
	}
	if err := f.RequireEpoch(f.ctx, m.ID, 2); err != nil {
		t.Fatalf("current epoch: %v", err)
	}
	if _, err := f.RecordHeartbeat(f.ctx, m.ID, store.Heartbeat{Epoch: 1}); !errors.Is(err, store.ErrStaleEpoch) {
		t.Fatalf("heartbeat with the old epoch = %v, want ErrStaleEpoch", err)
	}
}

func TestHeartbeatCheckpointsAndRestart(t *testing.T) {
	ctx := context.Background()
	url := storetest.DatabaseURL(t)
	clock := storetest.NewClock(t0)
	open := func() *store.Store {
		st, err := store.Open(ctx, url, store.WithClock(clock.Now), store.WithoutFileLock()) // a restart while the test holds the first
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(st.Close)
		return st
	}
	f := &fixture{Store: open(), clock: clock, ctx: ctx}
	if err := f.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	id := f.machine(t, "alpha").ID
	beat := func(h store.Heartbeat) {
		t.Helper()
		if _, err := f.RecordHeartbeat(ctx, id, h); err != nil {
			t.Fatal(err)
		}
	}
	read := func(st *store.Store) store.Machine {
		t.Helper()
		m, err := st.GetMachine(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	beat(store.Heartbeat{CapacityAvailable: ptr(true)})
	initial := f.ms()
	clock.Advance(10 * time.Second)
	beat(store.Heartbeat{CapacityAvailable: ptr(true), Report: json.RawMessage(`{"cores":8}`), ReportAgeMs: 100})
	live := read(f.Store)
	if live.UpdatedAt != initial || *live.LastBeatAt != f.ms() || *live.ReportedAt != f.ms()-100 || jsonField(t, live.LastReport, "cores") != float64(8) {
		t.Fatal("unchanged capacity must refresh only memory")
	}
	clock.Advance(10 * time.Second)
	if _, err := f.RecordHeartbeat(ctx, id, store.Heartbeat{Epoch: 1, CapacityAvailable: ptr(false)}); !errors.Is(err, store.ErrStaleEpoch) {
		t.Fatalf("wrong epoch: %v", err)
	}
	if m := read(f.Store); m.UpdatedAt != initial || *m.LastBeatAt != *live.LastBeatAt {
		t.Fatal("refused heartbeat changed liveness")
	}
	beat(store.Heartbeat{CapacityAvailable: ptr(false)})
	if m := read(f.Store); m.UpdatedAt != f.ms() || m.CapacityAvailable {
		t.Fatal("capacity change was not written")
	}
	changed := f.ms()
	clock.Advance(5 * time.Minute)
	beat(store.Heartbeat{Report: json.RawMessage(`{"cores":16}`)})
	if read(f.Store).UpdatedAt != changed {
		t.Fatal("checkpoint too early")
	}
	clock.Advance(10 * time.Second)
	beat(store.Heartbeat{})
	checkpoint := f.ms()
	clock.Advance(time.Minute)
	f.Store = open()
	if m := read(f.Store); m.UpdatedAt != checkpoint || *m.LastBeatAt != checkpoint || *m.ReportedAt != checkpoint-10000 || jsonField(t, m.LastReport, "cores") != float64(16) {
		t.Fatal("restart lost checkpoint")
	}
	sweep := func() {
		t.Helper()
		if ids, err := f.MarkUnreachable(ctx, 30*time.Second); err != nil || len(ids) != 0 {
			t.Fatalf("unexpected unreachable after restart: %v, %v", ids, err)
		}
	}
	clock.Advance(29 * time.Second)
	sweep()
	beat(store.Heartbeat{})
	clock.Advance(2 * time.Second)
	sweep()
}

func TestHeartbeatAndReachability(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	if _, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{Protocol: 1, LabdVersion: "0.1.0"}); err != nil {
		t.Fatal(err)
	}

	res, err := f.RecordHeartbeat(f.ctx, m.ID, store.Heartbeat{
		Epoch: 1, Report: json.RawMessage(`{"machine":{"cores":16}}`), ReportAgeMs: 140, CapacityAvailable: ptr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.BecameReachable || !res.Machine.Reachable || !res.Machine.CapacityAvailable {
		t.Fatalf("result = %+v", res)
	}
	if *res.Machine.LastBeatAt != f.ms() || *res.Machine.ReportedAt != f.ms()-140 {
		t.Fatalf("beat %d reported %d, clock %d", *res.Machine.LastBeatAt, *res.Machine.ReportedAt, f.ms())
	}

	// A heartbeat without a report keeps the last report.
	f.clock.Advance(10 * time.Second)
	res, err = f.RecordHeartbeat(f.ctx, m.ID, store.Heartbeat{Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.BecameReachable || jsonField(t, res.Machine.LastReport, "machine") == nil {
		t.Fatalf("result = %+v", res)
	}

	// Fresh heartbeat: nothing to mark. Stale one: marked once, with an event.
	if ids, err := f.MarkUnreachable(f.ctx, 30*time.Second); err != nil || len(ids) != 0 {
		t.Fatalf("MarkUnreachable fresh = %v, %v", ids, err)
	}
	f.clock.Advance(31 * time.Second)
	ids, err := f.MarkUnreachable(f.ctx, 30*time.Second)
	if err != nil || len(ids) != 1 || ids[0] != m.ID {
		t.Fatalf("MarkUnreachable stale = %v, %v", ids, err)
	}
	if ids, _ := f.MarkUnreachable(f.ctx, 30*time.Second); len(ids) != 0 {
		t.Fatalf("second MarkUnreachable = %v, want none", ids)
	}
	got, _ := f.GetMachine(f.ctx, m.ID)
	if got.Reachable {
		t.Fatal("machine still reachable")
	}

	// Coming back writes machine.reachable again.
	res, err = f.RecordHeartbeat(f.ctx, m.ID, store.Heartbeat{Epoch: 1})
	if err != nil || !res.BecameReachable {
		t.Fatalf("heartbeat after outage = %+v, %v", res, err)
	}
	f.hasEvents(t, store.SubjectMachine, m.ID,
		"machine.registered", "machine.session_opened", "machine.reachable", "machine.unreachable", "machine.reachable")
}

func TestRevokeMachineEndsItsSessions(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "beta")
	other := f.machine(t, "alpha")
	obs := f.observed(t, m.ID, 100)
	keep := f.observed(t, other.ID, 200)

	if err := f.RevokeMachine(f.ctx, m.ID, owner); err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetMachine(f.ctx, m.ID)
	if !got.Revoked() || got.CredentialDigest != nil || got.Reachable {
		t.Fatalf("machine = %+v", got)
	}
	s, _ := f.GetSession(f.ctx, obs.LaneID)
	if s.State != store.StateEnded || *s.EndReason != store.EndMachineRevoked {
		t.Fatalf("session = %s %v", s.State, s.EndReason)
	}
	if k, _ := f.GetSession(f.ctx, keep.LaneID); k.State == store.StateEnded {
		t.Fatal("another machine's session was ended")
	}
	f.hasEvents(t, store.SubjectMachine, m.ID, "machine.revoked")
	if err := f.RevokeMachine(f.ctx, m.ID, owner); err != nil {
		t.Fatalf("second revoke: %v", err)
	}
	if _, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{Protocol: 1}); !errors.Is(err, store.ErrMachineRevoked) {
		t.Fatalf("open session on a revoked machine = %v", err)
	}
	// The name is free again for a new machine.
	f.machine(t, "beta")
}

func TestAllowWorkersBumpsDesiredRev(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "beta")
	if err := f.SetAllowWorkers(f.ctx, m.ID, true, owner); err != nil {
		t.Fatal(err)
	}
	got, _ := f.GetMachine(f.ctx, m.ID)
	if !got.AllowWorkers || got.DesiredRev <= m.DesiredRev {
		t.Fatalf("machine = %+v", got)
	}
	f.hasEvents(t, store.SubjectMachine, m.ID, "machine.workers_allowed_changed")
}

func TestDesiredRevComesFromOneSequence(t *testing.T) {
	f := newFixture(t)
	a, b := f.machine(t, "alpha"), f.machine(t, "beta")
	r1, err := f.BumpDesiredRev(f.ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	r2, _ := f.BumpDesiredRev(f.ctx, b.ID)
	r3, _ := f.NextDesiredRev(f.ctx)
	if r1 >= r2 || r2 >= r3 {
		t.Fatalf("revisions %d, %d, %d are not increasing", r1, r2, r3)
	}
	if _, err := f.BumpDesiredRev(f.ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bump of a missing machine = %v", err)
	}
}

func TestEventsHighWaterNeverLowers(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	for _, c := range []struct{ through, want int64 }{{10, 10}, {5, 10}, {11, 11}} {
		got, err := f.AdvanceEventsHighWater(f.ctx, m.ID, c.through)
		if err != nil || got != c.want {
			t.Fatalf("AdvanceEventsHighWater(%d) = %d, %v, want %d", c.through, got, err, c.want)
		}
	}
}

func TestSetCapacityAvailable(t *testing.T) {
	f := newFixture(t)
	m := f.machine(t, "alpha")
	if err := f.SetCapacityAvailable(f.ctx, m.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.GetMachine(f.ctx, m.ID); !got.CapacityAvailable {
		t.Fatal("capacity not set")
	}
	if err := f.SetCapacityAvailable(f.ctx, "missing", true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestListMachines(t *testing.T) {
	f := newFixture(t)
	f.machine(t, "alpha")
	gamma := f.machine(t, "gamma")
	if err := f.RevokeMachine(f.ctx, gamma.ID, owner); err != nil {
		t.Fatal(err)
	}
	live, _ := f.ListMachines(f.ctx, false)
	all, _ := f.ListMachines(f.ctx, true)
	if len(live) != 1 || len(all) != 2 {
		t.Fatalf("live %d, all %d", len(live), len(all))
	}
	if got, err := f.GetLiveMachineByName(f.ctx, "gamma"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked machine by name = %v, %v", got.ID, err)
	}
}
