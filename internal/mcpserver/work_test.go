package mcpserver_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/mcpserver"
)

// The note's description tells an agent that a control character is refused, before the console does (X126).
func TestProgressNoteDescriptionNamesControlCharacters(t *testing.T) {
	s := mcpserver.New("test", "0", "")
	mcpserver.AddWorkTools(s, nil, nil)
	answers := serve(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tool := result(t, answers[0])["tools"].([]any)[0].(map[string]any)
	note := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)["note"].(map[string]any)["description"].(string)
	if !strings.Contains(note, "no control character") {
		t.Errorf("the note's description = %q", note)
	}
}
