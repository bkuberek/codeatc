package discovery_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestRealTmuxCodexWorkingRollout(t *testing.T) {
	wants := []string{"working", "idle", "working", "working", "working", "working", "working", "idle", "idle", "idle", "idle", "working", "idle", "working", "idle"}
	testRealTmuxCodexReplay(t, "working-replay.jsonl", wants, 3)
}

func TestRealTmuxCodexSameTurnCompaction(t *testing.T) {
	wants := []string{"working", "idle", "working", "working"}
	for range 27 {
		wants = append(wants, "working")
	}
	wants = append(wants, "idle")
	testRealTmuxCodexReplay(t, "compaction-replay.jsonl", wants, 10)
}

func testRealTmuxCodexReplay(t *testing.T, fixture string, wants []string, quietAt int) {
	t.Helper()
	env := newTmuxEnv(t)
	home := t.TempDir()
	agent := filepath.Join(env.base, "bin", "codex")
	copyExecutable(t, agent)
	raw, err := os.ReadFile(filepath.Join("codex", "testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	id, started := rolloutMeta(t, string(raw))
	path := filepath.Join(home, ".codex", "sessions", started.Format("2006/01/02"), "rollout-"+started.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	mustWrite(t, path, lines[0]+"\n")
	lock := filepath.Join(home, ".codex", "thread-writer-locks", id+".lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(env.base, "owner.pid")
	env.tmux("codeatc", "new-session", "-d", "-s", "example-worker", "env", "HOME="+home, fakeAgentEnv+"=codex-rollout", "ATC_FAKE_CODEX_LOCK="+lock, "ATC_FAKE_CODEX_PID="+pidFile, agent, "--no-daemon")
	lane, launch := protocol.NewULID(), protocol.NewULID()
	for k, v := range map[string]string{"@lab_lane": lane, "@lab_launch": launch, "@lab_generation": "1"} {
		env.tmux("codeatc", "set-option", "-t", "example-worker", k, v)
	}
	var owner proc.Proc
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, readErr := os.ReadFile(pidFile)
		table, tableErr := proc.System().Table(t.Context())
		if readErr == nil && tableErr == nil {
			pid, _ := strconv.Atoi(string(data))
			owner, _ = table.Get(pid)
			if owner.Comm == "codex" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("fake Codex did not acquire its writer lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	now := time.Now()
	cfg := discovery.Config{Home: home, StateDir: filepath.Join(home, "state"), TmuxTmpDir: env.base, UID: env.uid, Procs: scoped(owner.PID), Clock: func() time.Time { return now }}
	engine, err := discovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	engine.NoteLaunch(discovery.Launch{LaneID: lane, LaunchID: launch, Generation: 1, Provider: protocol.ProviderCodex, PID: owner.PID, ProcessStartedAt: owner.StartedAt()})
	check := func(want string) protocol.SessionRow {
		t.Helper()
		events := engine.Step(t.Context())
		everyEventIsUploadable(t, events)
		rows := engine.Snapshot().Rows
		if len(rows) != 1 {
			t.Fatalf("found %d sessions, want one", len(rows))
		}
		row := rows[0]
		if row.State != want || string(row.LaneID) != lane || row.Kind != protocol.KindManaged || row.ProviderSessionID != id {
			t.Fatalf("state = %s (%s), want %s; lane=%s kind=%s thread=%s", row.State, row.StateReason, want, row.LaneID, row.Kind, row.ProviderSessionID)
		}
		if want == protocol.StateWorking && (row.StateReason != "turn_started" || row.StateSource != protocol.SourceRollout) {
			t.Fatalf("working state evidence = %+v", row)
		}
		return row
	}
	check(protocol.StateStarting)
	for i, want := range wants {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := f.WriteString(lines[i+1] + "\n")
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			t.Fatalf("append: %v, %v", writeErr, closeErr)
		}
		now = now.Add(6 * time.Second)
		row := check(want)
		if i == quietAt {
			// A foreground command can write nothing for many minutes. Neither a
			// quiet rollout nor a discovery restart may turn that into idle.
			now = now.Add(18 * time.Minute)
			if after := check(protocol.StateWorking); after.StateAt != row.StateAt {
				t.Fatal("quiet tool changed its state timestamp")
			}
			if fixture == "compaction-replay.jsonl" {
				// Put task_started beyond discovery's bounded first read.
				// A long rollout can leave only same-turn compaction and
				// work evidence in the tail when discovery restarts.
				padding := `{"timestamp":"2025-11-08T16:10:00Z","type":"world_state","payload":{"padding":"` + strings.Repeat(" ", 2*discovery.FirstReadBytes) + `"}}` + "\n"
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				_, writeErr := f.WriteString(padding + strings.Join(lines[5:14], "\n") + "\n")
				closeErr := f.Close()
				if writeErr != nil || closeErr != nil {
					t.Fatalf("append compaction tail: %v, %v", writeErr, closeErr)
				}
			}
			engine.Flush()
			engine, err = discovery.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			check(protocol.StateWorking)
		}
	}
}
