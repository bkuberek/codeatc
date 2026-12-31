package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// newDelivery is the message delivery of the machine's atcd: the real routes, over the machine's home, with the
// real tmux and the fake codex of the test.
func (m *machine) newDelivery() daemon.Delivery {
	return delivery.New(delivery.Config{
		Home: m.home.root, Logger: debugLogger(m.logs), Timing: daemon.Timing{Scale: labdScale},
		Lookup: func(name string) (string, bool) {
			switch name {
			case "codex":
				return m.codexBin, m.codexBin != ""
			case "tmux":
				path, err := exec.LookPath("tmux")
				return path, err == nil
			}
			return "", false
		},
	})
}

// reidentify gives a Claude Code session another session ID, as a session of its own would have.
func (h *home) reidentify(s *claudeSession, id string) {
	h.t.Helper()
	old := filepath.Join(h.root, ".claude", "projects", claude.EncodeProjectDir(s.cwd), s.sessionID+".jsonl")
	raw, err := os.ReadFile(old)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.Remove(old); err != nil {
		h.t.Fatal(err)
	}
	h.write(filepath.Join(filepath.Dir(old), id+".jsonl"), bytes.ReplaceAll(raw, []byte(s.sessionID), []byte(id)))
	s.sessionID = id
	s.registry["sessionId"] = id
	h.writeRegistry(s)
}

// buildLab builds the real `atc` binary, which the sessions of the tests run: nothing here stands in for it.
func buildLab(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go tool is not on the path: the atc binary cannot be built")
	}
	out := filepath.Join(t.TempDir(), "atc")
	cmd := exec.Command(goBin, "build", "-o", out, "./cmd/atc")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/atc: %v\n%s", err, output)
	}
	return out
}

// fakeCodex writes an executable that records the arguments of each call, NUL-terminated, in a file of its own.
func fakeCodex(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "codex")
	script := "#!/bin/sh\nd=\"$(dirname \"$0\")/calls\"\nmkdir -p \"$d\"\nprintf '%s\\0' \"$@\" > \"$d/call.$$\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// codexCalls reads what the fake codex was asked: one slice of arguments for each call.
func codexCalls(dir string) [][]string {
	files, _ := filepath.Glob(filepath.Join(dir, "calls", "call.*"))
	var calls [][]string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil || len(raw) == 0 {
			continue
		}
		calls = append(calls, strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00"))
	}
	return calls
}

// socketLog is a Claude Code session's messaging socket: a real Unix socket that keeps the lines written to it.
type socketLog struct {
	path string
	mu   sync.Mutex
	got  []string
}

func newSocketLog(t *testing.T, dir, name string) *socketLog {
	t.Helper()
	l := &socketLog{path: filepath.Join(dir, name)}
	ln, err := net.Listen("unix", l.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
				line, err := bufio.NewReader(conn).ReadString('\n')
				if err == nil {
					l.mu.Lock()
					l.got = append(l.got, line)
					l.mu.Unlock()
				}
			}()
		}
	}()
	return l
}

// contents returns the text of each line written to the socket.
func (l *socketLog) contents(t *testing.T) []string {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range l.got {
		var got struct {
			Type    string `json:"type"`
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &got); err != nil || got.Type != "user" || got.Message.Role != "user" {
			t.Fatalf("the line is not a user message: %v\n%s", err, line)
		}
		out = append(out, got.Message.Content)
	}
	return out
}

// messagingScene is a machine with three sessions that can message each other, each from a case of
// testdata/fixtures, in real tmux panes: a Claude Code session that is working (alpha), one that is idle
// (charlie), and a Codex TUI (gamma). alpha and gamma run what the test tells them to, so that the test speaks
// as them. The tools are real: the `atc` binary, tmux, and a codex that only records what it is asked.
type messagingScene struct {
	*machine
	atc string

	alpha, charlie       *claudeSession
	gamma                agent
	thread               codexThread
	alphaCtl, gammaCtl   *control
	alphaSock, charlieSk *socketLog
	codexDir             string
	// run is the machine's atcd, which a test may stop and start again.
	run *atcd
}

