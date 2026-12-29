package discovery_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type screenSource struct {
	dtmux.Source
	view  string
	err   error
	reads int
}

func (s *screenSource) Screen(context.Context, string, string) (string, error) {
	s.reads++
	return s.view, s.err
}

func promptCapture(t testing.TB, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "tmux", "testdata", "command-prompts", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The original event sequence was not retained. This synthetic replay models a
// message handed off mid-turn followed by a final answer without task_complete.
func TestCodexIdleScreenAfterMessageHandoff(t *testing.T) {
	screen := &screenSource{view: promptCapture(t, "codex-0.172.0-real-idle-placeholder.ansi")}
	r := newRigWith(t, caseNamed(t, codexIdle), func(cfg *discovery.Config) {
		screen.Source, cfg.Tmux = cfg.Tmux, screen
	})
	paths, err := filepath.Glob(filepath.Join(r.home, ".codex", "sessions", "*", "*", "*", "*.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("rollouts=%v: %v", paths, err)
	}
	appendRollout := func(payload string) {
		t.Helper()
		f, err := os.OpenFile(paths[0], os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := f.WriteString(payload + "\n")
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	appendRollout(`{"timestamp":"2025-11-08T17:00:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"example-turn"}}`)
	appendRollout(`{"timestamp":"2025-11-08T17:00:01Z","type":"response_item","payload":{"type":"message","role":"user"}}`)
	appendRollout(`{"timestamp":"2025-11-08T17:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer"}}`)
	check := func(want, reason string) {
		t.Helper()
		rows := r.engine.Snapshot().Rows
		if len(rows) != 1 || rows[0].State != want || (reason != "" && rows[0].StateReason != reason) {
			t.Fatalf("rows=%+v, want %s (%s)", rows, want, reason)
		}
	}
	r.step(0)
	check(protocol.StateWorking, "turn_started")
	r.step(24 * time.Second)
	check(protocol.StateWorking, "turn_started")
	r.step(6 * time.Second)
	check(protocol.StateIdle, "idle_by_screen")
	// New work wins immediately, even if the terminal has not redrawn yet.
	appendRollout(`{"timestamp":"2025-11-08T17:01:00Z","type":"response_item","payload":{"type":"function_call"}}`)
	r.step(6 * time.Second)
	check(protocol.StateWorking, "turn_started")
	// Failure breaks the debounce rather than manufacturing idle evidence.
	screen.err = errors.New("capture unavailable")
	r.step(31 * time.Second)
	check(protocol.StateWorking, "turn_started")
	screen.err = nil
	r.step(6 * time.Second)
	check(protocol.StateWorking, "turn_started")
	r.step(30 * time.Second)
	check(protocol.StateIdle, "idle_by_screen")
}

func TestClaudeScreenDialogOverridesWorking(t *testing.T) {
	screen := &screenSource{}
	r := newRigWith(t, caseNamed(t, claudeWorking), func(cfg *discovery.Config) {
		screen.Source, cfg.Tmux = cfg.Tmux, screen
	})
	// The fixture's completed main turn and shell registry normally derive idle.
	// A background task can still own a blocking permission dialog.
	screen.view = "Do you want to proceed?\n❯ 1. Yes\n  2. No\nEsc to cancel"
	r.step(0)
	row := r.engine.Snapshot().Rows[0]
	if row.State != protocol.StateWaitingForInput || row.StateReason != protocol.StateReasonAwaitingPermission {
		t.Fatalf("dialog state=%+v", row)
	}
	if row.StateSource != protocol.SourceProcess {
		t.Fatalf("source=%s", row.StateSource)
	}
	// Background activity can update the registry while the dialog stays open.
	// Keep the observed dialog authoritative between scheduled captures.
	path := filepath.Join(r.home, ".claude", "sessions", "207.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	reg["status"], reg["statusUpdatedAt"] = "busy", r.now.Add(2*time.Second).UnixMilli()
	raw, err = json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, string(raw))
	reads := screen.reads
	r.step(2 * time.Second)
	if row := r.engine.Snapshot().Rows[0]; row.State != protocol.StateWaitingForInput || screen.reads != reads {
		t.Fatalf("registry activity hid a visible dialog or exceeded capture cadence: state=%s captures=%d, want %d", row.State, screen.reads, reads)
	}
	screen.view = promptCapture(t, "claude-2.1.353-default-idle-empty.ansi")
	r.step(6 * time.Second)
	if row := r.engine.Snapshot().Rows[0]; row.State != protocol.StateWorking {
		t.Fatalf("dismissed dialog=%+v", row)
	}
}

func TestClaudeBusyScreenNeverBecomesIdle(t *testing.T) {
	screen := &screenSource{view: promptCapture(t, "claude-2.1.353-default-busy-empty.ansi")}
	r := workingRig(t)
	engine, err := discovery.New(discovery.Config{Home: r.home, Procs: r.procs, Tmux: screen, Clock: func() time.Time { return r.now }})
	if err != nil {
		t.Fatal(err)
	}
	screen.Source = r.tmux
	r.engine = engine
	r.step(0)
	r.step(time.Minute)
	if row := r.engine.Snapshot().Rows[0]; row.State != protocol.StateWorking {
		t.Fatalf("busy screen=%+v", row)
	}
}
