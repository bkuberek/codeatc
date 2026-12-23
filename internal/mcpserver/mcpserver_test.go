package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/mcpserver"
)

// serve runs a server over the messages, one per line, and returns the answers it wrote, one per line.
func serve(t *testing.T, s *mcpserver.Server, messages ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := s.Serve(t.Context(), strings.NewReader(strings.Join(messages, "\n")+"\n"), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var answers []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var answer map[string]any
		if err := json.Unmarshal([]byte(line), &answer); err != nil {
			t.Fatalf("an answer is not JSON: %v\n%s", err, line)
		}
		answers = append(answers, answer)
	}
	return answers
}

func echo() *mcpserver.Server {
	s := mcpserver.New("atc", "1.2.3", "use the tools")
	s.Add(mcpserver.Tool{
		Name: "echo", Description: "says back what it is given",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
		Handler: func(_ context.Context, args json.RawMessage) mcpserver.Result {
			var in struct{ Text string }
			if err := json.Unmarshal(args, &in); err != nil || in.Text == "" {
				return mcpserver.Result{Text: "text is required", IsError: true}
			}
			return mcpserver.Result{Text: in.Text}
		},
	})
	return s
}

func result(t *testing.T, answer map[string]any) map[string]any {
	t.Helper()
	got, ok := answer["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", answer)
	}
	return got
}

func errorOf(t *testing.T, answer map[string]any) (code float64, message string) {
	t.Helper()
	got, ok := answer["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error in %v", answer)
	}
	return got["code"].(float64), got["message"].(string)
}

