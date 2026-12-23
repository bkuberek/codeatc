package console

import (
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

// OwnerCacheFor is how long the console trusts a session it checked against the store. A signed-in page polls
// several routes every few seconds; without the cache each of them read the session from Postgres. Signing out
// drops the entry at once, so the cache never outlives a sign-out on this console.
const OwnerCacheFor = 30 * time.Second

// ownerCacheMax bounds the cache. There is one owner, with a session per browser.
const ownerCacheMax = 64

type cachedOwner struct {
	session store.OwnerSession
	checked time.Time
}

// ownerCache remembers the owner sessions the console checked lately, by token digest.
type ownerCache struct {
	mu sync.Mutex
	m  map[string]cachedOwner
}

func newOwnerCache() *ownerCache { return &ownerCache{m: map[string]cachedOwner{}} }

// get returns a session checked less than OwnerCacheFor ago that has not expired.
func (c *ownerCache) get(digest string, now time.Time) (store.OwnerSession, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[digest]
	if !ok || now.Sub(e.checked) >= OwnerCacheFor || e.session.ExpiresAt <= now.UnixMilli() {
		return store.OwnerSession{}, false
	}
	return e.session, true
}

func (c *ownerCache) put(digest string, s store.OwnerSession, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= ownerCacheMax {
		for k, e := range c.m {
			if now.Sub(e.checked) >= OwnerCacheFor || e.session.ExpiresAt <= now.UnixMilli() {
				delete(c.m, k)
			}
		}
		if len(c.m) >= ownerCacheMax {
			c.m = map[string]cachedOwner{}
		}
	}
	c.m[digest] = cachedOwner{session: s, checked: now}
}

func (c *ownerCache) drop(digest string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, digest)
}
