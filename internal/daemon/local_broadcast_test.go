package daemon

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// atcd's local socket takes any process with a controlling terminal and no session among its ancestors for the
// owner, and an agent can make such a process, so no route of it previews or sends an owner broadcast, or reads a
// session's conversation with the owner (messaging.md, "Why browser only"). The handler's route table is read by
// asking it which pattern each request would run.
func TestTheLocalSocketHasNoRouteForBroadcastsOrConversations(t *testing.T) {
	mux, ok := (&daemon{}).localHandler().(*http.ServeMux)
	if !ok {
		t.Fatal("the local handler is no ServeMux, whose patterns this test reads")
	}
	patternOf := func(method, path string) string {
		req := httptest.NewRequest(method, path, strings.NewReader(""))
		_, pattern := mux.Handler(req)
		return pattern
	}
	// The probe sees the routes that are there.
	if got := patternOf(http.MethodPost, localapi.PathSend); got != "POST "+localapi.PathSend {
		t.Fatalf("the send route's pattern = %q", got)
	}

	lane := protocol.NewULID()
	paths := []string{
		protocol.PathBroadcasts, protocol.PathBroadcasts + "/", protocol.PathBroadcastPreview, protocol.PathBroadcasts + "/" + lane,
		localapi.PathSessions + "/" + lane + "/messages", "/v1/sessions/handle-1/messages",
		"/v1/machines/" + lane + "/broadcasts", localapi.PathSend + "/broadcast", "/v1/broadcast", "/v1/preview",
	}
	for _, path := range paths {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			if got := patternOf(method, path); got != "" {
				t.Errorf("%s %s runs the route %q", method, path, got)
			}
		}
	}
}
