package delivery_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/testwait"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// scale makes every wait of the delivery a thousandth of the spec's: a step every millisecond, a retry every 3 ms,
// and a refusal after 120 ms of failing.
const scale = 0.001

const wait = 10 * time.Second

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	if !testwait.Until(wait, 2*time.Millisecond, condition) {
		t.Fatalf("timed out waiting for %s", what)
	}
}

// passes waits until the delivery has begun n more passes over what it holds, so that the n-1 passes between ran
// whole after the test changed something. A test that asserts that something did not happen waits on this, not on a
// sleep: under load a sleep can end before a single pass ran, and the assertion then proves nothing.
func (e *env) passes(n int64) {
	e.t.Helper()
	want := e.source.reads.Load() + n
	if !testwait.Until(wait, time.Millisecond, func() bool { return e.source.reads.Load() >= want }) {
		e.t.Fatalf("the delivery made %d of %d passes", n-(want-e.source.reads.Load()), n)
	}
}

// host is what atcd gives a delivery: the real queue and the real journal, so every event is checked as the
// console will check it, and every record is kept as atcd keeps it.
type host struct {
	*daemon.Queue
	*journal.Journal
	log *slog.Logger
	// calls counts the events the delivery tried to journal. The calls from failFrom, for failCount of them, fail.
	calls             atomic.Int32
	failFrom          atomic.Int32
	failCount         atomic.Int32
	failIntent        atomic.Bool
	commitIntentError atomic.Bool
	failOutcome       atomic.Bool
	setFailures       atomic.Int32
}

func (h *host) Emit(ctx context.Context, spec daemon.EventSpec) (protocol.Event, error) {
	n := h.calls.Add(1)
	if from := h.failFrom.Load(); from > 0 && n >= from && n < from+h.failCount.Load() {
		return protocol.Event{}, errors.New("the journal is full")
	}
	return h.Queue.Emit(ctx, spec)
}

func (h *host) SetApplied(ctx context.Context, key, outcome string) error {
	if strings.HasPrefix(key, "command:") {
		var record struct {
			Typed bool `json:"typed"`
		}
		if err := json.Unmarshal([]byte(outcome), &record); err != nil {
			return err
		}
		if (!record.Typed && h.failIntent.Load()) || (record.Typed && h.failOutcome.Load()) {
			h.setFailures.Add(1)
			return errors.New("the journal is full")
		}
		if !record.Typed && h.commitIntentError.CompareAndSwap(true, false) {
			if err := h.Journal.SetApplied(ctx, key, outcome); err != nil {
				return err
			}
			h.setFailures.Add(1)
			return errors.New("intent committed but its reply was lost")
		}
	}
	return h.Journal.SetApplied(ctx, key, outcome)
}

// failCalls makes the calls from the nth, count of them, fail to journal.
func (h *host) failCalls(from, count int32) {
	h.failFrom.Store(from)
	h.failCount.Store(count)
}

func (h *host) Projects() []protocol.ProjectRef { return nil }
func (h *host) SetWarning(string, bool)         {}
func (h *host) SetParseRejects(int)             {}
func (h *host) Logger() *slog.Logger            { return h.log }

// source is the sessions of the machine as discovery reports them.
type source struct {
	mu   sync.Mutex
	rows []protocol.SessionRow
	// reads counts the delivery's snapshots: it takes one at the start of every pass.
	reads atomic.Int64
	// lagged is a change discovery has not seen yet: it shows in the snapshot from read lagAt on (changeAfter).
	lagged func()
	lagAt  int64
}

func (s *source) Run(ctx context.Context, _ daemon.Host) error { <-ctx.Done(); return nil }
func (s *source) Summary() []protocol.SummarySession           { return nil }
func (s *source) AssignLanes([]protocol.LaneAssignment)        {}
func (s *source) Snapshot() ([]protocol.SessionRow, bool) {
	n := s.reads.Add(1)
	s.mu.Lock()
	if s.lagged != nil && n >= s.lagAt {
		s.lagged()
		s.lagged = nil
	}
	s.mu.Unlock()
	return s.current(), true
}

// changeAfter changes a lane's row as discovery does, late: the delivery's next n snapshots still show the row as
// it was, and the change shows from the one after. Discovery updates its snapshot only at the end of a cycle, which
// takes half a second or more, so a command's effect reaches it well after the Enter.
func (s *source) changeAfter(n int64, lane string, f func(*protocol.SessionRow)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lagAt = s.reads.Load() + n + 1
	s.lagged = func() {
		for i := range s.rows {
			if string(s.rows[i].LaneID) == lane {
				f(&s.rows[i])
			}
		}
	}
}

func (s *source) current() []protocol.SessionRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.SessionRow(nil), s.rows...)
}

