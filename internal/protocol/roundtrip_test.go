package protocol_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// decodeStrict decodes with unknown fields refused, so a field the spec example has and a type lacks fails here.
func decodeStrict(t *testing.T, raw []byte, v any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func sameJSON(t *testing.T, want, got []byte) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(want, &a); err != nil {
		t.Fatalf("want is not JSON: %v", err)
	}
	if err := json.Unmarshal(got, &b); err != nil {
		t.Fatalf("got is not JSON: %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		wantPretty, _ := json.MarshalIndent(a, "", "  ")
		gotPretty, _ := json.MarshalIndent(b, "", "  ")
		t.Errorf("JSON differs\nwant:\n%s\ngot:\n%s", wantPretty, gotPretty)
	}
}

// roundTrip decodes a spec example strictly into T, re-encodes it, and expects the same JSON.
func roundTrip[T any](t *testing.T, name string) T {
	t.Helper()
	raw := fixture(t, name)
	var v T
	decodeStrict(t, raw, &v)
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, raw, out)
	return v
}

// validatable is what request and answer types offer.
type validatable interface{ Validate() error }

func TestSpecExamplesRoundTrip(t *testing.T) {
	t.Run("register request", func(t *testing.T) {
		req := roundTrip[protocol.RegisterRequest](t, "register_request.json")
		if err := req.Validate(); err != nil {
			t.Error(err)
		}
	})
	t.Run("register response", func(t *testing.T) {
		resp := roundTrip[protocol.RegisterResponse](t, "register_response.json")
		if !protocol.ValidSecret(resp.Credential) {
			t.Errorf("the credential example is not 43 base64url characters")
		}
	})
	t.Run("session request", func(t *testing.T) {
		req := roundTrip[protocol.SessionRequest](t, "session_request.json")
		if err := req.Validate(); err != nil {
			t.Error(err)
		}
	})
	t.Run("session response", func(t *testing.T) {
		resp := roundTrip[protocol.SessionResponse](t, "session_response.json")
		if err := resp.Validate(); err != nil {
			t.Error(err)
		}
	})
	t.Run("heartbeat request", func(t *testing.T) {
		req := roundTrip[protocol.HeartbeatRequest](t, "heartbeat_request.json")
		if err := req.Validate(); err != nil {
			t.Error(err)
		}
		if got := len(req.Snapshot.Sessions); got != 2 {
			t.Fatalf("snapshot rows %d, want 2", got)
		}
		if observed := req.Snapshot.Sessions[1]; observed.LaneID != "" {
			t.Errorf("the observed row carries lane %q, want null", observed.LaneID)
		}
	})
	t.Run("heartbeat response", func(t *testing.T) {
		resp := roundTrip[protocol.HeartbeatResponse](t, "heartbeat_response.json")
		var sent protocol.HeartbeatRequest
		decodeStrict(t, fixture(t, "heartbeat_request.json"), &sent)
		if err := resp.Check(sent); err != nil {
			t.Error(err)
		}
		if lanes := resp.ValidLanes(); len(lanes) != 2 || lanes[0].Replaces != "" || lanes[1].Replaces != "01JF2MANAGED00000000000000" {
			t.Errorf("the example assigns %+v: one lane, and one that replaces a managed lane", lanes)
		}
	})
	t.Run("desired state", func(t *testing.T) {
		state := roundTrip[protocol.DesiredState](t, "desired.json")
		if err := state.Validate(); err != nil {
			t.Error(err)
		}
		if len(state.Launches) != 1 || len(state.Stops) != 1 || len(state.Messages) != 1 || len(state.Relays) != 1 || len(state.WorktreeRemovals) != 1 {
			t.Errorf("snapshot lists: %+v", state)
		}
	})
	t.Run("desired state unchanged", func(t *testing.T) {
		state := roundTrip[protocol.DesiredState](t, "desired_unchanged.json")
		if !state.Unchanged || state.Rev != 4190 {
			t.Errorf("unchanged answer read as %+v", state)
		}
	})
	t.Run("upload request", func(t *testing.T) {
		req := roundTrip[protocol.UploadRequest](t, "events_request.json")
		if err := req.Validate(); err != nil {
			t.Fatal(err)
		}
		if err := req.Events[0].ValidateUpload(); err != nil {
			t.Errorf("event 0: %v", err)
		}
		err := req.Events[1].ValidateUpload()
		if err == nil || err.Error() != "unknown type session.bogus" {
			t.Errorf("event 1 error %v, want the unknown type rejection of the spec", err)
		}
		if err := req.Events[2].ValidateUpload(); err != nil {
			t.Errorf("event 2: %v", err)
		}
	})
	t.Run("upload reply", func(t *testing.T) {
		reply := roundTrip[protocol.UploadReply](t, "upload_reply.json")
		if reply.HighWater != 9314 || len(reply.Rejected) != 1 || reply.Rejected[0].Detail != "unknown type session.bogus" {
			t.Errorf("reply read as %+v", reply)
		}
	})
	for _, name := range []string{"error_seq_gap.json", "error_protocol.json", "error_too_many_attempts.json"} {
		t.Run(name, func(t *testing.T) { roundTrip[protocol.ErrorBody](t, name) })
	}
}

