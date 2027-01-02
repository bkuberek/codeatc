package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/localapi"
)

func TestSendTaskItemCLIAndMCP(t *testing.T) {
	f := startFakeLabd(t)
	status, _, stderr := labIn("", "send", "--to", "owner", "--item", "TASK-1", "Update")
	if status != exitOK {
		t.Fatalf("send: %d %s", status, stderr)
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		t.Fatal(err)
	}
	result := labSend(context.Background(), client, json.RawMessage(`{"to":"owner","body":"Update","item":"TASK-2"}`))
	if result.IsError {
		t.Fatalf("MCP: %+v", result)
	}
	for i, want := range []string{"TASK-1", "TASK-2"} {
		raw, _ := json.Marshal(f.bodies()[i])
		if !strings.Contains(string(raw), `"item":"`+want+`"`) {
			t.Fatalf("send dropped item: %s", raw)
		}
	}
}
