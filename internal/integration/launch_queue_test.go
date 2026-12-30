package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	dterm "github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/fakeagent"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// The real atc CLI calls the daemon from a fake Claude CLI's real tmux pane; the queued worker starts
// through the real terminal handler and a fake provider CLI on another disposable tmux socket.
func TestQueuedLaunchStartsAfterCapacityAndExpiresWithANotice(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{launchWorkers: true})
	coordinator, _, _ := s.lanes()
	st, ctx := s.console.st, t.Context()
	maxWorkers, launchesPerHour := 3, 0
	p, err := st.CreateProject(ctx, store.NewProject{Slug: "queue", Name: "Queue", Autonomy: store.AutonomyAutonomous,
		AllowedMachineIDs: []string{s.id}, MaxWorkers: &maxWorkers, LaunchesPerHour: &launchesPerHour,
		Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo"}}}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	s.owner.do(http.MethodPost, "/v1/machines/"+s.id+"/allow-workers", map[string]bool{"allow_workers": true}, nil)
	workerCap := 1
	if _, err := st.SetWorkerCap(ctx, s.id, &workerCap, ownerLogin); err != nil {
		t.Fatal(err)
	}
	// A launch needs a Git repository at its checkout, so the fixture makes one.
	checkout := filepath.Join(s.home.root, "repo")
	initGit := exec.CommandContext(ctx, "git", "init", "-q", "-b", "main", checkout)
	initGit.Env = []string{"HOME=" + s.home.root, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := initGit.CombinedOutput(); err != nil {
		t.Fatalf("fixture Git failed: %v %s", err, out)
	}
	if err := st.SetRepositoryCheckout(ctx, *p.HomeRepositoryID, s.id, checkout, ownerLogin); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s.console.dbURL, "UPDATE sessions SET project_id=$2, role='coordinator' WHERE lane_id=$1", coordinator, p.ID)
	blocker, _, err := st.CreateLaunch(ctx, store.LaunchRequest{LaunchID: st.NewID(), MachineID: s.id, ProjectID: p.ID, Provider: store.ProviderClaude,
		Role: store.RoleWorker, Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor})
	if err != nil {
		t.Fatal(err)
	}
	launch := func(name string) protocol.LabLaunchReply {
		t.Helper()
		result := s.alphaCtl.run(s.env(), s.atc, "launch", "--json", "--queue", "--ttl", "1m", "--machine", "omega", "--provider", "claude", "--mode", "checkout", "--name", name, "Implement an example change")
		if result.status != 0 {
			t.Fatalf("atc launch = %d %s", result.status, result.output)
		}
		var reply protocol.LabLaunchReply
		if err := json.Unmarshal([]byte(strings.TrimSpace(result.output)), &reply); err != nil {
			t.Fatal(err)
		}
		if !reply.Queued || reply.QueueID == "" {
			t.Fatalf("expected queue: %+v", reply)
		}
		return reply
	}
	first := launch("First example worker")
	s.console.Stop()
	s.console.Start()
	if _, _, err := st.EndSession(ctx, blocker.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "queued work to become a pending launch after console restart and room opens", func() bool {
		entry, err := st.GetQueuedLaunch(ctx, first.QueueID)
		return err == nil && entry.State == "started" && entry.LaneID != nil
	})
	var started store.Session
	eventually(t, "dequeued fake CLI to start in real tmux", func() bool {
		started, err = st.GetSessionByLaunchID(ctx, first.LaunchID)
		return err == nil && started.PID != nil && started.TmuxTarget != nil && started.State != store.StateEnded && started.State != store.StatePending
	})
	table, err := proc.System().Table(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if process, ok := table.Get(*started.PID); !ok || process.StartedAt() != *started.ProcessStartedAt {
		t.Fatal("launched CLI process is not running")
	}
	if started.CoordinatorLaneID == nil || *started.CoordinatorLaneID != coordinator {
		t.Fatalf("lost coordinator link: %+v", started)
	}
	// Keep the next request blocked independently of discovery's synthetic process scope.
	workerCap = 0
	if _, err := st.SetWorkerCap(ctx, s.id, &workerCap, ownerLogin); err != nil {
		t.Fatal(err)
	}
	second := launch("Second example worker")
	// Make the persisted deadline due without a wall-clock sleep; fake-clock unit tests exercise the duration itself.
	now := st.Now().UnixMilli()
	storetest.Exec(t, s.console.dbURL, "UPDATE launch_queue SET created_at=$2, expires_at=$3 WHERE id=$1", second.QueueID, now-time.Minute.Milliseconds(), now)
	eventually(t, "expiry and its notice to reach the real coordinator socket", func() bool {
		entry, err := st.GetQueuedLaunch(ctx, second.QueueID)
		if err != nil || entry.State != "expired" {
			return false
		}
		for _, text := range s.alphaSock.contents(t) {
			if strings.Contains(text, "Second example worker did not start on omega within 1m0s") {
				return true
			}
		}
		return false
	})
}

// launchHandler enables actual worker launches for integration scenes that request them.
func (m *machine) launchHandler() daemon.DesiredHandler {
	t := m.t
	t.Helper()
	dir := t.TempDir()
	fake := filepath.Join(dir, "fakecli")
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	build := exec.Command(goBin, "build", "-o", fake, "../daemon/terminal/testdata/fakecli")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fake CLI: %v\n%s", err, output)
	}
	for _, name := range []string{"claude", "codex"} {
		if _, err := fakeagent.Install(fake, dir, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"tmux", "git"} {
		binary, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(binary, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	const socket = "queue-launch"
	tmuxtest.Own(t, tmuxtest.Socket(m.tmux.base, socket))
	handler := dterm.New(dterm.Config{SocketName: socket, TmuxTmpDir: m.tmux.base, Home: m.home.root,
		Scopes: tmuxtest.NoScopes{},
		Prober: &daemon.Prober{Dirs: []string{dir}, Timeout: 10 * time.Second},
		Environ: func() []string {
			return []string{"HOME=" + m.home.root, "USER=tester", "SHELL=/bin/sh", "PATH=" + dir + ":/usr/bin:/bin"}
		},
		Timing: dterm.Timing{StartWatch: []time.Duration{100 * time.Millisecond}, SweepHour: -1},
	})
	t.Cleanup(func() {
		handler.Wait()

	})
	return handler
}