// sceneOptions say how the sessions are set up.
type sceneOptions struct {
	launchWorkers bool
	// charlieHasNoSocket takes the messaging socket out of charlie's registry, so that only its pane reaches it.
	charlieHasNoSocket bool
	// alphaHasNoSocket does the same for alpha, which is working.
	alphaHasNoSocket bool
}

func newMessagingScene(t *testing.T, opts sceneOptions) *messagingScene {
	t.Helper()
	m := newMachine(t, "omega")
	m.launchWorkers = opts.launchWorkers
	s := &messagingScene{machine: m, atc: buildLab(t)}
	dir, err := os.MkdirTemp("", "msg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s.codexDir = filepath.Join(dir, "bin")
	if err := os.MkdirAll(s.codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	m.codexBin = fakeCodex(t, s.codexDir)

	alphaCase, charlieCase, gammaCase := fixtureFor(t, "claude", "working-tool"), fixtureFor(t, "claude", "idle"), fixtureFor(t, "codex", "no-daemon-idle")
	var meta struct {
		Running string `json:"running_cli_version"`
	}
	if err := json.Unmarshal(gammaCase.read(t, "case.json"), &meta); err != nil {
		t.Fatal(err)
	}
	m.codexVersion = discovery.ParseVersion(meta.Running)

	if err := os.MkdirAll(filepath.Join(dir, "gamma"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.alphaCtl, s.gammaCtl = newControl(t, dir), newControl(t, filepath.Join(dir, "gamma"))
	alpha := m.tmux.start("alpha", "claude", nil, s.alphaCtl.env())
	charlie := m.tmux.start("charlie", "claude", nil)
	s.alpha = m.home.layClaude(alphaCase, alpha, filepath.Join(m.home.root, "work", "alpha"))
	s.charlie = m.home.layClaude(charlieCase, charlie, filepath.Join(m.home.root, "work", "charlie"))
	// The fixtures of one captured session share their fake IDs, so that the two Claude sessions would be one: charlie
	// is given an ID of its own, in its registry, the name of its transcript and the records inside it.
	m.home.reidentify(s.charlie, "5b6e0d0e-3a41-4c7e-9b1f-2c0a7d3f9e11")
	s.alphaSock, s.charlieSk = newSocketLog(t, dir, "alpha.sock"), newSocketLog(t, dir, "charlie.sock")
	for _, c := range []struct {
		session *claudeSession
		name    string
		socket  *socketLog
		none    bool
	}{{s.alpha, "alpha", s.alphaSock, opts.alphaHasNoSocket}, {s.charlie, "charlie", s.charlieSk, opts.charlieHasNoSocket}} {
		c.session.registry["name"] = c.name
		if c.none {
			delete(c.session.registry, "messagingSocketPath")
		} else {
			c.session.registry["messagingSocketPath"] = c.socket.path
		}
		m.home.writeRegistry(c.session)
	}
	s.thread = m.home.layCodex(gammaCase)
	// The thread has a name, which the fixture's redaction took out: it is what `name:` finds the session by.
	index, err := json.Marshal(map[string]any{"id": s.thread.threadID, "thread_name": "gamma", "updated_at": "2025-11-08T16:48:21.683Z"})
	if err != nil {
		t.Fatal(err)
	}
	m.home.write(filepath.Join(m.home.root, ".codex", "session_index.jsonl"), append(index, '\n'))
	s.gamma = m.tmux.start("gamma", "codex", []string{"--no-daemon"}, fakeHoldEnv+"="+s.thread.lock, s.gammaCtl.env())
	m.track(alpha, charlie, s.gamma)
	s.run = m.startLabd()
	return s
}

// lanes waits until the console has the three sessions live with their lanes, and returns the lane of each by
// process.
func (s *messagingScene) lanes() (alpha, charlie, gamma string) {
	s.t.Helper()
	var byProcess map[int]string
	eventually(s.t, "the three sessions to be live in the console", func() bool {
		byProcess = map[int]string{}
		for pid, view := range byPID(s.owner.sessions()) {
			if view.State != protocol.StateEnded {
				byProcess[pid] = view.LaneID
			}
		}
		return len(byProcess) == 3
	})
	// The console has the lanes; atcd has them once it has heard them, which is when a session that asks who it is
	// is told its lane. Until then a send is answered "no lane yet".
	for name, ctl := range map[string]*control{"alpha": s.alphaCtl, "gamma": s.gammaCtl} {
		eventually(s.t, name+" to be known to atcd by its lane", func() bool {
			var status struct {
				Caller struct {
					LaneID string `json:"lane_id"`
				} `json:"caller"`
			}
			r := ctl.run(s.env(), s.atc, "status", "--json")
			return r.status == 0 && json.Unmarshal([]byte(r.output), &status) == nil && status.Caller.LaneID != ""
		})
	}
	return byProcess[s.alpha.agent.proc.PID], byProcess[s.charlie.agent.proc.PID], byProcess[s.gamma.proc.PID]
}

// env says where atcd is, to a program the test runs as a session.
func (s *messagingScene) env() []string { return []string{"ATCD_STATE_DIR=" + s.paths.Dir} }

// message reads a message through the owner's API.
// handleOf is a session's handle, which the wrapper line names it by once the machine's atcd names handles.
func (s *messagingScene) handleOf(lane string) string {
	s.t.Helper()
	var detail struct {
		Session struct {
			Handle string `json:"handle"`
		} `json:"session"`
	}
	s.owner.do("GET", "/v1/sessions/"+lane, nil, &detail)
	if detail.Session.Handle == "" {
		s.t.Fatalf("lane %s has no handle", lane)
	}
	return detail.Session.Handle
}

func (s *messagingScene) message(id string) messaging.MessageView {
	s.t.Helper()
	var view messaging.MessageView
	s.owner.do("GET", "/v1/messages/"+id, nil, &view)
	return view
}

// waitState waits for a message to be in a state, and returns it.
func (s *messagingScene) waitState(id, state string) messaging.MessageView {
	s.t.Helper()
	var view messaging.MessageView
	until(s.t, "message "+id+" to be "+state, func() string {
		view = s.message(id)
		if view.State == state {
			return ""
		}
		return "it is " + view.State
	})
	return view
}

// sentID reads the message ID out of what `atc send` printed.
func sentID(t *testing.T, r result) string {
	t.Helper()
	if r.status != 0 {
		t.Fatalf("atc send exited %d:\n%s", r.status, r.output)
	}
	for _, line := range lines(r.output) {
		if rest, ok := strings.CutPrefix(line, "sent "); ok {
			return strings.Fields(rest)[0]
		}
	}
	t.Fatalf("atc send printed no message ID:\n%s", r.output)
	return ""
}

// appendJSON appends one line to a session's file, as the provider writes its records.
func appendJSON(t *testing.T, path string, record any) {
	t.Helper()
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

// admitClaude writes the record Claude Code writes when a session starts a turn on a message.
func (s *messagingScene) admitClaude(c *claudeSession, text string) {
	s.t.Helper()
	path := filepath.Join(s.home.root, ".claude", "projects", claude.EncodeProjectDir(c.cwd), c.sessionID+".jsonl")
	appendJSON(s.t, path, map[string]any{
		"parentUuid": "d85f8a27-d0b1-4382-88f2-8eb7d57c687b", "isSidechain": false, "type": "user",
		"message": map[string]any{"role": "user", "content": text}, "uuid": "d0b9b590-00a1-4ee7-8d56-e15cd232014f",
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "sessionId": c.sessionID,
	})
}

// admitCodex writes the record Codex writes when a session starts a turn on a queued message.
func (s *messagingScene) admitCodex(text string) {
	s.t.Helper()
	matches, _ := filepath.Glob(filepath.Join(s.home.root, ".codex", "sessions", "*", "*", "*", "rollout-*-"+s.thread.threadID+".jsonl"))
	if len(matches) != 1 {
		s.t.Fatalf("the rollout of the thread: %v", matches)
	}
	appendJSON(s.t, matches[0], map[string]any{
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "ordinal": 99, "type": "event_msg",
		"payload": map[string]any{
			"type": "item_completed", "thread_id": s.thread.threadID, "turn_id": "b49d00d6-b41d-4cd4-83e4-a8a1314afd0d",
			"item": map[string]any{"type": "UserMessage", "id": "1c497d4e-65d3-4114-8642-b6ae17e8c721",
				"content": []map[string]any{{"type": "text", "text": text}}},
		},
	})
}

// exitStatus is the status a program ended with, 0 for none.
func exitStatus(t *testing.T, err error) int {
	t.Helper()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	t.Fatal(err)
	return -1
}

// runOnTerminal runs a program as the owner does at a shell: with a controlling terminal of its own.
func runOnTerminal(t *testing.T, env []string, args ...string) result {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), env...)
	terminal, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(&out, terminal)
		close(copied)
	}()
	err = cmd.Wait()
	time.Sleep(100 * time.Millisecond)
	_ = terminal.Close()
	<-copied
	return result{status: exitStatus(t, err), output: out.String()}
}

// runWithoutTerminal runs a program as `ssh host atc send ...` does: in a session of its own, with no terminal.
func runWithoutTerminal(t *testing.T, env []string, args ...string) result {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.CombinedOutput()
	return result{status: exitStatus(t, err), output: string(out)}
}

// A message from one session reaches a session of the other provider, is stored by the console, delivered by atcd,
// admitted when the recipient's own files show the turn, and answered, all through the real `atc` and the real
// local socket.
func TestAMessageFromAClaudeSessionReachesACodexSessionAndIsAnswered(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{})
	alphaLane, _, gammaLane := s.lanes()

	// alpha, a Claude Code session, writes to gamma, a Codex session, by its lane.
	sent := s.alphaCtl.run(s.env(), s.atc, "send", "--to", "lane:"+gammaLane, "please run the migration")
	id := sentID(t, sent)
	if !strings.Contains(sent.output, "to lane:"+gammaLane+" (queued)") {
		t.Errorf("atc send printed:\n%s", sent.output)
	}
	stored := s.message(id)
	if stored.From.Kind != "session" || stored.From.ID != alphaLane || stored.To.ID != gammaLane || stored.Kind != protocol.MessageInstruction {
		t.Fatalf("stored message = %+v: the sender is the session atc ran in", stored)
	}

	// atcd queues it with codex, with the wrapper that says who sent it.
	eventually(t, "codex queue to be asked", func() bool { return len(codexCalls(s.codexDir)) == 1 })
	call := codexCalls(s.codexDir)[0]
	if len(call) != 5 || call[0] != "queue" || call[1] != "--thread" || call[2] != s.thread.threadID || call[3] != "--message" {
		t.Fatalf("codex was asked %q", call)
	}
	wrapper := call[4]
	for _, want := range []string{
		"[atc message " + id + " from handle:" + s.handleOf(alphaLane) + " (Claude Code on omega) · kind instruction · thread " + id + "]",
		`Reply with: atc send --reply ` + id + ` "<text>"  (or the atc_send tool with reply_to)`, "\n\nplease run the migration",
	} {
		if !strings.Contains(wrapper, want) {
			t.Errorf("the wrapper lacks %q:\n%s", want, wrapper)
		}
	}
	handed := s.waitState(id, protocol.MessageHandedOff)
	if handed.DeliveredVia != protocol.ViaCodexQueue {
		t.Errorf("delivered via %q", handed.DeliveredVia)
	}

	// gamma starts a turn on it.
	s.admitCodex(wrapper)
	s.waitState(id, protocol.MessageAdmitted)

	// gamma answers with the ID it was given, and the answer reaches alpha's messaging socket.
	answer := s.gammaCtl.run(s.env(), s.atc, "send", "--reply", id, "migration done")
	answerID := sentID(t, answer)
	eventually(t, "the answer at alpha's socket", func() bool { return len(s.alphaSock.contents(t)) == 1 })
	text := s.alphaSock.contents(t)[0]
	if !strings.HasPrefix(text, "[atc message "+answerID+" from handle:"+s.handleOf(gammaLane)+" (Codex on omega) · kind answer · thread "+id+"]") ||
		!strings.HasSuffix(text, "\n\nmigration done") {
		t.Errorf("the answer as alpha reads it:\n%s", text)
	}
	if view := s.waitState(id, protocol.MessageReplied); view.Reply != "migration done" {
		t.Errorf("the message answered = %+v", view)
	}
	s.waitState(answerID, protocol.MessageHandedOff)

	// The thread has both, with their routes, and the answer is the thread's.
	var thread struct {
		Messages []messaging.MessageView `json:"messages"`
	}
	s.owner.do("GET", "/v1/threads/"+id, nil, &thread)
	if len(thread.Messages) != 2 || thread.Messages[0].ID != id || thread.Messages[1].ID != answerID ||
		thread.Messages[1].DeliveredVia != protocol.ViaClaudeSocket || thread.Messages[1].To.ID != alphaLane {
		t.Fatalf("thread = %+v", thread.Messages)
	}
	// What each step wrote to the log: the states in order, and never the text.
	var states []string
	for _, e := range s.owner.events("message.changed", "") {
		var data struct {
			ID, State string
		}
		if err := json.Unmarshal(e.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data.ID == id {
			states = append(states, data.State)
		}
		if strings.Contains(string(e.Data), "migration") {
			t.Errorf("an event holds the text: %s", e.Data)
		}
	}
	if got := strings.Join(states, ","); got != "queued,at_worker,handed_off,admitted,replied" {
		t.Errorf("states of the first message = %s", got)
	}
}

// A message from a Codex session reaches a Claude Code session through its messaging socket, by its name.
func TestAMessageFromACodexSessionReachesAClaudeSessionByNameThroughItsSocket(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{})
	_, charlieLane, gammaLane := s.lanes()

	id := sentID(t, s.gammaCtl.run(s.env(), s.atc, "send", "--to", "name:charlie@omega", "--kind", "notice", "tests are green"))
	eventually(t, "the line at charlie's socket", func() bool { return len(s.charlieSk.contents(t)) == 1 })
	text := s.charlieSk.contents(t)[0]
	if !strings.HasPrefix(text, "[atc message "+id+" from handle:"+s.handleOf(gammaLane)+" (Codex on omega) · kind notice · thread "+id+"]\n") ||
		!strings.HasSuffix(text, "\n\ntests are green") {
		t.Fatalf("what charlie reads:\n%s", text)
	}
	if stored := s.message(id); stored.To.ID != charlieLane || stored.Address != "name:charlie@omega" || stored.Kind != protocol.MessageNotice {
		t.Errorf("stored = %+v", stored)
	}
	if view := s.waitState(id, protocol.MessageHandedOff); view.DeliveredVia != protocol.ViaClaudeSocket {
		t.Errorf("delivered via %q", view.DeliveredVia)
	}
	s.admitClaude(s.charlie, text)
	s.waitState(id, protocol.MessageAdmitted)
	if n := len(s.charlieSk.contents(t)); n != 1 {
		t.Errorf("the message was written %d times", n)
	}
	// Nothing was typed into the pane of a session that has a socket.
	if pane := s.tmux.output("capture-pane", "-p", "-t", "charlie:"); strings.Contains(pane, "atc message") {
		t.Errorf("text reached the pane:\n%s", pane)
	}
}

// The owner sends from a shell with a terminal, and from nowhere else.
func TestTheOwnerSendsFromAnInteractiveShellOnly(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{})
	_, charlieLane, _ := s.lanes()

	refused := runWithoutTerminal(t, s.env(), s.atc, "send", "--to", "lane:"+charlieLane, "from a script")
	if refused.status != 1 || !strings.Contains(refused.output, "forbidden") || !strings.Contains(refused.output, "interactive shell") {
		t.Fatalf("a send with no terminal: status %d\n%s", refused.status, refused.output)
	}
	if n := len(s.charlieSk.contents(t)); n != 0 {
		t.Fatalf("a caller that is no one reached charlie: %d lines", n)
	}

	sent := runOnTerminal(t, s.env(), s.atc, "send", "--to", "lane:"+charlieLane, "from the owner")
	id := sentID(t, sent)
	stored := s.message(id)
	if stored.From.Kind != "owner" || stored.From.Name != "owner" {
		t.Fatalf("stored = %+v", stored)
	}
	eventually(t, "the line at charlie's socket", func() bool { return len(s.charlieSk.contents(t)) == 1 })
	if text := s.charlieSk.contents(t)[0]; !strings.HasPrefix(text, "[atc message "+id+" from owner · kind instruction") {
		t.Errorf("what charlie reads:\n%s", text)
	}

	// The owner reads the directory, and is told the addresses of the sessions.
	listed := runOnTerminal(t, s.env(), s.atc, "sessions")
	if listed.status != 0 || !strings.Contains(listed.output, "HANDLE") || !strings.Contains(listed.output, "handle:omega-driven-") ||
		!strings.Contains(listed.output, "owner reaches the owner") {
		t.Errorf("atc sessions printed:\n%s", listed.output)
	}
	// The owner writes to the owner's inbox through no one else's name.
	if bad := runOnTerminal(t, s.env(), s.atc, "send", "--to", "owner", "to myself"); bad.status != 1 || !strings.Contains(bad.output, "invalid") {
		t.Errorf("the owner to the owner: status %d\n%s", bad.status, bad.output)
	}
}

