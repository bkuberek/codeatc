// Package watch tells discovery that a directory changed: inotify on Linux, `stat` polling on macOS and as
// the fallback (session-discovery.md, "Polling and file watching"). On macOS fsnotify would use kqueue,
// which opens a descriptor for every file of a watched directory, including the .key files of
// ~/.claude/sessions and every rollout, so macOS never uses it. Both kinds feed one change queue, and the
// engine's full reconcile catches an event that was missed.
package watch

import (
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Dir is a directory to watch. Entries asks for a signature of every file in it (its name, size and
// modification time); without it the signature is the directory's own modification time and size, which
// changes when a file is added or removed and costs one stat.
type Dir struct {
	Path    string
	Entries bool
}

// Watcher reports changed directories.
type Watcher interface {
	// Signal delivers a value when at least one directory changed since the last Drain. It never holds more
	// than one, and a change is never lost: Drain returns every directory that changed.
	Signal() <-chan struct{}
	// Drain returns the directories that changed since the last Drain, and forgets them.
	Drain() []string
	// Degraded says inotify was wanted and failed, so a directory is polled instead. It is false on macOS,
	// where polling is the design.
	Degraded() bool
	// Close stops the watcher.
	Close() error
}

// queue collects changed directories until the engine drains them.
type queue struct {
	mu      sync.Mutex
	changed map[string]bool
	signal  chan struct{}
}

func newQueue() *queue { return &queue{changed: map[string]bool{}, signal: make(chan struct{}, 1)} }

func (q *queue) add(path string) {
	q.mu.Lock()
	q.changed[path] = true
	q.mu.Unlock()
	select {
	case q.signal <- struct{}{}:
	default: // a signal is already waiting
	}
}

func (q *queue) drain() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, 0, len(q.changed))
	for path := range q.changed {
		out = append(out, path)
	}
	sort.Strings(out)
	clear(q.changed)
	return out
}

// signature summarizes the state of a directory, cheaply comparable. A directory that does not exist has
// the signature "absent", so its creation is a change.
func signature(d Dir) string {
	if !d.Entries {
		info, err := os.Stat(d.Path)
		if err != nil {
			return "absent"
		}
		return strconv.FormatInt(info.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(info.Size(), 10)
	}
	entries, err := os.ReadDir(d.Path)
	if err != nil {
		return "absent"
	}
	h := fnv.New64a()
	n := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue // removed between the listing and the stat
		}
		n++
		_, _ = h.Write([]byte(e.Name() + "\x00" + strconv.FormatInt(info.Size(), 10) + "\x00" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "\x00"))
	}
	return strconv.FormatUint(h.Sum64(), 16) + ":" + strconv.Itoa(n)
}

// poller watches directories by comparing signatures at an interval.
type poller struct {
	q        *queue
	stop     chan struct{}
	once     sync.Once
	wg       sync.WaitGroup
	degraded bool
}

// NewPoll watches the directories by comparing their signatures every interval. A quiet directory stays
// quiet: only a change from the signature at the start is reported.
func NewPoll(dirs []Dir, interval time.Duration) Watcher { return newPoller(dirs, interval, false) }

func newPoller(dirs []Dir, interval time.Duration, degraded bool) *poller {
	p := &poller{q: newQueue(), stop: make(chan struct{}), degraded: degraded}
	last := make(map[string]string, len(dirs))
	for _, d := range dirs {
		last[d.Path] = signature(d)
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-ticker.C:
				for _, d := range dirs {
					if sig := signature(d); sig != last[d.Path] {
						last[d.Path] = sig
						p.q.add(d.Path)
					}
				}
			}
		}
	}()
	return p
}

func (p *poller) Signal() <-chan struct{} { return p.q.signal }
func (p *poller) Drain() []string         { return p.q.drain() }
func (p *poller) Degraded() bool          { return p.degraded }

func (p *poller) Close() error {
	p.once.Do(func() { close(p.stop) })
	p.wg.Wait()
	return nil
}

// clean makes the watched paths clean, so a change names the directory the way the engine does.
func clean(dirs []Dir) []Dir {
	out := make([]Dir, len(dirs))
	for i, d := range dirs {
		out[i] = Dir{Path: filepath.Clean(d.Path), Entries: d.Entries}
	}
	return out
}
