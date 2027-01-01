package merge_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

var t0 = time.Date(2025, 11, 8, 16, 0, 0, 0, time.UTC)

func p(pid, ppid int, comm string, opts ...func(*proc.Proc)) proc.Proc {
	pr := proc.Proc{PID: pid, PPID: ppid, Comm: comm, Start: t0, StartKey: proc.FormatLstart(t0)}
	for _, o := range opts {
		o(&pr)
	}
	return pr
}

func tty(name string) func(*proc.Proc) { return func(pr *proc.Proc) { pr.TTY = name } }
func exe(path string) func(*proc.Proc) { return func(pr *proc.Proc) { pr.Exe = path } }

func TestClaudeDerivationFromTheRegistry(t *testing.T) {
	tests := []struct {
		status, waitingFor string
		wantState, reason  string
		warnings           []string
	}{
		{"idle", "", protocol.StateIdle, merge.ReasonTurnFinished, nil},
		{"busy", "", protocol.StateWorking, merge.ReasonTurnStarted, nil},
		{"shell", "", protocol.StateWorking, merge.ReasonTurnStarted, nil},
		{"waiting", "permission prompt", protocol.StateWaitingForInput, merge.ReasonAwaitingPermission, nil},
		{"waiting", "input needed", protocol.StateWaitingForInput, merge.ReasonAwaitingInput, nil},
		{"waiting", "background task", protocol.StateWorking, merge.ReasonTurnStarted, []string{merge.WarnUnknownStatus}},
		{"waiting", "", protocol.StateWorking, merge.ReasonTurnStarted, []string{merge.WarnUnknownStatus}},
	}
	for _, tc := range tests {
		reg := &claude.Registry{Status: tc.status, WaitingFor: tc.waitingFor, StatusUpdatedAt: 1762620336118}
		d, warnings := merge.Claude(reg, nil)
		if d.State != tc.wantState || d.Reason != tc.reason || d.Source != protocol.SourceRegistry || !reflect.DeepEqual(warnings, tc.warnings) {
			t.Errorf("%s/%s: %+v %v", tc.status, tc.waitingFor, d, warnings)
		}
		if d.At.UnixMilli() != 1762620336118 {
			t.Errorf("%s: the state is dated by statusUpdatedAt, got %v", tc.status, d.At)
		}
	}
}