// A desired state with nothing to do still carries every list, so a reader never meets null.
func TestEmptyDesiredStateWritesEveryList(t *testing.T) {
	raw, err := json.Marshal(protocol.DesiredState{Rev: 3, AcceptLaunches: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"projects", "launches", "stops", "messages", "relays", "worktree_removals"} {
		if !strings.Contains(string(raw), `"`+key+`":[]`) {
			t.Errorf("%s is not an empty list in %s", key, raw)
		}
	}
	raw, err = json.Marshal(protocol.UnchangedState(9))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"rev":9,"unchanged":true}` {
		t.Errorf("unchanged answer is %s", raw)
	}
}

func TestEmptyUploadReplyWritesEmptyLists(t *testing.T) {
	raw, err := json.Marshal(protocol.UploadReply{HighWater: 4})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"high_water":4,"rejected":[],"lanes":[]}` {
		t.Errorf("empty reply is %s", raw)
	}
}

// catalogCase is one entry of event_catalog.json.
type catalogCase struct {
	Type string          `json:"type"`
	Lane bool            `json:"lane"`
	Data json.RawMessage `json:"data"`
}

func catalogCases(t *testing.T) []catalogCase {
	t.Helper()
	var cases []catalogCase
	if err := json.Unmarshal(fixture(t, "event_catalog.json"), &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

// Every event type has an example whose data decodes strictly into the payload type of the catalog and
// encodes back to the same JSON, so a payload type cannot lose or invent a field of its example.
func TestEveryEventTypeHasAPayloadThatRoundTrips(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range catalogCases(t) {
		seen[c.Type] = true
		t.Run(c.Type, func(t *testing.T) {
			info, ok := protocol.Lookup(c.Type)
			if !ok {
				t.Fatalf("%s is not in the catalog", c.Type)
			}
			payload := info.New()
			decodeStrict(t, c.Data, payload)
			if v, ok := payload.(validatable); ok {
				if err := v.Validate(); err != nil {
					t.Errorf("the example does not validate: %v", err)
				}
			}
			out, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			sameJSON(t, c.Data, out)
		})
	}
	for _, eventType := range protocol.EventTypes() {
		if !seen[eventType] {
			t.Errorf("event type %s has no example in event_catalog.json", eventType)
		}
	}
}

// What atcd uploads passes the console's checks, and what it does not upload is refused.
func TestUploadedEventsValidateAndConsoleEventsAreRefused(t *testing.T) {
	const lane = "01JF2SESS10N00000000000000"
	for i, c := range catalogCases(t) {
		info, _ := protocol.Lookup(c.Type)
		event := protocol.Event{
			Seq: int64(i + 1), ID: protocol.EncodeULID(int64(i+1), [protocol.ULIDEntropy]byte{1}), Type: c.Type,
			OccurredAt: 1765690000000, Data: c.Data,
		}
		if c.Lane {
			event.LaneID, event.Generation = lane, 2
		}
		err := event.ValidateUpload()
		if info.Writer.Uploaded() && err != nil {
			t.Errorf("%s: an uploaded event is refused: %v", c.Type, err)
		}
		if !info.Writer.Uploaded() && err == nil {
			t.Errorf("%s: the console's own event is accepted as an upload", c.Type)
		}
	}
}

func TestEventSubjectsAreWhatTheConsoleStores(t *testing.T) {
	const (
		lane    = "01JF2SESS10N00000000000000"
		machine = "01JF4MACH1NE00000000000000"
	)
	tests := []struct {
		eventType string
		lane      bool
		data      string
		want      protocol.Ref
	}{
		{protocol.EventSessionStopped, true, `{"mode":"graceful","end_reason":"stopped"}`, protocol.Ref{Kind: "session", ID: lane}},
		{protocol.EventMessageReport, false, `{"message_id":"01JF7MESSAGE00000000000000","state":"admitted"}`, protocol.Ref{Kind: "message", ID: "01JF7MESSAGE00000000000000"}},
		{protocol.EventMachineAvailabilityChanged, false, `{"available":true,"reasons":[]}`, protocol.Ref{Kind: "machine", ID: machine}},
		{protocol.EventUsageWindow, false, `{"provider":"codex","window_name":"weekly","used_pct":3,"source":"codex_token_count"}`, protocol.Ref{Kind: "console", ID: "console"}},
		{protocol.EventUsageMinute, true, `{"minute_at":60000,"provider":"codex"}`, protocol.Ref{Kind: "session", ID: lane}},
		{protocol.EventUsageMinute, false, `{"minute_at":60000,"provider":"codex"}`, protocol.Ref{Kind: "machine", ID: machine}},
		{protocol.EventUsageMinute, true, `{"minute_at":60000,"dropped":true}`, protocol.Ref{Kind: "machine", ID: machine}},
		{protocol.EventTerminalClosed, false, `{"terminal_id":"01JG0TERM1NA10000000000000","reason":"exited"}`, protocol.Ref{Kind: "terminal", ID: "01JG0TERM1NA10000000000000"}},
		{protocol.EventTerminalOpenFailed, false, `{"terminal_id":"01JG0TERM1NA10000000000000","code":"shell_missing"}`, protocol.Ref{Kind: "terminal", ID: "01JG0TERM1NA10000000000000"}},
		{protocol.EventTerminalFilesDelivered, true, `{"delivery_id":"01JGADE11VERY0000000000000","file_count":1,"total_bytes":9}`, protocol.Ref{Kind: "session", ID: lane}},
		{protocol.EventTerminalFilesFailed, false, `{"delivery_id":"01JGADE11VERY0000000000000","terminal_id":"01JG0TERM1NA10000000000000","code":"no_pane"}`, protocol.Ref{Kind: "terminal", ID: "01JG0TERM1NA10000000000000"}},
	}
	for _, tt := range tests {
		event := protocol.Event{Seq: 1, ID: protocol.NewULID(), Type: tt.eventType, OccurredAt: 1, Data: json.RawMessage(tt.data)}
		if tt.lane {
			event.LaneID, event.Generation = lane, 1
		}
		got, err := event.SubjectOf(machine)
		if err != nil || got != tt.want {
			t.Errorf("%s: subject %+v, %v; want %+v", tt.eventType, got, err, tt.want)
		}
	}
	event := protocol.Event{Seq: 1, ID: protocol.NewULID(), Type: protocol.EventSessionStopped, OccurredAt: 1, Data: json.RawMessage(`{}`)}
	if _, err := event.SubjectOf(machine); err == nil {
		t.Error("an event about a session with no lane has a subject")
	}
	// A file delivery's event names its lane or its terminal, exactly one.
	for _, c := range []struct {
		lane bool
		data string
	}{{false, `{"delivery_id":"01JGADE11VERY0000000000000","code":"no_pane"}`}, {true, `{"delivery_id":"01JGADE11VERY0000000000000","terminal_id":"01JG0TERM1NA10000000000000","code":"no_pane"}`}} {
		event := protocol.Event{Seq: 1, ID: protocol.NewULID(), Type: protocol.EventTerminalFilesFailed, OccurredAt: 1, Data: json.RawMessage(c.data)}
		if c.lane {
			event.LaneID, event.Generation = lane, 1
		}
		if got, err := event.SubjectOf(machine); err == nil {
			t.Errorf("a file delivery's event %s (lane %v) has the subject %+v", c.data, c.lane, got)
		}
	}
}

func TestRelayFramesRoundTripAndValidate(t *testing.T) {
	var frames struct {
		Console []json.RawMessage `json:"console"`
		Daemon  []json.RawMessage `json:"daemon"`
	}
	decodeStrict(t, fixture(t, "relay_frames.json"), &frames)
	for _, raw := range frames.Console {
		frame, err := protocol.DecodeConsoleFrame(raw)
		if err != nil {
			t.Errorf("console frame %s: %v", raw, err)
			continue
		}
		out, err := protocol.EncodeFrame(frame)
		if err != nil {
			t.Errorf("console frame %s: %v", raw, err)
			continue
		}
		sameJSON(t, raw, out)
	}
	for _, raw := range frames.Daemon {
		frame, err := protocol.DecodeDaemonFrame(raw)
		if err != nil {
			t.Errorf("daemon frame %s: %v", raw, err)
			continue
		}
		out, err := protocol.EncodeFrame(frame)
		if err != nil {
			t.Errorf("daemon frame %s: %v", raw, err)
			continue
		}
		sameJSON(t, raw, out)
	}
}
