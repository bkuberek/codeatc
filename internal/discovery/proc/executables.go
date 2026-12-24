package proc

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"
)

// ExeCache keeps executable lookups by process identity. Transient failures
// are retried; ErrGone is final for that key, and PID reuse never inherits it.
type ExeCache struct {
	mu    sync.Mutex
	paths map[executableKey]executableEntry
}

type executableEntry struct {
	path, hint, comm string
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
	for _, p := range path {
		key := executableKey{pid: p.PID, start: p.Start}
		entry, cached := c.paths[key]
		if cached && (entry.comm != p.Comm || p.Exe != entry.path && p.Exe != entry.hint) {
			cached = false
		}
		if !cached {
			resolved, err := source.Exe(ctx, p.PID)
			entry = executableEntry{hint: p.Exe, comm: p.Comm}
			if err == nil && filepath.IsAbs(resolved) {
				entry.path = resolved
			} else if filepath.IsAbs(p.Exe) {
				entry.path = p.Exe
			}
			if err == nil || errors.Is(err, ErrGone) {
				c.paths[key] = entry
			}
		}
		p.Exe = entry.path
		table.byPID[p.PID] = p
	}
}