// The handshake: the server answers with a version it speaks, says what it can do, and takes the notification that
// follows without an answer.
func TestInitializeNegotiatesTheVersionAndNamesTheServer(t *testing.T) {
	for _, tc := range []struct{ asked, want string }{
		{"2025-11-25", "2025-11-25"},
		{"2025-06-18", "2025-06-18"},
		{"2024-11-05", "2024-11-05"},
		{"2099-01-01", mcpserver.Versions[0]},
		{"", mcpserver.Versions[0]},
	} {
		answers := serve(t, echo(),
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+tc.asked+`","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		if len(answers) != 1 {
			t.Fatalf("answers = %v: a notification is not answered", answers)
		}
		got := result(t, answers[0])
		if got["protocolVersion"] != tc.want || got["instructions"] != "use the tools" {
			t.Errorf("asked %q: result = %v", tc.asked, got)
		}
		info := got["serverInfo"].(map[string]any)
		if info["name"] != "atc" || info["version"] != "1.2.3" {
			t.Errorf("serverInfo = %v", info)
		}
		if tools := got["capabilities"].(map[string]any)["tools"]; tools == nil {
			t.Errorf("capabilities = %v", got["capabilities"])
		}
		if answers[0]["id"] != float64(1) || answers[0]["jsonrpc"] != "2.0" {
			t.Errorf("envelope = %v", answers[0])
		}
	}
}

func TestToolsListAndCall(t *testing.T) {
	answers := serve(t, echo(),
		`{"jsonrpc":"2.0","id":"a","method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hello <world> & more"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"ping"}`)
	if len(answers) != 4 {
		t.Fatalf("answers = %v", answers)
	}
	tools := result(t, answers[0])["tools"].([]any)
	tool := tools[0].(map[string]any)
	if answers[0]["id"] != "a" || len(tools) != 1 || tool["name"] != "echo" || tool["description"] != "says back what it is given" {
		t.Errorf("tools = %v", answers[0])
	}
	if schema := tool["inputSchema"].(map[string]any); schema["type"] != "object" || schema["required"] == nil {
		t.Errorf("schema = %v", schema)
	}

	call := result(t, answers[1])
	content := call["content"].([]any)[0].(map[string]any)
	if content["type"] != "text" || content["text"] != "hello <world> & more" || call["isError"] != false {
		t.Errorf("call = %v", call)
	}
	// A tool that fails says so inside its result, where the model reads it.
	failed := result(t, answers[2])
	if failed["isError"] != true || failed["content"].([]any)[0].(map[string]any)["text"] != "text is required" {
		t.Errorf("failed call = %v", failed)
	}
	if got := result(t, answers[3]); len(got) != 0 {
		t.Errorf("ping = %v", got)
	}
}

func TestProtocolErrors(t *testing.T) {
	answers := serve(t, echo(),
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"nope"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":"x"}`,
		`{"id":5,"method":"ping"}`,
		`[{"jsonrpc":"2.0","id":6,"method":"ping"}]`,
		`{"jsonrpc":"2.0","method":"ping"}`)
	if len(answers) != 6 {
		t.Fatalf("answers = %v", answers)
	}
	for i, want := range []float64{-32601, -32602, -32602, -32602, -32600, -32600} {
		if code, _ := errorOf(t, answers[i]); code != want {
			t.Errorf("answer %d: code %v, want %v", i+1, code, want)
		}
	}
	if _, message := errorOf(t, answers[1]); !strings.Contains(message, "nope") {
		t.Errorf("the message does not name the tool: %q", message)
	}
}

// A stream that is not JSON is answered once and ends, because it cannot be followed.
func TestAStreamThatIsNotJSONEndsWithAParseError(t *testing.T) {
	answers := serve(t, echo(), `{"jsonrpc":"2.0","id":1,"method":"ping"}`, `this is not json`, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if len(answers) != 2 {
		t.Fatalf("answers = %v", answers)
	}
	if code, _ := errorOf(t, answers[1]); code != -32700 || answers[1]["id"] != nil {
		t.Errorf("answer = %v", answers[1])
	}
}

// A tool added twice is one tool, and the later one wins.
func TestAddReplacesATool(t *testing.T) {
	s := echo()
	s.Add(mcpserver.Tool{Name: "echo", Description: "second", Handler: func(context.Context, json.RawMessage) mcpserver.Result { return mcpserver.Result{Text: "two"} }})
	answers := serve(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo"}}`)
	tools := result(t, answers[0])["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["description"] != "second" {
		t.Errorf("tools = %v", tools)
	}
	if text := result(t, answers[1])["content"].([]any)[0].(map[string]any)["text"]; text != "two" {
		t.Errorf("call = %v", text)
	}
	// A tool with no schema takes an object.
	if schema := tools[0].(map[string]any)["inputSchema"].(map[string]any); schema["type"] != "object" {
		t.Errorf("schema = %v", schema)
	}
}

// The server ends when its input does, and when its context does between two messages.
func TestServeEnds(t *testing.T) {
	if err := echo().Serve(t.Context(), strings.NewReader(""), io.Discard); err != nil {
		t.Errorf("an input that ends: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := echo().Serve(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), io.Discard); err == nil {
		t.Error("a context that ended did not end the server")
	}
	// A request that arrives in pieces is read whole.
	reader, writer := io.Pipe()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- echo().Serve(t.Context(), reader, &out) }()
	_, _ = writer.Write([]byte(`{"jsonrpc":"2.0","id":1,`))
	time.Sleep(20 * time.Millisecond)
	_, _ = writer.Write([]byte(`"method":"ping"}` + "\n"))
	_ = writer.Close()
	if err := <-done; err != nil || !strings.Contains(out.String(), `"id":1`) {
		t.Errorf("Serve = %v, out %q", err, out.String())
	}
}

// A call to a tool's lab_ name, from before the rename to CodeATC, runs its atc_ tool; tools/list names the lab_
// aliases only when asked to, for a server started as lab (deployment.md, "Old MCP tool names").
func TestTheOldToolNamesAreAliases(t *testing.T) {
	s := mcpserver.New("atc", "1", "")
	s.Add(mcpserver.Tool{Name: "atc_send", Description: "sends", Handler: func(context.Context, json.RawMessage) mcpserver.Result {
		return mcpserver.Result{Text: "sent"}
	}})
	names := func(answer map[string]any) []string {
		var out []string
		for _, tool := range result(t, answer)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return out
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	const call = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"lab_send","arguments":{}}}`
	answers := serve(t, s, list, call)
	if got := names(answers[0]); len(got) != 1 || got[0] != "atc_send" {
		t.Errorf("atc mcp lists %q", got)
	}
	if content := result(t, answers[1])["content"].([]any); content[0].(map[string]any)["text"] != "sent" {
		t.Errorf("lab_send answered %v", answers[1])
	}
	s.ListAliases(true)
	answers = serve(t, s, list)
	if got := names(answers[0]); len(got) != 2 || got[1] != "lab_send" {
		t.Errorf("lab mcp lists %q", got)
	}
	if tool := result(t, answers[0])["tools"].([]any)[1].(map[string]any); tool["description"] != "Alias of atc_send, kept until v0.4.0." {
		t.Errorf("the alias = %v", tool)
	}
}
