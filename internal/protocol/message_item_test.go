package protocol_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestMessageItemValidation(t *testing.T) {
	for _, item := range []string{"TASK-1", "", " ", "a\nb", strings.Repeat("x", 201)} {
		raw, _ := json.Marshal(map[string]string{"to": "owner", "body": "hello", "item": item})
		var body protocol.SendBody
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		want := protocol.CheckRequestItem(item)
		got := body.Refusal()
		if (want == nil) != (got == nil) {
			t.Errorf("item %q: refusal=%v, want %v", item, got, want)
		}
		if want != nil && got != nil && want.Detail.Code != got.Detail.Code {
			t.Errorf("item refusal code=%s, want %s", got.Detail.Code, want.Detail.Code)
		}
		encoded, _ := json.Marshal(body)
		if item == "TASK-1" && !strings.Contains(string(encoded), `"item":"TASK-1"`) {
			t.Error("send lost the task item")
		}
	}
}
