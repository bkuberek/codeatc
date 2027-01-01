package discovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// writeFileAtomic writes a file with mode 0600 in a directory of mode 0700, through a temporary file in the
// same directory, so a crash leaves the old file or the new one.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// laneEntry is what lanes.json keeps of one session: its lane and where its generations stand, so a restart
// of atcd reuses them. Adopted says the lane came with an assignment that replaced a managed lane the console
// does not know: only such a lane wins over the lane of a managed pane.
type laneEntry struct {
	PID               int                  `json:"pid"`
	StartedAt         int64                `json:"process_started_at"`
	Thread            string               `json:"thread,omitempty"`
	Provider          string               `json:"provider"`
	LaneID            string               `json:"lane_id,omitempty"`
	Adopted           bool                 `json:"adopted,omitempty"`
	Generation        int                  `json:"generation"`
	ProviderSessionID string               `json:"provider_session_id,omitempty"`
	LastSeenAt        int64                `json:"last_seen_at"`
	LaunchID          string               `json:"launch_id,omitempty"`
	PaneSocket        string               `json:"pane_socket,omitempty"`
	PaneTarget        string               `json:"pane_target,omitempty"`
	PaneGeneration    string               `json:"pane_generation,omitempty"`
	ReplacesProcess   *protocol.ProcessKey `json:"replaces_process,omitempty"`
	BoundOwner        bool                 `json:"bound_owner,omitempty"`
}

type laneFile struct {
	Version      int            `json:"version"`
	Lanes        []*laneEntry   `json:"lanes"`
	PendingUsage []pendingUsage `json:"pending_usage,omitempty"`
}

// laneStore is ~/.local/state/atcd/lanes.json, keyed by process key (and the thread, for a daemon thread
// that runs with no client).
type laneStore struct {
	path         string
	entries      map[string]*laneEntry
	dirty        bool
	pendingUsage []pendingUsage
}

func laneKey(pid int, startedAt int64, thread string) string {
	key := strconv.Itoa(pid) + "@" + strconv.FormatInt(startedAt, 10)
	if thread != "" {
		key += "/" + thread
	}
	return key
}

