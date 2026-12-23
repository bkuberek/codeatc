package link_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// load reads a spec example of the protocol package into v, strictly.
func load(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.DecodeJSON(strings.NewReader(string(raw)), v); err != nil {
		t.Fatal(err)
	}
}

// reply answers a request with a spec example.
func reply(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	w.Header().Set("Content-Type", protocol.MediaJSON)
	_, _ = w.Write(raw)
}

// The whole of atcd's conversation, against a console that answers with the spec's examples: register with
// no bearer, then every call with the credential, the epoch where the spec puts it, and the bodies of the spec.
func TestTheProtocolFlowAgainstTheSpecExamples(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternRegister, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.RegisterRequest
		if err := protocol.DecodeBody(w, r, &req); err != nil {
			protocol.WriteError(w, err)
			return
		}
		if err := req.Validate(); err != nil {
			protocol.WriteError(w, protocol.Invalid("%s", err))
			return
		}
		reply(t, w, "register_response.json")
	})
	console.handle(protocol.PatternOpenSession, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.SessionRequest
		if err := protocol.DecodeBody(w, r, &req); err != nil || req.Validate() != nil {
			protocol.WriteError(w, protocol.Invalid("bad session request"))
			return
		}
		reply(t, w, "session_response.json")
	})
	console.handle(protocol.PatternHeartbeat, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.HeartbeatRequest
		if err := protocol.DecodeBody(w, r, &req); err != nil || req.Validate() != nil {
			protocol.WriteError(w, protocol.Invalid("bad heartbeat"))
			return
		}
		reply(t, w, "heartbeat_response.json")
	})
	console.handle(protocol.PatternDesired, func(w http.ResponseWriter, r *http.Request) {
		since, err := protocol.ParseSince(r.URL.Query().Get("since"))
		if err != nil {
			protocol.WriteError(w, err)
			return
		}
		if since == 4190 {
			protocol.WriteJSON(w, http.StatusOK, protocol.UnchangedState(4190))
			return
		}
		reply(t, w, "desired.json")
	})
	console.handle(protocol.PatternUpload, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.UploadRequest
		if err := protocol.DecodeBody(w, r, &req); err != nil || req.Validate() != nil {
			protocol.WriteError(w, protocol.Invalid("bad batch"))
			return
		}
		reply(t, w, "upload_reply.json")
	})
	server := console.serve(t)

	// A client with no identity registers: no bearer goes out.
	anonymous, err := link.New(link.ServerLink{URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer anonymous.Close()
	var register protocol.RegisterRequest
	load(t, "register_request.json", &register)
	registered, err := anonymous.Register(t.Context(), register)
	if err != nil || registered.Credential != testCredential {
		t.Fatalf("register: %+v, %v", registered, err)
	}
	if got := console.last(t); got.Authorization != "" || got.Path != protocol.PathRegister {
		t.Errorf("register request %+v", got)
	}

	client := newClient(t, server.URL)
	var open protocol.SessionRequest
	load(t, "session_request.json", &open)
	session, err := client.OpenSession(t.Context(), open)
	if err != nil || session.Epoch != 7 || session.HeartbeatMs != 10000 {
		t.Fatalf("open session: %+v, %v", session, err)
	}
	if got := console.last(t); got.Authorization != "Bearer "+testCredential || got.Path != "/v1/machines/"+testMachine+"/sessions" {
		t.Errorf("session request %+v", got)
	}

	var beat protocol.HeartbeatRequest
	load(t, "heartbeat_request.json", &beat)
	answer, err := client.Heartbeat(t.Context(), beat)
	if err != nil || len(answer.Lanes) != 2 || answer.Lanes[0].LaneID != "01JF2SESS10N00000000000000" || answer.Lanes[0].Replaces != "" ||
		answer.Lanes[1].Replaces != "01JF2MANAGED00000000000000" {
		t.Fatalf("heartbeat: %+v, %v", answer, err)
	}

	state, err := client.Desired(t.Context(), 7, 4182)
	if err != nil || state.Rev != 4190 || len(state.Launches) != 1 {
		t.Fatalf("desired: %+v, %v", state, err)
	}
	if got := console.last(t); got.Epoch != "7" || got.Query != "since=4182" || got.Method != http.MethodGet {
		t.Errorf("desired request %+v", got)
	}
	state, err = client.Desired(t.Context(), 7, 4190)
	if err != nil || !state.Unchanged || state.Rev != 4190 {
		t.Fatalf("unchanged desired: %+v, %v", state, err)
	}

	var upload protocol.UploadRequest
	load(t, "events_request.json", &upload)
	got, err := client.Upload(t.Context(), upload)
	if err != nil || got.HighWater != 9314 || len(got.Rejected) != 1 {
		t.Fatalf("upload: %+v, %v", got, err)
	}
}

func TestHeartbeatRefusesAnAnswerWithAnotherNonce(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternHeartbeat, func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.HeartbeatResponse{Nonce: protocol.NewULID(), DesiredRev: 1})
	})
	client := newClient(t, console.serve(t).URL)
	var beat protocol.HeartbeatRequest
	load(t, "heartbeat_request.json", &beat)
	if _, err := client.Heartbeat(t.Context(), beat); !errors.Is(err, protocol.ErrNonce) {
		t.Errorf("heartbeat with the wrong nonce: %v", err)
	}
}