func (s *source) set(rows ...protocol.SessionRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = rows
}

func (s *source) change(lane string, f func(*protocol.SessionRow)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if string(s.rows[i].LaneID) == lane {
			f(&s.rows[i])
		}
	}
}

// codexQueue records what `codex queue` was asked and can be made to fail.
type codexQueue struct {
	mu    sync.Mutex
	calls [][2]string
	fail  error
}

func (c *codexQueue) run(_ context.Context, thread, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, [2]string{thread, text})
	return c.fail
}

func (c *codexQueue) all() [][2]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][2]string(nil), c.calls...)
}

func (c *codexQueue) setFail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail = err
}

// panes records what is typed into tmux panes, and lists the panes the test gives it.
type panes struct {
	ignoreEnter bool
	onEnter     func()
	mu          sync.Mutex
	calls       []string
	listing     []tmux.PaneInfo
	lists       int
	input       map[string]string
	// view, when set, is the screen of a pane with nothing typed in it, in place of a bare prompt.
	view string
}

func (p *panes) Screen(_ context.Context, target string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.view != "" && p.input[target] == "" {
		return p.view, nil
	}
	return "❯ " + p.input[target], nil
}

func (p *panes) ListPanes(context.Context) ([]tmux.PaneInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lists++
	return append([]tmux.PaneInfo(nil), p.listing...), nil
}

func (p *panes) listed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lists
}

func (p *panes) Type(_ context.Context, target, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.input == nil {
		p.input = make(map[string]string)
	}
	p.input[target] += text
	p.calls = append(p.calls, "type "+target+" "+text)
	return nil
}

func (p *panes) Keys(_ context.Context, target string, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, key := range keys {
		if (key == "Enter" && !p.ignoreEnter) || key == "C-u" {
			delete(p.input, target)
		}
	}
	p.calls = append(p.calls, "keys "+target+" "+strings.Join(keys, " "))
	if p.onEnter != nil && slices.Contains(keys, "Enter") {
		p.onEnter()
	}
	return nil
}

func (p *panes) all() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// env is one machine's delivery, with a home of its own, a socket directory, and fakes for the tools.
type env struct {
	t       *testing.T
	home    string
	dir     string
	journal *journal.Journal
	host    *host
	source  *source
	queue   *codexQueue
	panes   *panes
	logs    *syncBuffer
	d       *delivery.Delivery
	cancel  context.CancelFunc
	done    chan error
	now     func() time.Time
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir, err := os.MkdirTemp("", "dl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	j, err := journal.Open(filepath.Join(dir, "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	logs := &syncBuffer{}
	e := &env{
		t: t, home: filepath.Join(dir, "home"), dir: dir, journal: j, source: &source{}, queue: &codexQueue{}, panes: &panes{}, logs: logs,
		now: time.Now,
	}
	if err := os.MkdirAll(e.home, 0o700); err != nil {
		t.Fatal(err)
	}
	e.host = &host{Queue: daemon.NewQueue(j, time.Now), Journal: j, log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the delivery's log:\n%s", logs.String())
		}
	})
	e.d = e.newDelivery()
	return e
}

func (e *env) newDelivery() *delivery.Delivery {
	return delivery.New(delivery.Config{
		Home: e.home, Logger: e.host.log, Timing: daemon.Timing{Scale: scale}, Now: func() time.Time { return e.now() },
		Queue: e.queue.run, Tmux: func(string) (delivery.Typer, error) { return e.panes, nil },
		Lookup: func(string) (string, bool) { return "", false },
	})
}

// start runs the delivery, and returns when it stopped.
func (e *env) start() {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.done = make(chan error, 1)
	d := e.d
	go func() { e.done <- d.Run(ctx, e.host, e.source) }()
	e.t.Cleanup(e.stop)
}

func (e *env) stop() {
	if e.cancel == nil {
		return
	}
	e.cancel()
	select {
	case err := <-e.done:
		if err != nil {
			e.t.Errorf("the delivery ended with %v", err)
		}
	case <-time.After(wait):
		e.t.Error("the delivery did not stop")
	}
	e.cancel = nil
}

// restart stops the delivery and starts a new one over the same journal and files, as a restart of atcd does.
func (e *env) restart() {
	e.t.Helper()
	e.stop()
	e.d = e.newDelivery()
	e.start()
}

