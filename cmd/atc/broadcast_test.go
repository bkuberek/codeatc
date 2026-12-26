package main

import (
	"strings"
	"testing"
)

// An owner broadcast speaks as the owner to every session at once, and atcd's socket takes an agent for the owner,
// so neither a command of atc nor a tool of its MCP server reaches one (messaging.md, "Why browser only").
func TestNoCommandOrMCPToolSendsABroadcast(t *testing.T) {
	startFakeLabd(t)

	for _, command := range []string{"broadcast", "broadcasts", "preview", "conversation"} {
		status, _, stderr := atc(command, "--select", "workers", "hello")
		if status != exitUsage || !strings.Contains(stderr, "unknown command") {
			t.Errorf("atc %s: status %d, stderr %q, want an unknown command", command, status, stderr)
		}
	}
	if _, stdout, _ := atc("help"); strings.Contains(stdout, "atc broadcast") || strings.Contains(stdout, "atc conversation") {
		t.Errorf("the help names a broadcast command:\n%s", stdout)
	}

	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_broadcast","arguments":{"body":"hello"}}}`)
	tools := answers[1]["result"].(map[string]any)["tools"].([]any)
	if len(tools) == 0 {
		t.Fatal("the MCP server lists no tools")
	}
	for _, tool := range tools {
		entry := tool.(map[string]any)
		name := entry["name"].(string)
		schema, _ := entry["inputSchema"].(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		if strings.Contains(name, "broadcast") || strings.Contains(name, "conversation") {
			t.Errorf("the MCP tool %s names a broadcast or a conversation", name)
		}
		for property := range properties {
			if strings.Contains(property, "broadcast") || property == "select" || property == "recipients" {
				t.Errorf("the MCP tool %s takes %s, a broadcast's argument", name, property)
			}
		}
	}
	if failure, _ := answers[2]["error"].(map[string]any); failure == nil || !strings.Contains(failure["message"].(string), "unknown tool") {
		t.Errorf("a call of atc_broadcast = %v, want an unknown tool", answers[2])
	}
}
