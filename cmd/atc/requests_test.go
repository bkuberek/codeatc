package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// requestLabd is an atcd's local socket that answers the owner-request routes as the test says, over a real Unix
// socket and the real client, as fakeLabd does for messages.
type requestLabd struct {
	t *testing.T

	mu      sync.Mutex
	asks    []localapi.AskRequest
	actions []action
	// fail is what the routes answer instead of success, when set.
	fail *protocol.Error
	// plain404 makes every route answer the router's plain 404, as an atcd that predates requests does.
	plain404 bool
}

// action is one answer, escalation or cancel atcd received.
type action struct {
	kind, id string
	answer   protocol.RequestAnswerBody
	escalate protocol.RequestEscalateBody
}

func startRequestLabd(t *testing.T) *requestLabd {
	t.Helper()
	paths := stateDir(t)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	f := &requestLabd{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+localapi.PathRequests, f.ask)
	for _, suffix := range []string{localapi.PathRequestAnswer, localapi.PathRequestEscalate, localapi.PathRequestCancel} {
		mux.HandleFunc("POST "+localapi.RequestPath("{request_id}", suffix), f.act(suffix))
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func (f *requestLabd) refused(w http.ResponseWriter) bool {
	if f.plain404 {
		http.NotFound(w, nil)
		return true
	}
	if f.fail != nil {
		protocol.WriteError(w, f.fail)
		return true
	}
	return false
}

func (f *requestLabd) ask(w http.ResponseWriter, r *http.Request) {
	var req localapi.AskRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		protocol.WriteError(w, err)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, req)
	if f.refused(w) {
		return
	}
	protocol.WriteJSON(w, http.StatusCreated, protocol.AskReply{
		RequestID: req.ID, ThreadID: req.ID, State: protocol.RequestStateAtCoordinator, To: "coordinator:codeatc",
		ExpiresAt: time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC).UnixMilli(),
	})
}

func (f *requestLabd) act(suffix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a := action{kind: strings.TrimPrefix(suffix, "/"), id: r.PathValue("request_id")}
		var err error
		switch suffix {
		case localapi.PathRequestAnswer:
			err = protocol.DecodeBody(w, r, &a.answer)
		case localapi.PathRequestEscalate:
			err = protocol.DecodeBody(w, r, &a.escalate)
		}
		if err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.actions = append(f.actions, a)
		if f.refused(w) {
			return
		}
		reply := protocol.RequestActionReply{RequestID: a.id, State: protocol.RequestStateCanceled}
		switch suffix {
		case localapi.PathRequestAnswer:
			reply.State, reply.Option = protocol.RequestStateAnswered, a.answer.Option
		case localapi.PathRequestEscalate:
			reply.State = protocol.RequestStateAtOwner
		}
		protocol.WriteJSON(w, http.StatusOK, reply)
	}
}

func (f *requestLabd) lastAsk(t *testing.T) localapi.AskRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.asks) == 0 {
		t.Fatal("atcd got no ask")
	}
	return f.asks[len(f.asks)-1]
}

func (f *requestLabd) lastAction(t *testing.T) action {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actions) == 0 {
		t.Fatal("atcd got no action")
	}
	return f.actions[len(f.actions)-1]
}