// reports lists the message.report events atcd journaled, in order.
func (e *env) reports() []protocol.MessageReport {
	e.t.Helper()
	events, err := e.journal.Pending(context.Background(), 0, 1000, 1<<24)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []protocol.MessageReport
	for _, ev := range events {
		if ev.Type != "message.report" {
			continue
		}
		var r protocol.MessageReport
		if err := json.Unmarshal(ev.Data, &r); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// states lists the states reported for one message.
func (e *env) states(id string) []string {
	var out []string
	for _, r := range e.reports() {
		if r.MessageID == id {
			out = append(out, r.State)
		}
	}
	return out
}

func (e *env) report(id, state string) (protocol.MessageReport, bool) {
	for _, r := range e.reports() {
		if r.MessageID == id && r.State == state {
			return r, true
		}
	}
	return protocol.MessageReport{}, false
}

func (e *env) apply(items ...protocol.MessageItem) {
	e.t.Helper()
	if err := e.d.Apply(context.Background(), protocol.DesiredState{Rev: 1, Messages: items}); err != nil {
		e.t.Fatal(err)
	}
}

// --- sessions and messages ---

type claudeSession struct {
	lane, sessionID, cwd, transcript string
	socket                           *listener
}

// claude lays out a Claude Code session: a messaging socket, a transcript of the fixture, and the row discovery
// would report for it. With tmux set the row also says the session is in a pane.
func (e *env) claude(name string, mutate ...func(*protocol.SessionRow)) *claudeSession {
	e.t.Helper()
	s := &claudeSession{lane: protocol.NewULID(), cwd: "/home/user/" + name}
	s.sessionID = "sess-" + strings.ToLower(protocol.NewULID())
	s.socket = listenOn(e.t, e.dir, name+".sock")
	s.transcript = filepath.Join(e.home, ".claude", "projects", encode(s.cwd), s.sessionID+".jsonl")
	writeFile(e.t, s.transcript, string(fixtureFile(e.t, "claude", "idle", "transcript.jsonl")))
	row := protocol.SessionRow{
		LaneID: protocol.NullString(s.lane), Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved, PID: 4242,
		ProcessStartedAt: 1, ProviderSessionID: s.sessionID, CWD: s.cwd, State: protocol.StateIdle, StateAt: 1,
		Messaging: &protocol.Messaging{SocketPath: s.socket.path, PeerProtocol: 1},
	}
	for _, f := range mutate {
		f(&row)
	}
	e.source.set(append(rowsOf(e.source), row)...)
	return s
}

func rowsOf(s *source) []protocol.SessionRow { return s.current() }

type codexSession struct {
	lane, thread, rollout string
}

// codex lays out a Codex session: a rollout of the fixture, and the row discovery would report for it.
func (e *env) codex(mutate ...func(*protocol.SessionRow)) *codexSession {
	e.t.Helper()
	s := &codexSession{lane: protocol.NewULID(), thread: "a8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0"}
	s.rollout = filepath.Join(e.home, ".codex", "sessions", "2026", "12", "13", "rollout-2026-12-13T10-00-00-"+s.thread+".jsonl")
	writeFile(e.t, s.rollout, string(fixtureFile(e.t, "codex", "no-daemon-idle", "rollout.jsonl")))
	row := protocol.SessionRow{
		LaneID: protocol.NullString(s.lane), Generation: 1, Provider: protocol.ProviderCodex, Kind: protocol.KindObserved, PID: 4343,
		ProcessStartedAt: 1, ProviderSessionID: s.thread, State: protocol.StateIdle, StateAt: 1,
		Messaging: &protocol.Messaging{QueueCapable: true},
	}
	for _, f := range mutate {
		f(&row)
	}
	e.source.set(append(rowsOf(e.source), row)...)
	return s
}

func encode(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendLine(t *testing.T, path string, line []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
}

// message makes the item of desired state for a message to a lane.
func message(lane, body string) protocol.MessageItem {
	id := protocol.NewULID()
	return protocol.MessageItem{
		ID: id, LaneID: lane, Generation: 1, ThreadID: id, Kind: protocol.MessageInstruction, Body: body,
		From:         protocol.MessageSender{Kind: protocol.FromSession, ID: protocol.NewULID(), Name: "boss", Address: "coordinator:ropeshift", Provider: "codex", Machine: "alpha"},
		StaleAfterMs: 600_000, ExpireAfterMs: 86_400_000,
	}
}

// listener is a fake Claude Code messaging socket, which keeps every line written to it.
type listener struct {
	path string
	ln   net.Listener
	mu   sync.Mutex
	got  []string
}

func listenOn(t *testing.T, dir, name string) *listener {
	t.Helper()
	l := &listener{path: filepath.Join(dir, name)}
	ln, err := net.Listen("unix", l.path)
	if err != nil {
		t.Fatal(err)
	}
	l.ln = ln
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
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

func (l *listener) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.got...)
}

// content decodes the text a line of the socket carries.
func content(t *testing.T, line string) string {
	t.Helper()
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
	return got.Message.Content
}

// --- the tests ---

// A message to a Claude Code session goes through its messaging socket, and its admission is read from the
// transcript.
func TestClaudeMessageGoesThroughTheSocketAndIsAdmittedByTheTranscript(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker")
	msg := message(s.lane, "please review PR 12")
	e.start()
	e.apply(msg)

	eventually(t, "the message at the socket", func() bool { return len(s.socket.lines()) == 1 })
	if got, want := content(t, s.socket.lines()[0]), delivery.Wrap(msg); got != want {
		t.Fatalf("delivered text =\n%s\nwant\n%s", got, want)
	}
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	if r, _ := e.report(msg.ID, "handed_off"); r.DeliveredVia != protocol.ViaClaudeSocket {
		t.Errorf("the route recorded = %q", r.DeliveredVia)
	}
	if got := e.states(msg.ID); strings.Join(got, ",") != "at_worker,handed_off" {
		t.Fatalf("states = %v, want at_worker then handed_off", got)
	}

	// The session starts a turn on the message: its transcript has the user's record.
	e.passes(20)
	if _, ok := e.report(msg.ID, "admitted"); ok {
		t.Fatal("admitted before the transcript shows the message")
	}
	appendLine(t, s.transcript, claudeUser(t, delivery.Wrap(msg)))
	eventually(t, "admitted", func() bool { _, ok := e.report(msg.ID, "admitted"); return ok })
	r, _ := e.report(msg.ID, "admitted")
	if r.DeliveredVia != protocol.ViaClaudeSocket {
		t.Errorf("the admission says the route was %q", r.DeliveredVia)
	}
	if got := e.states(msg.ID); strings.Join(got, ",") != "at_worker,handed_off,admitted" {
		t.Fatalf("states = %v", got)
	}
	// It is done: a snapshot that still lists it delivers nothing again.
	e.apply(msg)
	e.passes(30)
	if n := len(s.socket.lines()); n != 1 {
		t.Fatalf("the message was written %d times", n)
	}
	// Every event of the delivery is one the console takes: the queue validated each as the console will.
	for _, r := range e.reports() {
		if r.MessageID != msg.ID {
			t.Errorf("a report of %s", r.MessageID)
		}
	}
	// No body in any log line.
	if strings.Contains(e.logs.String(), "please review") {
		t.Errorf("the log holds the message:\n%s", e.logs.String())
	}
}

// A message to a Codex session is queued with `codex queue`, and its admission is read from the rollout.
func TestCodexMessageIsQueuedAndIsAdmittedByTheRollout(t *testing.T) {
	e := newEnv(t)
	s := e.codex()
	msg := message(s.lane, "run the migration")
	e.start()
	e.apply(msg)

	eventually(t, "codex queue", func() bool { return len(e.queue.all()) == 1 })
	call := e.queue.all()[0]
	if call[0] != s.thread || call[1] != delivery.Wrap(msg) {
		t.Fatalf("codex queue was asked %q", call)
	}
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	if r, _ := e.report(msg.ID, "handed_off"); r.DeliveredVia != protocol.ViaCodexQueue {
		t.Errorf("the route recorded = %q", r.DeliveredVia)
	}
	appendLine(t, s.rollout, codexUserMessage(t, delivery.Wrap(msg)))
	eventually(t, "admitted", func() bool { _, ok := e.report(msg.ID, "admitted"); return ok })
	if got := e.states(msg.ID); strings.Join(got, ",") != "at_worker,handed_off,admitted" {
		t.Fatalf("states = %v", got)
	}
}

// What was in the transcript before the delivery is no admission, and a message that is quoted is none either.
func TestOnlyWhatIsWrittenAfterTheDeliveryAdmits(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker")
	msg := message(s.lane, "hello")
	// A copy of the message already sits in the transcript, as an earlier delivery of the same message would have
	// left it: the new delivery reads from the end of the file at the moment it hands the message off.
	appendLine(t, s.transcript, claudeUser(t, delivery.Wrap(msg)))
	e.start()
	e.apply(msg)
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	e.passes(30)
	if _, ok := e.report(msg.ID, "admitted"); ok {
		t.Fatal("a line that was there before the delivery admitted the message")
	}
	appendLine(t, s.transcript, mustJSON(t, map[string]any{
		"type": "assistant", "message": map[string]any{"role": "assistant", "content": "I will answer " + msg.ID},
	}))
	e.passes(30)
	if _, ok := e.report(msg.ID, "admitted"); ok {
		t.Fatal("an assistant record admitted the message")
	}
	appendLine(t, s.transcript, claudeUser(t, delivery.Wrap(msg)))
	eventually(t, "admitted", func() bool { _, ok := e.report(msg.ID, "admitted"); return ok })
}

// A session that holds or refuses messages from other sessions is skipped by the socket route, and the pane takes
// the message when the session is idle.
func TestCrossSessionInboundHoldFallsBackToTheTmuxPane(t *testing.T) {
	for _, inbound := range []string{"hold", "refuse"} {
		t.Run(inbound, func(t *testing.T) {
			e := newEnv(t)
			s := e.claude("worker", func(r *protocol.SessionRow) {
				r.Messaging.Inbound = inbound
				r.TmuxSocket, r.TmuxTarget = "/tmp/tmux-1000/default", "work:@1.%1"
			})
			msg := message(s.lane, "knock knock")
			e.start()
			e.apply(msg)
			eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
			if n := len(s.socket.lines()); n != 0 {
				t.Fatalf("the socket of a session that %ss was written %d times", inbound, n)
			}
			calls := e.panes.all()
			if len(calls) != 2 || calls[0] != "type work:@1.%1 "+delivery.Wrap(msg) || calls[1] != "keys work:@1.%1 Enter" {
				t.Fatalf("the pane was given %q", calls)
			}
			if r, _ := e.report(msg.ID, "handed_off"); r.DeliveredVia != protocol.ViaTmuxKeys {
				t.Errorf("the route recorded = %q", r.DeliveredVia)
			}
		})
	}
}

// When the socket cannot be reached the pane is the next route, and it takes a message only while the session is
// idle: a session at work, or at a permission prompt, is waited for.
func TestPaneTypesOnlyIntoAnIdleSession(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", func(r *protocol.SessionRow) {
		r.TmuxSocket, r.TmuxTarget = "/tmp/tmux-1000/default", "work:@1.%1"
		r.State = protocol.StateWorking
	})
	_ = s.socket.ln.Close() // the socket does not answer
	msg := message(s.lane, "when you are free")
	e.start()
	e.apply(msg)

	eventually(t, "at_worker", func() bool { _, ok := e.report(msg.ID, "at_worker"); return ok })
	for _, state := range []string{protocol.StateWorking, protocol.StateWaitingForInput} {
		e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = state })
		e.passes(40)
		if calls := e.panes.all(); len(calls) != 0 {
			t.Fatalf("text was typed into a session that is %s: %q", state, calls)
		}
	}
	if _, ok := e.report(msg.ID, "refused"); ok {
		t.Fatal("a message that waits for an idle session was refused")
	}
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	if len(e.panes.all()) != 2 {
		t.Fatalf("pane calls = %q", e.panes.all())
	}
}

