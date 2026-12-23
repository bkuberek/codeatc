package watch

import (
	"errors"
	"io/fs"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// New watches the directories with inotify, through fsnotify, and falls back to polling every interval
// for the directories inotify cannot watch, and for all of them after an overflow. A fallback makes the
// watcher Degraded, which atcd reports as the machine warning watch_degraded.
func New(dirs []Dir, interval time.Duration) (Watcher, error) {
	dirs = clean(dirs)
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return newPoller(dirs, interval, true), nil
	}
	w := &inotifyWatcher{q: newQueue(), fw: fw, interval: interval, stop: make(chan struct{})}
	var missing, failed []Dir
	for _, d := range dirs {
		if err := fw.Add(d.Path); err != nil {
			// A directory that does not exist yet (no Codex installed, no status line drop yet) cannot be
			// watched; polling notices when it appears. That is normal, not degraded. Any other failure,
			// such as the inotify watch limit, is.
			if errors.Is(err, fs.ErrNotExist) {
				missing = append(missing, d)
			} else {
				failed = append(failed, d)
			}
		}
	}
	if len(missing) > 0 {
		w.startPolling(missing, false)
	}
	if len(failed) > 0 {
		w.startPolling(failed, true)
	}
	w.wg.Add(1)
	go w.loop(dirs)
	return w, nil
}

// inotifyWatcher is a Watcher over fsnotify.
type inotifyWatcher struct {
	q        *queue
	fw       *fsnotify.Watcher
	interval time.Duration
	stop     chan struct{}
	once     sync.Once
	wg       sync.WaitGroup

	mu       sync.Mutex
	polling  []Watcher
	degraded bool
}

func (w *inotifyWatcher) startPolling(dirs []Dir, degraded bool) {
	p := newPoller(dirs, w.interval, degraded)
	w.mu.Lock()
	w.polling = append(w.polling, p)
	if degraded {
		w.degraded = true
	}
	w.mu.Unlock()
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		for {
			select {
			case <-w.stop:
				return
			case <-p.Signal():
				for _, path := range p.Drain() {
					w.q.add(path)
				}
			}
		}
	}()
}

func (w *inotifyWatcher) loop(dirs []Dir) {
	defer w.wg.Done()
	for {
		select {
		case <-w.stop:
			return
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			// The key files of ~/.claude/sessions are never opened, and a change of one is not news.
			if strings.HasSuffix(ev.Name, ".key") || ev.Op == fsnotify.Chmod {
				continue
			}
			w.q.add(parentOf(ev.Name, dirs))
		case err, ok := <-w.fw.Errors:
			if !ok {
				return
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				// Events were lost: poll every directory from now on, and report each one changed once.
				w.startPolling(dirs, true)
				for _, d := range dirs {
					w.q.add(d.Path)
				}
			}
		}
	}
}

// parentOf returns the watched directory that holds a changed path.
func parentOf(name string, dirs []Dir) string {
	best := ""
	for _, d := range dirs {
		if len(d.Path) > len(best) && len(name) > len(d.Path) && name[:len(d.Path)] == d.Path && name[len(d.Path)] == '/' {
			best = d.Path
		}
	}
	if best == "" {
		return name
	}
	return best
}

func (w *inotifyWatcher) Signal() <-chan struct{} { return w.q.signal }
func (w *inotifyWatcher) Drain() []string         { return w.q.drain() }

func (w *inotifyWatcher) Degraded() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.degraded
}

func (w *inotifyWatcher) Close() error {
	var err error
	w.once.Do(func() {
		close(w.stop)
		err = w.fw.Close()
	})
	w.wg.Wait()
	w.mu.Lock()
	polling := w.polling
	w.mu.Unlock()
	for _, p := range polling {
		_ = p.Close()
	}
	return err
}
