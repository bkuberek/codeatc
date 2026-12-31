package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The contract of the Claude status line drop file (metrics.md, "Claude status line drop file").
const (
	// LimitsDirName is the directory below the state directory that the status line writes into.
	LimitsDirName = "claude-limits"
	// DropSchema is the only schema of the drop file atcd reads.
	DropSchema = 1
	// MaxDropBytes is the largest drop file atcd reads; a larger one is ignored.
	MaxDropBytes = 64 << 10
	// DropMaxAge is how long a drop file is read, and kept: older files are deleted.
	DropMaxAge = 7 * 24 * time.Hour
	// DropSource is what the status line writes in the source field.
	DropSource = "claude-statusline"
)

// The names Claude gives its windows, and their durations in minutes. atcd names a window by its duration
// (metrics.md, "Window names"), so the five-hour window is five_hour whatever it is called in the source.
var claudeWindows = []struct {
	key     string
	minutes int
}{{"five_hour", 300}, {"seven_day", 10080}}

var dropName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// DropFile is the content of one drop file. Fields the reader does not use (cwd, version) are not decoded.
type DropFile struct {
	Schema     int     `json:"schema"`
	Source     string  `json:"source"`
	WrittenAt  float64 `json:"written_at"`
	SessionID  string  `json:"session_id"`
	RateLimits map[string]struct {
		UsedPercentage *float64        `json:"used_percentage"`
		ResetsAt       json.RawMessage `json:"resets_at"`
	} `json:"rate_limits"`
	Cost *struct {
		TotalCostUSD *float64 `json:"total_cost_usd"`
	} `json:"cost"`
	Model *struct {
		ID string `json:"id"`
	} `json:"model"`
	ContextWindow *struct {
		UsedPercentage    *float64 `json:"used_percentage"`
		ContextWindowSize *float64 `json:"context_window_size"`
		CurrentUsage      *struct {
			InputTokens   *float64 `json:"input_tokens"`
			CacheRead     *float64 `json:"cache_read_input_tokens"`
			CacheCreation *float64 `json:"cache_creation_input_tokens"`
		} `json:"current_usage"`
	} `json:"context_window"`
}

// longWindowModel is the marker of a model id that runs with the 1M context window.
const longWindowModel = "[1m]"

// contextReading is what the file says of the session's context window: its size, the used percentage, and the
// tokens of the request it shows (current_usage: input, cache read and cache creation), dated by the file. A file
// with none of them has none. A size the file does not carry is 1M for a model id marked "[1m]" and unknown
// otherwise.
func (d DropFile) contextReading(at time.Time) (discovery.ContextReading, bool) {
	r := discovery.ContextReading{UsedPct: -1, At: at}
	if w := d.ContextWindow; w != nil {
		if w.ContextWindowSize != nil && *w.ContextWindowSize > 0 && *w.ContextWindowSize < 1e12 {
			r.WindowTokens = int64(*w.ContextWindowSize)
		}
		if w.UsedPercentage != nil && *w.UsedPercentage >= 0 && *w.UsedPercentage <= 100 {
			r.UsedPct = *w.UsedPercentage
		}
		if u := w.CurrentUsage; u != nil {
			r.UsedTokens = tokenCount(u.InputTokens) + tokenCount(u.CacheRead) + tokenCount(u.CacheCreation)
		}
	}
	if r.WindowTokens == 0 && d.Model != nil && strings.Contains(d.Model.ID, longWindowModel) {
		r.WindowTokens = 1_000_000
	}
	return r, r.WindowTokens > 0 || r.UsedPct >= 0 || r.UsedTokens > 0
}

// tokenCount reads one token count of current_usage; absent or out of range is 0.
func tokenCount(n *float64) int64 {
	if n == nil || *n < 0 || *n >= 1e12 || math.IsNaN(*n) {
		return 0
	}
	return int64(*n)
}

// Reading is one subscription window as the status line reported it.
type Reading struct {
	Window     protocol.UsageWindow
	ObservedAt int64 // epoch milliseconds
	SessionID  string
}

// Scan is what one pass over the drop directory found.
type Scan struct {
	// Windows holds the newest reading of each window.
	Windows []Reading
	// BySession holds every session's reading of each window, so each can be attributed to the login of its session.
	BySession []Reading
	// Costs holds the status line's cost of each session, by provider session ID, with the time of the file.
	Costs map[string]costReading
	// Contexts holds the context window reading of each session, by provider session ID.
	Contexts map[string]contextReading
	// Files holds the sessions that have a file written in the last 7 days, usable or not.
	Files map[string]bool
	// Ignored counts the files that were present and unusable, and Deleted the old ones removed.
	Ignored, Deleted int
}

type costReading struct {
	USD float64
	At  int64
}

type contextReading struct {
	discovery.ContextReading
	At int64
}

// EnsureLimitsDir creates the drop directory with mode 0700, and makes one that exists private. The status line
// script writes only when the directory exists, so a machine without atcd sees no change.
func EnsureLimitsDir(stateDir string) (string, error) {
	dir := filepath.Join(stateDir, LimitsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create the status line drop directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("make %s private: %w", dir, err)
	}
	return dir, nil
}