// A session that no route reaches has its message refused once it has been tried for a while.
func TestMessageNoRouteCanTakeIsRefused(t *testing.T) {
	for name, build := range map[string]func(*env) string{
		"a Claude Code session with no socket and no pane": func(e *env) string {
			return e.claude("mute", func(r *protocol.SessionRow) { r.Messaging = nil }).lane
		},
		"a Codex session with no thread": func(e *env) string {
			return e.codex(func(r *protocol.SessionRow) { r.ProviderSessionID = "" }).lane
		},
		// An agent that another session started in its pane is reported with no pane (session-discovery.md,
		// "Agents in another session's pane"): with no socket, nothing may type into the parent's pane for it.
		"a nested Claude Code session with no socket": func(e *env) string {
			return e.claude("nested", func(r *protocol.SessionRow) {
				r.Messaging, r.TerminalKind = nil, protocol.TerminalUnknown
			}).lane
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			lane := build(e)
			msg := message(lane, "anyone there?")
			e.start()
			e.apply(msg)
			eventually(t, "refused", func() bool { _, ok := e.report(msg.ID, "refused"); return ok })
			r, _ := e.report(msg.ID, "refused")
			if r.Reason != protocol.ReasonChannelUnavailable {
				t.Errorf("reason = %q", r.Reason)
			}
			if got := e.states(msg.ID); strings.Join(got, ",") != "at_worker,refused" {
				t.Errorf("states = %v", got)
			}
			if calls := e.panes.all(); len(calls) != 0 {
				t.Errorf("a session in no pane was typed into: %q", calls)
			}
		})
	}
}

