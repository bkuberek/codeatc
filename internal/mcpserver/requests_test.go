package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fakeRequests is the socket of atcd, as the owner-request tools see it.
type fakeRequests struct {
	asks      []localapi.AskRequest
	answers   []protocol.RequestAnswerBody
	escalates []protocol.RequestEscalateBody
	cancels   []string
	ids       []string
	err       error
}

func (f *fakeRequests) Ask(_ context.Context, req localapi.AskRequest) (protocol.AskReply, error) {
	f.asks = append(f.asks, req)
	if f.err != nil {
		return protocol.AskReply{}, f.err
	}
	return protocol.AskReply{RequestID: req.ID, ThreadID: req.ID, State: protocol.RequestStateAtOwner, To: "owner", ExpiresAt: 1_766_412_000_000}, nil
}

func (f *fakeRequests) AnswerRequest(_ context.Context, id string, body protocol.RequestAnswerBody) (protocol.RequestActionReply, error) {
	f.ids, f.answers = append(f.ids, id), append(f.answers, body)
	return protocol.RequestActionReply{RequestID: id, State: protocol.RequestStateAnswered, Option: body.Option}, f.err
}

func (f *fakeRequests) EscalateRequest(_ context.Context, id string, body protocol.RequestEscalateBody) (protocol.RequestActionReply, error) {
	f.ids, f.escalates = append(f.ids, id), append(f.escalates, body)
	return protocol.RequestActionReply{RequestID: id, State: protocol.RequestStateAtOwner}, f.err
}

func (f *fakeRequests) CancelRequest(_ context.Context, id string) (protocol.RequestActionReply, error) {
	f.ids, f.cancels = append(f.ids, id), append(f.cancels, id)
	return protocol.RequestActionReply{RequestID: id, State: protocol.RequestStateCanceled}, f.err
}

func requestServer(f *fakeRequests) *mcpserver.Server {
	s := mcpserver.New("atc", "1", "")
	mcpserver.AddRequestTools(s, f, func(err error) string { return "described: " + err.Error() })
	return s
}

func call(id int, tool string, args any) string {
	raw, _ := json.Marshal(args)
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, tool, raw)
}

func toolResult(t *testing.T, answer map[string]any) (string, bool) {
	t.Helper()
	got := result(t, answer)
	return got["content"].([]any)[0].(map[string]any)["text"].(string), got["isError"].(bool)
}

