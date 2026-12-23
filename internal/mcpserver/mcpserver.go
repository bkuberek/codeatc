// Package mcpserver is the small Model Context Protocol server that `atc mcp` runs: JSON-RPC 2.0 over standard
// input and output, one message per line, and the three methods an agent needs of a tool server: initialize,
// tools/list and tools/call (modelcontextprotocol.io, "Basic > Lifecycle" and "Server > Tools"). It has no
// resources, prompts or sampling, and no dependency beyond the standard library.
//
// Features add their tools with Add: atc_send and atc_sessions are messaging's, and the launch and stop tools of
// the coordinators are theirs. The server runs one request at a time, in the order they arrive.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

// Versions of the protocol this server speaks, newest first. A client that asks for one of them gets it, and any
// other client gets the newest and decides whether it can use it (lifecycle, "Version Negotiation").
var Versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Result is what a tool answers: text for the model to read. IsError says the call failed in a way the model
// can act on, which is reported inside the result and not as a protocol error, so that the model sees it.
type Result struct {
	Text    string
	IsError bool
}

// Tool is one tool of the server.
type Tool struct {
	Name        string
	Description string
	// InputSchema is a JSON Schema object for the tool's arguments.
	InputSchema json.RawMessage
	// Handler runs the tool. args is the arguments object as the client sent it, or null.
	Handler func(ctx context.Context, args json.RawMessage) Result
}

// Server is an MCP server over a pair of streams.
type Server struct {
	name, version, instructions string

	mu      sync.Mutex
	tools   []Tool
	aliases bool
}

// The tool names before the rename to CodeATC: a call to lab_<name> runs atc_<name> until v1.0.0 (deployment.md,
// "Old MCP tool names").
const (
	toolPrefix    = "atc_"
	oldToolPrefix = "lab_"
)

// ListAliases makes tools/list name each atc_ tool under its old lab_ name as well, for a session whose MCP
// configuration still starts the server as lab and whose model knows the old names. A call to an old name works
// either way.
func (s *Server) ListAliases(list bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.aliases = list
}

// New returns a server that names itself in the handshake.
func New(name, version, instructions string) *Server {
	return &Server{name: name, version: version, instructions: instructions}
}

// Add registers a tool. A tool with the name of an earlier one replaces it.
func (s *Server) Add(t Tool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.tools {
		if s.tools[i].Name == t.Name {
			s.tools[i] = t
			return
		}
	}
	s.tools = append(s.tools, t)
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads requests from in and writes answers to out until in ends or ctx does. A message that is not JSON is
// answered with a parse error and the server goes on; a closed input is a clean end.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	decoder := json.NewDecoder(in)
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	var writing sync.Mutex
	write := func(r response) error {
		writing.Lock()
		defer writing.Unlock()
		return encoder.Encode(r)
	}
	for ctx.Err() == nil {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			var syntax *json.SyntaxError
			if errors.As(err, &syntax) {
				// The stream cannot be followed after a syntax error: answer it, and end.
				_ = write(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{codeParse, "the message is not JSON"}})
				return nil
			}
			return err
		}
		if reply, ok := s.handle(ctx, raw); ok {
			if err := write(reply); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// handle answers one message. A notification has no answer.
func (s *Server) handle(ctx context.Context, raw json.RawMessage) (response, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{codeInvalidRequest, "batches are not supported"}}, true
	}
	var req request
	if err := json.Unmarshal(raw, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		return response{JSONRPC: "2.0", ID: idOf(req.ID), Error: &rpcError{codeInvalidRequest, "this is not a JSON-RPC 2.0 request"}}, true
	}
	if len(req.ID) == 0 {
		// A notification: notifications/initialized and notifications/cancelled need nothing of this server.
		return response{}, false
	}
	reply := response{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		reply.Result = s.initialize(req.Params)
	case "ping":
		reply.Result = struct{}{}
	case "tools/list":
		reply.Result = s.list()
	case "tools/call":
		result, err := s.call(ctx, req.Params)
		if err != nil {
			reply.Error = err
		} else {
			reply.Result = result
		}
	default:
		reply.Error = &rpcError{codeMethodNotFound, "this server has tools only: " + req.Method + " is not supported"}
	}
	return reply, true
}

func idOf(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	var asked struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &asked)
	version := Versions[0]
	for _, v := range Versions {
		if v == asked.ProtocolVersion {
			version = v
		}
	}
	result := map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": s.name, "version": s.version},
	}
	if s.instructions != "" {
		result["instructions"] = s.instructions
	}
	return result
}

func (s *Server) list() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	tools := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": schema})
	}
	if s.aliases {
		for _, t := range s.tools {
			if rest, ok := strings.CutPrefix(t.Name, toolPrefix); ok {
				schema := t.InputSchema
				if len(schema) == 0 {
					schema = json.RawMessage(`{"type":"object"}`)
				}
				tools = append(tools, map[string]any{"name": oldToolPrefix + rest,
					"description": "Alias of " + t.Name + ", kept until v1.0.0.", "inputSchema": schema})
			}
		}
	}
	return map[string]any{"tools": tools}
}

func (s *Server) call(ctx context.Context, params json.RawMessage) (map[string]any, *rpcError) {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &call); err != nil || call.Name == "" {
		return nil, &rpcError{codeInvalidParams, "tools/call needs a tool name"}
	}
	name := call.Name
	if rest, ok := strings.CutPrefix(name, oldToolPrefix); ok {
		name = toolPrefix + rest
	}
	s.mu.Lock()
	var tool *Tool
	for i := range s.tools {
		if s.tools[i].Name == name {
			tool = &s.tools[i]
		}
	}
	s.mu.Unlock()
	if tool == nil {
		return nil, &rpcError{codeInvalidParams, "unknown tool: " + call.Name}
	}
	result := tool.Handler(ctx, call.Arguments)
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": result.Text}},
		"isError": result.IsError,
	}, nil
}