// A route that keeps failing ends in a refusal, and one that fails once is tried again.
func TestFailingRoutesAreRetriedAndThenRefused(t *testing.T) {
	e := newEnv(t)
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	e.now = func() time.Time { return time.Unix(0, clock.Load()) }
	e.d = e.newDelivery()
	s := e.codex()
	msg := message(s.lane, "queue me")
	e.queue.setFail(errors.New("codex queue exited with status 1: busy"))
	e.start()
	e.apply(msg)
	for n := 1; n <= 3; n++ {
		eventually(t, "a retry attempt", func() bool { return len(e.queue.all()) >= n })
		clock.Add(int64(4 * time.Millisecond))
	}
	if _, ok := e.report(msg.ID, "handed_off"); ok {
		t.Fatal("handed off by a route that failed")
	}
	e.queue.setFail(nil)
	clock.Add(int64(4 * time.Millisecond))
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })

	// A route that never works ends the message.
	e2 := newEnv(t)
	var clock2 atomic.Int64
	clock2.Store(time.Now().UnixNano())
	e2.now = func() time.Time { return time.Unix(0, clock2.Load()) }
	e2.d = e2.newDelivery()
	s2 := e2.codex()
	msg2 := message(s2.lane, "never")
	e2.queue.setFail(errors.New("codex queue exited with status 1: no such thread"))
	e2.start()
	e2.apply(msg2)
	eventually(t, "the first failed attempt", func() bool { return strings.Contains(e2.logs.String(), "a message could not be delivered yet") })
	clock2.Add(int64(time.Second))
	eventually(t, "refused", func() bool { _, ok := e2.report(msg2.ID, "refused"); return ok })
	if r, _ := e2.report(msg2.ID, "refused"); r.Reason != protocol.ReasonUndeliverable {
		t.Errorf("reason = %q", r.Reason)
	}
	if strings.Contains(e2.logs.String(), "never") && strings.Contains(e2.logs.String(), "body") {
		t.Errorf("the log holds the body:\n%s", e2.logs.String())
	}
}

