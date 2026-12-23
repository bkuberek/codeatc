package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// A copy of the test binary started under an actor's name is that actor, as atc-tower is in the demo.
func TestMain(m *testing.M) {
	if actor.Is(os.Args[0]) {
		os.Exit(actor.Main(os.Args[0], os.Args[1:]))
	}
	os.Exit(m.Run())
}

// The scenario is consistent: every name it uses resolves, every item ID is one a tracker takes, and every session
// plays a script that exists (demo.md, "Scenario").
func TestTheScenarioIsValid(t *testing.T) {
	machines := map[string]bool{}
	for _, m := range Fleet {
		if !protocol.ValidMachineName(m.Name) || machines[m.Name] {
			t.Errorf("machine %q: not a machine name, or named twice", m.Name)
		}
		if m.OS != "linux" && m.OS != "darwin" || m.Cores < 1 || m.MemoryGiB < 1 || m.Cap < 1 {
			t.Errorf("machine %s: an invalid system or size", m.Name)
		}
		machines[m.Name] = true
	}
	if !machines[ConsoleMachine] {
		t.Errorf("the console machine %s is not in the fleet", ConsoleMachine)
	}
	color := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	projects := map[string]Project{}
	for _, p := range Projects {
		if _, ok := projects[p.Slug]; ok || !color.MatchString(p.Color) || len(p.Repos) == 0 {
			t.Errorf("project %s: named twice, a bad colour or no repository", p.Slug)
		}
		projects[p.Slug] = p
		if !machines[p.CoordinatorMachine] {
			t.Errorf("project %s: no machine %s", p.Slug, p.CoordinatorMachine)
		}
		if !slices.Contains([]string{"none", "beads", "files"}, p.Tracker) {
			t.Errorf("project %s: tracker %q", p.Slug, p.Tracker)
		}
		for _, r := range p.Repos {
			for _, m := range r.Machines {
				if !machines[m] {
					t.Errorf("repository %s: no machine %s", r.Slug, m)
				}
			}
		}
		items := map[string]bool{}
		for _, it := range p.Items {
			if !protocol.ItemPattern.MatchString(it.ID) || items[it.ID] {
				t.Errorf("project %s: item %q is no item ID, or is there twice", p.Slug, it.ID)
			}
			items[it.ID] = true
		}
		for _, it := range p.Items {
			for _, b := range it.BlockedBy {
				if !items[b] {
					t.Errorf("item %s is blocked by %s, which is not in the project", it.ID, b)
				}
			}
		}
	}
	all := scripts()
	states := map[string]bool{}
	for _, s := range append(slices.Clone(Sessions), StoryWorkers...) {
		p, ok := projects[s.Project]
		switch {
		case !ok:
			t.Errorf("session %s: no project %s", s.Key, s.Project)
		case !machines[s.Machine]:
			t.Errorf("session %s: no machine %s", s.Key, s.Machine)
		case all[s.Script] == nil:
			t.Errorf("session %s: no script %s", s.Key, s.Script)
		case !protocol.ValidProvider(s.Provider):
			t.Errorf("session %s: provider %q", s.Key, s.Provider)
		}
		if s.Issue != "" && !slices.ContainsFunc(p.Items, func(it Item) bool { return it.ID == s.Issue }) {
			t.Errorf("session %s works on %s, which is not an item of %s", s.Key, s.Issue, s.Project)
		}
		states[s.Part] = true
		if name := sessionName(s); name == "" || len(name) > 64 {
			t.Errorf("session %s: the name %q is no launch name", s.Key, name)
		}
	}
	for _, part := range []string{PartCoordinator, PartWorker, PartPlanner, PartOwner} {
		if !states[part] {
			t.Errorf("no session plays a %s", part)
		}
	}
}

// The trackers the demo writes are what atcd's readers take: the Beads actor answers bd's read-only queries from
// the issues, and each task file has a status.
func TestTheTrackersParse(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for _, p := range Projects {
		files := trackerFiles(p, now)
		switch p.Tracker {
		case "beads":
			dir := t.TempDir()
			if err := writeTree(dir, files); err != nil {
				t.Fatal(err)
			}
			for _, query := range [][]string{
				{"list", "--flat", "--brief", "--limit", "2000"},
				{"list", "--flat", "--brief", "--status", "closed", "--closed-after", "2026-12-08", "--limit", "500"},
				{"ready", "--limit", "500"},
				{"show", p.Items[0].ID},
			} {
				out := runActor(t, actor.NameBd, append([]string{"--readonly", "--json", "-C", dir}, query...)...)
				var issues []map[string]any
				if err := json.Unmarshal(out, &issues); err != nil || len(issues) == 0 {
					t.Errorf("%s: bd %s answered %q", p.Slug, query[0], out)
				}
			}
		case "files":
			if len(files) != len(p.Items) {
				t.Errorf("%s: %d task files for %d items", p.Slug, len(files), len(p.Items))
			}
			for path, content := range files {
				if !strings.HasPrefix(content, "---\nstatus: ") || !strings.Contains(content, "\n# ") {
					t.Errorf("%s: %s has no status or no title", p.Slug, path)
				}
			}
		}
	}
}

// runActor runs this test binary under an actor's name.
func runActor(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	link := filepath.Join(t.TempDir(), name)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(link, args...).Output()
	if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return out
}

func TestTheDemoRefusesAPortOrADirectoryItMustNotTake(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:8741", "0.0.0.0:18741", "127.0.0.1:17999", "nothing"} {
		if _, err := (Options{Listen: listen}).withDefaults(); err == nil {
			t.Errorf("the demo takes --listen %s", listen)
		}
	}
	busy := t.TempDir()
	if err := os.WriteFile(filepath.Join(busy, "notes.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareDir(busy); err == nil {
		t.Error("the demo took a directory that holds someone's files")
	}
	if _, err := os.Stat(filepath.Join(busy, "notes.txt")); err != nil {
		t.Error("the demo removed a file it does not own")
	}
}

