package proc

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"
)

// ExeCache keeps executable lookups by process identity. Transient failures
// wait RetryInterval before retrying; ErrGone is final for that key, and PID reuse never inherits it.
type ExeCache struct {
	// Set before first use. Zero values use a 30-second retry and the wall clock.
	RetryInterval time.Duration
	Clock         func() time.Time
	mu            sync.Mutex
	paths         map[executableKey]executableEntry
}

type executableEntry struct {
	path, hint, comm string
	retryAt          time.Time
}

type executableKey struct {
	pid   int
	start time.Time
}

// ResolveAncestors reads executable paths for the process and its
// ancestors in this snapshot, so every wrapper check uses the same evidence.
func (c *ExeCache) ResolveAncestors(ctx context.Context, source Source, table *Table, pid int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paths == nil {
		c.paths = make(map[executableKey]executableEntry)
	}
	for key := range c.paths {
		p, ok := table.Get(key.pid)
		if !ok || p.Start != key.start {
			delete(c.paths, key)
		}
	}
	p, ok := table.Get(pid)
	if !ok {
		return
	}
	path := append([]Proc{p}, table.Ancestors(pid, table.Len())...)
	clock := c.Clock
	if clock == nil {
		clock = time.Now
	}
	retry := c.RetryInterval
	if retry <= 0 {
		retry = 30 * time.Second
	}
	for _, p := range path {
		key := executableKey{pid: p.PID, start: p.Start}
		entry, cached := c.paths[key]
		if cached && (entry.comm != p.Comm || p.Exe != entry.path && p.Exe != entry.hint) {
			cached = false
		}
		if !cached || !entry.retryAt.IsZero() && !clock().Before(entry.retryAt) {
			resolved, err := source.Exe(ctx, p.PID)
			entry = executableEntry{hint: p.Exe, comm: p.Comm}
			if err == nil && filepath.IsAbs(resolved) {
				entry.path = resolved
			} else if filepath.IsAbs(p.Exe) {
				entry.path = p.Exe
			}
			if err != nil && !errors.Is(err, ErrGone) || err == nil && !filepath.IsAbs(resolved) {
				entry.retryAt = clock().Add(retry)
			}
			c.paths[key] = entry
		}
		p.Exe = entry.path
		table.byPID[p.PID] = p
	}
}