// A session that ended, or began a new generation, refuses what was meant for the old one.
func TestMessageToASessionThatEndedIsRefused(t *testing.T) {
	for name, change := range map[string]func(*protocol.SessionRow){
		"the session ended":        func(r *protocol.SessionRow) { r.State = protocol.StateEnded },
		"the session started anew": func(r *protocol.SessionRow) { r.Generation = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			s := e.claude("worker")
			msg := message(s.lane, "too late")
			e.source.change(s.lane, change)
			e.start()
			e.apply(msg)
			eventually(t, "refused", func() bool { _, ok := e.report(msg.ID, "refused"); return ok })
			r, _ := e.report(msg.ID, "refused")
			if r.Reason != protocol.ReasonGenerationEnded || len(s.socket.lines()) != 0 {
				t.Errorf("report = %+v, socket lines = %d", r, len(s.socket.lines()))
			}
		})
	}
}

// A session discovery has not found yet is waited for, and the message is delivered when it appears.
func TestMessageWaitsForASessionDiscoveryHasNotFoundYet(t *testing.T) {
	e := newEnv(t)
	lane := protocol.NewULID()
	msg := message(lane, "early")
	e.start()
	e.apply(msg)
	eventually(t, "at_worker", func() bool { _, ok := e.report(msg.ID, "at_worker"); return ok })
	e.passes(30)
	if _, ok := e.report(msg.ID, "refused"); ok {
		t.Fatal("a message to a session that is not known yet was refused")
	}
	s := e.claude("late", func(r *protocol.SessionRow) { r.LaneID = protocol.NullString(lane) })
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	eventually(t, "the line at the socket", func() bool { return len(s.socket.lines()) == 1 })
}

// A message that has expired is not delivered.
func TestExpiredMessageIsNotDelivered(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker")
	msg := message(s.lane, "stale")
	msg.AgeMs, msg.ExpireAfterMs = 90_000, 60_000 // it expired half a minute ago
	e.start()
	e.apply(msg)
	eventually(t, "at_worker", func() bool { _, ok := e.report(msg.ID, "at_worker"); return ok })
	e.passes(30)
	if len(s.socket.lines()) != 0 {
		t.Fatal("an expired message was delivered")
	}
	if _, ok := e.report(msg.ID, "handed_off"); ok {
		t.Fatal("an expired message was handed off")
	}
}

// A message that the console no longer lists is let go.
func TestAMessageTheConsoleNoLongerListsIsNotDelivered(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", func(r *protocol.SessionRow) {
		r.Messaging = nil
		r.TmuxSocket, r.TmuxTarget = "/x", "w:@1.%1"
		r.State = protocol.StateWorking
	})
	msg := message(s.lane, "retracted")
	e.start()
	e.apply(msg)
	eventually(t, "at_worker", func() bool { _, ok := e.report(msg.ID, "at_worker"); return ok })
	e.apply() // the console expired it
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateIdle })
	e.passes(40)
	if len(e.panes.all()) != 0 {
		t.Fatalf("a message the console let go was typed: %q", e.panes.all())
	}
}

