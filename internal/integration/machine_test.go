package integration

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// fixtureRoot is where the captured fixtures are, from this package.
const fixtureRoot = "../../testdata/fixtures"

// fixtureCase is one case of testdata/fixtures for the operating system the test runs on.
type fixtureCase struct {
	dir string
}

// fixtureFor finds the case of a provider ("claude" or "codex") by name for this operating system: the
// captured sets are one per CLI version and system, and the newest version that has the case is used.
func fixtureFor(t *testing.T, provider, name string) fixtureCase {
	t.Helper()
	return fixtureOn(t, provider, runtime.GOOS, name)
}

// fixtureOn finds the case of a provider by name as it was captured on one operating system, in the newest
// CLI version that has it.
func fixtureOn(t *testing.T, provider, goos, name string) fixtureCase {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(fixtureRoot, provider, "*", goos, name))
	if err != nil || len(matches) == 0 {
		t.Fatalf("fixture %s/%s for %s: %v %v", provider, name, goos, matches, err)
	}
	return fixtureCase{dir: slices.MaxFunc(matches, func(a, b string) int {
		return compareVersions(filepath.Base(filepath.Dir(filepath.Dir(a))), filepath.Base(filepath.Dir(filepath.Dir(b))))
	})}
}

// compareVersions orders dotted version numbers by their numeric parts: 2.1.353 is after 2.1.346.
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x - y
		}
	}
	return 0
}

// workingFixture is a Claude Code session in the middle of a turn on every operating system: the Linux capture of
// working-tool. The macOS capture is of an older version whose registry says shell after its transcript finished the
// turn, which the current rule reads as idle. layClaude writes procStart in the form of the machine it runs on.
func workingFixture(t *testing.T) fixtureCase {
	t.Helper()
	return fixtureOn(t, "claude", workingFixtureOS, "working-tool")
}

// workingFixtureOS is the system whose captures hold a working session.
const workingFixtureOS = "linux"