// The four tools are listed, and their descriptions tell an agent what owner-requests.md says they must.
func TestRequestToolsAreListedWithTheirGuidance(t *testing.T) {
	answers := serve(t, requestServer(&fakeRequests{}), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	descriptions := map[string]string{}
	for _, tool := range result(t, answers[0])["tools"].([]any) {
		m := tool.(map[string]any)
		descriptions[m["name"].(string)] = m["description"].(string)
		var schema map[string]any
		if err := json.Unmarshal([]byte(mustMarshal(t, m["inputSchema"])), &schema); err != nil || schema["type"] != "object" {
			t.Errorf("%s: schema %v", m["name"], m["inputSchema"])
		}
	}
	if len(descriptions) != 4 {
		t.Fatalf("tools = %v", descriptions)
	}
	for tool, phrases := range map[string][]string{
		"atc_ask": {"your task and your instructions do not settle", "code span holding its path", "lead somewhere you can act on", "\"Not now\"", "go on with other work", "end your turn",
			"`[answer <request_id>] <option>`"},
		"atc_answer_request": {"coordinator", "atc_escalate", "does not answer a request", "atc_send"},
		"atc_escalate":       {"coordinator", "owner"},
		"atc_cancel_request": {"your own open request"},
	} {
		for _, phrase := range phrases {
			if !strings.Contains(descriptions[tool], phrase) {
				t.Errorf("%s does not say %q:\n%s", tool, phrase, descriptions[tool])
			}
		}
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRequestToolsCallLabdAndSayWhatHappened(t *testing.T) {
	f := &fakeRequests{}
	id := protocol.NewULID()
	answers := serve(t, requestServer(f),
		call(1, "atc_ask", map[string]any{"question": "Which store?", "options": []string{"Postgres", "SQLite", "Not now"}, "kind": "decision",
			"detail": "## Notes\n- a", "expires_in": "2h", "files": []string{"shot.png", "/abs/page.html"}, "item": "Print budget"}),
		call(2, "atc_answer_request", map[string]any{"request_id": id, "option": "sqlite", "comment": "ok"}),
		call(3, "atc_escalate", map[string]any{"request_id": id, "note": "owner call"}),
		call(4, "atc_escalate", map[string]any{"request_id": id}),
		call(5, "atc_cancel_request", map[string]any{"request_id": id}))
	if len(answers) != 5 {
		t.Fatalf("answers = %v", answers)
	}
	for i, answer := range answers {
		if text, isError := toolResult(t, answer); isError {
			t.Fatalf("call %d failed: %s", i+1, text)
		}
	}
	if len(f.asks) != 1 {
		t.Fatalf("asks = %v", f.asks)
	}
	ask := f.asks[0]
	want := protocol.RequestAsk{
		ID: ask.ID, Question: "Which store?", Options: []string{"Postgres", "SQLite", "Not now"}, Kind: "decision", Detail: "## Notes\n- a", ExpiresInMs: 2 * 3600_000,
		Item: "Print budget",
	}
	if !protocol.ValidULID(ask.ID) || !reflect.DeepEqual(ask.RequestAsk, want) || !reflect.DeepEqual(ask.Files, []string{"shot.png", "/abs/page.html"}) {
		t.Errorf("atcd was asked %+v", ask)
	}
	text, _ := toolResult(t, answers[0])
	for _, want := range []string{"asked " + ask.ID, "owner", "[answer " + ask.ID + "] <option>"} {
		if !strings.Contains(text, want) {
			t.Errorf("atc_ask says %q, not %q", text, want)
		}
	}
	if text, _ := toolResult(t, answers[1]); text != "answered "+id+": sqlite" {
		t.Errorf("atc_answer_request says %q", text)
	}
	if !reflect.DeepEqual(f.answers, []protocol.RequestAnswerBody{{Option: "sqlite", Comment: "ok"}}) ||
		!reflect.DeepEqual(f.escalates, []protocol.RequestEscalateBody{{Note: "owner call"}, {}}) || len(f.cancels) != 1 {
		t.Errorf("answers %+v, escalates %+v, cancels %v", f.answers, f.escalates, f.cancels)
	}
	for _, got := range f.ids {
		if got != id {
			t.Errorf("a call named %q", got)
		}
	}
}

func TestLabAskMakesAnIDForEachCall(t *testing.T) {
	f := &fakeRequests{}
	args := map[string]any{"question": "Ship it?", "options": []string{"Yes", "No"}, "kind": "approval"}
	serve(t, requestServer(f), call(1, "atc_ask", args), call(2, "atc_ask", args))
	if len(f.asks) != 2 || f.asks[0].ID == f.asks[1].ID || !protocol.ValidULID(f.asks[0].ID) || !protocol.ValidULID(f.asks[1].ID) {
		t.Fatalf("asks = %+v", f.asks)
	}
	// An ID the caller gives is not taken: the handler makes it.
	args["id"] = protocol.NewULID()
	serve(t, requestServer(f), call(1, "atc_ask", args))
	if f.asks[2].ID == args["id"] {
		t.Error("atc_ask took the ID of its arguments")
	}
}

// A call of no shape fails in its result with the reason, and atcd is not called.
func TestRequestToolsRefuseWhatHasNoShape(t *testing.T) {
	f := &fakeRequests{}
	id := protocol.NewULID()
	ok := func() map[string]any {
		return map[string]any{"question": "Which?", "options": []string{"A", "B"}, "kind": "decision"}
	}
	with := func(k string, v any) map[string]any { m := ok(); m[k] = v; return m }
	for _, tc := range []struct {
		name, tool string
		args       any
		want       string
	}{
		{"no question", "atc_ask", with("question", ""), "question"},
		{"one option", "atc_ask", with("options", []string{"A"}), "options"},
		{"a kind that is none", "atc_ask", with("kind", "wish"), "kind"},
		{"an expiry that is no duration", "atc_ask", with("expires_in", "soon"), "expires_in"},
		{"an expiry of a second", "atc_ask", with("expires_in", "1s"), "expires_in"},
		{"an item over 200 bytes", "atc_ask", with("item", strings.Repeat("i", 201)), "item"},
		{"an item of the wrong type", "atc_ask", with("item", 7), "arguments"},
		{"six files", "atc_ask", with("files", []string{"1", "2", "3", "4", "5", "6"}), "at most 5 files"},
		{"a detail of the wrong type", "atc_ask", with("detail", 3), "arguments"},
		{"an answer with no option", "atc_answer_request", map[string]any{"request_id": id, "option": " "}, "option"},
		{"an answer for no request", "atc_answer_request", map[string]any{"request_id": "x", "option": "A"}, "ULID"},
		{"a comment that is too long", "atc_answer_request", map[string]any{"request_id": id, "option": "A", "comment": strings.Repeat("c", 2001)}, "comment"},
		{"a note that is too long", "atc_escalate", map[string]any{"request_id": id, "note": strings.Repeat("n", 801)}, "note"},
		{"an escalation for no request", "atc_escalate", map[string]any{}, "ULID"},
		{"a cancel for no request", "atc_cancel_request", map[string]any{"request_id": "x"}, "ULID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answers := serve(t, requestServer(f), call(1, tc.tool, tc.args))
			if text, isError := toolResult(t, answers[0]); !isError || !strings.Contains(text, tc.want) {
				t.Errorf("%q (error %v), want a failure naming %q", text, isError, tc.want)
			}
		})
	}
	if len(f.asks)+len(f.ids) != 0 {
		t.Fatalf("atcd was called: %+v %v", f.asks, f.ids)
	}
}

// What atcd refuses is described for the model, and is a failure of the call.
func TestRequestToolsDescribeWhatLabdRefused(t *testing.T) {
	f := &fakeRequests{err: errors.New("forbidden: the owner answers requests and asks none")}
	id := protocol.NewULID()
	answers := serve(t, requestServer(f),
		call(1, "atc_ask", map[string]any{"question": "Which?", "options": []string{"A", "B"}, "kind": "decision"}),
		call(2, "atc_answer_request", map[string]any{"request_id": id, "option": "A"}),
		call(3, "atc_escalate", map[string]any{"request_id": id}),
		call(4, "atc_cancel_request", map[string]any{"request_id": id}))
	for i, answer := range answers {
		if text, isError := toolResult(t, answer); !isError || text != "described: forbidden: the owner answers requests and asks none" {
			t.Errorf("call %d: %q (error %v)", i+1, text, isError)
		}
	}
}

func TestExpiryMs(t *testing.T) {
	for text, want := range map[string]int64{"90m": 5_400_000, "168h": 604_800_000, "1ns": 1} {
		if got, err := mcpserver.ExpiryMs(text); err != nil || got != want {
			t.Errorf("ExpiryMs(%q) = %d, %v, want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"", "soon", "0s", "-1h"} {
		if _, err := mcpserver.ExpiryMs(text); err == nil {
			t.Errorf("ExpiryMs(%q) = no error", text)
		}
	}
}
