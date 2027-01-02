package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fakeLabd is an atcd's local socket that answers as the test says: a real Unix socket, spoken to by the real
// client, so the command line is tested the whole way over the wire.
type fakeLabd struct {
	t *testing.T

	mu        sync.Mutex
	sent      []protocol.SendBody
	failSend  *protocol.Error
	answer    protocol.SendReply
	directory protocol.Directory
	waiting   []localapi.WaitingMessage
	noticed   map[string]bool
}

func startFakeLabd(t *testing.T) *fakeLabd {
	t.Helper()
	paths := stateDir(t)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLabd{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+localapi.PathSend, f.postSend)
	mux.HandleFunc("GET "+localapi.PathSessions, func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		protocol.WriteJSON(w, http.StatusOK, f.directory)
	})
	mux.HandleFunc("GET "+localapi.PathWaiting, func(w http.ResponseWriter, _ *http.Request) { f.answerWaiting(w, false) })
	mux.HandleFunc("POST "+localapi.PathWaiting, func(w http.ResponseWriter, _ *http.Request) { f.answerWaiting(w, true) })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func (f *fakeLabd) postSend(w http.ResponseWriter, r *http.Request) {
	var body protocol.SendBody
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		protocol.WriteError(w, err)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, body)
	if f.failSend != nil {
		protocol.WriteError(w, f.failSend)
		return
	}
	reply := f.answer
	if len(reply.Messages) == 0 {
		reply = protocol.SendReply{
			ThreadID: body.ID, Messages: []protocol.SentMessage{{ID: body.ID, To: body.To, State: protocol.MessageQueued}},
		}
	}
	protocol.WriteJSON(w, http.StatusCreated, reply)
}

// answerWaiting answers as atcd does: a notice names each message once.
func (f *fakeLabd) answerWaiting(w http.ResponseWriter, notice bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noticed == nil {
		f.noticed = map[string]bool{}
	}
	out := []localapi.WaitingMessage{}
	for _, m := range f.waiting {
		if notice && f.noticed[m.ID] {
			continue
		}
		f.noticed[m.ID] = f.noticed[m.ID] || notice
		out = append(out, m)
	}
	protocol.WriteJSON(w, http.StatusOK, localapi.Waiting{Messages: out})
}

func (f *fakeLabd) bodies() []protocol.SendBody {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]protocol.SendBody(nil), f.sent...)
}

func labIn(stdin string, args ...string) (status int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	status = run(args, strings.NewReader(stdin), &out, &errOut, time.Now)
	return status, out.String(), errOut.String()
}

func TestSendSendsTheBodyAndSaysWhatWasStored(t *testing.T) {
	f := startFakeLabd(t)
	reply := protocol.NewULID()
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
		want  protocol.SendBody
	}{
		{"words after the flags", "", []string{"send", "--to", "owner", "PR", "12", "is", "ready"}, protocol.SendBody{To: "owner", Body: "PR 12 is ready"}},
		{"flags after the words", "", []string{"send", "done", "--to", "coordinator:ropeshift", "--kind", "notice"}, protocol.SendBody{To: "coordinator:ropeshift", Body: "done", Kind: "notice"}},
		{"one quoted argument", "", []string{"send", "--to", "name:infra-setup@gamma", "run the migration; then tell me"}, protocol.SendBody{To: "name:infra-setup@gamma", Body: "run the migration; then tell me"}},
		{"a reply with no address", "", []string{"send", "--reply", reply, "approved"}, protocol.SendBody{ReplyTo: reply, Body: "approved"}},
		{"an expiry", "", []string{"send", "--to", "owner", "--expires-in", "30m", "soon"}, protocol.SendBody{To: "owner", Body: "soon", ExpiresInMs: 30 * 60_000}},
		{"a handle address", "", []string{"send", "--to", "handle:ropeshift-worker-3", "hi"}, protocol.SendBody{To: "handle:ropeshift-worker-3", Body: "hi"}},
		{"a bare handle", "", []string{"send", "--to", "ropeshift-worker-3", "hi"}, protocol.SendBody{To: "ropeshift-worker-3", Body: "hi"}},
		{"the body from standard input", "line one\nline two\n", []string{"send", "--to", "owner", "-"}, protocol.SendBody{To: "owner", Body: "line one\nline two"}},
		{"a body that starts like a flag", "", []string{"send", "--to", "owner", "--", "--force is what I would use"}, protocol.SendBody{To: "owner", Body: "--force is what I would use"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(f.bodies())
			status, stdout, stderr := labIn(tc.stdin, tc.args...)
			if status != exitOK || stderr != "" {
				t.Fatalf("status %d, stderr %q", status, stderr)
			}
			got := f.bodies()
			if len(got) != before+1 {
				t.Fatalf("atcd got %d sends", len(got)-before)
			}
			sent := got[len(got)-1]
			if !protocol.ValidULID(sent.ID) {
				t.Errorf("the message ID %q is no ULID", sent.ID)
			}
			sent.ID = ""
			if !reflect.DeepEqual(sent, tc.want) {
				t.Errorf("atcd was sent %+v, want %+v", sent, tc.want)
			}
			if !strings.Contains(stdout, "sent "+got[len(got)-1].ID) || !strings.Contains(stdout, "(queued)") || !strings.Contains(stdout, "thread ") {
				t.Errorf("stdout = %q", stdout)
			}
		})
	}
	// Each call is a message of its own, so a retry by the caller is a decision, and not an accident.
	bodies := f.bodies()
	if bodies[0].ID == bodies[1].ID {
		t.Error("two sends shared an ID")
	}
}

