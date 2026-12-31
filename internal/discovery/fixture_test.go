package discovery_test

import (
	"context"
	"encoding/json"
	"flag"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

var update = flag.Bool("update", false, "rewrite the expected.json of every fixture case")

// fixtureRoot is testdata/fixtures of the repository.
const fixtureRoot = "../../testdata/fixtures"

// tmuxDir is the socket directory the fixtures pretend to have: user 1000 on a machine with no TMUX_TMPDIR.
const tmuxDir = "/tmp/tmux-1000"

// caseMeta is the case.json of a fixture case. The fields the capture tool writes are listed; a synthetic
// case adds synthetic, derived_from and steps_seconds.
type caseMeta struct {
	Provider          string `json:"provider"`
	Version           string `json:"version"`
	OS                string `json:"os"`
	Case              string `json:"case"`
	Note              string `json:"note"`
	Synthetic         bool   `json:"synthetic"`
	DerivedFrom       string `json:"derived_from"`
	RunningCLIVersion string `json:"running_cli_version"`
	LockHolderPIDs    []int  `json:"lock_holder_pids"`
	LockPresent       bool   `json:"lock_present"`
	// Locks names the rollout of each lock and the PIDs that hold it, for cases with several threads.
	Locks []struct {
		Rollout string `json:"rollout"`
		Holders []int  `json:"holders"`
	} `json:"locks"`
	// InvalidRegistry says registry.json is a file the parser rejects, and gives what a valid one would have.
	InvalidRegistry *struct {
		PID       int    `json:"pid"`
		CWD       string `json:"cwd"`
		SessionID string `json:"session_id"`
	} `json:"invalid_registry"`
	// Now is the clock of the first cycle, for a case whose files carry no time. The default is five
	// seconds after the newest record.
	Now string `json:"now"`
	// StepsSeconds are the clock offsets of the cycles, from the case's own "now". The default is 0 and 31.
	StepsSeconds []int `json:"steps_seconds"`
}

// fixtureCase is one directory of testdata/fixtures.
type fixtureCase struct {
	dir  string
	name string
	meta caseMeta
}

// listCases returns every fixture case, sorted.
func listCases(t testing.TB) []fixtureCase {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(fixtureRoot, "*", "*", "*", "*", "case.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixture cases under %s: %v", fixtureRoot, err)
	}
	sort.Strings(files)
	var cases []fixtureCase
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var meta caseMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		dir := filepath.Dir(f)
		rel, _ := filepath.Rel(fixtureRoot, dir)
		// The directory names the set: <provider>/<version>/<os>/<case>.
		if parts := strings.Split(rel, string(filepath.Separator)); len(parts) == 4 {
			meta.Provider, meta.Version, meta.OS, meta.Case = parts[0], parts[1], parts[2], parts[3]
		}
		cases = append(cases, fixtureCase{dir: dir, name: rel, meta: meta})
	}
	return cases
}

func (c fixtureCase) read(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(c.dir, name))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// rig is an Engine over a fixture case: a temporary home that holds the case's files where Claude Code and
// Codex keep them, and fake process, tmux and clock sources.
type rig struct {
	t      testing.TB
	home   string
	engine *discovery.Engine
	procs  *proc.Static
	tmux   dtmux.StaticSource
	now    time.Time
	// fileRead counts what the engine read, by wrapping the file system.
	fs *countingFS
}

// countingFS counts the reads of the engine and the most files it ever held open at once. FS opens and
// closes each read inside one call, so the second is always 1 or 0; the count of reads is what bounds work.
type countingFS struct {
	discovery.FS
	reads     int
	bytes     int64
	statCalls int
	paths     map[string]int
	// onAccess, when set, is told the path of every stat, listing and read.
	onAccess func(path string)
	// onRead, when set, is told every read range.
	onRead func(path string, off int64, n int)
}