func TestAskSendsTheRequestAndSaysWhereItWent(t *testing.T) {
	f := startRequestLabd(t)
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
		want  localapi.AskRequest
	}{
		{"the options, the question as words", "", []string{"ask", "--kind", "decision", "--option", "Postgres", "--option", "SQLite", "Which", "store?"},
			localapi.AskRequest{RequestAsk: protocol.RequestAsk{Question: "Which store?", Options: []string{"Postgres", "SQLite"}, Kind: "decision"}}},
		{"flags after the question", "", []string{"ask", "Ship it?", "--kind", "approval", "--option", "Yes", "--option", "No", "--option", "Not now"},
			localapi.AskRequest{RequestAsk: protocol.RequestAsk{Question: "Ship it?", Options: []string{"Yes", "No", "Not now"}, Kind: "approval"}}},
		{"a detail, files and an expiry", "", []string{"ask", "--kind", "check", "--option", "Looks right", "--option", "Broken", "--detail", "See the **photo**.",
			"--file", "photo.png", "--file", "/abs/notes.md", "--expires-in", "2h", "Does the board light up?"},
			localapi.AskRequest{RequestAsk: protocol.RequestAsk{Question: "Does the board light up?", Options: []string{"Looks right", "Broken"}, Kind: "check",
				Detail: "See the **photo**.", ExpiresInMs: 2 * 3600_000}, Files: []string{"photo.png", "/abs/notes.md"}}},
		{"the detail from standard input", "# Plan\n\nline two\n\n", []string{"ask", "--kind", "decision", "--option", "A", "--option", "B", "--detail-file", "-", "Which?"},
			localapi.AskRequest{RequestAsk: protocol.RequestAsk{Question: "Which?", Options: []string{"A", "B"}, Kind: "decision", Detail: "# Plan\n\nline two"}}},
		{"the item it is about", "", []string{"ask", "--kind", "decision", "--item", "Print budget", "--option", "Raise", "--option", "Keep", "Raise", "the", "cap?"},
			localapi.AskRequest{RequestAsk: protocol.RequestAsk{Question: "Raise the cap?", Options: []string{"Raise", "Keep"}, Kind: "decision", Item: "Print budget"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, stdout, stderr := labIn(tc.stdin, tc.args...)
			if status != exitOK || stderr != "" {
				t.Fatalf("status %d, stderr %q", status, stderr)
			}
			got := f.lastAsk(t)
			if !protocol.ValidULID(got.ID) {
				t.Errorf("the request ID %q is no ULID", got.ID)
			}
			if !strings.Contains(stdout, "asked "+got.ID) || !strings.Contains(stdout, "coordinator:codeatc") ||
				!strings.Contains(stdout, "2026-12-22T14:00Z") || !strings.Contains(stdout, "[answer "+got.ID+"]") {
				t.Errorf("stdout = %q", stdout)
			}
			got.ID = ""
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("atcd was asked %+v, want %+v", got, tc.want)
			}
		})
	}
	// Each call is a request of its own.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.asks[0].ID == f.asks[1].ID {
		t.Error("two asks shared an ID")
	}
}