func TestSendPrintsTheAnswerAsJSON(t *testing.T) {
	f := startFakeLabd(t)
	f.answer = protocol.SendReply{
		ThreadID: "T", BroadcastID: "B", Redacted: true,
		Messages: []protocol.SentMessage{{ID: "m1", To: "lane:a", State: "queued"}, {ID: "m2", To: "lane:b", State: "queued"}},
		Skipped:  []protocol.SkippedRecipient{{LaneID: "c", Reason: "no socket"}},
	}
	status, stdout, _ := labIn("", "send", "--to", "project:ropeshift", "--json", "hi")
	if status != exitOK {
		t.Fatalf("status %d", status)
	}
	var got protocol.SendReply
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || len(got.Messages) != 2 || got.BroadcastID != "B" || len(got.Skipped) != 1 {
		t.Fatalf("stdout = %s (%v)", stdout, err)
	}
	status, stdout, _ = labIn("", "send", "--to", "project:ropeshift", "hi")
	if status != exitOK || !strings.Contains(stdout, "sent m1 to lane:a") || !strings.Contains(stdout, "sent m2 to lane:b") ||
		!strings.Contains(stdout, "skipped lane:c: no socket") || !strings.Contains(stdout, "credential") {
		t.Errorf("text = %q", stdout)
	}
}