func (c *countingFS) ReadRange(path string, off int64, n int) ([]byte, error) {
	if c.onAccess != nil {
		c.onAccess(path)
	}
	if c.onRead != nil {
		c.onRead(path, off, n)
	}
	data, err := c.FS.ReadRange(path, off, n)
	c.reads++
	c.bytes += int64(len(data))
	if c.paths != nil {
		c.paths[path]++
	}
	return data, err
}

func (c *countingFS) Stat(path string) (discovery.FileInfo, error) {
	if c.onAccess != nil {
		c.onAccess(path)
	}
	c.statCalls++
	return c.FS.Stat(path)
}

func (c *countingFS) ReadDir(path string) ([]fs.DirEntry, error) {
	if c.onAccess != nil {
		c.onAccess(path)
	}
	entries, err := c.FS.ReadDir(path)
	if c.onAccess != nil {
		for _, e := range entries {
			c.onAccess(filepath.Join(path, e.Name()+"#listed"))
		}
	}
	return entries, err
}

// newRig builds the home of a case and an engine over it. The clock starts at the case's own now: five
// seconds after its newest record.
func newRig(t testing.TB, c fixtureCase) *rig { return newRigWith(t, c, nil) }

// newRigWith is newRig with a change to the engine's configuration.
func newRigWith(t testing.TB, c fixtureCase, tweak func(*discovery.Config)) *rig {
	t.Helper()
	home := t.TempDir()
	r := &rig{t: t, home: home, tmux: dtmux.StaticSource{}, fs: &countingFS{FS: discovery.OS{}, paths: map[string]int{}}}
	newest := r.layOut(c)
	r.now = newest.Add(5 * time.Second)
	if c.meta.Now != "" {
		var err error
		if r.now, err = time.Parse(time.RFC3339, c.meta.Now); err != nil {
			t.Fatalf("%s: now: %v", c.name, err)
		}
	}

	table, flags := r.processTable(c)
	r.procs = &proc.Static{Procs: table, FlagsOf: flags, CwdOf: r.cwds(c), Held: r.held(c)}
	r.layOutPanes(c)

	version := discovery.ParseVersion(c.meta.RunningCLIVersion)
	cfg := discovery.Config{
		Home: home, StateDir: filepath.Join(home, ".local", "state", "atcd"), UID: 1000, SelfPID: 999999,
		Procs: r.procs, Tmux: r.tmux, FS: r.fs, Clock: func() time.Time { return r.now },
		CodexVersion: func(context.Context, proc.Proc) string { return version },
		Logger:       slog.New(slog.NewTextHandler(testLog{t}, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	if tweak != nil {
		tweak(&cfg)
	}
	engine, err := discovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.engine = engine
	return r
}

type testLog struct{ t testing.TB }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

func mustMkdir(t testing.TB, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t testing.TB, path, content string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

var timestampRe = regexp.MustCompile(`"timestamp":"([^"]+)"`)

// layOut copies the files of a case where the CLI keeps them, and returns the newest time any of them holds.
func (r *rig) layOut(c fixtureCase) time.Time {
	t := r.t
	var newest time.Time
	see := func(ts time.Time) {
		if ts.After(newest) {
			newest = ts
		}
	}
	seeFile := func(text string) {
		for _, m := range timestampRe.FindAllStringSubmatch(text, -1) {
			if ts, err := time.Parse(time.RFC3339Nano, m[1]); err == nil {
				see(ts)
			}
		}
	}
	if reg := c.read(t, "registry.json"); reg != "" {
		var parsed claude.Registry
		if c.meta.InvalidRegistry != nil {
			parsed = claude.Registry{PID: c.meta.InvalidRegistry.PID, CWD: c.meta.InvalidRegistry.CWD, SessionID: c.meta.InvalidRegistry.SessionID}
		} else if err := json.Unmarshal([]byte(reg), &parsed); err != nil {
			t.Fatalf("%s: registry: %v", c.name, err)
		}
		mustWrite(t, filepath.Join(r.home, ".claude", "sessions", strconv.Itoa(parsed.PID)+".json"), reg)
		see(time.UnixMilli(parsed.UpdatedAt))
		see(time.UnixMilli(parsed.StatusUpdatedAt))
		project := filepath.Join(r.home, ".claude", "projects", claude.EncodeProjectDir(parsed.CWD))
		if tr := c.read(t, "transcript.jsonl"); tr != "" {
			mustWrite(t, filepath.Join(project, parsed.SessionID+".jsonl"), tr)
			seeFile(tr)
		}
		subs, _ := filepath.Glob(filepath.Join(c.dir, "subagents", "*.jsonl"))
		for _, sub := range subs {
			text, err := os.ReadFile(sub)
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(project, parsed.SessionID, "subagents", filepath.Base(sub))
			mustWrite(t, dst, string(text))
			seeFile(string(text))
			// The file was last written at its newest record, so its subagent_list entry does not depend on when the
			// test runs.
			var last time.Time
			for _, m := range timestampRe.FindAllStringSubmatch(string(text), -1) {
				if ts, err := time.Parse(time.RFC3339Nano, m[1]); err == nil && ts.After(last) {
					last = ts
				}
			}
			if !last.IsZero() {
				if err := os.Chtimes(dst, last, last); err != nil {
					t.Fatal(err)
				}
			}
		}
	} else if tr := c.read(t, "transcript.jsonl"); tr != "" {
		seeFile(tr)
	}
	rollouts, _ := filepath.Glob(filepath.Join(c.dir, "rollout*.jsonl"))
	more, _ := filepath.Glob(filepath.Join(c.dir, "rollouts", "*.jsonl"))
	for _, path := range append(rollouts, more...) {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		id, started := rolloutMeta(t, string(text))
		name := "rollout-" + started.Format("2006-01-02T15-04-05") + "-" + id + ".jsonl"
		mustWrite(t, filepath.Join(r.home, ".codex", "sessions", started.Format("2006"), started.Format("01"), started.Format("02"), name), string(text))
		mustMkdir(t, filepath.Join(r.home, ".codex", "thread-writer-locks"))
		seeFile(string(text))
	}
	if idx := c.read(t, "session_index.jsonl"); idx != "" {
		mustWrite(t, filepath.Join(r.home, ".codex", "session_index.jsonl"), idx)
	}
	if newest.IsZero() && c.meta.Now == "" {
		t.Fatalf("%s: no record carries a time, and the case sets no now", c.name)
	}
	return newest
}

// rolloutMeta returns the thread ID and start time out of a rollout's session_meta line.
func rolloutMeta(t testing.TB, text string) (string, time.Time) {
	t.Helper()
	line, _, _ := strings.Cut(text, "\n")
	parsed, err := codex.ParseLine([]byte(line))
	if err != nil || parsed.Meta == nil {
		t.Fatalf("a rollout must start with a session_meta line: %v", err)
	}
	return parsed.Meta.ID, parsed.Timestamp
}

func (r *rig) processTable(c fixtureCase) (*proc.Table, map[int][]string) {
	text := c.read(r.t, "ps.txt")
	procs, err := proc.ParseTable(text)
	if err != nil {
		r.t.Fatalf("%s: %v", c.name, err)
	}
	return proc.NewTable(procs), proc.ParseTableFlags(text)
}

func (r *rig) cwds(c fixtureCase) map[int]string {
	out := map[int]string{}
	for line := range strings.SplitSeq(c.read(r.t, "cwd.txt"), "\n") {
		pid, cwd, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		out[atoi(r.t, pid)] = cwd
	}
	return out
}

// held maps each Codex process to the lock files it holds open.
func (r *rig) held(c fixtureCase) map[int][]string {
	held := map[int][]string{}
	hold := func(rollout string, pids []int) {
		id, _ := rolloutMeta(r.t, c.read(r.t, rollout))
		lock := filepath.Join(r.home, ".codex", "thread-writer-locks", id+".lock")
		mustWrite(r.t, lock, "")
		for _, pid := range pids {
			held[pid] = append(held[pid], lock)
		}
	}
	if len(c.meta.Locks) > 0 {
		for _, l := range c.meta.Locks {
			hold(l.Rollout, l.Holders)
		}
	} else if c.meta.LockPresent && len(c.meta.LockHolderPIDs) > 0 {
		hold("rollout.jsonl", c.meta.LockHolderPIDs)
	}
	return held
}

func (r *rig) layOutPanes(c fixtureCase) {
	text := c.read(r.t, "tmux-list-panes.txt")
	if strings.TrimSpace(text) == "" {
		return
	}
	panes, err := dtmux.ParseCaptured(text, tmuxDir)
	if err != nil {
		r.t.Fatalf("%s: %v", c.name, err)
	}
	for _, p := range panes {
		r.tmux[p.SocketPath] = append(r.tmux[p.SocketPath], p)
	}
}

// step advances the clock by d and runs one cycle.
func (r *rig) step(d time.Duration) []protocol.Event {
	r.now = r.now.Add(d)
	events := r.engine.Step(context.Background())
	assignLanes(r.engine, events)
	return events
}

// laneOf is the lane the fake console assigns to a process: a valid ULID that names the PID.
func laneOf(pid int) string {
	var entropy [protocol.ULIDEntropy]byte
	entropy[8], entropy[9] = byte(pid>>8), byte(pid)
	return protocol.EncodeULID(1_700_000_000_000, entropy)
}

// assignLanes plays the console: it answers each row that has no lane with an assignment, as the next
// heartbeat does.
func assignLanes(e *discovery.Engine, events []protocol.Event) {
	var assignments []protocol.LaneAssignment
	for _, ev := range events {
		if ev.Type != protocol.EventSessionUpdated || ev.LaneID != "" {
			continue
		}
		var row protocol.SessionRow
		if err := json.Unmarshal(ev.Data, &row); err != nil || row.Kind != protocol.KindObserved {
			continue
		}
		assignments = append(assignments, protocol.LaneAssignment{PID: row.PID, ProcessStartedAt: row.ProcessStartedAt, LaneID: laneOf(row.PID), Generation: 1})
	}
	e.AssignLanes(assignments)
}

// goldenEvent is an event as expected.json holds it: the envelope without the journal's Seq and ID.
type goldenEvent struct {
	Type       string          `json:"type"`
	OccurredAt int64           `json:"occurred_at"`
	LaneID     *string         `json:"lane_id"`
	Generation int             `json:"generation,omitempty"`
	Data       json.RawMessage `json:"data"`
}

type goldenStep struct {
	AtSeconds int           `json:"at_seconds"`
	Events    []goldenEvent `json:"events"`
}

type golden struct {
	Steps []goldenStep `json:"steps"`
}

func toGolden(events []protocol.Event) []goldenEvent {
	out := []goldenEvent{}
	for _, ev := range events {
		g := goldenEvent{Type: ev.Type, OccurredAt: ev.OccurredAt, Generation: ev.Generation, Data: ev.Data}
		if ev.LaneID != "" {
			lane := string(ev.LaneID)
			g.LaneID = &lane
		}
		out = append(out, g)
	}
	return out
}

// runCase plays a case: one cycle per offset of steps_seconds, the first at the case's own now.
func runCase(t testing.TB, c fixtureCase) golden {
	r := newRig(t, c)
	steps := c.meta.StepsSeconds
	if len(steps) == 0 {
		steps = []int{0, 31}
	}
	var g golden
	prev := 0
	for _, at := range steps {
		events := r.step(time.Duration(at-prev) * time.Second)
		prev = at
		g.Steps = append(g.Steps, goldenStep{AtSeconds: at, Events: toGolden(events)})
	}
	return g
}

func marshalGolden(t testing.TB, g golden) []byte {
	t.Helper()
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	// json escapes <, > and & in strings; the golden reads better with them as they are.
	text := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(string(data))
	return []byte(text + "\n")
}

func atoi(t testing.TB, s string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		t.Fatalf("not a number: %q", s)
	}
	return n
}