func TestAskReadsTheDetailFromAFileAndPrintsTheAnswerAsJSON(t *testing.T) {
	f := startRequestLabd(t)
	detail := filepath.Join(t.TempDir(), "detail.md")
	if err := os.WriteFile(detail, []byte("from a file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, stdout, stderr := atc("ask", "--json", "--kind", "decision", "--option", "A", "--option", "B", "--detail-file", detail, "Which?")
	if status != exitOK || stderr != "" {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
	var reply protocol.AskReply
	if err := json.Unmarshal([]byte(stdout), &reply); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if got := f.lastAsk(t); reply.RequestID != got.ID || got.Detail != "from a file" || reply.To != "coordinator:codeatc" {
		t.Errorf("reply %+v, asked %+v", reply, got)
	}
}

// A request of no shape is a usage error before atcd is called.
func TestAskRefusesWhatIsWrongWithTheRequestBeforeCallingLabd(t *testing.T) {
	f := startRequestLabd(t)
	two := []string{"--option", "A", "--option", "B"}
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{"no question", "", append([]string{"ask", "--kind", "decision"}, two...), "question"},
		{"no kind", "", append([]string{"ask", "Which?"}, two...), "kind"},
		{"an unknown kind", "", append([]string{"ask", "--kind", "wish", "Which?"}, two...), "kind"},
		{"one option", "", []string{"ask", "--kind", "decision", "--option", "A", "Which?"}, "options"},
		{"an empty option", "", []string{"ask", "--kind", "decision", "--option", "", "--option", "B", "Which?"}, "--option is not empty"},
		{"options twice", "", []string{"ask", "--kind", "decision", "--option", "A", "--option", "a", "Which?"}, "twice"},
		{"an expiry of a second", "", append([]string{"ask", "--kind", "decision", "--expires-in", "1s", "Which?"}, two...), "expires_in"},
		{"an expiry of a nanosecond", "", append([]string{"ask", "--kind", "decision", "--expires-in", "1ns", "Which?"}, two...), "expires_in"},
		{"a detail twice", "x", append([]string{"ask", "--kind", "decision", "--detail", "a", "--detail-file", "-", "Which?"}, two...), "not both"},
		{"a detail over 6000 bytes", strings.Repeat("d", 6001), append([]string{"ask", "--kind", "decision", "--detail-file", "-", "Which?"}, two...), "6000"},
		{"a missing detail file", "", append([]string{"ask", "--kind", "decision", "--detail-file", "/nonexistent/detail.md", "Which?"}, two...), "detail-file"},
		{"an item over 200 bytes", "", append([]string{"ask", "--kind", "decision", "--item", strings.Repeat("i", 201), "Which?"}, two...), "item"},
		{"six files", "", append([]string{"ask", "--kind", "decision", "Which?", "--file", "1", "--file", "2", "--file", "3", "--file", "4", "--file", "5", "--file", "6"}, two...), "at most 5 files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, stdout, stderr := labIn(tc.stdin, tc.args...)
			if status != exitUsage || stdout != "" || !strings.Contains(stderr, tc.want) {
				t.Fatalf("status %d, stdout %q, stderr %q (want %q)", status, stdout, stderr, tc.want)
			}
		})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.asks) != 0 {
		t.Fatalf("atcd was asked %d times", len(f.asks))
	}
}

func TestAskSaysWhyLabdRefusedIt(t *testing.T) {
	f := startRequestLabd(t)
	f.fail = protocol.OwnerAsksNone()
	status, _, stderr := atc("ask", "--kind", "decision", "--option", "A", "--option", "B", "Which?")
	if status != exitFailure || !strings.Contains(stderr, "forbidden: the owner answers requests and asks none") {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
	f.fail = protocol.NewError(protocol.CodeLimitReached, "10 requests in the last hour").WaitFor(90 * time.Second)
	status, _, stderr = atc("ask", "--kind", "decision", "--option", "A", "--option", "B", "Which?")
	if status != exitFailure || !strings.Contains(stderr, "limit_reached") || !strings.Contains(stderr, "try again in") {
		t.Fatalf("status %d, stderr %q", status, stderr)
	}
}

func TestAnOlderLabdIsToldToUpgrade(t *testing.T) {
	f := startRequestLabd(t)
	f.plain404 = true
	for _, args := range [][]string{
		{"ask", "--kind", "decision", "--option", "A", "--option", "B", "Which?"},
		{"request", "cancel", protocol.NewULID()},
	} {
		status, _, stderr := atc(args...)
		if status != exitFailure || !strings.Contains(stderr, "atcd is older than owner requests: upgrade") {
			t.Errorf("%v: status %d, stderr %q", args, status, stderr)
		}
	}
	// A 404 the console answers is a request that does not exist, and says so.
	f.plain404, f.fail = false, protocol.NewError(protocol.CodeNotFound, "no such request")
	status, _, stderr := atc("request", "cancel", protocol.NewULID())
	if status != exitFailure || !strings.Contains(stderr, "not_found: no such request") {
		t.Errorf("status %d, stderr %q", status, stderr)
	}
}

func TestRequestAnswerEscalateAndCancel(t *testing.T) {
	f := startRequestLabd(t)
	id := protocol.NewULID()

	status, stdout, stderr := atc("request", "answer", "--comment", "fewer moving parts", id, "Not", "now")
	if status != exitOK || stderr != "" || !strings.Contains(stdout, "answered "+id+": Not now") {
		t.Fatalf("answer: status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if got := f.lastAction(t); got.kind != "answer" || got.id != id || got.answer != (protocol.RequestAnswerBody{Option: "Not now", Comment: "fewer moving parts"}) {
		t.Errorf("atcd got %+v", got)
	}

	status, stdout, stderr = atc("request", "escalate", id, "--note", "needs a person")
	if status != exitOK || stderr != "" || !strings.Contains(stdout, "escalated "+id) {
		t.Fatalf("escalate: status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if got := f.lastAction(t); got.kind != "escalate" || got.id != id || got.escalate.Note != "needs a person" {
		t.Errorf("atcd got %+v", got)
	}

	status, stdout, stderr = atc("request", "cancel", "--json", id)
	var reply protocol.RequestActionReply
	if status != exitOK || stderr != "" || json.Unmarshal([]byte(stdout), &reply) != nil || reply.State != protocol.RequestStateCanceled || reply.RequestID != id {
		t.Fatalf("cancel: status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if got := f.lastAction(t); got.kind != "cancel" || got.id != id {
		t.Errorf("atcd got %+v", got)
	}
}

func TestRequestCommandsRefuseWhatIsWrongBeforeCallingLabd(t *testing.T) {
	f := startRequestLabd(t)
	id := protocol.NewULID()
	for _, args := range [][]string{
		{"request"},
		{"request", "answer"},
		{"request", "approve", id},
		{"request", "answer", "not-an-id", "Yes"},
		{"request", "answer", id},
		{"request", "answer", "--comment", strings.Repeat("c", 2001), id, "Yes"},
		{"request", "escalate", "--note", strings.Repeat("n", 801), id},
		{"request", "escalate", id, "extra"},
		{"request", "cancel", id, "extra"},
		{"request", "cancel", "--note", "x", id},
	} {
		status, stdout, _ := atc(args...)
		if status != exitUsage || stdout != "" {
			t.Errorf("%v: status %d, stdout %q", args, status, stdout)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actions) != 0 {
		t.Fatalf("atcd got %d actions", len(f.actions))
	}
}

func TestRequestHelp(t *testing.T) {
	for _, args := range [][]string{{"ask", "--help"}, {"request", "--help"}} {
		status, stdout, _ := atc(args...)
		if status != exitOK || !strings.Contains(stdout, "usage: atc "+args[0]) {
			t.Errorf("%v: status %d, stdout %q", args, status, stdout)
		}
	}
}

// --- atc mcp ---

func TestMCPServesTheRequestTools(t *testing.T) {
	f := startRequestLabd(t)
	id := protocol.NewULID()
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_ask","arguments":{"question":"Which store?","options":["Postgres","SQLite"],"kind":"decision","detail":"Notes.","expires_in":"90m","files":["shot.png","/abs/plan.md"]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_answer_request","arguments":{"request_id":"`+id+`","option":"SQLite","comment":"ok"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_escalate","arguments":{"request_id":"`+id+`","note":"owner call"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atc_cancel_request","arguments":{"request_id":"`+id+`"}}}`)
	if len(answers) != 4 {
		t.Fatalf("answers = %v", answers)
	}
	for i, answer := range answers {
		if text, isError := toolText(t, answer); isError {
			t.Fatalf("tool %d failed: %s", i+1, text)
		}
	}
	ask := f.lastAsk(t)
	if !protocol.ValidULID(ask.ID) || ask.Question != "Which store?" || !reflect.DeepEqual(ask.Options, []string{"Postgres", "SQLite"}) || ask.Kind != "decision" ||
		ask.Detail != "Notes." || ask.ExpiresInMs != 90*60_000 || !reflect.DeepEqual(ask.Files, []string{"shot.png", "/abs/plan.md"}) {
		t.Errorf("atcd was asked %+v", ask)
	}
	text, _ := toolText(t, answers[0])
	if !strings.Contains(text, "asked "+ask.ID) || !strings.Contains(text, "[answer "+ask.ID+"]") {
		t.Errorf("atc_ask says %q", text)
	}
	if text, _ := toolText(t, answers[1]); !strings.Contains(text, "answered "+id+": SQLite") {
		t.Errorf("atc_answer_request says %q", text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actions) != 3 || f.actions[0].answer != (protocol.RequestAnswerBody{Option: "SQLite", Comment: "ok"}) || f.actions[1].escalate.Note != "owner call" ||
		f.actions[2].kind != "cancel" {
		t.Errorf("actions = %+v", f.actions)
	}
}

// The tool makes the ID, so two calls are two requests, and one of no shape fails with the reason, unsent.
func TestMCPAskMakesItsOwnIDAndChecksTheShape(t *testing.T) {
	f := startRequestLabd(t)
	good := `{"question":"Which?","options":["A","B"],"kind":"check","id":"` + protocol.NewULID() + `"}`
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_ask","arguments":`+good+`}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_ask","arguments":`+good+`}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_ask","arguments":{"question":"Which?","options":["A"],"kind":"check"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atc_ask","arguments":{"question":"Which?","options":["A","B"],"kind":"wish"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"atc_ask","arguments":{"question":"Which?","options":["A","B"],"kind":"check","expires_in":"soon"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"atc_answer_request","arguments":{"request_id":"nope","option":"A"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"atc_ask","arguments":{"question":"Which?","options":["A","B"],"kind":"check","files":["1","2","3","4","5","6"]}}}`)
	if len(answers) != 7 {
		t.Fatalf("answers = %v", answers)
	}
	for i := 0; i < 2; i++ {
		if text, isError := toolText(t, answers[i]); isError {
			t.Fatalf("call %d failed: %s", i+1, text)
		}
	}
	for i, want := range []string{"options", "kind", "expires_in", "ULID", "at most 5 files"} {
		if text, isError := toolText(t, answers[i+2]); !isError || !strings.Contains(text, want) {
			t.Errorf("call %d: %q (error %v), want %q", i+3, text, isError, want)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.asks) != 2 || f.asks[0].ID == f.asks[1].ID || len(f.actions) != 0 {
		t.Fatalf("atcd got %d asks and %d actions", len(f.asks), len(f.actions))
	}
}

func TestMCPRequestToolsReportWhatLabdRefused(t *testing.T) {
	f := startRequestLabd(t)
	f.fail = protocol.NewError(protocol.CodeForbidden, "only the request's coordinator answers it")
	id := protocol.NewULID()
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_answer_request","arguments":{"request_id":"`+id+`","option":"A"}}}`)
	if text, isError := toolText(t, answers[0]); !isError || !strings.Contains(text, "forbidden: only the request's coordinator answers it") {
		t.Errorf("text %q, error %v", text, isError)
	}
	f.fail, f.plain404 = nil, true
	answers = mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_cancel_request","arguments":{"request_id":"`+id+`"}}}`)
	if text, isError := toolText(t, answers[0]); !isError || !strings.Contains(text, "upgrade") {
		t.Errorf("text %q, error %v", text, isError)
	}
}