func (c fixtureCase) read(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// golden returns the events a case's expected.json holds, of one type, across all its steps.
func (c fixtureCase) golden(t *testing.T, eventType string) []json.RawMessage {
	t.Helper()
	var file struct {
		Steps []struct {
			Events []struct {
				Type string          `json:"type"`
				Data json.RawMessage `json:"data"`
			} `json:"events"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(c.read(t, "expected.json"), &file); err != nil {
		t.Fatal(err)
	}
	var out []json.RawMessage
	for _, step := range file.Steps {
		for _, ev := range step.Events {
			if ev.Type == eventType {
				out = append(out, ev.Data)
			}
		}
	}
	return out
}

// tmuxEnv is a real tmux server on a socket of the test's own, in a directory of the test's own: the default
// socket, `atc-tower` and `lab-console-pilot` of the person running the test are never touched.
type tmuxEnv struct {
	t    *testing.T
	base string
	uid  int
	bin  string
}

// socketName is the one tmux socket of the machine in these tests.
const socketName = "labtest"

func newTmuxEnv(t *testing.T) *tmuxEnv {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed: these tests run against real tmux")
	}
	// A socket path is limited to about 100 bytes, which t.TempDir() can exceed on macOS.
	base, err := os.MkdirTemp("/tmp", "lt-")
	if err != nil {
		t.Fatal(err)
	}
	e := &tmuxEnv{t: t, base: base, uid: os.Getuid(), bin: filepath.Join(base, "bin")}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	// Own stops the server before the directory goes, and its watchdog stops it when a killed test binary runs
	// no cleanup at all.
	tmuxtest.Own(t, tmuxtest.Socket(base, socketName))
	return e
}

func (e *tmuxEnv) command(args ...string) *exec.Cmd {
	cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-L", socketName}, args...)...)
	cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+e.base, "TMUX=", "TMUX_PANE=")
	return cmd
}

// run runs one tmux command. A server that is already gone is how cleanup finds one that ended on its own.
func (e *tmuxEnv) run(args ...string) {
	out, err := e.command(args...).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "no server running") && !strings.Contains(string(out), "error connecting") {
		e.t.Logf("tmux %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func (e *tmuxEnv) output(args ...string) string {
	out, err := e.command(args...).Output()
	if err != nil {
		e.t.Fatalf("tmux %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// copyExecutable makes a copy of the running test binary named name, which is a process of that name when it
// runs.
func (e *tmuxEnv) copyExecutable(name string) string {
	e.t.Helper()
	path := filepath.Join(e.bin, name)
	// A copy that runs is never written again: macOS kills a process whose executable changes under it.
	if _, err := os.Stat(path); err == nil {
		return path
	}
	self, err := os.Executable()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.MkdirAll(e.bin, 0o755); err != nil {
		e.t.Fatal(err)
	}
	// A hard link is a file of that name that costs nothing; a copy is what a volume of its own gets.
	if err := os.Link(self, path); err == nil {
		return path
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o755); err != nil {
		e.t.Fatal(err)
	}
	return path
}

// agent is a fake agent in a tmux session: the process, and where tmux says its pane is.
type agent struct {
	proc    proc.Proc
	session string
	target  string
}

// start runs a fake agent named name (claude or codex) in a new tmux session, and returns it once its process
// is there. env is extra environment of the process.
func (e *tmuxEnv) start(session, name string, args []string, env ...string) agent {
	e.t.Helper()
	binary := e.copyExecutable(name)
	words := append([]string{"env", fakeAgentEnv + "=1"}, env...)
	words = append(words, binary)
	words = append(words, args...)
	e.run("new-session", "-d", "-s", session, "-x", "80", "-y", "24", strings.Join(words, " "))
	panePID, err := strconv.Atoi(e.output("list-panes", "-t", session+":", "-F", "#{pane_pid}"))
	if err != nil {
		e.t.Fatal(err)
	}
	target := e.output("list-panes", "-t", session+":", "-F", "#{session_name}:#{window_id}.#{pane_id}")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if table, err := proc.System().Table(context.Background()); err == nil {
			for _, pid := range append([]int{panePID}, table.Descendants(panePID)...) {
				if p, ok := table.Get(pid); ok && p.Comm == name {
					return agent{proc: p, session: session, target: target}
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("no process named %s runs in the pane of process %d", name, panePID)
	return agent{}
}

// kill ends an agent's tmux session, and so its process.
func (e *tmuxEnv) kill(a agent) { e.run("kill-session", "-t", a.session) }

// scope is the process table of the machine as discovery sees it in these tests: the real table, cut down to
// the processes the test started, their ancestors (the tmux server) and their descendants. The machine that
// runs the test may have agents of its own, which are not the test's business.
//
// While the gate is shut a read of the table waits for it, which is a machine whose first look at itself takes
// a long time.
type scope struct {
	proc.Source

	mu   sync.Mutex
	pids []int
	gate chan struct{}
}

func newScope() *scope { return &scope{Source: proc.System()} }

// add makes the processes of an agent part of the machine.
func (s *scope) add(agents ...agent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range agents {
		s.pids = append(s.pids, a.proc.PID)
	}
}

// shut makes reads of the process table wait, until open is called.
func (s *scope) shut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate = make(chan struct{})
}

func (s *scope) open() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gate != nil {
		close(s.gate)
		s.gate = nil
	}
}

// Table reads the process table, once the gate is open.
func (s *scope) Table(ctx context.Context) (*proc.Table, error) {
	s.mu.Lock()
	gate, pids := s.gate, slices.Clone(s.pids)
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	table, err := s.Source.Table(ctx)
	if err != nil {
		return nil, err
	}
	keep := map[int]bool{}
	for _, pid := range pids {
		keep[pid] = true
		for _, a := range table.Ancestors(pid, 16) {
			keep[a.PID] = true
		}
		for _, d := range table.Descendants(pid) {
			keep[d] = true
		}
	}
	var procs []proc.Proc
	for _, p := range table.All() {
		if keep[p.PID] {
			procs = append(procs, p)
		}
	}
	return proc.NewTable(procs), nil
}

// home is the home directory of the machine: the files the CLIs keep, laid out from the fixtures.
type home struct {
	t    *testing.T
	root string
}

func newHome(t *testing.T) *home {
	t.Helper()
	// The path is left as the test framework gives it. On macOS that is behind a symbolic link (/var is
	// /private/var) while lsof names a file by its real path, which is how a real home behaves when it lies
	// behind a link: discovery must find the Codex locks all the same.
	return &home{t: t, root: t.TempDir()}
}

func (h *home) write(path string, data []byte) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.t.Fatal(err)
	}
	// A file the CLI keeps is replaced whole, so that discovery never reads half of it.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		h.t.Fatal(err)
	}
}

// claudeSession is a Claude Code session as its files say it: the registry file of its process and its transcript.
type claudeSession struct {
	agent     agent
	cwd       string
	sessionID string
	registry  map[string]any
}

// layClaude writes what Claude Code would write for a fake agent: the registry file of the fixture, naming the
// agent's process, and the fixture's transcript.
func (h *home) layClaude(c fixtureCase, a agent, cwd string) *claudeSession {
	h.t.Helper()
	var reg map[string]any
	if err := json.Unmarshal(c.read(h.t, "registry.json"), &reg); err != nil {
		h.t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	reg["pid"], reg["procStart"], reg["startedAt"] = a.proc.PID, a.proc.StartKey, a.proc.Start.UnixMilli()
	reg["cwd"], reg["tmux"] = cwd, a.target
	reg["updatedAt"], reg["statusUpdatedAt"] = now, now
	s := &claudeSession{agent: a, cwd: cwd, sessionID: reg["sessionId"].(string), registry: reg}
	h.writeRegistry(s)
	transcript := filepath.Join(h.root, ".claude", "projects", claude.EncodeProjectDir(cwd), s.sessionID+".jsonl")
	h.write(transcript, c.read(h.t, "transcript.jsonl"))
	return s
}

func (h *home) writeRegistry(s *claudeSession) {
	h.t.Helper()
	raw, err := json.Marshal(s.registry)
	if err != nil {
		h.t.Fatal(err)
	}
	h.write(filepath.Join(h.root, ".claude", "sessions", strconv.Itoa(s.agent.proc.PID)+".json"), raw)
}

// setStatus changes the status of the session as Claude Code does: the registry file says it, and when.
func (h *home) setStatus(s *claudeSession, status string) {
	h.t.Helper()
	now := time.Now().UnixMilli()
	s.registry["status"], s.registry["updatedAt"], s.registry["statusUpdatedAt"] = status, now, now
	h.writeRegistry(s)
}

// codexThread is what a Codex session lays out before its process starts: the rollout and the lock it will hold.
type codexThread struct {
	threadID string
	lock     string
}

// layCodex writes the rollout and the index of a fixture where Codex keeps them, and the empty thread-writer
// lock that the Codex TUI holds open while it runs.
func (h *home) layCodex(c fixtureCase) codexThread {
	h.t.Helper()
	rollout := c.read(h.t, "rollout.jsonl")
	first, _, _ := strings.Cut(string(rollout), "\n")
	parsed, err := codex.ParseLine([]byte(first))
	if err != nil || parsed.Meta == nil {
		h.t.Fatalf("a rollout starts with a session_meta line: %v", err)
	}
	started := parsed.Timestamp
	name := "rollout-" + started.Format("2006-01-02T15-04-05") + "-" + parsed.Meta.ID + ".jsonl"
	h.write(filepath.Join(h.root, ".codex", "sessions", started.Format("2006"), started.Format("01"), started.Format("02"), name), rollout)
	h.write(filepath.Join(h.root, ".codex", "session_index.jsonl"), c.read(h.t, "session_index.jsonl"))
	lock := filepath.Join(h.root, ".codex", "thread-writer-locks", parsed.Meta.ID+".lock")
	h.write(lock, nil)
	return codexThread{threadID: parsed.Meta.ID, lock: lock}
}
