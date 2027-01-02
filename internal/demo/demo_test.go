package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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

	"github.com/bkuberek/codeatc/internal/checkout"
	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/health"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// A copy of the test binary started under an actor's name is that actor, as atc-tower is in the demo.
func TestMain(m *testing.M) {
	if actor.Is(os.Args[0]) {
		os.Exit(actor.Main(os.Args[0], os.Args[1:]))
	}
	os.Exit(m.Run())
}

// The invented machines have the health demo.md gives them, at every time of day and with up to four sessions
// working: vega a warning for its swap, kepler critical for its disk, the others ok, and every machine keeps its
// capacity.
func TestTheInventedMachinesHaveTheirHealth(t *testing.T) {
	start := time.Date(2026, time.December, 13, 15, 0, 0, 0, time.UTC)
	want := map[string][]string{"vega": {"swap_used_high"}, "kepler": {"disk_free_low"}}
	wantState := map[string]string{"vega": health.StateWarning, "kepler": health.StateCritical}
	for _, m := range Fleet {
		boot := start.Add(-time.Duration(m.UptimeDays) * 24 * time.Hour)
		for i := range 48 {
			at := start.Add(time.Duration(i) * 30 * time.Minute)
			for working := range 5 {
				sample := sampleAt(m, "/home/user", at, boot, working)
				report := &protocol.ResourceReport{
					IntervalMs: 10_000, Capacity: daemon.Capacity(sample, true),
					Machine: protocol.MachineReport{Cores: sample.Cores, MachineLoad: sample.Load, MachineReadings: sample.Readings, Volumes: sample.Volumes},
				}
				if err := report.Validate(); err != nil {
					t.Fatalf("%s: the report does not validate: %v", m.Name, err)
				}
				if !report.Capacity.Available {
					t.Fatalf("%s at %s with %d working has no capacity: %v", m.Name, at.Format("15:04"), working, report.Capacity.Reasons)
				}
				atMillis := at.UnixMilli()
				got := health.Evaluate(health.Input{Status: health.StatusReachable, OS: m.OS, Report: report, ReportedAt: &atMillis, Now: atMillis})
				codes := []string{}
				for _, r := range got.Reasons {
					codes = append(codes, r.Code)
				}
				state := wantState[m.Name]
				if state == "" {
					state = health.StateOK
				}
				if got.State != state || !slices.Equal(codes, want[m.Name]) {
					t.Fatalf("%s at %s with %d working: %s %v (%+v), want %s %v", m.Name, at.Format("15:04"), working, got.State, codes, got.Reasons, state, want[m.Name])
				}
				if up := sample.Readings.UptimeMs; up == nil || *up != at.Sub(boot).Milliseconds() {
					t.Fatalf("%s: uptime %v", m.Name, up)
				}
				if (m.OS == "darwin") != (sample.Readings.CPUPressureSomeAvg60 == nil) {
					t.Fatalf("%s: pressures present only on Linux: %+v", m.Name, sample.Readings)
				}
			}
		}
	}
}

