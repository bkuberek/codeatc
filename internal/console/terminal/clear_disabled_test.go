package terminal_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestClearInputDisabledBeforePaneLookup(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	lane := m.observe(observedRow(1234, "/tmp/example-tmux", "alpha:@1.%1"))
	reply := e.owner().post("/v1/panes/"+lane+"/clear", map[string]any{})
	if reply.StatusCode != http.StatusConflict || !strings.Contains(string(reply.Body), `"code":"feature_disabled"`) || !strings.Contains(string(reply.Body), "Clear input is not available in this release") {
		t.Fatalf("disabled route: %d %s", reply.StatusCode, reply.Body)
	}
	detail := e.owner().get("/v1/sessions/" + lane)
	if !strings.Contains(string(detail.Body), `"clear_input":false`) {
		t.Fatalf("missing disabled capability: %s", detail.Body)
	}
}
