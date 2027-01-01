package link_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A null character in a discovery title or an event payload reaches the console as U+FFFD, and the heartbeat and
// the upload are accepted: the console refuses a null (DecodeBody), and one bad value must not refuse the whole
// request nor wedge the upload, which atcd resends unchanged (X126).
func TestAHeartbeatAndAnUploadWithANullCharacterReachTheConsoleScrubbed(t *testing.T) {
	console := newFakeConsole()
	var title, payload string
	console.handle(protocol.PatternHeartbeat, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.HeartbeatRequest
		if err := protocol.DecodeBody(w, r, &req); err != nil {
			protocol.WriteError(w, err)
			return
		}
		title = req.Snapshot.Sessions[0].Title
		reply(t, w, "heartbeat_response.json")
	})
	console.handle(protocol.PatternUpload, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.UploadRequest
		if err := protocol.DecodeBody(w, r, &req); err != nil {
			protocol.WriteError(w, err)
			return
		}
		payload = string(req.Events[0].Data)
		protocol.WriteJSON(w, http.StatusOK, protocol.UploadReply{HighWater: req.Events[0].Seq})
	})
	client := newClient(t, console.serve(t).URL)

	var beat protocol.HeartbeatRequest
	load(t, "heartbeat_request.json", &beat)
	beat.Snapshot.Sessions[0].Title = "fix \x00 the build"
	if _, err := client.Heartbeat(t.Context(), beat); err != nil {
		t.Fatalf("heartbeat with a null in a title: %v", err)
	}
	if want := "fix \ufffd the build"; title != want {
		t.Errorf("title %q, want %q", title, want)
	}

	var upload protocol.UploadRequest
	load(t, "events_request.json", &upload)
	upload.Events = upload.Events[:1]
	upload.Events[0].Data = json.RawMessage(`{"note":"a\u0000b"}`)
	if _, err := client.Upload(t.Context(), upload); err != nil {
		t.Fatalf("upload with a null in a payload: %v", err)
	}
	if strings.Contains(payload, `\u0000`) || !strings.Contains(payload, `a\ufffdb`) {
		t.Errorf("payload %s", payload)
	}
}