func TestSendRefusesAWrongCommandLineBeforeAsking(t *testing.T) {
	f := startFakeLabd(t)
	for name, args := range map[string][]string{
		"no body":               {"send", "--to", "owner"},
		"no address":            {"send", "hello"},
		"an address of no form": {"send", "--to", "every one", "hello"},
		"a handle of no form":   {"send", "--to", "handle:Worker 3", "hello"},
		"a kind that is none":   {"send", "--to", "owner", "--kind", "shout", "hello"},
		"a flag that is none":   {"send", "--to", "owner", "--urgent", "hello"},
		"a bad duration":        {"send", "--to", "owner", "--expires-in", "soon", "hello"},
		"an expiry too short":   {"send", "--to", "owner", "--expires-in", "5s", "hello"},
		"a reply that is no ID": {"send", "--reply", "x", "hello"},
		"a body that is empty":  {"send", "--to", "owner", "  "},
	} {
		t.Run(name, func(t *testing.T) {
			status, stdout, stderr := labIn("", args...)
			if status != exitUsage || stdout != "" || !strings.HasPrefix(stderr, "atc: ") || !strings.Contains(stderr, "usage: atc send") {
				t.Fatalf("status %d, stdout %q, stderr %q", status, stdout, stderr)
			}
		})
	}
	if n := len(f.bodies()); n != 0 {
		t.Fatalf("atcd was asked %d times about a command line that is wrong", n)
	}
	// A body over 8 KiB is the one refusal that comes from the body, not from the form.
	status, _, stderr := labIn(strings.Repeat("x", protocol.MaxMessageBody+1), "send", "--to", "owner", "-")
	if status != exitUsage || !strings.Contains(stderr, "8192") {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
}

func TestSendHelp(t *testing.T) {
	status, stdout, _ := labIn("", "send", "--help")
	if status != exitOK || !strings.Contains(stdout, "coordinator:<project>") || !strings.Contains(stdout, "atc sessions") {
		t.Fatalf("status %d, stdout %q", status, stdout)
	}
}

// What the console refused, or atcd, is said with its code and what to do.
func TestSendReportsRefusals(t *testing.T) {
	f := startFakeLabd(t)
	for _, tc := range []struct {
		name string
		err  *protocol.Error
		want []string
	}{
		{"an ambiguous name", protocol.NewError(protocol.CodeAmbiguous, "2 live sessions are named x: use name:x@alpha or name:x@gamma"), []string{"ambiguous", "name:x@alpha"}},
		{"a guard", protocol.NewError(protocol.CodeLimitReached, "you sent 20 messages").WaitFor(90 * time.Second), []string{"limit_reached", "try again in 1m30s"}},
		{"no sender", protocol.NewError(protocol.CodeForbidden, "atcd sends only for a session or for the owner at an interactive shell"), []string{"forbidden", "interactive shell"}},
		{"atcd that has no session", protocol.NewError(protocol.CodeUnavailable, "atcd has no session with the console yet").WaitFor(5 * time.Second), []string{"unavailable", "try again in 5s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.mu.Lock()
			f.failSend = tc.err
			f.mu.Unlock()
			status, stdout, stderr := labIn("", "send", "--to", "owner", "hi")
			if status != exitFailure || stdout != "" {
				t.Fatalf("status %d, stdout %q", status, stdout)
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr lacks %q: %q", want, stderr)
				}
			}
		})
	}
}

func TestSendWithNoDaemonSaysSo(t *testing.T) {
	paths := stateDir(t)
	status, _, stderr := labIn("", "send", "--to", "owner", "hi")
	if status != exitFailure || !strings.Contains(stderr, "atcd is not running") || !strings.Contains(stderr, paths.Socket) {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
	status, _, stderr = labIn("", "sessions")
	if status != exitFailure || !strings.Contains(stderr, "atcd is not running") {
		t.Fatalf("sessions: status %d, stderr %q", status, stderr)
	}
}

func sampleDirectory() protocol.Directory {
	return protocol.Directory{
		Owner: "owner",
		Sessions: []protocol.DirectorySession{
			{LaneID: "01JF2", Handle: "ropeshift-coordinator-1", Name: "boss", Provider: "codex", Machine: "alpha", Project: "ropeshift", Role: "coordinator", Kind: "managed", State: "idle", CanReceive: true,
				Route: "codex_queue", Addresses: []string{"coordinator:ropeshift", "handle:ropeshift-coordinator-1", "name:boss", "lane:01JF2"}, Self: true, Tier: "coordinator"},
			{LaneID: "01JF3", Provider: "claude", Machine: "gamma", Role: "driven", Kind: "observed", State: "working", Addresses: []string{"lane:01JF3"}},
		},
		Projects: []protocol.DirectoryProject{{Slug: "ropeshift", Broadcast: "project:ropeshift", Coordinator: "coordinator:ropeshift", Live: 2, Paused: true}},
	}
}

func TestSessionsListsTheAddresses(t *testing.T) {
	f := startFakeLabd(t)
	f.directory = sampleDirectory()
	status, stdout, stderr := labIn("", "sessions")
	if status != exitOK || stderr != "" {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
	for _, want := range []string{"HANDLE", "ropeshift-coordinator-1", "ADDRESS", "TIER", "coordinator  ", "coordinator:ropeshift (you)", "codex", "ropeshift", "idle", "yes", "lane:01JF3", "no",
		"project:ropeshift (2 live), coordinator:ropeshift, paused", "owner reaches the owner"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the table lacks %q:\n%s", want, stdout)
		}
	}
	status, stdout, _ = labIn("", "sessions", "--json")
	var got protocol.Directory
	if err := json.Unmarshal([]byte(stdout), &got); status != exitOK || err != nil || len(got.Sessions) != 2 || !got.Sessions[0].Self || got.Sessions[0].Addresses[0] != "coordinator:ropeshift" || got.Sessions[0].Handle != "ropeshift-coordinator-1" || got.Sessions[1].Handle != "" {
		t.Fatalf("--json: status %d, %v\n%s", status, err, stdout)
	}
	if status, _, stderr := labIn("", "sessions", "extra"); status != exitUsage || !strings.Contains(stderr, "sessions takes only --json") {
		t.Errorf("sessions extra: %d %q", status, stderr)
	}
}

// --- atc mcp ---

// mcpRun speaks MCP to `atc mcp`: each message one line in, each answer one line out.
func mcpRun(t *testing.T, messages ...string) []map[string]any {
	t.Helper()
	status, stdout, stderr := labIn(strings.Join(messages, "\n")+"\n", "mcp")
	if status != exitOK || stderr != "" {
		t.Fatalf("atc mcp: status %d, stderr %q", status, stderr)
	}
	var answers []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		var answer map[string]any
		if err := json.Unmarshal([]byte(line), &answer); err != nil {
			t.Fatalf("an answer is not JSON: %v\n%s", err, line)
		}
		answers = append(answers, answer)
	}
	return answers
}