func TestOpenSessionRefusesAnAnswerLabdCannotRunOn(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternOpenSession, func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.SessionResponse{Epoch: 1, Protocol: 1, HeartbeatMs: 1})
	})
	client := newClient(t, console.serve(t).URL)
	var open protocol.SessionRequest
	load(t, "session_request.json", &open)
	if _, err := client.OpenSession(t.Context(), open); err == nil {
		t.Error("a session answer with a 1 ms heartbeat was accepted")
	}
}

// Every refusal the spec lists reaches atcd as the console's own error, with its status, code, fields and wait.
func TestRefusalsComeBackAsTheConsolesError(t *testing.T) {
	tests := []struct {
		name       string
		write      func(http.ResponseWriter)
		status     int
		code       string
		retryAfter time.Duration
	}{
		{"credential", func(w http.ResponseWriter) {
			protocol.WriteError(w, protocol.NewError(protocol.CodeBadCredential, "no"))
		}, 401, "bad_credential", 0},
		{"seq gap", func(w http.ResponseWriter) { protocol.WriteError(w, protocol.SeqGap(9311)) }, 409, "seq_gap", 0},
		{"stale epoch", func(w http.ResponseWriter) { protocol.WriteError(w, protocol.NewError(protocol.CodeStaleEpoch, "old")) }, 409, "stale_epoch", 0},
		{"protocol", func(w http.ResponseWriter) { protocol.WriteError(w, protocol.UnsupportedProtocol(9, 1, 1)) }, 426, "protocol", 0},
		{"attempts", func(w http.ResponseWriter) {
			protocol.WriteError(w, protocol.NewError(protocol.CodeTooManyAttempts, "slow down").WaitFor(15*time.Minute))
		}, 429, "too_many_attempts", 15 * time.Minute},
		{"retry after in the body only", func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"unavailable","message":"db","retry_after_ms":5000}}`))
		}, 503, "unavailable", 5 * time.Second},
		{"proxy page", func(w http.ResponseWriter) { http.Error(w, "bad gateway", http.StatusBadGateway) }, 502, "unavailable", 0},
		{"unreadable client error", func(w http.ResponseWriter) { http.Error(w, "teapot", http.StatusTeapot) }, 418, "internal", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			console := newFakeConsole()
			console.handle(protocol.PatternHeartbeat, func(w http.ResponseWriter, _ *http.Request) { tt.write(w) })
			client := newClient(t, console.serve(t).URL)
			var beat protocol.HeartbeatRequest
			load(t, "heartbeat_request.json", &beat)
			_, err := client.Heartbeat(t.Context(), beat)
			var refused *protocol.Error
			if !errors.As(err, &refused) {
				t.Fatalf("error %v is not the console's", err)
			}
			if refused.Status != tt.status || refused.Detail.Code != tt.code || refused.RetryAfter != tt.retryAfter {
				t.Errorf("got status %d code %s wait %s, want %d %s %s", refused.Status, refused.Detail.Code, refused.RetryAfter, tt.status, tt.code, tt.retryAfter)
			}
		})
	}
}

func TestSeqGapCarriesTheHighWaterMark(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternUpload, func(w http.ResponseWriter, _ *http.Request) { protocol.WriteError(w, protocol.SeqGap(0)) })
	client := newClient(t, console.serve(t).URL)
	var upload protocol.UploadRequest
	load(t, "events_request.json", &upload)
	_, err := client.Upload(t.Context(), upload)
	decision := link.Classify(err)
	if decision.Action != link.ActionResend || decision.HighWater != 0 || decision.Code != protocol.CodeSeqGap {
		t.Errorf("decision %+v for %v", decision, err)
	}
}

// A batch over the body limit never leaves the machine: the client refuses it as the console would, so atcd halves it.
func TestAnOversizedUploadIsRefusedBeforeItIsSent(t *testing.T) {
	console := newFakeConsole()
	console.handle(protocol.PatternUpload, func(http.ResponseWriter, *http.Request) { t.Error("the request reached the console") })
	client := newClient(t, console.serve(t).URL)
	big := json.RawMessage(`{"x":"` + strings.Repeat("a", protocol.MaxBodyBytes/2) + `"}`)
	req := protocol.UploadRequest{Epoch: 1, Events: []protocol.Event{
		{Seq: 1, ID: protocol.NewULID(), Type: "x", OccurredAt: 1, Data: big},
		{Seq: 2, ID: protocol.NewULID(), Type: "x", OccurredAt: 1, Data: big},
	}}
	_, err := client.Upload(t.Context(), req)
	if got := link.Classify(err); got.Action != link.ActionHalve {
		t.Errorf("decision %+v for %v", got, err)
	}
	if console.count() != 0 {
		t.Errorf("the console saw %d requests", console.count())
	}
	// A batch the console would refuse by shape never leaves either.
	if _, err := client.Upload(t.Context(), protocol.UploadRequest{Epoch: 1}); protocol.CodeOf(err) != protocol.CodeInvalid {
		t.Errorf("an empty batch: %v", err)
	}
}

func TestUnreachableAndCanceled(t *testing.T) {
	console := newFakeConsole()
	server := console.serve(t)
	client := newClient(t, server.URL)
	server.Close()
	var beat protocol.HeartbeatRequest
	load(t, "heartbeat_request.json", &beat)
	_, err := client.Heartbeat(t.Context(), beat)
	if !errors.Is(err, link.ErrUnreachable) || link.Classify(err).Action != link.ActionRetry {
		t.Errorf("a closed console: %v (%+v)", err, link.Classify(err))
	}

	slow := newFakeConsole()
	release := make(chan struct{})
	slow.handle(protocol.PatternHeartbeat, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	slowServer := slow.serve(t)
	t.Cleanup(func() { close(release) })
	client = newClient(t, slowServer.URL, link.WithRequestTimeout(50*time.Millisecond))
	start := time.Now()
	_, err = client.Heartbeat(t.Context(), beat)
	if !errors.Is(err, link.ErrUnreachable) || time.Since(start) > 5*time.Second {
		t.Errorf("a console that never answers: %v after %s", err, time.Since(start))
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client = newClient(t, slowServer.URL)
	if _, err := client.Heartbeat(ctx, beat); !errors.Is(err, context.Canceled) || link.Classify(err).Action != link.ActionCanceled {
		t.Errorf("a canceled call: %v", err)
	}
}

func TestNewRefusesAddressesWithoutEchoingThem(t *testing.T) {
	tests := map[string]link.ServerLink{
		"plain http off loopback": {URL: "http://console.example.ts.net"},
		"not a URL":               {URL: "console.example.ts.net"},
		"pin on http":             {URL: "http://127.0.0.1:8741", CASHA256: strings.Repeat("ab", 32)},
		"short pin":               {URL: "https://console.example.ts.net", CASHA256: "abcd"},
		"path":                    {URL: "https://console.example.ts.net/x"},
		"credentials":             {URL: "https://user:hunter2@console.example.ts.net"},
	}
	for name, in := range tests {
		_, err := link.New(in)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		for _, secret := range []string{"secret", "hunter2", "abab"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s: the refusal repeats %q: %v", name, secret, err)
			}
		}
	}
	client, err := link.New(link.ServerLink{URL: "https://ALPHA.Example.ts.net"})
	if err != nil || client.BaseURL() != "https://alpha.example.ts.net:443" {
		t.Errorf("base URL %q, %v", client.BaseURL(), err)
	}
}

// A link follows no redirect: the credential goes to the address it was given and nowhere else.
func TestARedirectIsNotFollowed(t *testing.T) {
	target := newFakeConsole()
	target.handle(protocol.PatternHeartbeat, func(http.ResponseWriter, *http.Request) { t.Error("the redirect was followed") })
	targetServer := target.serve(t)
	console := newFakeConsole()
	console.handle(protocol.PatternHeartbeat, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetServer.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})
	client := newClient(t, console.serve(t).URL)
	var beat protocol.HeartbeatRequest
	load(t, "heartbeat_request.json", &beat)
	if _, err := client.Heartbeat(t.Context(), beat); err == nil {
		t.Error("a redirect answered a heartbeat")
	}
}
