package discovery_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/claude"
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

// codexScreenRig lays out codexIdle with screen as its tmux source, and returns a writer that appends a
// record to its rollout. @NOW in a record stands for the rig's clock: a record dated in the future
// would count as activity in every cycle.
func codexScreenRig(t *testing.T, screen *screenSource) (*rig, func(string)) {
	t.Helper()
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
		_, writeErr := f.WriteString(strings.ReplaceAll(payload, "@NOW", r.now.Format(time.RFC3339Nano)) + "\n")
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	return r, appendRollout
}

// The original event sequence was not retained. This synthetic replay models a
// message handed off mid-turn followed by a final answer without task_complete.
func TestCodexIdleScreenAfterMessageHandoff(t *testing.T) {
	screen := &screenSource{view: promptCapture(t, "codex-0.172.0-real-idle-placeholder.ansi")}
	r, appendRollout := codexScreenRig(t, screen)
	appendRollout(`{"timestamp":"@NOW","type":"event_msg","payload":{"type":"task_started","turn_id":"example-turn"}}`)
	appendRollout(`{"timestamp":"@NOW","type":"response_item","payload":{"type":"message","role":"user"}}`)
	appendRollout(`{"timestamp":"@NOW","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer"}}`)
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
	appendRollout(`{"timestamp":"@NOW","type":"response_item","payload":{"type":"function_call"}}`)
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
	// The fixture's main turn has finished, and its shell registry derives idle.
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
	// Dismissed, the provider state decides again: the registry now says busy after the main turn
	// finished, which is background work (Claude Code derivation, rule 2), so working.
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

func onlyRow(t *testing.T, r *rig) protocol.SessionRow {
	t.Helper()
	rows := r.engine.Snapshot().Rows
	if len(rows) != 1 {
		t.Fatalf("rows=%+v", rows)
	}
	return rows[0]
}

// A Codex turn running one long foreground command writes no rollout record and keeps the empty
// composer and its idle footer. Its working status row keeps it working (real Codex 0.172.0 captures).
func TestCodexBusyScreenNeverBecomesIdle(t *testing.T) {
	for _, name := range []string{"codex-0.172.0-real-busy-empty.ansi", "codex-0.172.0-real-busy-command.ansi", "codex-0.172.0-real-busy-narrow.ansi", "codex-0.172.0-real-busy-draft.ansi"} {
		// The captures show a configuration warning; without one, the footer is the plain idle footer.
		for _, notice := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s notice=%v", name, notice), func(t *testing.T) {
				view := promptCapture(t, name)
				if !notice {
					view = withoutNotice(t, view)
				}
				screen := &screenSource{view: view}
				r, appendRollout := codexScreenRig(t, screen)
				appendRollout(`{"timestamp":"@NOW","type":"event_msg","payload":{"type":"task_started","turn_id":"example-turn"}}`)
				r.step(0)
				for range 24 {
					r.step(5 * time.Second)
					if row := onlyRow(t, r); row.State != protocol.StateWorking {
						t.Fatalf("busy screen=%+v", row)
					}
				}
			})
		}
	}
}

// codexNotice is the notice Codex aligns to the right of its idle footer, here a configuration warning.
var codexNotice = regexp.MustCompile(` +(?:\x1b\[[0-9;]*m)*⚠ .*to view`)

// withoutNotice removes Codex's right-aligned footer notice, or the abbreviated one of a narrow pane, if
// the capture shows one.
func withoutNotice(t *testing.T, view string) string {
	t.Helper()
	out := codexNotice.ReplaceAllString(view, "")
	out = regexp.MustCompile(` ⚠ .*f2`).ReplaceAllString(out, "")
	if strings.Contains(out, "⚠") {
		t.Fatal("a notice remains")
	}
	return out
}

// Work the screen does not show, such as a command's CPU time, advances last_activity_at, and an
// advance restarts the idle debounce, also after the screen made the session idle.
func TestScreenIdleWaitsForActivityToStop(t *testing.T) {
	screen := &screenSource{view: promptCapture(t, "codex-0.172.0-real-idle-after-turn.ansi")}
	r, appendRollout := codexScreenRig(t, screen)
	appendRollout(`{"timestamp":"@NOW","type":"event_msg","payload":{"type":"task_started","turn_id":"example-turn"}}`)
	r.step(0)
	pid := onlyRow(t, r).PID
	cpu := time.Duration(0)
	r.procs.CPUOf = map[int]time.Duration{pid: cpu}
	busy := func(steps int) {
		t.Helper()
		for range steps {
			cpu += 3 * time.Second
			r.procs.CPUOf = map[int]time.Duration{pid: cpu}
			r.step(discovery.ProcessScanInterval)
			if row := onlyRow(t, r); row.State != protocol.StateWorking {
				t.Fatalf("idle while CPU advanced: %+v", row)
			}
		}
	}
	busy(20)
	for range 12 {
		r.step(discovery.ProcessScanInterval)
	}
	if row := onlyRow(t, r); row.State != protocol.StateIdle || row.StateReason != discovery.ReasonIdleByScreen {
		t.Fatalf("quiet idle screen=%+v", row)
	}
	busy(5)
}