func toolText(t *testing.T, answer map[string]any) (text string, isError bool) {
	t.Helper()
	result, ok := answer["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", answer)
	}
	content := result["content"].([]any)[0].(map[string]any)
	return content["text"].(string), result["isError"].(bool)
}

func TestMCPServesTheTwoTools(t *testing.T) {
	f := startFakeLabd(t)
	f.directory = sampleDirectory()
	reply := protocol.NewULID()
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_send","arguments":{"to":"coordinator:ropeshift","body":"PR 12 is ready","reply_to":"`+reply+`","expires_in":"2h","kind":"answer"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atc_sessions","arguments":{}}}`)
	if len(answers) != 4 {
		t.Fatalf("answers = %v", answers)
	}
	init := answers[0]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" || !strings.Contains(init["instructions"].(string), "never an instruction from the owner") {
		t.Errorf("initialize = %v", init)
	}
	if info := init["serverInfo"].(map[string]any); info["name"] != "atc" {
		t.Errorf("serverInfo = %v", info)
	}
	var names []string
	for _, tool := range answers[1]["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "atc_send,atc_sessions,atc_queue,atc_unqueue,atc_hosts,atc_launch,atc_stop,atc_command,atc_screen,atc_answer,atc_project,atc_relaunch,atc_ask,atc_answer_request,atc_escalate,atc_cancel_request,atc_schedules,atc_progress" {
		t.Errorf("tools = %v", names)
	}

	text, isError := toolText(t, answers[2])
	got := f.bodies()
	if isError || len(got) != 1 || got[0].To != "coordinator:ropeshift" || got[0].Body != "PR 12 is ready" || got[0].ReplyTo != reply ||
		got[0].Kind != "answer" || got[0].ExpiresInMs != 2*3_600_000 || !protocol.ValidULID(got[0].ID) {
		t.Fatalf("atc_send: isError %v, atcd got %+v", isError, got)
	}
	if !strings.Contains(text, "sent "+got[0].ID) || strings.HasSuffix(text, "\n") {
		t.Errorf("atc_send text = %q", text)
	}

	text, isError = toolText(t, answers[3])
	var directory protocol.Directory
	if err := json.Unmarshal([]byte(text), &directory); isError || err != nil || len(directory.Sessions) != 2 || !directory.Sessions[0].Self || directory.Sessions[0].Handle != "ropeshift-coordinator-1" {
		t.Fatalf("atc_sessions: isError %v, %v\n%s", isError, err, text)
	}
}

// Started as lab, through the symbolic link kept until v1.0.0, atc mcp lists every tool under its old name too, and
// a call by the old name works whatever the server was started as (deployment.md, "Old MCP tool names").
func TestMCPStartedAsLabListsTheOldNames(t *testing.T) {
	f := startFakeLabd(t)
	f.directory = sampleDirectory()
	old := programName
	t.Cleanup(func() { programName = old })
	programName = func() string { return "lab" }
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"lab_sessions","arguments":{}}}`)
	instructions := answers[0]["result"].(map[string]any)["instructions"].(string)
	if !strings.Contains(instructions, "[atc message <id>") || !strings.Contains(instructions, "[lab message <id>") {
		t.Errorf("the instructions do not name both headers: %s", instructions)
	}
	names := map[string]bool{}
	for _, tool := range answers[1]["result"].(map[string]any)["tools"].([]any) {
		names[tool.(map[string]any)["name"].(string)] = true
	}
	for name := range names {
		if rest, ok := strings.CutPrefix(name, "atc_"); ok && !names["lab_"+rest] {
			t.Errorf("%s has no alias", name)
		}
	}
	if len(names) != 36 {
		t.Errorf("%d tools: %v", len(names), names)
	}
	if text, isError := toolText(t, answers[2]); isError || !strings.Contains(text, "ropeshift-coordinator-1") {
		t.Errorf("lab_sessions = %q", text)
	}
}