// The disks of the invented machines: a home that holds the checkouts has three roles, and atlas keeps them on a disk
// of its own.
func TestTheInventedMachinesHaveTheirDisks(t *testing.T) {
	at := time.Date(2026, time.December, 13, 15, 0, 0, 0, time.UTC)
	for _, m := range Fleet {
		volumes := sampleAt(m, "/home/user", at, at.Add(-time.Hour), 0).Volumes
		if m.Name == "atlas" {
			if len(volumes) != 2 || !slices.Equal(volumes[0].Roles, []string{"home", "worktrees"}) ||
				volumes[1].Path != "/home/user/src" || !slices.Equal(volumes[1].Roles, []string{"projects"}) || volumes[1].TotalBytes != 7452<<30 {
				t.Errorf("atlas volumes = %+v", volumes)
			}
			continue
		}
		if len(volumes) != 1 || !slices.Equal(volumes[0].Roles, []string{"home", "worktrees", "projects"}) {
			t.Errorf("%s volumes = %+v", m.Name, volumes)
		}
	}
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
			if p.Slug == "quill" {
				continue
			} // The ledger is verified against real local Git below.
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
	stopped := false
	t.Cleanup(func() {
		cancel()
		if !stopped {
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("demo cleanup: %v", err)
				}
			case <-time.After(time.Minute):
				t.Error("demo cleanup did not finish")
			}
		}
	})
	steps := newStepLog()
	go func() {
		done <- Run(ctx, Options{Dir: dir, Listen: listen, Ready: func(i Info) { ready <- i }, Progress: steps.add})
	}()
	var info Info
	select {
	case info = <-ready:
	case err := <-done:
		stopped = true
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
			Health    struct {
				State   string `json:"state"`
				Reasons []struct {
					Code string `json:"code"`
				} `json:"reasons"`
			} `json:"health"`
		} `json:"machines"`
	}
	// Each machine's atcd reports in its first seconds; its health then is the one demo.md gives it.
	healthDeadline := time.Now().Add(30 * time.Second)
	for {
		if err := owner.call(ctx, http.MethodGet, "/v1/machines", nil, &machines); err != nil {
			t.Fatal(err)
		}
		known := len(machines.Machines) == len(Fleet)
		for _, m := range machines.Machines {
			known = known && m.Health.State != health.StateUnknown
		}
		if known {
			break
		}
		if time.Now().After(healthDeadline) {
			t.Fatalf("machines = %+v, want each with a health", machines.Machines)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(machines.Machines) != len(Fleet) {
		t.Fatalf("%d machines, want %d", len(machines.Machines), len(Fleet))
	}
	for _, m := range machines.Machines {
		want := map[string]string{"vega": health.StateWarning, "kepler": health.StateCritical}[m.Name]
		if want == "" {
			want = health.StateOK
		}
		if m.Health.State != want {
			t.Errorf("%s health = %s %+v, want %s", m.Name, m.Health.State, m.Health.Reasons, want)
		}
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
	// The new fleet facts survive the real discovery/upload path.
	featureDeadline := time.Now().Add(100 * time.Second)
	for {
		var list struct {
			Sessions []struct {
				Parent  *string  `json:"parent_lane_id"`
				ForLane string   `json:"for_lane"`
				Context *float64 `json:"context_pct"`
			} `json:"sessions"`
		}
		if err := owner.call(ctx, http.MethodGet, "/v1/sessions", nil, &list); err != nil {
			t.Fatal(err)
		}
		nested, reviewer, contextFull := false, false, false
		for _, s := range list.Sessions {
			nested = nested || (s.Parent != nil && *s.Parent != "")
			reviewer = reviewer || s.ForLane != ""
			contextFull = contextFull || (s.Context != nil && *s.Context >= 92 && *s.Context < 100)
		}
		if nested && reviewer && contextFull {
			break
		}
		if time.Now().After(featureDeadline) {
			t.Fatalf("feature facts: nested=%v reviewer=%v context=%v", nested, reviewer, contextFull)
		}
		time.Sleep(200 * time.Millisecond)
	}
	queueDeadline := time.Now().Add(10 * time.Second)
	for {
		var queue protocol.QueueReply
		if err := owner.call(ctx, http.MethodGet, "/v1/launch-queue", nil, &queue); err != nil {
			t.Fatal(err)
		}
		if len(queue.Entries) != 1 || queue.Entries[0].Machine != "kepler" || queue.Entries[0].RequestedByKind != "session" {
			t.Fatalf("queued launch: %+v", queue)
		}
		if slices.ContainsFunc(queue.Entries[0].LastReasons, func(block protocol.LaunchBlock) bool { return block.Code == protocol.BlockProjectPolicy }) {
			break
		}
		if time.Now().After(queueDeadline) {
			t.Fatal("the queued launch has no ground stop reason")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var projects struct {
		Projects []struct {
			Slug    string `json:"slug"`
			Paused  bool   `json:"paused"`
			Streams []struct {
				Slug       string `json:"slug"`
				MaxWorkers *int   `json:"max_workers"`
			} `json:"streams"`
			Economy struct {
				BudgetGuard bool     `json:"budget_guard"`
				DailyCap    *float64 `json:"daily_spend_cap_usd"`
			} `json:"economy"`
		} `json:"projects"`
	}
	if err := owner.call(ctx, http.MethodGet, "/v1/projects", nil, &projects); err != nil {
		t.Fatal(err)
	}
	paused := false
	for _, project := range projects.Projects {
		paused = paused || project.Slug == "quill" && project.Paused
		// Harbor has streams and a daily cap, so a project's Overview shows them (demo.md, "Scenario").
		if project.Slug != "harbor" {
			continue
		}
		var slugs []string
		for _, s := range project.Streams {
			slugs = append(slugs, s.Slug)
		}
		if strings.Join(slugs, ",") != "payments,orders,web" || project.Streams[0].MaxWorkers == nil || *project.Streams[0].MaxWorkers != 2 {
			t.Errorf("Harbor's streams = %v", slugs)
		}
		if !project.Economy.BudgetGuard || project.Economy.DailyCap == nil || *project.Economy.DailyCap != 500 {
			t.Errorf("Harbor's budget guard = %+v", project.Economy)
		}
	}
	if !paused {
		t.Error("Quill has no ground stop")
	}
	var notifications struct {
		Destinations []struct {
			Label   string `json:"label"`
			Enabled bool   `json:"enabled"`
		} `json:"destinations"`
	}
	if err := owner.call(ctx, http.MethodGet, "/v1/notifications", nil, &notifications); err != nil {
		t.Fatal(err)
	}
	if len(notifications.Destinations) != 1 || notifications.Destinations[0].Label != "Demo alerts" || notifications.Destinations[0].Enabled {
		t.Fatalf("notification destination: %+v", notifications)
	}
	// The history is there: 30 days of usage for the stats.
	var history json.RawMessage
	if err := owner.call(ctx, http.MethodGet, "/v1/usage/history", nil, &history); err != nil || len(history) < 100 {
		t.Errorf("no usage history: %v %s", err, history)
	}

	cancel()
	select {
	case err := <-done:
		stopped = true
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

func TestLedgerShowsLanesAndStaleReviewedHead(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTree(dir, map[string]string{"tasks/ledger.md": quillLedger("HEAD")}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "Initial ledger"}} {
		if err := gitRun(t.Context(), git, dir, now, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := seedLedger(t.Context(), git, dir, now); err != nil {
		t.Fatal(err)
	}
	reader, err := work.NewReader(protocol.WorkRead{Kind: "files", Ref: "tasks/ledger.md", Config: []byte(`{"layout":"table"}`), CheckoutPath: dir,
		DefaultRepository: "quill", Repositories: []protocol.WorkRepository{{Slug: "quill", CheckoutPath: dir, DefaultBranch: "main"}}}, work.Env{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"Q-5", "Q-7", "Q-8", "Q-9"} {
		item, err := reader.Item(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if id == "Q-8" && (item.Head == nil || !item.Head.Stale || item.Head.Branch != "demo/admonitions") {
			t.Fatalf("reviewed head: %+v", item.Head)
		}
		if id == "Q-7" && item.Assignee != "Search" {
			t.Fatalf("search lane: %+v", item)
		}
		if id == "Q-8" && item.Assignee != "Publishing" {
			t.Fatalf("publishing lane: %+v", item)
		}
	}
}

func TestObservedHelperTakesConsoleAssignment(t *testing.T) {
	parent, assigned := protocol.NewULID(), protocol.NewULID()
	helper := &liveRow{row: protocol.SessionRow{Kind: protocol.KindObserved, PID: 42, ProcessStartedAt: 1234, ParentLaneID: parent}}
	managed := &liveRow{row: protocol.SessionRow{Kind: protocol.KindManaged, PID: 43, ProcessStartedAt: 1234}}
	s := &source{rows: map[string]*liveRow{"helper": helper, "managed": managed}}
	if events := s.usageSession(helper, time.Now(), true); len(events) != 0 {
		t.Fatal("unassigned helper emitted usage")
	}
	s.AssignLanes([]protocol.LaneAssignment{{PID: 42, ProcessStartedAt: 1234, LaneID: assigned, Generation: 1}, {PID: 43, ProcessStartedAt: 1234, LaneID: protocol.NewULID(), Generation: 2}})
	if s.rows[assigned] != helper || s.rows["helper"] != nil || helper.row.ParentLaneID != parent || string(helper.row.LaneID) != assigned {
		t.Fatal("observed identity or parent lost")
	}
	if managed.row.Generation != 0 || s.rows["managed"] != managed {
		t.Fatal("managed identity changed")
	}
}

func TestNearCompactionContextRemainsBounded(t *testing.T) {
	s := &source{}
	window := contextWindow(protocol.ProviderClaude)
	r := &liveRow{row: protocol.SessionRow{LaneID: protocol.NullString(protocol.NewULID()), Provider: protocol.ProviderClaude, Generation: 1}, contextBase: window * 92 / 100, usage: usageCounters{Input: 1}}
	for _, cache := range []int64{0, window * 100} {
		r.usage.CacheRead = cache
		events := s.usageSession(r, time.Now(), true)
		if len(events) != 1 {
			t.Fatalf("usage events: %d", len(events))
		}
		data := events[0].Data.(protocol.UsageSession)
		if *data.ContextPct < 92 || *data.ContextPct >= 100 || *data.ContextUsedTokens >= window {
			t.Fatalf("context escaped bounds: %v", *data.ContextPct)
		}
	}
}

// journalCheck enforces the upload contract before a heartbeat can mask a bad event.
type journalCheck struct {
	daemon.Host
	t      *testing.T
	events []protocol.Event
}

func (h *journalCheck) Emit(_ context.Context, spec daemon.EventSpec) (protocol.Event, error) {
	raw, err := json.Marshal(spec.Data)
	if err != nil {
		return protocol.Event{}, err
	}
	event := protocol.Event{ID: protocol.NewULID(), Seq: int64(len(h.events) + 1), Type: spec.Type, OccurredAt: spec.At.UnixMilli(), LaneID: protocol.NullString(spec.LaneID), Generation: spec.Generation, Data: raw}
	if err := event.ValidateUpload(); err != nil {
		h.t.Error(err)
		return event, err
	}
	h.events = append(h.events, event)
	return event, nil
}

func (h *journalCheck) Logger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestObservedHelperJournalsBeforeAndAfterAssignment(t *testing.T) {
	trueBin, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	helper := &liveRow{row: protocol.SessionRow{Kind: protocol.KindObserved, Generation: 1, Provider: protocol.ProviderCodex,
		PID: os.Getpid(), ProcessStartedAt: now.UnixMilli(), State: protocol.StateIdle, StateAt: now.UnixMilli(),
		TmuxConsole: true, TmuxTarget: "helper:0.0"}}
	source := newSource("alpha", trueBin, "unused", nil)
	source.rows["helper"] = helper
	host := &journalCheck{t: t}
	source.cycle(t.Context(), host)
	assigned := protocol.NewULID()
	source.AssignLanes([]protocol.LaneAssignment{{PID: helper.row.PID, ProcessStartedAt: helper.row.ProcessStartedAt, LaneID: assigned, Generation: 1}})
	source.cycle(t.Context(), host)
	if len(host.events) != 2 || host.events[0].Generation != 0 || host.events[0].LaneID != "" || string(host.events[1].LaneID) != assigned || host.events[1].Generation != 1 {
		t.Fatalf("unexpected journal envelopes: %+v", host.events)
	}
}

// A seeded checkout names its repository among its remotes, so atcd reports it ready, as a real clone would be, and
// the project page's checkouts matrix marks it checked out (demo.md, "Scenario").
func TestSeededCheckoutsAreReady(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	const url = "git@github.com:example/repo.git"
	origin := filepath.Join(root, "remotes", "repo.git")
	if err := gitRun(t.Context(), git, "", now, "init", "-q", "--bare", "-b", "main", origin); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alpha", "beta"} {
		dir := filepath.Join(root, name, "src", "repo")
		if err := writeTree(dir, map[string]string{"README.md": "# repo\n"}); err != nil {
			t.Fatal(err)
		}
		if err := gitInit(t.Context(), git, dir, origin, url, now); err != nil {
			t.Fatal(err)
		}
		if got := checkout.Check(t.Context(), checkout.Git{Path: git, Env: checkout.GitEnv(os.Environ())}, url, dir, nil); got != protocol.CheckoutReady {
			t.Fatalf("the checkout on %s is %q, want %q", name, got, protocol.CheckoutReady)
		}
	}
}