// Claude Code derivation, rule 2: a registry that says busy after the main turn finished is background
// work (a background agent), and the free main prompt never makes it idle. A main turn that runs and
// misses its completion is still corrected.
func TestClaudeBackgroundWorkIsNotIdleByScreen(t *testing.T) {
	screen := &screenSource{view: promptCapture(t, "claude-2.1.353-real-idle-after-turn.ansi")}
	r := workingRig(t)
	engine, err := discovery.New(discovery.Config{Home: r.home, Procs: r.procs, Tmux: screen, Clock: func() time.Time { return r.now }})
	if err != nil {
		t.Fatal(err)
	}
	screen.Source, r.engine = r.tmux, engine
	r.step(0)
	for range 24 {
		r.step(5 * time.Second)
		if row := onlyRow(t, r); row.State != protocol.StateWorking || row.StateReason != "turn_started" {
			t.Fatalf("background work=%+v", row)
		}
	}
	raw, err := os.ReadFile(filepath.Join(r.home, ".claude", "sessions", "207.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(r.home, ".claude", "projects", claude.EncodeProjectDir(reg["cwd"].(string)), reg["sessionId"].(string)+".jsonl")
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"assistant","timestamp":"` + r.now.Format(time.RFC3339Nano) + `","message":{"id":"msg_example","model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Bash"}],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n")
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	r.step(5 * time.Second)
	if row := onlyRow(t, r); row.State != protocol.StateWorking {
		t.Fatalf("main turn=%+v", row)
	}
	for range 7 {
		r.step(5 * time.Second)
	}
	if row := onlyRow(t, r); row.State != protocol.StateIdle || row.StateReason != discovery.ReasonIdleByScreen {
		t.Fatalf("main turn missed its completion=%+v", row)
	}
}

// A dialog Claude Code shows before its first prompt counts only while the provider has said nothing: the login menu
// typed with /login, or any start dialog, in a session whose provider decided a state is not awaiting_dialog.
func TestClaudeStartDialogNeedsAnUndecidedProvider(t *testing.T) {
	for _, capture := range []string{"login", "mcp", "adddir"} {
		t.Run(capture, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "tmux", "testdata", "first-run", "claude-2.1.353-"+capture+".ansi"))
			if err != nil {
				t.Fatal(err)
			}
			screen := &screenSource{view: string(raw)}
			r := newRigWith(t, caseNamed(t, claudeWorking), func(cfg *discovery.Config) {
				screen.Source, cfg.Tmux = cfg.Tmux, screen
			})
			r.step(0)
			row := r.engine.Snapshot().Rows[0]
			if screen.reads == 0 {
				t.Fatal("the screen was never read")
			}
			if row.StateReason == protocol.StateReasonAwaitingDialog {
				t.Fatalf("a decided session reads as a start dialog: %+v", row)
			}
		})
	}
}

// G43: Claude Code reports a /compact as busy, like any turn; its compaction spinner, the busy status row above the
// input, gives the working session the reason compacting, dated after the state it replaces, and the reason goes
// back to the provider's once the spinner is gone.
func TestClaudeCompactionSpinnerIsCompacting(t *testing.T) {
	screen := &screenSource{view: promptCapture(t, "claude-2.1.353-default-busy-empty.ansi")}
	r := workingRig(t)
	engine, err := discovery.New(discovery.Config{Home: r.home, Procs: r.procs, Tmux: screen, Clock: func() time.Time { return r.now }})
	if err != nil {
		t.Fatal(err)
	}
	screen.Source = r.tmux
	r.engine = engine
	r.step(0)
	before := onlyRow(t, r)
	if before.State != protocol.StateWorking || before.StateReason == protocol.StateReasonCompacting {
		t.Fatalf("busy screen=%+v", before)
	}
	screen.view = promptCapture(t, "claude-2.1.353-compacting.ansi")
	r.step(6 * time.Second)
	during := onlyRow(t, r)
	if during.State != protocol.StateWorking || during.StateReason != protocol.StateReasonCompacting || during.StateSource != protocol.SourceProcess {
		t.Fatalf("compacting screen=%+v", during)
	}
	if during.StateAt <= before.StateAt {
		t.Fatalf("compacting dated %d, not after %d", during.StateAt, before.StateAt)
	}
	screen.view = promptCapture(t, "claude-2.1.353-default-busy-empty.ansi")
	r.step(6 * time.Second)
	after := onlyRow(t, r)
	if after.State != protocol.StateWorking || after.StateReason == protocol.StateReasonCompacting || after.StateAt <= during.StateAt {
		t.Fatalf("after the compaction=%+v (compacting dated %d)", after, during.StateAt)
	}
}
