package usage

import (
	"sync"
	"time"
)

// The watch on a status line that writes no drop file (metrics.md, "Claude status line drop file").
const (
	// SilentStatusLineAfter is how long session discovery follows a live Claude session that has no drop file
	// before atcd warns.
	SilentStatusLineAfter = 30 * time.Minute
	// SilentStatusLineEvery is the least time between two warnings.
	SilentStatusLineEvery = 6 * time.Hour
	// followGap is how long a session can go without discovery asking about it and still be followed: discovery
	// asks every few seconds while the session lives.
	followGap = 5 * time.Minute
)

// followSpan is when discovery first and last asked about a session without a gap of followGap.
type followSpan struct{ first, last time.Time }

// dropWatch remembers the live Claude sessions that discovery asks about, so atcd can warn when the status line
// writes no drop file for them.
type dropWatch struct {
	mu       sync.Mutex
	followed map[string]followSpan
	warned   time.Time
}

func newDropWatch() *dropWatch { return &dropWatch{followed: map[string]followSpan{}} }

// follow records that discovery asked about a live Claude session at now.
func (w *dropWatch) follow(psid string, now time.Time) {
	if psid == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	span, ok := w.followed[psid]
	if !ok || now.Sub(span.last) > followGap {
		span.first = now
	}
	span.last = now
	w.followed[psid] = span
}

// silent returns how many sessions discovery has followed for SilentStatusLineAfter that have no file among files,
// and whether a warning about them is due at now. It forgets the sessions discovery stopped asking about.
func (w *dropWatch) silent(files map[string]bool, now time.Time) (int, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	missing := 0
	for psid, span := range w.followed {
		if now.Sub(span.last) > followGap {
			delete(w.followed, psid)
			continue
		}
		if now.Sub(span.first) >= SilentStatusLineAfter && !files[psid] {
			missing++
		}
	}
	if missing == 0 || !w.warned.IsZero() && now.Sub(w.warned) < SilentStatusLineEvery {
		return missing, false
	}
	w.warned = now
	return missing, true
}