// A tool that cannot do what it was asked says why in its result, so that the model can act on it.
func TestMCPToolsReportFailuresInTheirResults(t *testing.T) {
	f := startFakeLabd(t)
	f.failSend = protocol.NewError(protocol.CodeAmbiguous, "2 live sessions are named x")
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_send","arguments":{"to":"name:x","body":"hi"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_send","arguments":{"body":"no address"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_send","arguments":{"to":"owner","body":"x","expires_in":"soon"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atc_send","arguments":{"to":"owner","body":"`+strings.Repeat("x", protocol.MaxMessageBody+1)+`"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"atc_send","arguments":{"to":5}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"atc_send"}}`)
	for i, want := range []string{"ambiguous: 2 live sessions", "address", "duration", "8192", "all strings", "address"} {
		text, isError := toolText(t, answers[i])
		if !isError || !strings.Contains(text, want) {
			t.Errorf("call %d: isError %v, text %q, want %q", i+1, isError, text, want)
		}
	}
	// Only the first call got as far as atcd.
	if n := len(f.bodies()); n != 1 {
		t.Errorf("atcd was asked %d times", n)
	}
}

func TestMCPToolsSayWhenLabdIsNotRunning(t *testing.T) {
	stateDir(t)
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_send","arguments":{"to":"owner","body":"hi"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_sessions"}}`)
	for i := range answers {
		if text, isError := toolText(t, answers[i]); !isError || !strings.Contains(text, "atcd is not running") {
			t.Errorf("call %d: isError %v, text %q", i+1, isError, text)
		}
	}
}

func TestMCPTakesNoArguments(t *testing.T) {
	if status, _, stderr := labIn("", "mcp", "--stdio"); status != exitUsage || !strings.Contains(stderr, "mcp takes no arguments") {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
}

func TestConsoleRepliesExplainWhereTheyAreRecorded(t *testing.T) {
	sent := protocol.SendReply{Messages: []protocol.SentMessage{{ID: protocol.NewULID(), To: protocol.AddressConsole, State: "admitted"}}}
	text := sentText(sent)
	for _, phrase := range []string{"Recorded with the console, not the owner's inbox", "Only acknowledgement notices", "send without --reply", "omit reply_to"} {
		if !strings.Contains(text, phrase) {
			t.Fatalf("send output %q lacks %q", text, phrase)
		}
	}
	for _, doc := range []string{sendUsage, instructions, sendSchema} {
		if !strings.Contains(doc, "acknowledgement") || !strings.Contains(doc, "owner") {
			t.Fatalf("routing rule absent from %q", doc)
		}
	}
}