// loadLanes reads lanes.json. A missing file is an empty store, and an unreadable one is too: a lane is
// reassigned, which is safe, and the error is returned so it is logged.
func loadLanes(path string) (*laneStore, error) {
	store := &laneStore{path: path, entries: map[string]*laneEntry{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return store, err
	}
	var file laneFile
	if err := json.Unmarshal(data, &file); err != nil {
		return store, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, e := range file.Lanes {
		if e != nil && e.PID > 0 {
			store.entries[laneKey(e.PID, e.StartedAt, e.Thread)] = e
		}
	}
	store.pendingUsage = file.PendingUsage
	return store, nil
}

func (s *laneStore) get(pid int, startedAt int64, thread string) *laneEntry {
	return s.entries[laneKey(pid, startedAt, thread)]
}

// touch returns the entry of a process, creating it, and records that it was seen.
func (s *laneStore) touch(provider string, pid int, startedAt int64, thread string, now time.Time) *laneEntry {
	key := laneKey(pid, startedAt, thread)
	e := s.entries[key]
	if e == nil {
		e = &laneEntry{PID: pid, StartedAt: startedAt, Thread: thread, Provider: provider}
		s.entries[key] = e
		s.dirty = true
	}
	if now.UnixMilli()-e.LastSeenAt >= int64(time.Minute/time.Millisecond) {
		e.LastSeenAt = now.UnixMilli()
		s.dirty = true
	}
	return e
}

// prune drops the entries of processes not seen for LaneKeep.
func (s *laneStore) prune(now time.Time) {
	for key, e := range s.entries {
		if now.UnixMilli()-e.LastSeenAt > LaneKeep.Milliseconds() {
			delete(s.entries, key)
			s.dirty = true
		}
	}
}

func (s *laneStore) save() error {
	if !s.dirty {
		return nil
	}
	file := laneFile{Version: 1, Lanes: make([]*laneEntry, 0, len(s.entries)), PendingUsage: s.pendingUsage}
	for _, e := range s.entries {
		file.Lanes = append(file.Lanes, e)
	}
	slices.SortFunc(file.Lanes, func(a, b *laneEntry) int {
		return compareStrings(laneKey(a.PID, a.StartedAt, a.Thread), laneKey(b.PID, b.StartedAt, b.Thread))
	})
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.dirty = false
	return nil
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// offsetEntry is what the offset cache keeps of one transcript: where the usage scan stands and the totals
// it has counted, with no content.
type offsetEntry struct {
	Path     string                `json:"path"`
	Inode    uint64                `json:"inode"`
	Size     int64                 `json:"size"`
	ModTime  int64                 `json:"mod_time"`
	Offset   int64                 `json:"offset"`
	Complete bool                  `json:"complete,omitempty"`
	Totals   claude.Usage          `json:"totals"`
	Context  int64                 `json:"context,omitempty"`
	Model    string                `json:"model,omitempty"`
	Recent   []claude.MessageUsage `json:"recent,omitempty"`
}

type offsetFile struct {
	Version int            `json:"version"`
	Entries []*offsetEntry `json:"entries"`
}

// PersistedRecent is how many remembered messages the offset cache keeps per file. The lines of one message
// are consecutive, so a few are enough to count a message that straddles a restart once.
const PersistedRecent = 32

// offsetCache is ~/.local/state/atcd/offsets.json, mode 0600, keyed by path. An entry is valid for a file
// whose inode is the same and whose size has not fallen below the offset.
type offsetCache struct {
	path    string
	entries map[string]*offsetEntry
	dirty   bool
}

func loadOffsets(path string) (*offsetCache, error) {
	cache := &offsetCache{path: path, entries: map[string]*offsetEntry{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cache, nil
	}
	if err != nil {
		return cache, err
	}
	var file offsetFile
	if err := json.Unmarshal(data, &file); err != nil {
		return cache, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, e := range file.Entries {
		if e != nil && e.Path != "" {
			cache.entries[e.Path] = e
		}
	}
	return cache, nil
}

// lookup returns the entry of a file when it still describes the file.
func (c *offsetCache) lookup(path string, info FileInfo) *offsetEntry {
	e := c.entries[path]
	if e == nil || e.Inode != info.Inode || e.Offset > info.Size {
		return nil
	}
	return e
}

func (c *offsetCache) put(e *offsetEntry) {
	c.entries[e.Path] = e
	c.dirty = true
}

// prune drops the entries of files that are gone or were not modified for OffsetKeep.
func (c *offsetCache) prune(fsys FS, now time.Time) {
	for path, e := range c.entries {
		if now.Sub(time.Unix(e.ModTime, 0)) > OffsetKeep {
			delete(c.entries, path)
			c.dirty = true
			continue
		}
		if _, err := fsys.Stat(path); errors.Is(err, fs.ErrNotExist) {
			delete(c.entries, path)
			c.dirty = true
		}
	}
}

func (c *offsetCache) save() error {
	if !c.dirty {
		return nil
	}
	file := offsetFile{Version: 1, Entries: make([]*offsetEntry, 0, len(c.entries))}
	for _, e := range c.entries {
		file.Entries = append(file.Entries, e)
	}
	slices.SortFunc(file.Entries, func(a, b *offsetEntry) int { return compareStrings(a.Path, b.Path) })
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(c.path, data); err != nil {
		return err
	}
	c.dirty = false
	return nil
}

// rejectCounter counts the records discovery refused, by source and reason, and how many fell in the last
// hour, which the heartbeat report carries as parse_rejects_1h (the counter atcd.parse_rejects).
type rejectCounter struct {
	totals  map[[2]string]int64
	buckets [60]struct {
		minute int64
		n      int64
	}
}

func (r *rejectCounter) add(source, reason string, now time.Time) {
	if r.totals == nil {
		r.totals = map[[2]string]int64{}
	}
	r.totals[[2]string{source, reason}]++
	minute := now.Unix() / 60
	b := &r.buckets[minute%60]
	if b.minute != minute {
		b.minute, b.n = minute, 0
	}
	b.n++
}

// lastHour returns the rejects of the last 60 minutes.
func (r *rejectCounter) lastHour(now time.Time) int {
	minute := now.Unix() / 60
	var n int64
	for _, b := range r.buckets {
		if b.minute > minute-60 && b.minute <= minute {
			n += b.n
		}
	}
	return int(n)
}

// Rejects returns the reject counter by source and reason.
type Rejects map[string]map[string]int64