// A snapshot that lists a message again does not deliver it again, and neither does a restart.
func TestAMessageIsDeliveredOnceAcrossSnapshotsAndRestarts(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker")
	msg := message(s.lane, "once")
	e.start()
	for range 3 {
		e.apply(msg)
	}
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	e.apply(msg)
	e.restart()
	e.apply(msg) // the console has not heard of the handoff yet, and lists it again
	e.passes(50)
	if n := len(s.socket.lines()); n != 1 {
		t.Fatalf("the message was written %d times", n)
	}
	// The restarted delivery goes on watching, and reports the admission.
	appendLine(t, s.transcript, claudeUser(t, delivery.Wrap(msg)))
	eventually(t, "admitted after the restart", func() bool { _, ok := e.report(msg.ID, "admitted"); return ok })
	if n := len(s.socket.lines()); n != 1 {
		t.Fatalf("the message was written %d times", n)
	}
}

// A restart between taking a message and handing it off delivers it, once.
func TestARestartBeforeTheHandoffDeliversTheMessage(t *testing.T) {
	e := newEnv(t)
	s := e.codex()
	msg := message(s.lane, "carry on")
	e.queue.setFail(errors.New("not yet"))
	e.start()
	e.apply(msg)
	eventually(t, "at_worker and a try", func() bool {
		_, ok := e.report(msg.ID, "at_worker")
		return ok && len(e.queue.all()) > 0
	})
	e.queue.setFail(nil)
	e.restart()
	e.apply(msg) // the console, which was told only at_worker, offers it again
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	// at_worker was reported once: the record said the message was taken.
	if got := e.states(msg.ID); strings.Join(got, ",") != "at_worker,handed_off" {
		t.Fatalf("states = %v", got)
	}
}

// A handoff whose report could not be journaled is reported when the journal can take it, and the message is not
// delivered again; a report of at_worker that fails is made again before the message is delivered.
func TestAReportThatCouldNotBeJournaledIsMadeLater(t *testing.T) {
	for name, failing := range map[string]int32{"the at_worker report": 1, "the handed_off report": 2} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			s := e.claude("worker")
			msg := message(s.lane, "journal trouble")
			e.host.failCalls(failing, 1)
			e.start()
			e.apply(msg)
			eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
			if got := e.states(msg.ID); strings.Join(got, ",") != "at_worker,handed_off" {
				t.Fatalf("states = %v", got)
			}
			e.passes(30)
			if n := len(s.socket.lines()); n != 1 {
				t.Fatalf("the message was written %d times", n)
			}
		})
	}
}

// The watch for an admission ends with the session, and with the message's time.
func TestWatchEnds(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker")
	msg := message(s.lane, "will the session end first")
	e.start()
	e.apply(msg)
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	e.source.change(s.lane, func(r *protocol.SessionRow) { r.State = protocol.StateEnded })
	eventually(t, "the watch to end", func() bool {
		items, err := e.journal.AppliedWithPrefix(context.Background(), "message:")
		if err != nil || len(items) != 1 {
			return false
		}
		return strings.Contains(items[0].Outcome, `"phase":"done"`)
	})
	if _, ok := e.report(msg.ID, "admitted"); ok {
		t.Error("a message of a session that ended was admitted")
	}
}

// A message in the wrapper of a body that is not text for the shell or the terminal reaches Codex whole.
func TestBodiesReachTheSessionUnchanged(t *testing.T) {
	e := newEnv(t)
	s := e.codex()
	body := "line one\n\nline three with \"quotes\", $(subshell), `ticks`, <angle> & unicode · é\n" + strings.Repeat("x", 8000)
	msg := message(s.lane, body)
	e.start()
	e.apply(msg)
	eventually(t, "codex queue", func() bool { return len(e.queue.all()) == 1 })
	if got := e.queue.all()[0][1]; !strings.HasSuffix(got, body) || !strings.HasPrefix(got, "[atc message "+msg.ID) {
		t.Fatalf("the queued text does not end with the body")
	}
}