// `atc mcp` run by a session sends as that session, with the two tools of messaging.md.
func TestLabMCPSendsAsTheSessionItRunsIn(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{})
	alphaLane, charlieLane, gammaLane := s.lanes()

	fifo := filepath.Join(s.alphaCtl.dir, "mcp-in")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	out := s.alphaCtl.start(fifo, s.env(), s.atc, "mcp")
	in, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	call := func(id int, name string, args map[string]any) {
		raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := in.Write(append(raw, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(id int) map[string]any {
		var got map[string]any
		until(t, "an answer to request "+strconv.Itoa(id), func() string {
			for _, line := range lines(readOutput(out)) {
				var a map[string]any
				if json.Unmarshal([]byte(line), &a) == nil && a["id"] == float64(id) {
					got = a
					return ""
				}
			}
			return "none yet"
		})
		return got
	}
	if _, err := in.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if init := answer(1)["result"].(map[string]any); init["serverInfo"].(map[string]any)["name"] != "atc" {
		t.Fatalf("initialize = %v", init)
	}

	call(2, "atc_sessions", map[string]any{})
	text := answer(2)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var directory protocol.Directory
	if err := json.Unmarshal([]byte(text), &directory); err != nil {
		t.Fatalf("atc_sessions: %v\n%s", err, text)
	}
	selves := 0
	for _, entry := range directory.Sessions {
		if entry.Self {
			selves++
			if entry.LaneID != alphaLane {
				t.Errorf("self is lane %s, want alpha's %s", entry.LaneID, alphaLane)
			}
		}
	}
	if len(directory.Sessions) != 3 || selves != 1 {
		t.Fatalf("directory = %+v", directory)
	}

	call(3, "atc_send", map[string]any{"to": "lane:" + gammaLane, "body": "from the MCP tool", "expires_in": "2h"})
	result := answer(3)["result"].(map[string]any)
	if result["isError"] != false {
		t.Fatalf("atc_send = %v", result)
	}
	id := strings.Fields(strings.TrimPrefix(result["content"].([]any)[0].(map[string]any)["text"].(string), "sent "))[0]
	stored := s.message(id)
	// The console computes the expiry a moment before it stamps the message, so the two are 2 hours apart to within
	// the time that takes.
	if span := stored.ExpiresAt - stored.CreatedAt; stored.From.ID != alphaLane || stored.To.ID != gammaLane ||
		span < 2*time.Hour.Milliseconds()-1000 || span > 2*time.Hour.Milliseconds() {
		t.Fatalf("stored = %+v", stored)
	}
	eventually(t, "codex queue to be asked", func() bool { return len(codexCalls(s.codexDir)) == 1 })

	// A refusal of the console comes back inside the result.
	call(4, "atc_send", map[string]any{"to": "name:nobody", "body": "hi"})
	refused := answer(4)["result"].(map[string]any)
	if refused["isError"] != true || !strings.Contains(refused["content"].([]any)[0].(map[string]any)["text"].(string), "not_found") {
		t.Errorf("a send to a name that is nobody's = %v", refused)
	}

	// An address with a "/" names a stream: an empty one after it reaches nobody, never the whole project
	// (messaging.md, "Addressing"), though the project has a live coordinator and sessions outside any stream.
	ctx := context.Background()
	p, err := s.console.st.CreateProject(ctx, store.NewProject{
		Slug: "shop", Name: "shop", Repositories: []store.NewRepository{{Slug: "shop", RepoURL: "git@github.com:example/repo.git"}},
		AllowedMachineIDs: []string{s.id},
	}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	for lane, role := range map[string]string{charlieLane: store.RoleCoordinator, gammaLane: store.RoleWorker} {
		storetest.Exec(t, s.console.dbURL, "UPDATE sessions SET project_id = $2, role = $3 WHERE lane_id = $1", lane, p.ID, role)
	}
	for i, to := range []string{"project:shop/", "coordinator:shop/"} {
		call(5+i, "atc_send", map[string]any{"to": to, "body": "hi"})
		refused := answer(5 + i)["result"].(map[string]any)
		if refused["isError"] != true || !strings.Contains(refused["content"].([]any)[0].(map[string]any)["text"].(string), "not_found") {
			t.Errorf("a send to %s = %v", to, refused)
		}
	}
}

// A Claude Code session with no socket is reached through its pane, and only while it is idle.
func TestAMessageReachesAnIdleSessionThroughItsPaneAndWaitsForABusyOne(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{charlieHasNoSocket: true, alphaHasNoSocket: true})
	alphaLane, charlieLane, gammaLane := s.lanes()

	// charlie is idle: the text is typed into its pane, and Enter pressed.
	idle := sentID(t, s.gammaCtl.run(s.env(), s.atc, "send", "--to", "lane:"+charlieLane, "knock knock"))
	var pane string
	eventually(t, "the message to be typed into charlie's pane", func() bool {
		pane = s.tmux.output("capture-pane", "-p", "-J", "-t", "charlie:")
		return strings.Contains(pane, "knock knock")
	})
	if !strings.Contains(pane, "[atc message "+idle+" from handle:"+s.handleOf(gammaLane)+" (Codex on omega) · kind instruction") {
		t.Errorf("charlie's pane:\n%s", pane)
	}
	if view := s.waitState(idle, protocol.MessageHandedOff); view.DeliveredVia != protocol.ViaTmuxKeys {
		t.Errorf("delivered via %q", view.DeliveredVia)
	}

	// alpha is working: its pane is left alone until it is idle.
	busy := sentID(t, s.gammaCtl.run(s.env(), s.atc, "send", "--to", "lane:"+alphaLane, "when you are free"))
	s.waitState(busy, protocol.MessageAtWorker)
	time.Sleep(500 * time.Millisecond)
	if pane := s.tmux.output("capture-pane", "-p", "-J", "-t", "alpha:"); strings.Contains(pane, "when you are free") {
		t.Fatalf("text was typed into a session at work:\n%s", pane)
	}
	if got := s.message(busy).State; got != protocol.MessageAtWorker {
		t.Fatalf("the message to a session at work is %s", got)
	}
	s.home.setStatus(s.alpha, "idle")
	eventually(t, "the message to be typed once alpha is idle", func() bool {
		return strings.Contains(s.tmux.output("capture-pane", "-p", "-J", "-t", "alpha:"), "when you are free")
	})
	s.waitState(busy, protocol.MessageHandedOff)
}
