package metrics

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The stats routes' cache (metrics.md, "When the panels read"): each answer is kept 60 seconds, keyed by the route,
// its scope and its range (and the ring's step), at most 64 answers, dropping the oldest. Requests for a key that is
// being computed wait for that computation, so any number of tabs and devices costs at most one run of the queries
// per scope and range a minute. A refusal is not kept.
const (
	statsCacheTTL  = 60 * time.Second
	statsCacheSize = 64
)

type cacheEntry struct {
	ready chan struct{} // closed when body and err are set
	body  []byte
	err   error
	at    time.Time
}

type statsCache struct {
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]*cacheEntry
	order   []string // keys, oldest first
}

func newStatsCache(now func() time.Time) *statsCache {
	return &statsCache{now: now, entries: map[string]*cacheEntry{}}
}

// get answers the kept body of a key, computing it with fn when none is fresh.
func (c *statsCache) get(key string, fn func() (any, error)) ([]byte, error) {
	c.mu.Lock()
	e := c.entries[key]
	if e != nil {
		select {
		case <-e.ready:
			if e.err == nil && c.now().Sub(e.at) < statsCacheTTL {
				c.mu.Unlock()
				return e.body, nil
			}
			e = nil
		default:
			// Being computed: wait for it.
		}
	}
	if e != nil {
		c.mu.Unlock()
		<-e.ready
		return e.body, e.err
	}
	e = &cacheEntry{ready: make(chan struct{})}
	c.put(key, e)
	c.mu.Unlock()

	v, err := fn()
	if err == nil {
		e.body, err = json.Marshal(v)
	}
	e.err, e.at = err, c.now()
	close(e.ready)
	if err != nil {
		c.mu.Lock()
		if c.entries[key] == e {
			c.remove(key)
		}
		c.mu.Unlock()
	}
	return e.body, err
}

// put stores an entry as the newest, dropping the oldest beyond the cache's size. The caller holds mu.
func (c *statsCache) put(key string, e *cacheEntry) {
	if _, ok := c.entries[key]; ok {
		c.remove(key)
	}
	c.entries[key] = e
	c.order = append(c.order, key)
	for len(c.order) > statsCacheSize {
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *statsCache) remove(key string) {
	delete(c.entries, key)
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

// serve writes the kept or computed answer of a key.
func (c *statsCache) serve(w http.ResponseWriter, key string, fn func() (any, error)) error {
	body, err := c.get(key, fn)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", protocol.MediaJSON)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
	return nil
}