// fakeCodexBin writes a codex that records its arguments in a file beside itself.
func fakeCodexBin(t *testing.T) (codex, args string) {
	t.Helper()
	bin := t.TempDir()
	codex, args = filepath.Join(bin, "codex"), filepath.Join(bin, "args")
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > \"" + args + "\"\n"
	if err := os.WriteFile(codex, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return codex, args
}

// deliverToCodex runs a delivery with the config over a Codex session, and checks what the codex it ran was asked.
func deliverToCodex(t *testing.T, cfg delivery.Config, argsFile string) {
	t.Helper()
	e := newEnv(t)
	s := e.codex()
	cfg.Home, cfg.Logger, cfg.Timing = e.home, e.host.log, daemon.Timing{Scale: scale}
	cfg.Tmux = func(string) (delivery.Typer, error) { return e.panes, nil }
	e.d = delivery.New(cfg)
	msg := message(s.lane, "run by the default route")
	e.start()
	e.apply(msg)
	eventually(t, "handed_off", func() bool { _, ok := e.report(msg.ID, "handed_off"); return ok })
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	if len(args) != 5 || args[0] != "queue" || args[1] != "--thread" || args[2] != s.thread || args[3] != "--message" || args[4] != delivery.Wrap(msg) {
		t.Fatalf("codex was asked %q", args)
	}
}

// With no queue of its own, the delivery runs the codex its lookup finds.
func TestTheDefaultQueueRunsTheCodexItFinds(t *testing.T) {
	codex, args := fakeCodexBin(t)
	deliverToCodex(t, delivery.Config{Lookup: func(name string) (string, bool) { return codex, name == "codex" }}, args)
}

// With no lookup either, the delivery finds codex the way atcd finds the provider CLIs. The test puts a codex of
// its own first on the PATH, and goes no further when another one is found before it: the real one is never asked
// to queue anything.
func TestTheDefaultLookupFindsCodexOnThePath(t *testing.T) {
	codex, args := fakeCodexBin(t)
	t.Setenv("PATH", filepath.Dir(codex)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if found, ok := daemon.NewProber(t.TempDir()).Lookup("codex"); !ok || found != codex {
		t.Skipf("atcd would run %q for codex, not the one of this test", found)
	}
	deliverToCodex(t, delivery.Config{}, args)
}

// waitings lists the message.waiting events atcd journaled for a message.
func (e *env) waitings(id string) []protocol.MessageWaiting {
	e.t.Helper()
	events, err := e.journal.Pending(context.Background(), 0, 1000, 1<<24)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []protocol.MessageWaiting
	for _, ev := range events {
		if ev.Type != protocol.EventMessageWaiting {
			continue
		}
		var w protocol.MessageWaiting
		if err := json.Unmarshal(ev.Data, &w); err != nil {
			e.t.Fatal(err)
		}
		if w.MessageID == id {
			out = append(out, w)
		}
	}
	return out
}

// The pane route never types a message after unsent text in the input, which Enter would submit with it: the
// message waits, the console is told why once, and it goes in alone once the input is empty.
func TestPaneNeverJoinsAMessageToUnsentInput(t *testing.T) {
	e := newEnv(t)
	s := e.claude("worker", func(r *protocol.SessionRow) {
		r.TmuxSocket, r.TmuxTarget = "/tmp/tmux-1000/default", "work:@1.%1"
	})
	_ = s.socket.ln.Close() // the socket does not answer
	e.panes.mu.Lock()
	e.panes.input = map[string]string{"work:@1.%1": "owner draft"}
	e.panes.mu.Unlock()
	msg, other := message(s.lane, "when you are free"), message(s.lane, "and this too")
	e.start()
	e.apply(msg, other)

	eventually(t, "message.waiting", func() bool { return len(e.waitings(msg.ID)) > 0 && len(e.waitings(other.ID)) > 0 })
	// Several retries pass: the messages are tried again and again, and each is reported once.
	e.passes(200)
	if calls := e.panes.all(); len(calls) != 0 {
		t.Fatalf("text was typed after unsent input: %q", calls)
	}
	a, b := e.waitings(msg.ID), e.waitings(other.ID)
	if len(a) != 1 || len(b) != 1 || a[0].Reason != protocol.WaitingInputNotEmpty || b[0].Reason != protocol.WaitingInputNotEmpty {
		t.Fatalf("message.waiting = %+v %+v, want one input_not_empty each", a, b)
	}
	// One draft: only the first message to wait for it marks a new draft, which is what the owner is told of.
	if a[0].NewDraft == b[0].NewDraft {
		t.Fatalf("new_draft = %v and %v, want exactly one", a[0].NewDraft, b[0].NewDraft)
	}
	if _, ok := e.report(msg.ID, "refused"); ok {
		t.Fatal("a message that waits for an empty input was refused")
	}
	e.panes.mu.Lock()
	delete(e.panes.input, "work:@1.%1")
	e.panes.mu.Unlock()
	eventually(t, "handed_off", func() bool {
		_, one := e.report(msg.ID, "handed_off")
		_, two := e.report(other.ID, "handed_off")
		return one && two
	})
	for _, m := range []protocol.MessageItem{msg, other} {
		if !slices.Contains(e.panes.all(), "type work:@1.%1 "+delivery.Wrap(m)) {
			t.Fatalf("the pane was given %q", e.panes.all())
		}
	}
	// A later draft is a new one: its first waiting message marks it again.
	e.panes.mu.Lock()
	e.panes.input["work:@1.%1"] = "another draft"
	e.panes.mu.Unlock()
	later := message(s.lane, "later")
	e.apply(msg, other, later)
	eventually(t, "the later message.waiting", func() bool { return len(e.waitings(later.ID)) == 1 })
	if w := e.waitings(later.ID); !w[0].NewDraft {
		t.Fatalf("a later draft: %+v", w)
	}
}
