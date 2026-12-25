package terminal_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestClearInputEnabledKeepsObservedConfirmation(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	lane := m.observe(observedRow(1234, "/tmp/example-tmux", "alpha:@1.%1"))
	reply := e.owner().post("/v1/panes/"+lane+"/clear", map[string]any{})
	if reply.StatusCode != http.StatusForbidden || !strings.Contains(string(reply.Body), `"code":"observed_confirmation_required"`) {
		t.Fatalf("observed confirmation: %d %s", reply.StatusCode, reply.Body)
	}
	detail := e.owner().get("/v1/sessions/" + lane)
	if !strings.Contains(string(detail.Body), `"clear_input":true`) {
		t.Fatalf("missing enabled capability: %s", detail.Body)
	}
}
