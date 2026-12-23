package console

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestTheOwnerCacheTrustsACheckForThirtySecondsAndForgetsASignOut(t *testing.T) {
	c := newOwnerCache()
	now := time.UnixMilli(1_800_000_000_000)
	s := store.OwnerSession{TokenDigest: "d", Login: "owner", ExpiresAt: now.Add(time.Hour).UnixMilli()}
	if _, ok := c.get("d", now); ok {
		t.Fatal("an empty cache answered")
	}
	c.put("d", s, now)
	if got, ok := c.get("d", now.Add(OwnerCacheFor-time.Millisecond)); !ok || got.Login != "owner" {
		t.Fatalf("within %v: %+v, %v", OwnerCacheFor, got, ok)
	}
	if _, ok := c.get("d", now.Add(OwnerCacheFor)); ok {
		t.Fatal("the cache answered after OwnerCacheFor")
	}
	c.put("d", s, now)
	c.drop("d")
	if _, ok := c.get("d", now); ok {
		t.Fatal("the cache answered after a sign-out")
	}
	expiring := store.OwnerSession{TokenDigest: "e", ExpiresAt: now.Add(time.Second).UnixMilli()}
	c.put("e", expiring, now)
	if _, ok := c.get("e", now.Add(time.Second)); ok {
		t.Fatal("the cache answered for an expired session")
	}
	for i := 0; i < ownerCacheMax*2; i++ {
		c.put(string(rune('a'+i%26))+time.Duration(i).String(), s, now)
	}
	if len(c.m) > ownerCacheMax {
		t.Fatalf("the cache holds %d entries, more than %d", len(c.m), ownerCacheMax)
	}
}
