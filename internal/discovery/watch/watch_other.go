//go:build !linux

package watch

import "time"

// New polls the directories every interval: macOS never uses kqueue for these directories (see the package
// comment), and polling is the design there, so the watcher is not Degraded.
func New(dirs []Dir, interval time.Duration) (Watcher, error) {
	return newPoller(clean(dirs), interval, false), nil
}