// ScanDropDir reads the drop directory. It reads only regular files named <session_id>.json whose name matches
// the contract, ignores a name that starts with a dot (a file the script is still writing), a file over 64 KiB,
// another schema, and one whose session_id is not its name; it deletes the files last modified more than 7 days
// ago. It never fails on one bad file: that file is counted and skipped.
func ScanDropDir(dir string, now time.Time) (Scan, error) {
	scan := Scan{Costs: map[string]costReading{}, Contexts: map[string]contextReading{}, Files: map[string]bool{}}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return scan, nil
	}
	if err != nil {
		return scan, fmt.Errorf("read the status line drop directory: %w", err)
	}
	best := map[string]Reading{}
	for _, entry := range entries {
		name := entry.Name()
		stem, ok := strings.CutSuffix(name, ".json")
		if strings.HasPrefix(name, ".") || !ok || !dropName.MatchString(stem) {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			scan.Ignored++
			continue
		}
		if now.Sub(info.ModTime()) > DropMaxAge {
			if os.Remove(path) == nil {
				scan.Deleted++
			}
			continue
		}
		scan.Files[stem] = true
		if info.Size() > MaxDropBytes {
			scan.Ignored++
			continue
		}
		drop, ok := readDrop(path, stem)
		if !ok {
			scan.Ignored++
			continue
		}
		observed := int64(drop.WrittenAt * 1000)
		if observed <= 0 || now.Sub(time.UnixMilli(observed)) > DropMaxAge {
			scan.Ignored++
			continue
		}
		if drop.Cost != nil && drop.Cost.TotalCostUSD != nil && *drop.Cost.TotalCostUSD >= 0 {
			scan.Costs[stem] = costReading{USD: *drop.Cost.TotalCostUSD, At: observed}
		}
		if ctx, ok := drop.contextReading(time.UnixMilli(observed)); ok {
			scan.Contexts[stem] = contextReading{ContextReading: ctx, At: observed}
		}
		for _, w := range claudeWindows {
			limit, present := drop.RateLimits[w.key]
			if !present || limit.UsedPercentage == nil {
				continue
			}
			window := protocol.UsageWindow{
				Provider: protocol.ProviderClaude, WindowName: protocol.WindowNameFor(w.minutes), UsedPct: *limit.UsedPercentage,
				ResetsAt: epochMillis(limit.ResetsAt), WindowMinutes: w.minutes, Source: protocol.WindowSourceStatusline,
			}
			if window.Validate() != nil {
				continue
			}
			scan.BySession = append(scan.BySession, Reading{Window: window, ObservedAt: observed, SessionID: stem})
			if old, seen := best[window.WindowName]; !seen || observed > old.ObservedAt {
				best[window.WindowName] = Reading{Window: window, ObservedAt: observed, SessionID: stem}
			}
		}
	}
	for _, name := range sortedKeys(best) {
		scan.Windows = append(scan.Windows, best[name])
	}
	return scan, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// readDrop decodes one drop file and checks the contract of its header. It returns false for a file that is
// not a usable schema-1 record of the session it is named for.
func readDrop(path, stem string) (DropFile, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return DropFile{}, false
	}
	var drop DropFile
	if err := json.Unmarshal(raw, &drop); err != nil {
		return DropFile{}, false
	}
	if drop.Schema != DropSchema || drop.SessionID != stem || math.IsNaN(drop.WrittenAt) || math.IsInf(drop.WrittenAt, 0) {
		return DropFile{}, false
	}
	return drop, true
}

// epochMillis reads a reset time that the drop file may carry as epoch seconds or as an RFC 3339 string, and
// returns epoch milliseconds, or 0 when it is absent or unreadable (metrics.md, "Live usage in the console").
func epochMillis(raw json.RawMessage) int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var number float64
	if json.Unmarshal(raw, &number) == nil {
		return secondsToMillis(number)
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return 0
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// secondsToMillis converts epoch seconds to milliseconds. A value that is already in milliseconds (above
// 10^11, which as seconds is the year 5138) is kept as it is.
func secondsToMillis(seconds float64) int64 {
	switch {
	case seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0):
		return 0
	case seconds > 1e11:
		return int64(seconds)
	}
	return int64(seconds * 1000)
}

// costBook keeps the status line's cost of each Claude session.
type costBook struct {
	mu sync.Mutex
	by map[string]costReading
}

func newCostBook() *costBook { return &costBook{by: map[string]costReading{}} }

func (b *costBook) replace(costs map[string]costReading) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.by = costs
}

func (b *costBook) get(psid string) (float64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.by[psid]
	return r.USD, ok
}

// contextBook keeps the status line's context window reading of each Claude session.
type contextBook struct {
	mu sync.Mutex
	by map[string]contextReading
}

func newContextBook() *contextBook { return &contextBook{by: map[string]contextReading{}} }

func (b *contextBook) replace(readings map[string]contextReading) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.by = readings
}

func (b *contextBook) get(psid string) (discovery.ContextReading, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.by[psid]
	return r.ContextReading, ok
}
