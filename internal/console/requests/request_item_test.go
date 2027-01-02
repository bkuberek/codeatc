package requests_test

import (
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestRequestsFilterByTaskItem(t *testing.T) {
	r := newRig(t)
	tm := newTeam(r)
	for _, item := range []string{"TASK-1", "TASK-2"} {
		in := ask("Which approach?")
		in.Item = item
		if _, err := tm.m.ask(tm.m.from(tm.coordinator), in); err != nil {
			t.Fatal(err)
		}
	}
	got := r.owner.get(protocol.PathRequests + "?item=TASK-1&state=all")
	if got.StatusCode != http.StatusOK {
		t.Fatalf("requests: %d %s", got.StatusCode, got.Body)
	}
	var out struct {
		Requests []requests.View `json:"requests"`
	}
	got.json(t, &out)
	if len(out.Requests) != 1 || out.Requests[0].Item != "TASK-1" {
		t.Fatalf("requests=%+v", out.Requests)
	}
	if got := r.owner.get(protocol.PathRequests + "?item=%0A"); got.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid item: %d", got.StatusCode)
	}
}