// Observed with Claude Code 2.1.346: the main turn had ended and the session sat at its
// prompt with a background task, while the registry said waiting for a permission prompt. A prompt of the main
// conversation leaves a tool_use as the newest record, and stays waiting_for_input.
func TestClaudeWaitingAfterTheMainTurnEndedIsWorking(t *testing.T) {
	tailOf := func(lines ...string) *claude.TailState {
		var tail claude.TailState
		for _, raw := range lines {
			line, err := claude.ParseLine([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			tail.Apply(line)
		}
		return &tail
	}
	ended := tailOf(`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text"}],"usage":{"input_tokens":1,"output_tokens":1}}}`)
	asking := tailOf(`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m2","stop_reason":"tool_use","content":[{"type":"tool_use"}],"usage":{"input_tokens":1,"output_tokens":1}}}`)
	reg := &claude.Registry{Status: "waiting", WaitingFor: "permission prompt", StatusUpdatedAt: 1762620336118}
	if d, warnings := merge.Claude(reg, ended); d.State != protocol.StateWorking || d.Reason != merge.ReasonTurnStarted || len(warnings) != 0 {
		t.Errorf("waiting after the turn ended: %+v %v, want working", d, warnings)
	}
	if d, _ := merge.Claude(reg, asking); d.State != protocol.StateWaitingForInput || d.Reason != merge.ReasonAwaitingPermission {
		t.Errorf("waiting on the main conversation's tool call: %+v, want waiting_for_input", d)
	}
	// G43: a coordinator compacted at its prompt while a background agent ran. /compact writes its command, output
	// and summary as user lines after the turn ended (Claude Code 2.1.353); read as a running turn, the background
	// agent's permission prompt showed the coordinator waiting for the owner, and a background shell kept it working.
	compacted := tailOf(`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text"}],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"type":"user","timestamp":"2025-11-08T16:46:00Z","rowSource":"local","isCompactSummary":true,"message":{"content":"x"}}`,
		`{"type":"user","timestamp":"2025-11-08T16:45:55Z","rowSource":"harness","isMeta":true,"message":{"content":"x"}}`,
		`{"type":"user","timestamp":"2025-11-08T16:45:55Z","rowSource":"local","message":{"content":"x"}}`,
		`{"type":"user","timestamp":"2025-11-08T16:46:00Z","rowSource":"local","message":{"content":"x"}}`)
	if d, _ := merge.Claude(reg, compacted); d.State != protocol.StateWorking || d.Reason != merge.ReasonTurnStarted {
		t.Errorf("waiting for background work after a /compact: %+v, want working", d)
	}
	if d, _ := merge.Claude(&claude.Registry{Status: "shell", StatusUpdatedAt: 1762620336118}, compacted); d.State != protocol.StateIdle {
		t.Errorf("a background shell after a /compact: %+v, want idle", d)
	}
}

func TestClaudeFallsBackToTheTranscriptWhenTheStatusIsUnknown(t *testing.T) {
	var tail claude.TailState
	line, err := claude.ParseLine([]byte(`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	tail.Apply(line)
	for _, status := range []string{"", "pondering"} {
		d, warnings := merge.Claude(&claude.Registry{Status: status}, &tail)
		if d.State != protocol.StateIdle || d.Source != protocol.SourceTranscript || !reflect.DeepEqual(warnings, []string{merge.WarnUnknownStatus}) {
			t.Errorf("status %q: %+v %v", status, d, warnings)
		}
	}
	// A rejected registry is the transcript's alone, with no unknown_status warning of its own.
	if d, warnings := merge.Claude(nil, &tail); d.State != protocol.StateIdle || len(warnings) != 0 {
		t.Errorf("no registry: %+v %v", d, warnings)
	}
	// When the transcript decides nothing, nothing is decided.
	if d, _ := merge.Claude(&claude.Registry{Status: "x"}, &claude.TailState{}); d.Decided() {
		t.Errorf("an empty transcript decided %+v", d)
	}
	if d, _ := merge.Claude(&claude.Registry{Status: "x"}, nil); d.Decided() {
		t.Errorf("no transcript decided %+v", d)
	}
}

func TestTerminalKind(t *testing.T) {
	self := p(100, 90, "claude", tty("ttys001"))
	tests := []struct {
		name      string
		self      proc.Proc
		ancestors []proc.Proc
		want      string
	}{
		{"terminal application", self, []proc.Proc{p(90, 80, "-zsh", tty("ttys001")), p(80, 70, "login"), p(70, 1, "Terminal")}, protocol.TerminalTerminal},
		{"iTerm", self, []proc.Proc{p(90, 80, "zsh", tty("ttys001")), p(80, 1, "iTerm2")}, protocol.TerminalTerminal},
		{"ssh beats the login shell", self, []proc.Proc{p(90, 80, "-bash", tty("pts/1")), p(80, 70, "sshd"), p(70, 1, "sshd")}, protocol.TerminalSSH},
		{"ssh beats a terminal application above it", self, []proc.Proc{p(90, 80, "zsh", tty("pts/1")), p(80, 70, "sshd-session"), p(70, 1, "Terminal")}, protocol.TerminalSSH},
		{"vs code on macOS", self, []proc.Proc{p(90, 80, "zsh", tty("ttys001")), p(80, 1, "Code Helper (Plugin)")}, protocol.TerminalIDE},
		{"cursor on linux", self, []proc.Proc{p(90, 80, "bash", tty("pts/2")), p(80, 1, "cursor")}, protocol.TerminalIDE},
		{"vs code server by its path", self, []proc.Proc{p(90, 80, "bash", tty("pts/2")), p(80, 1, "node", exe("/home/user/.vscode-server/bin/abc/node"))}, protocol.TerminalIDE},
		{"jetbrains", self, []proc.Proc{p(90, 80, "zsh", tty("ttys001")), p(80, 1, "idea")}, protocol.TerminalIDE},
		{"ide above a terminal-like shell", self, []proc.Proc{p(90, 80, "zsh", tty("ttys001")), p(80, 1, "GoLand", exe("/Applications/GoLand.app/Contents/jetbrains/bin/goland"))}, protocol.TerminalIDE},
		{"a login shell on a tty alone", self, []proc.Proc{p(90, 1, "-zsh", tty("ttys001"))}, protocol.TerminalTerminal},
		{"a shell on a tty alone", self, []proc.Proc{p(90, 1, "bash", tty("pts/3"))}, protocol.TerminalTerminal},
		{"a tty and no known ancestor", self, []proc.Proc{p(90, 1, "supervisord")}, protocol.TerminalTerminal},
		{"no tty and no known ancestor", p(100, 90, "claude"), []proc.Proc{p(90, 1, "systemd")}, protocol.TerminalUnknown},
		{"no ancestors", p(100, 1, "claude"), nil, protocol.TerminalUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := merge.TerminalKind(tc.self, tc.ancestors); got != tc.want {
				t.Errorf("TerminalKind = %s, want %s", got, tc.want)
			}
		})
	}
}

// codexRig builds the input of a join over a few Codex processes.
type codexRig struct {
	procs   []proc.Proc
	codex   []merge.CodexProc
	threads []merge.Thread
}

func (r *codexRig) addProc(pr proc.Proc, daemon bool, flags []string, cwd string) {
	r.procs = append(r.procs, pr)
	r.codex = append(r.codex, merge.CodexProc{Proc: pr, Flags: flags, Cwd: cwd, Daemon: daemon})
}

func (r *codexRig) addThread(id string, holder int, cwd string, working bool, lastAt time.Time, source codex.Source) {
	tail := &codex.TailState{LastAt: lastAt, CWD: cwd}
	if working {
		tail.LastTask = codex.KindTaskStarted
	} else {
		tail.LastTask = codex.KindTaskComplete
	}
	r.threads = append(r.threads, merge.Thread{ID: id, Holder: holder, Meta: &codex.Meta{ID: id, CWD: cwd, Source: source}, Tail: tail})
}

func (r *codexRig) join(now time.Time, live map[string]bool) []merge.Session {
	return merge.Join(merge.Input{
		Now: now, Table: proc.NewTable(r.procs), Panes: map[int]tmux.Pane{}, Codex: r.codex, Threads: r.threads, Live: live,
	})
}

func byKey(sessions []merge.Session) map[string]merge.Session {
	out := map[string]merge.Session{}
	for _, s := range sessions {
		out[s.Key] = s
	}
	return out
}

func TestWriterOwnsItsThread(t *testing.T) {
	var r codexRig
	r.addProc(p(10, 1, "codex"), false, []string{"--no-daemon"}, "")
	r.addThread("t1", 10, "/w", false, t0, codex.Source{Name: "cli"})
	sessions := r.join(t0, nil)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	s := sessions[0]
	if s.ThreadID != "t1" || s.Method != protocol.BindWriterLock || s.ClientPID != 0 || s.Proc.PID != 10 || s.CWD != "/w" {
		t.Errorf("session = %+v", s)
	}
}

func TestWriterThatHoldsSeveralThreadsOwnsTheNewest(t *testing.T) {
	var r codexRig
	r.addProc(p(10, 1, "codex"), false, []string{"--no-daemon"}, "")
	r.addThread("old", 10, "/w", false, t0, codex.Source{})
	r.addThread("new", 10, "/w", false, t0.Add(time.Minute), codex.Source{})
	sessions := r.join(t0, nil)
	if len(sessions) != 1 || sessions[0].ThreadID != "new" {
		t.Errorf("sessions = %+v", sessions)
	}
}

func TestSubagentThreadsJoinTheirParent(t *testing.T) {
	var r codexRig
	r.addProc(p(10, 1, "codex"), false, []string{"--no-daemon"}, "")
	r.addThread("parent", 10, "/w", false, t0, codex.Source{Name: "cli"})
	r.addThread("child2", 10, "/w", false, t0.Add(time.Minute), codex.Source{Subagent: true, ParentThreadID: "parent"})
	r.addThread("child1", 10, "/w", false, t0.Add(2*time.Minute), codex.Source{Subagent: true, ParentThreadID: "parent"})
	sessions := r.join(t0, nil)
	if len(sessions) != 1 {
		t.Fatalf("a subagent thread is not a session: %+v", sessions)
	}
	s := sessions[0]
	if s.ThreadID != "parent" || s.Subagents != 2 || !reflect.DeepEqual(s.Threads, []string{"parent", "child1", "child2"}) {
		t.Errorf("session = %+v", s)
	}
	// Both children are listed, the one written last first (session-discovery.md, "Subagents").
	if len(s.SubagentList) != 2 || s.SubagentList[0].ID != "child1" || s.SubagentList[1].ID != "child2" || s.SubagentList[0].Type != "subagent" {
		t.Errorf("subagent_list = %+v", s.SubagentList)
	}
}

func TestDaemonClientBindsToTheOneThreadOfItsDirectory(t *testing.T) {
	var r codexRig
	r.addProc(p(5, 1, "codex"), true, []string{"--listen"}, "")
	r.addProc(p(10, 3, "codex"), false, nil, "/w")
	r.addThread("t1", 5, "/w", false, t0, codex.Source{Name: "cli"})
	r.addThread("elsewhere", 5, "/other", false, t0, codex.Source{Name: "cli"})
	r.addThread("sub", 5, "/w", false, t0, codex.Source{Subagent: true, ParentThreadID: "elsewhere"})
	sessions := r.join(t0, nil)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	s := sessions[0]
	if s.ThreadID != "t1" || s.Method != protocol.BindRolloutMatch || s.ClientPID != 10 || s.Proc.PID != 10 || s.Headless || s.Unbound != nil {
		t.Errorf("session = %+v (a subagent thread is never a candidate)", s)
	}
}

func TestDaemonClientIsUnboundWhenTheMatchCannotBeProved(t *testing.T) {
	t.Run("two threads in its directory", func(t *testing.T) {
		var r codexRig
		r.addProc(p(5, 1, "codex"), true, []string{"--listen"}, "")
		r.addProc(p(10, 3, "codex"), false, nil, "/w")
		r.addThread("b", 5, "/w", false, t0, codex.Source{})
		r.addThread("a", 5, "/w", true, t0.Add(time.Hour), codex.Source{}) // the newest is not chosen by recency
		s := r.join(t0, nil)[0]
		if s.Unbound == nil || s.Unbound.Reason != protocol.UnboundAmbiguous || !reflect.DeepEqual(s.Unbound.Candidates, []string{"a", "b"}) || s.ThreadID != "" {
			t.Errorf("session = %+v", s)
		}
	})
	t.Run("two clients and one thread", func(t *testing.T) {
		var r codexRig
		r.addProc(p(5, 1, "codex"), true, []string{"--listen"}, "")
		r.addProc(p(10, 3, "codex"), false, nil, "/w")
		r.addProc(p(11, 3, "codex"), false, nil, "/w")
		r.addThread("t", 5, "/w", false, t0, codex.Source{})
		for _, s := range r.join(t0, nil) {
			if s.Unbound == nil || s.ThreadID != "" {
				t.Errorf("client %d took the thread: %+v", s.Proc.PID, s)
			}
		}
	})
	t.Run("no thread", func(t *testing.T) {
		var r codexRig
		r.addProc(p(5, 1, "codex"), true, []string{"--listen"}, "")
		r.addProc(p(10, 3, "codex"), false, nil, "/w")
		r.addThread("t", 5, "/else", false, t0, codex.Source{})
		s := r.join(t0, nil)[0]
		if !s.NoRollout || s.Unbound != nil || s.ThreadID != "" {
			t.Errorf("session = %+v", s)
		}
	})
	t.Run("working directory unknown", func(t *testing.T) {
		var r codexRig
		r.addProc(p(5, 1, "codex"), true, []string{"--listen"}, "")
		r.addProc(p(10, 3, "codex"), false, nil, "")
		r.addThread("t", 5, "", false, t0, codex.Source{})
		if s := r.join(t0, nil)[0]; !s.NoRollout {
			t.Errorf("a client whose directory is unknown binds nothing: %+v", s)
		}
	})
}

func TestNodeWrapperAndNativeChildAreOneSession(t *testing.T) {
	var r codexRig
	r.addProc(p(5, 1, "codex"), true, []string{"--listen"}, "")
	r.addProc(p(10, 3, "codex", exe("/opt/launcher/node")), false, nil, "/w") // the wrapper
	r.addProc(p(11, 10, "codex", exe("/opt/native/codex")), false, nil, "/w") // the native child
	r.addThread("t", 5, "/w", false, t0, codex.Source{})
	sessions := r.join(t0, nil)
	if len(sessions) != 1 || sessions[0].Proc.PID != 11 {
		t.Errorf("the deepest codex process wins: %+v", sessions)
	}
}

func TestDaemonThreadWithNoClient(t *testing.T) {
	daemon := p(5, 1, "codex")
	key := "codex:5:" + itoa(daemon.StartedAt()) + ":t"
	build := func(working bool, lastAt time.Time) codexRig {
		var r codexRig
		r.addProc(daemon, true, []string{"--listen"}, "")
		r.addThread("t", 5, "/w", working, lastAt, codex.Source{Name: "vscode"})
		return r
	}
	t.Run("a turn runs", func(t *testing.T) {
		r := build(true, t0)
		sessions := r.join(t0.Add(time.Minute), nil)
		if len(sessions) != 1 || !sessions[0].Headless || sessions[0].Key != key || sessions[0].Proc.PID != 5 || sessions[0].ClientPID != 0 {
			t.Errorf("sessions = %+v", sessions)
		}
	})
	t.Run("idle and never a session", func(t *testing.T) {
		r := build(false, t0)
		if sessions := r.join(t0.Add(time.Minute), nil); len(sessions) != 0 {
			t.Errorf("sessions = %+v", sessions)
		}
	})
	t.Run("idle but known stays until dormant", func(t *testing.T) {
		r := build(false, t0)
		if sessions := r.join(t0.Add(29*time.Minute), map[string]bool{key: true}); len(sessions) != 1 {
			t.Errorf("a known thread stays a session for 30 minutes: %+v", sessions)
		}
		if sessions := r.join(t0.Add(30*time.Minute), map[string]bool{key: true}); len(sessions) != 0 {
			t.Errorf("dormant at 30 minutes: %+v", sessions)
		}
	})
	t.Run("dormant even while its last task started", func(t *testing.T) {
		r := build(true, t0)
		if sessions := r.join(t0.Add(31*time.Minute), map[string]bool{key: true}); len(sessions) != 0 {
			t.Errorf("sessions = %+v", sessions)
		}
	})
}

func TestNoDaemonTUIWithoutAThreadYet(t *testing.T) {
	var r codexRig
	r.addProc(p(10, 1, "codex"), false, []string{"--no-daemon"}, "")
	sessions := r.join(t0, nil)
	if len(sessions) != 1 || !sessions[0].NoRollout || sessions[0].State.Decided() {
		t.Errorf("sessions = %+v", sessions)
	}
}

func TestThreadHeldByAnotherProcessIsIgnored(t *testing.T) {
	var r codexRig
	r.addProc(p(10, 1, "codex"), false, []string{"--no-daemon"}, "")
	r.addThread("t", 99, "/w", false, t0, codex.Source{}) // held by a process that is no Codex TUI or daemon
	sessions := byKey(r.join(t0, nil))
	for _, s := range sessions {
		if s.ThreadID != "" {
			t.Errorf("bound a thread held by an unknown process: %+v", s)
		}
	}
}

func TestClaudeJoinWarnings(t *testing.T) {
	table := proc.NewTable([]proc.Proc{p(100, 90, "claude", tty("ttys1")), p(90, 1, "-zsh", tty("ttys1"))})
	pane := tmux.Pane{SocketPath: "/tmp/tmux-1/default", PID: 90, Session: "s", WindowID: "@1", PaneID: "%1"}
	panes := map[int]tmux.Pane{90: pane}
	run := func(c merge.ClaudeInput, panes map[int]tmux.Pane) merge.Session {
		sessions := merge.Join(merge.Input{Now: t0, Table: table, Panes: panes, Claude: []merge.ClaudeInput{c}})
		if len(sessions) != 1 {
			t.Fatalf("sessions = %+v", sessions)
		}
		return sessions[0]
	}
	reg := &claude.Registry{PID: 100, SessionID: "sid", CWD: "/w", Status: "idle", Tmux: "s:@1.%1", Version: "2.1.332"}
	if s := run(merge.ClaudeInput{Proc: p(100, 90, "claude", tty("ttys1")), Registry: reg}, panes); len(s.Warnings) != 0 || s.TerminalKind != protocol.TerminalTmux || s.Pane == nil {
		t.Errorf("agreeing walk: %+v", s)
	}
	other := *reg
	other.Tmux = "elsewhere:@9.%9"
	if s := run(merge.ClaudeInput{Proc: p(100, 90, "claude", tty("ttys1")), Registry: &other}, panes); !reflect.DeepEqual(s.Warnings, []string{merge.WarnTmuxMismatch}) || s.Pane.Target() != "s:@1.%1" {
		t.Errorf("the walk wins over the registry's tmux field: %+v", s)
	}
	// The registry names a pane the walk cannot find.
	if s := run(merge.ClaudeInput{Proc: p(100, 90, "claude", tty("ttys1")), Registry: reg}, nil); !reflect.DeepEqual(s.Warnings, []string{merge.WarnTmuxMismatch}) || s.Pane != nil || s.TerminalKind != protocol.TerminalTerminal || s.TTY != "ttys1" {
		t.Errorf("no pane: %+v", s)
	}
	// A managed launch passes --session-id, which binds before the registry exists.
	if s := run(merge.ClaudeInput{Proc: p(100, 90, "claude"), FlagSessionID: "flagged"}, panes); s.Method != protocol.BindFlag || s.ProviderSessionID != "flagged" || !s.NoRegistry {
		t.Errorf("flag binding: %+v", s)
	}
	// With no registry and no flag the process has no provider session.
	if s := run(merge.ClaudeInput{Proc: p(100, 90, "claude")}, panes); s.ProviderSessionID != "" || s.Method != "" || !s.NoRegistry || s.State.Decided() {
		t.Errorf("no registry: %+v", s)
	}
}

func TestPaneJoinStartsWithTheProcessItself(t *testing.T) {
	// A managed launch runs claude as the pane's own process.
	table := proc.NewTable([]proc.Proc{p(100, 1, "claude")})
	pane := tmux.Pane{SocketPath: "/tmp/tmux-1/codeatc", PID: 100, Session: "lab-x", WindowID: "@1", PaneID: "%1", Lane: "01JF2AAAAAAAAAAAAAAAAAAAAA"}
	sessions := merge.Join(merge.Input{Now: t0, Table: table, Panes: map[int]tmux.Pane{100: pane},
		Claude: []merge.ClaudeInput{{Proc: p(100, 1, "claude"), Registry: &claude.Registry{SessionID: "s", CWD: "/w", Status: "busy", Tmux: "lab-x:@1.%1"}}}})
	if len(sessions) != 1 || sessions[0].Pane == nil || !sessions[0].Pane.Managed() || len(sessions[0].Warnings) != 0 {
		t.Errorf("sessions = %+v", sessions)
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// Observed with Claude Code on Linux: a managed Claude Code worker ran `codex` with its Bash tool. The Codex process sat in the
// worker's pane, took the pane's @lab_lane, and its exit a few seconds later ended the worker's lane while the
// worker still ran. An agent that another session's process started loses the pane: its lane, and every way to type
// into it, which would type into the parent.
func TestAnAgentStartedByAnotherSessionDoesNotTakeThePanesLane(t *testing.T) {
	const lane = "01JF2AAAAAAAAAAAAAAAAAAAAA"
	pane := tmux.Pane{SocketPath: "/tmp/tmux-1/codeatc", PID: 100, Session: "lab-x", WindowID: "@1", PaneID: "%1",
		Lane: lane, Launch: "01JF2BBBBBBBBBBBBBBBBBBBBB", Generation: "1"}
	shell := tmux.Pane{SocketPath: "/tmp/tmux-1/codeatc", PID: 200, Session: "lab-y", WindowID: "@2", PaneID: "%2", Lane: "01JF2CCCCCCCCCCCCCCCCCCCCC"}
	table := proc.NewTable([]proc.Proc{
		p(100, 1, "claude"), p(101, 100, "bash", tty("pts/3")), p(102, 101, "claude", tty("pts/3")), // a worker and the `claude -p` its Bash tool ran
		p(200, 1, "zsh"), p(201, 200, "claude"), // a pane whose shell started claude: the pane's session
	})
	sessions := merge.Join(merge.Input{Now: t0, Table: table, Panes: map[int]tmux.Pane{100: pane, 200: shell},
		Claude: []merge.ClaudeInput{
			{Proc: p(100, 1, "claude"), Registry: &claude.Registry{SessionID: "worker", CWD: "/w", Status: "busy"}},
			{Proc: p(102, 101, "claude"), Registry: &claude.Registry{SessionID: "nested", CWD: "/w/x", Status: "busy"}},
			{Proc: p(201, 200, "claude"), Registry: &claude.Registry{SessionID: "shell", CWD: "/s", Status: "idle"}},
		}})
	byPID := map[int]merge.Session{}
	for _, s := range sessions {
		byPID[s.Proc.PID] = s
	}
	if s := byPID[100]; s.Pane == nil || !s.Pane.Managed() || s.Pane.Lane != lane {
		t.Errorf("the pane's own process keeps the lane: %+v", s.Pane)
	}
	// Nothing may type into the worker's pane for the nested agent: it is reported with no pane at all.
	nested := byPID[102]
	if nested.Pane != nil || nested.TTY != "" || nested.TerminalKind != protocol.TerminalUnknown {
		t.Errorf("the nested agent must have no pane, TTY or terminal: %+v %q %q", nested.Pane, nested.TTY, nested.TerminalKind)
	}
	if pane.Lane != lane {
		t.Errorf("the input pane was changed: %+v", pane)
	}
	if s := byPID[201]; s.Pane == nil || !s.Pane.Managed() {
		t.Errorf("an agent below a pane's shell is the pane's session: %+v", s.Pane)
	}
}

// Observed with Claude Code 2.1.353 on Linux: a coordinator's turn had ended, but a background shell
// it started a day and a half before still ran, and the registry said shell the whole time. Read as working, the
// coordinator never reached its prompt for the console, and the /compact it queued for itself was never typed.
func TestClaudeShellAfterTheMainTurnEndedIsIdle(t *testing.T) {
	tailOf := func(raw string) *claude.TailState {
		var tail claude.TailState
		line, err := claude.ParseLine([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		tail.Apply(line)
		return &tail
	}
	ended := tailOf(`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text"}],"usage":{"input_tokens":1,"output_tokens":1}}}`)
	running := tailOf(`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m2","stop_reason":"tool_use","content":[{"type":"tool_use"}],"usage":{"input_tokens":1,"output_tokens":1}}}`)
	reg := &claude.Registry{Status: "shell", StatusUpdatedAt: 1762620336118}
	d, warnings := merge.Claude(reg, ended)
	if d.State != protocol.StateIdle || d.Reason != merge.ReasonTurnFinished || d.Source != protocol.SourceTranscript || len(warnings) != 0 {
		t.Errorf("shell after the turn ended: %+v %v, want idle from the transcript", d, warnings)
	}
	if !d.At.Equal(ended.LastAt) {
		t.Errorf("idle is dated by the turn's end, %v, got %v", ended.LastAt, d.At)
	}
	if d, _ := merge.Claude(reg, running); d.State != protocol.StateWorking || d.Source != protocol.SourceRegistry {
		t.Errorf("shell while the turn's Bash command runs: %+v, want working", d)
	}
	if d, _ := merge.Claude(&claude.Registry{Status: "busy"}, ended); d.State != protocol.StateWorking {
		t.Errorf("busy stays working whatever the transcript says: %+v", d)
	}
}

// The rule holds in any pane, for a parent that has no registry file, and never splits a Codex launch from its
// wrapper: a wrapper is no session, so the native child it starts is still the pane's session.
func TestNestedAgentsLoseThePaneWhereverTheyRun(t *testing.T) {
	console := func(pid int, lane string) tmux.Pane {
		return tmux.Pane{SocketPath: "/tmp/tmux-1/codeatc", PID: pid, Session: "lab-" + lane, WindowID: "@1", PaneID: "%1", Lane: lane}
	}
	plain := tmux.Pane{SocketPath: "/tmp/tmux-1/default", PID: 500, Session: "main", WindowID: "@2", PaneID: "%2"}
	noDaemon := []string{"--no-daemon"}
	procs := []proc.Proc{
		p(300, 1, "codex", exe("/opt/launcher/node")), p(301, 300, "codex", exe("/opt/native/codex")), // a managed Codex launch: wrapper and native child
		p(400, 1, "claude"), p(401, 400, "bash"), p(402, 401, "codex"), // a worker with no registry file runs codex
		p(500, 1, "zsh"), p(501, 500, "claude"), p(503, 501, "bash"), p(502, 503, "codex"), // the owner's tmux
	}
	sessions := merge.Join(merge.Input{
		Now: t0, Table: proc.NewTable(procs),
		Panes: map[int]tmux.Pane{300: console(300, "01JF2AAAAAAAAAAAAAAAAAAAAA"), 400: console(400, "01JF2BBBBBBBBBBBBBBBBBBBBB"), 500: plain},
		Claude: []merge.ClaudeInput{
			{Proc: p(400, 1, "claude")},
			{Proc: p(501, 500, "claude"), Registry: &claude.Registry{SessionID: "owner", CWD: "/o", Status: "idle"}},
		},
		Codex: []merge.CodexProc{
			{Proc: p(300, 1, "codex", exe("/opt/launcher/node")), Flags: noDaemon, Cwd: "/w"}, {Proc: p(301, 300, "codex", exe("/opt/native/codex")), Flags: noDaemon, Cwd: "/w"},
			{Proc: p(402, 401, "codex"), Flags: noDaemon, Cwd: "/x"}, {Proc: p(502, 503, "codex"), Flags: noDaemon, Cwd: "/y"},
		},
	})
	byPID := map[int]merge.Session{}
	for _, s := range sessions {
		byPID[s.Proc.PID] = s
	}
	if s, ok := byPID[301]; !ok || s.Pane == nil || !s.Pane.Managed() {
		t.Errorf("a Codex launch's native child is the pane's session: %+v", s.Pane)
	}
	for _, pid := range []int{402, 502} {
		if s, ok := byPID[pid]; !ok || s.Pane != nil || s.TerminalKind != protocol.TerminalUnknown {
			t.Errorf("nested agent %d: present %v, pane %+v, terminal %q", pid, ok, s.Pane, s.TerminalKind)
		}
	}
	if s := byPID[400]; s.Pane == nil || !s.Pane.Managed() {
		t.Errorf("the worker keeps its pane: %+v", s.Pane)
	}
	if s := byPID[501]; s.Pane == nil || s.Pane.Target() != plain.Target() {
		t.Errorf("the owner's session keeps its pane: %+v", s.Pane)
	}
}

// A Codex spawn with a role longer than a row accepts, or a thread ID that long, never makes the row invalid: the
// role is cut and the thread left out of the list (it still counts).
func TestSubagentListStaysValidWithALongRoleOrID(t *testing.T) {
	var r codexRig
	longID := strings.Repeat("f", 200)
	r.addProc(p(10, 1, "codex"), false, []string{"--no-daemon"}, "")
	r.addThread("parent", 10, "/w", false, t0, codex.Source{Name: "cli"})
	r.addThread("child", 10, "/w", false, t0.Add(time.Minute), codex.Source{Subagent: true, ParentThreadID: "parent", Role: strings.Repeat("role\n", 40)})
	r.addThread(longID, 10, "/w", false, t0.Add(2*time.Minute), codex.Source{Subagent: true, ParentThreadID: "parent"})
	s := r.join(t0, nil)[0]
	if s.Subagents != 2 || len(s.SubagentList) != 1 || s.SubagentList[0].ID != "child" {
		t.Fatalf("subagents = %d, subagent_list = %+v", s.Subagents, s.SubagentList)
	}
	if typ := s.SubagentList[0].Type; len(typ) > protocol.MaxSubagentTask || strings.Contains(typ, "\n") || !strings.HasPrefix(typ, "role role") {
		t.Errorf("type = %q", typ)
	}
	for _, sub := range s.SubagentList {
		if err := sub.Validate(); err != nil {
			t.Errorf("%+v: %v", sub, err)
		}
	}
}