// The demo starts a console with six machines and the scenario's sessions, keeps everything it writes in its own
// directory, and stops without leaving a process, a tmux server or a file behind (demo.md, "Tests").
func TestTheDemoStartsAndStopsCleanly(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("the demo needs tmux")
	}
	if testing.Short() {
		t.Skip("the demo takes a minute")
	}
	// The demo points this process at its own directory; t.Setenv puts every variable back afterwards. HOME is a
	// home of the test's own, standing for the person's, which the demo must leave untouched.
	realHome := t.TempDir()
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "TMUX_TMPDIR", "TMPDIR", "PATH"} {
		t.Setenv(name, os.Getenv(name))
	}
	t.Setenv("HOME", realHome)
	dir := filepath.Join(t.TempDir(), "demo")
	listen := freePort(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan Info, 1)
	done := make(chan error, 1)
	steps := newStepLog()
	go func() {
		done <- Run(ctx, Options{Dir: dir, Listen: listen, Ready: func(i Info) { ready <- i }, Progress: steps.add})
	}()
	var info Info
	select {
	case info = <-ready:
	case err := <-done:
		t.Fatalf("the demo stopped before it was ready: %v\n%s", err, steps)
	case <-time.After(3 * time.Minute):
		t.Fatalf("the demo was not ready within 3 minutes\n%s", steps)
	}
	t.Logf("the demo was ready:\n%s", steps)
	for name, want := range map[string]string{"HOME": dir, "XDG_CONFIG_HOME": dir, "TMUX_TMPDIR": dir} {
		if !strings.HasPrefix(os.Getenv(name), dir+string(filepath.Separator)) {
			t.Errorf("%s is %s, outside the demo's directory %s", name, os.Getenv(name), want)
		}
	}
	owner, err := newOwnerClient(ctx, info.URL, listen, info.Token)
	if err != nil {
		t.Fatal(err)
	}
	var machines struct {
		Machines []struct {
			Name      string `json:"name"`
			OS        string `json:"os"`
			Reachable bool   `json:"reachable"`
		} `json:"machines"`
	}
	if err := owner.call(ctx, http.MethodGet, "/v1/machines", nil, &machines); err != nil {
		t.Fatal(err)
	}
	if len(machines.Machines) != len(Fleet) {
		t.Fatalf("%d machines, want %d", len(machines.Machines), len(Fleet))
	}
	// Every session of the scenario runs, in its own pane, and reports a state.
	deadline := time.Now().Add(90 * time.Second)
	for {
		var list struct {
			Sessions []struct {
				State      string `json:"state"`
				TmuxSocket string `json:"tmux_socket"`
			} `json:"sessions"`
		}
		if err := owner.call(ctx, http.MethodGet, "/v1/sessions", nil, &list); err != nil {
			t.Fatal(err)
		}
		live := 0
		for _, s := range list.Sessions {
			if s.State != "ended" && s.State != "pending" && s.State != "starting" {
				live++
				if !strings.HasPrefix(s.TmuxSocket, dir+string(filepath.Separator)) {
					t.Fatalf("a session's tmux server is at %s, outside the demo's directory", s.TmuxSocket)
				}
			}
		}
		if live >= len(Sessions)-2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions run, want at least %d", live, len(Sessions)-2)
		}
		time.Sleep(500 * time.Millisecond)
	}
	// The history is there: 30 days of usage for the stats.
	var history json.RawMessage
	if err := owner.call(ctx, http.MethodGet, "/v1/usage/history", nil, &history); err != nil || len(history) < 100 {
		t.Errorf("no usage history: %v %s", err, history)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the demo stopped with %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the demo did not stop within a minute")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the demo left its directory: %v", err)
	}
	if entries, _ := os.ReadDir(realHome); len(entries) > 0 {
		t.Errorf("the demo wrote into the home it was started with: %d entries", len(entries))
	}
	if out, err := exec.Command("pgrep", "-f", "tmux.*"+regexp.QuoteMeta(dir)).Output(); err == nil {
		t.Errorf("a tmux server of the demo still runs: %s", out)
	}
	if conn, err := net.DialTimeout("tcp", listen, time.Second); err == nil {
		_ = conn.Close()
		t.Errorf("the demo's console still listens on %s", listen)
	}
}

// freePort finds a loopback port at MinPort or above that nothing listens on.
func freePort(t *testing.T) string {
	t.Helper()
	for port := MinPort + 500 + os.Getpid()%2000; port < 65000; port += 7 {
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		if ln, err := net.Listen("tcp", addr); err == nil {
			_ = ln.Close()
			return addr
		}
	}
	t.Fatal("no free port")
	return ""
}

// stepLog keeps the steps a starting demo reported, with when each began, so that a demo that is not ready says what
// it was still waiting for.
type stepLog struct {
	mu    sync.Mutex
	start time.Time
	steps []string
	at    []time.Duration
}

func newStepLog() *stepLog { return &stepLog{start: time.Now()} }

func (l *stepLog) add(step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.steps = append(l.steps, step)
	l.at = append(l.at, time.Since(l.start))
}

func (l *stepLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.steps) == 0 {
		return "it reported no step"
	}
	var b strings.Builder
	for i, s := range l.steps {
		fmt.Fprintf(&b, "  %6.1fs %s\n", l.at[i].Seconds(), s)
	}
	fmt.Fprintf(&b, "still waiting for: %s (for %.1fs)", l.steps[len(l.steps)-1], (time.Since(l.start) - l.at[len(l.at)-1]).Seconds())
	return b.String()
}
