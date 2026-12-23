package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestOwnerSessions(t *testing.T) {
	f := newFixture(t)
	s, err := f.CreateOwnerSession(f.ctx, "digest-1", owner, 12*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if s.Login != owner || s.ExpiresAt != f.ms()+12*time.Hour.Milliseconds() || s.LastSeenAt != f.ms() {
		t.Fatalf("session = %+v", s)
	}
	f.clock.Advance(time.Hour)
	got, err := f.TouchOwnerSession(f.ctx, "digest-1")
	if err != nil || got.LastSeenAt != f.ms() || got.CreatedAt != s.CreatedAt {
		t.Fatalf("touch = %+v, %v", got, err)
	}
	// Within OwnerSeenEvery of the last stamp, a request reads without writing.
	stamped := got.LastSeenAt
	f.clock.Advance(store.OwnerSeenEvery - time.Second)
	if again, err := f.TouchOwnerSession(f.ctx, "digest-1"); err != nil || again.LastSeenAt != stamped {
		t.Fatalf("touch within a minute = %+v, %v; want last_seen_at %d", again, err, stamped)
	}
	f.clock.Advance(time.Second)
	if again, err := f.TouchOwnerSession(f.ctx, "digest-1"); err != nil || again.LastSeenAt != f.ms() {
		t.Fatalf("touch after a minute = %+v, %v", again, err)
	}
	if _, err := f.TouchOwnerSession(f.ctx, "other"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown token: %v", err)
	}
	if _, err := f.CreateOwnerSession(f.ctx, "digest-1", owner, time.Hour); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate digest: %v", err)
	}
	for _, bad := range []struct {
		digest, login string
		ttl           time.Duration
	}{{"", owner, time.Hour}, {"d", "", time.Hour}, {"d", owner, 0}} {
		if _, err := f.CreateOwnerSession(f.ctx, bad.digest, bad.login, bad.ttl); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%+v: %v, want ErrInvalid", bad, err)
		}
	}
	f.clock.Advance(12 * time.Hour)
	if _, err := f.TouchOwnerSession(f.ctx, "digest-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired session: %v, want ErrNotFound", err)
	}

	if _, err := f.CreateOwnerSession(f.ctx, "digest-2", owner, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteOwnerSession(f.ctx, "digest-2"); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteOwnerSession(f.ctx, "digest-2"); err != nil {
		t.Fatalf("deleting a missing session: %v", err)
	}
	if _, err := f.TouchOwnerSession(f.ctx, "digest-2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("signed-out session: %v", err)
	}
}
