package protocol_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestULID(t *testing.T) {
	id := protocol.NewULIDAt(time.UnixMilli(1765690000000))
	if !protocol.ValidULID(id) {
		t.Fatalf("%q is not valid", id)
	}
	other := protocol.NewULIDAt(time.UnixMilli(1765690000001))
	if id >= other {
		t.Errorf("ULIDs do not sort by time: %s then %s", id, other)
	}
	// The vector of ULID's own specification: the zero timestamp and entropy encode to zeros.
	if got := protocol.EncodeULID(0, [protocol.ULIDEntropy]byte{}); got != "00000000000000000000000000" {
		t.Errorf("zero ULID is %s", got)
	}
	if got := protocol.EncodeULID(1<<48-1, [protocol.ULIDEntropy]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255}); got != "7ZZZZZZZZZZZZZZZZZZZZZZZZZ" {
		t.Errorf("maximum ULID is %s", got)
	}
	for _, bad := range []string{"", "01JF4", id + "0", strings.ToLower(id), "8" + id[1:], "0" + strings.Repeat("I", 25), "0" + strings.Repeat("U", 25)} {
		if protocol.ValidULID(bad) {
			t.Errorf("%q passes as a ULID", bad)
		}
	}
}

func TestMillisAreUTCEpochMilliseconds(t *testing.T) {
	at := time.Date(2026, 12, 13, 10, 0, 0, 5_000_000, time.FixedZone("EST", -5*3600))
	millis := protocol.Millis(at)
	if millis != at.UnixMilli() {
		t.Fatalf("Millis %d", millis)
	}
	if back := protocol.FromMillis(millis); !back.Equal(at) || back.Location() != time.UTC {
		t.Errorf("FromMillis gave %v", back)
	}
}

func TestNullStringIsNullWhenEmpty(t *testing.T) {
	raw, err := json.Marshal(struct {
		A protocol.NullString `json:"a"`
		B protocol.NullString `json:"b"`
	}{A: "", B: "x"})
	if err != nil || string(raw) != `{"a":null,"b":"x"}` {
		t.Fatalf("encoded %s, %v", raw, err)
	}
	var back struct{ A, B protocol.NullString }
	if err := json.Unmarshal([]byte(`{"A":null,"B":"y"}`), &back); err != nil || back.A != "" || back.B != "y" {
		t.Errorf("decoded %+v, %v", back, err)
	}
	if err := json.Unmarshal([]byte(`{"A":5}`), &back); err == nil {
		t.Error("a number decodes into a NullString")
	}
}

func TestSecretsAndJoinTokens(t *testing.T) {
	secret := protocol.NewSecret()
	if !protocol.ValidSecret(secret) {
		t.Fatalf("secret %q", secret)
	}
	other := protocol.NewSecret()
	if secret == other {
		t.Error("two secrets are equal")
	}
	grant := protocol.NewULID()
	token := protocol.JoinToken(grant, secret)
	gotGrant, gotSecret, err := protocol.ParseJoinToken(token)
	if err != nil || gotGrant != grant || gotSecret != secret {
		t.Errorf("parsed %q %q, %v", gotGrant, gotSecret, err)
	}
	for _, bad := range []string{"", grant, grant + ".", grant + "." + secret[:42], "x." + secret, grant + "." + secret + "A", grant + "." + strings.Repeat("!", 43)} {
		_, _, err := protocol.ParseJoinToken(bad)
		if err == nil {
			t.Errorf("%q parses as a join token", bad)
		} else if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal repeats the token: %v", err)
		}
	}
	digest := protocol.Digest(secret)
	if len(digest) != 64 || digest != strings.ToLower(digest) || !protocol.DigestEqual(secret, digest) || protocol.DigestEqual(other, digest) {
		t.Errorf("digest %q misbehaves", digest)
	}
}

func TestNegotiateAcceptsTheServersVersionAndOneBehind(t *testing.T) {
	tests := []struct {
		server, worker int
		ok             bool
	}{
		{1, 1, true}, {2, 2, true}, {2, 1, true}, {3, 1, false}, {3, 2, true}, {1, 2, false}, {1, 0, false},
	}
	for _, tt := range tests {
		got, err := protocol.Negotiate(tt.server, tt.worker)
		if (err == nil) != tt.ok {
			t.Errorf("server %d worker %d: %v", tt.server, tt.worker, err)
			continue
		}
		if tt.ok && got != tt.worker {
			t.Errorf("server %d worker %d negotiated %d", tt.server, tt.worker, got)
		}
		if !tt.ok {
			var refused *protocol.Error
			if !errors.As(err, &refused) || refused.Status != http.StatusUpgradeRequired || refused.Detail.WorkerProtocol != tt.worker || refused.Detail.NewestProtocol != tt.server {
				t.Errorf("server %d worker %d: refusal %+v", tt.server, tt.worker, refused)
			}
		}
	}
}

func TestJoinStringRoundTripAndRefusals(t *testing.T) {
	token := protocol.JoinToken(protocol.NewULID(), mustSecret(t))
	want := protocol.JoinString{ConsoleURL: "https://console.example.ts.net", Token: token}
	text, err := want.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, "lab-join-1.") || len(text) > protocol.MaxJoinStringBytes {
		t.Fatalf("join string %q", text)
	}
	got, err := protocol.ParseJoinString("  " + text + "\n")
	// The URL is kept in its one form, which names the port.
	want.ConsoleURL = "https://console.example.ts.net:443"
	if err != nil || got != want {
		t.Fatalf("parsed %q %v, want %q", got.ConsoleURL, err, want.ConsoleURL)
	}
	if fmt.Sprintf("%v %s %#v", got, got, got) != "a join string a join string protocol.JoinString{}" {
		t.Errorf("a join string prints its fields")
	}

	pinned := protocol.JoinString{ConsoleURL: "https://127.0.0.1:8443", CASHA256: strings.Repeat("AB", 32), Token: token}
	text, err = pinned.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := protocol.ParseJoinString(text); err != nil || got.CASHA256 != strings.Repeat("ab", 32) {
		t.Errorf("pinned join string read as %#v, %v", got, err)
	}
	// The console never writes ca_sha256 in production, so the plain form carries none.
	if strings.Contains(decodeJoin(t, want), "ca_sha256") {
		t.Error("a join string without a pin carries ca_sha256")
	}

	bad := []struct {
		name string
		in   protocol.JoinString
	}{
		{"no token", protocol.JoinString{ConsoleURL: "https://alpha.example.ts.net"}},
		{"token with space", protocol.JoinString{ConsoleURL: "https://alpha.example.ts.net", Token: "a b"}},
		{"plain http off loopback", protocol.JoinString{ConsoleURL: "http://alpha.example.ts.net", Token: token}},
		{"pin on http", protocol.JoinString{ConsoleURL: "http://127.0.0.1:8741", CASHA256: strings.Repeat("ab", 32), Token: token}},
		{"short pin", protocol.JoinString{ConsoleURL: "https://alpha.example.ts.net", CASHA256: "abcd", Token: token}},
		{"URL with path", protocol.JoinString{ConsoleURL: "https://alpha.example.ts.net/x", Token: token}},
		{"URL with credentials", protocol.JoinString{ConsoleURL: "https://u:p@alpha.example.ts.net", Token: token}},
	}
	for _, tt := range bad {
		if _, err := tt.in.Encode(); err == nil {
			t.Errorf("%s: encoded", tt.name)
		}
	}
	if text, err := (protocol.JoinString{ConsoleURL: "http://localhost:8741", Token: token}).Encode(); err != nil {
		t.Errorf("a loopback http URL is refused: %v", err)
	} else if parsed, _ := protocol.ParseJoinString(text); parsed.ConsoleURL != "http://127.0.0.1:8741" {
		t.Errorf("localhost kept its spelling: %q", parsed.ConsoleURL)
	}
	// A name that ends in .localhost is a loopback host (RFC 6761): it keeps its name, in lowercase, so the Host
	// check of the local provider sees it.
	if text, err := (protocol.JoinString{ConsoleURL: "http://CodeATC.localhost:8741", Token: token}).Encode(); err != nil {
		t.Errorf("a .localhost http URL is refused: %v", err)
	} else if parsed, _ := protocol.ParseJoinString(text); parsed.ConsoleURL != "http://codeatc.localhost:8741" {
		t.Errorf(".localhost name = %q", parsed.ConsoleURL)
	}
	for _, off := range []string{"http://localhost.example.com:8741", "http://.localhost:8741", "http://notlocalhost:8741", "http://localhost.evil:8741"} {
		if _, err := (protocol.JoinString{ConsoleURL: off, Token: token}).Encode(); err == nil {
			t.Errorf("%s: an http URL off loopback was accepted", off)
		}
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1": true, "127.5.6.7": true, "::1": true, "localhost": true, "LOCALHOST": true,
		"codeatc.localhost": true, "a.b.Localhost": true,
		".localhost": false, "localhost.com": false, "mylocalhost": false, "10.0.0.1": false, "example.com": false, "": false,
	} {
		if got := protocol.IsLoopbackHost(host); got != want {
			t.Errorf("IsLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func decodeJoin(t *testing.T, j protocol.JoinString) string {
	t.Helper()
	text, err := j.Encode()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64DecodeJoin(text)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseJoinStringNeverEchoesTheString(t *testing.T) {
	token := protocol.JoinToken(protocol.NewULID(), mustSecret(t))
	good, err := protocol.JoinString{ConsoleURL: "https://alpha.example.ts.net", Token: token}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimPrefix(good, protocol.JoinPrefix)
	inputs := map[string]string{
		"empty":           "",
		"wrong prefix":    "ropeshift-join-1." + body,
		"other version":   "lab-join-2." + body,
		"not base64":      protocol.JoinPrefix + "!!!!",
		"truncated":       good[:len(good)-5],
		"padded":          good + "=",
		"not an object":   protocol.JoinPrefix + b64(`"x"`),
		"unknown field":   protocol.JoinPrefix + b64(`{"console_url":"https://alpha.example.ts.net","token":"t","worker_url":"x"}`),
		"trailing data":   protocol.JoinPrefix + b64(`{"console_url":"https://alpha.example.ts.net","token":"t"} {}`),
		"empty pin":       protocol.JoinPrefix + b64(`{"console_url":"https://alpha.example.ts.net","token":"t","ca_sha256":""}`),
		"too long":        protocol.JoinPrefix + strings.Repeat("A", protocol.MaxJoinStringBytes),
		"RopeShift field": protocol.JoinPrefix + b64(`{"worker_url":"https://alpha.example.ts.net","token":"t"}`),
		"no console_url":  protocol.JoinPrefix + b64(`{"token":"t"}`),
	}
	for name, in := range inputs {
		_, err := protocol.ParseJoinString(in)
		if err == nil {
			t.Errorf("%s: parsed", name)
			continue
		}
		if in != "" && strings.Contains(err.Error(), in) || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "alpha.example.ts.net") {
			t.Errorf("%s: the refusal repeats the string: %v", name, err)
		}
	}
}

func TestErrorEnvelopeAndHelpers(t *testing.T) {
	rec := httptest.NewRecorder()
	protocol.WriteError(rec, fmt.Errorf("wrapped: %w", protocol.SeqGap(0)))
	if rec.Code != http.StatusConflict || rec.Header().Get("Content-Type") != protocol.MediaJSON {
		t.Fatalf("status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	sameJSON(t, fixture(t, "error_seq_gap.json"), rec.Body.Bytes())

	rec = httptest.NewRecorder()
	protocol.WriteError(rec, protocol.NewError(protocol.CodeTooManyAttempts, "too many failed registrations").WaitFor(15*time.Minute))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "900" {
		t.Errorf("status %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	sameJSON(t, fixture(t, "error_too_many_attempts.json"), rec.Body.Bytes())

	rec = httptest.NewRecorder()
	protocol.WriteError(rec, errors.New("pq: password authentication failed for user atc_tower"))
	var body protocol.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusInternalServerError || body.Error.Code != protocol.CodeInternal {
		t.Fatalf("unexpected error answered %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Errorf("an unexpected error leaked its cause: %s", rec.Body)
	}

	if !protocol.IsCode(fmt.Errorf("x: %w", protocol.Invalid("bad")), protocol.CodeInvalid) || protocol.IsCode(errors.New("x"), protocol.CodeInvalid) {
		t.Error("IsCode misreads the chain")
	}
	if got := protocol.UnsupportedProtocol(5, 1, 2); got.Detail.WorkerProtocol != 5 || got.Status != http.StatusUpgradeRequired {
		t.Errorf("protocol error %+v", got)
	}
	if protocol.StatusOf("no_such_code") != http.StatusInternalServerError {
		t.Error("an unknown code does not read as 500")
	}
}

func TestDecodeBody(t *testing.T) {
	post := func(contentType, body string) (protocol.RegisterResponse, error) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		var out protocol.RegisterResponse
		err := protocol.DecodeBody(httptest.NewRecorder(), req, &out)
		return out, err
	}
	if got, err := post("application/json; charset=utf-8", `{"machine_id":"m","credential":"c","future":1}`); err != nil || got.MachineID != "m" {
		t.Errorf("a body with a future field: %+v, %v", got, err)
	}
	tests := []struct {
		name, contentType, body, code string
	}{
		{"not JSON type", "text/plain", `{}`, protocol.CodeInvalid},
		{"no type", "", `{}`, protocol.CodeInvalid},
		{"malformed", protocol.MediaJSON, `{`, protocol.CodeInvalid},
		{"two values", protocol.MediaJSON, `{} {}`, protocol.CodeInvalid},
		{"wrong shape", protocol.MediaJSON, `{"machine_id": 5}`, protocol.CodeInvalid},
		{"too large", protocol.MediaJSON, `{"credential":"` + strings.Repeat("a", protocol.MaxBodyBytes) + `"}`, protocol.CodeTooLarge},
	}
	for _, tt := range tests {
		_, err := post(tt.contentType, tt.body)
		if protocol.CodeOf(err) != tt.code {
			t.Errorf("%s: %v, want code %s", tt.name, err, tt.code)
		}
	}
	var out protocol.RegisterResponse
	if err := protocol.DecodeJSON(strings.NewReader(`{"credential":"`+strings.Repeat("a", protocol.MaxBodyBytes)+`"}`), &out); protocol.CodeOf(err) != protocol.CodeTooLarge {
		t.Errorf("DecodeJSON of a large body: %v", err)
	}
}

func TestRequestValidation(t *testing.T) {
	var register protocol.RegisterRequest
	decodeStrict(t, fixture(t, "register_request.json"), &register)
	var session protocol.SessionRequest
	decodeStrict(t, fixture(t, "session_request.json"), &session)
	var beat protocol.HeartbeatRequest
	decodeStrict(t, fixture(t, "heartbeat_request.json"), &beat)

	tests := []struct {
		name   string
		mutate func() validatable
	}{
		{"register: bad token", func() validatable { r := register; r.JoinToken = "nope"; return r }},
		{"register: machine id", func() validatable { r := register; r.MachineID = "nope"; return r }},
		{"register: upper-case name", func() validatable { r := register; r.Name = "Beta"; return r }},
		{"register: name starts with a digit", func() validatable { r := register; r.Name = "3mint"; return r }},
		{"register: name too long", func() validatable { r := register; r.Name = "a" + strings.Repeat("b", 32); return r }},
		{"register: no version", func() validatable { r := register; r.LabdVersion = ""; return r }},
		{"session: protocol 0", func() validatable { s := session; s.Protocol = 0; return s }},
		{"session: unknown sign_in", func() validatable {
			s := session
			s.Manifest.Providers = []protocol.ProviderInfo{{Provider: "claude", SignIn: "maybe"}}
			return s
		}},
		{"session: duplicate provider", func() validatable {
			s := session
			s.Manifest.Providers = []protocol.ProviderInfo{{Provider: "claude", SignIn: "unknown"}, {Provider: "claude", SignIn: "unknown"}}
			return s
		}},
		{"session: unknown provider", func() validatable {
			s := session
			s.Manifest.Providers = []protocol.ProviderInfo{{Provider: "gemini", SignIn: "unknown"}}
			return s
		}},
		{"heartbeat: epoch 0", func() validatable { b := beat; b.Epoch = 0; return b }},
		{"heartbeat: nonce", func() validatable { b := beat; b.Nonce = "n"; return b }},
		{"heartbeat: negative rev", func() validatable { b := beat; b.DesiredRev = -1; return b }},
		{"heartbeat: pressure", func() validatable {
			b := beat
			report := *b.Report
			report.Machine.MemoryPressure = "high"
			b.Report = &report
			return b
		}},
		{"heartbeat: capacity reason", func() validatable {
			b := beat
			report := *b.Report
			report.Capacity = protocol.Capacity{Available: false, Reasons: []string{"sad"}}
			b.Report = &report
			return b
		}},
		{"heartbeat: available with reasons", func() validatable {
			b := beat
			report := *b.Report
			report.Capacity = protocol.Capacity{Available: true, Reasons: []string{"memory_low"}}
			b.Report = &report
			return b
		}},
		{"heartbeat: snapshot state pending", func() validatable {
			b := beat
			rows := slices.Clone(b.Snapshot.Sessions)
			rows[0].State = protocol.StatePending
			b.Snapshot = &protocol.SessionSnapshot{Sessions: rows}
			return b
		}},
		{"heartbeat: managed row with no lane", func() validatable {
			b := beat
			rows := slices.Clone(b.Snapshot.Sessions)
			rows[0].LaneID = ""
			b.Snapshot = &protocol.SessionSnapshot{Sessions: rows}
			return b
		}},
		{"heartbeat: console tmux without target", func() validatable {
			b := beat
			rows := slices.Clone(b.Snapshot.Sessions)
			rows[0].TmuxTarget = ""
			b.Snapshot = &protocol.SessionSnapshot{Sessions: rows}
			return b
		}},
		{"join token: name", func() validatable { return protocol.CreateJoinToken{MachineName: "Bad Name"} }},
		{"join token: auto is reserved", func() validatable { return protocol.CreateJoinToken{MachineName: "auto"} }},
		{"join token: any is reserved", func() validatable { return protocol.CreateJoinToken{MachineName: "any"} }},
		{"join token: lifetime", func() validatable {
			return protocol.CreateJoinToken{MachineName: "beta", ExpiresInMs: protocol.MaxJoinTokenLifetimeMs + 1}
		}},
	}
	for _, tt := range tests {
		err := tt.mutate().Validate()
		if err == nil {
			t.Errorf("%s: accepted", tt.name)
			continue
		}
		if strings.Contains(err.Error(), "01JF3GRANT") {
			t.Errorf("%s: the refusal repeats the token: %v", tt.name, err)
		}
	}
	if got := (protocol.CreateJoinToken{MachineName: "beta"}).Lifetime(); got != protocol.DefaultJoinTokenLifetimeMs {
		t.Errorf("default lifetime %d", got)
	}
}

func TestUploadRequestValidationIsAboutTheBatch(t *testing.T) {
	event := func(seq int64) protocol.Event {
		return protocol.Event{Seq: seq, ID: protocol.NewULID(), Type: "x", OccurredAt: 1}
	}
	tests := []struct {
		name string
		req  protocol.UploadRequest
		ok   bool
	}{
		{"ascending", protocol.UploadRequest{Epoch: 1, Events: []protocol.Event{event(5), event(6), event(7)}}, true},
		{"gap", protocol.UploadRequest{Epoch: 1, Events: []protocol.Event{event(5), event(7)}}, false},
		{"descending", protocol.UploadRequest{Epoch: 1, Events: []protocol.Event{event(6), event(5)}}, false},
		{"empty", protocol.UploadRequest{Epoch: 1}, false},
		{"no epoch", protocol.UploadRequest{Events: []protocol.Event{event(1)}}, false},
	}
	for _, tt := range tests {
		if err := tt.req.Validate(); (err == nil) != tt.ok {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
	events := make([]protocol.Event, protocol.MaxBatchEvents+1)
	for i := range events {
		events[i] = event(int64(i + 1))
	}
	if err := (protocol.UploadRequest{Epoch: 1, Events: events[:protocol.MaxBatchEvents]}).Validate(); err != nil {
		t.Errorf("a full batch is refused: %v", err)
	}
	if err := (protocol.UploadRequest{Epoch: 1, Events: events}).Validate(); err == nil {
		t.Error("a batch over the limit is accepted")
	}
	if r := (protocol.UploadRequest{Epoch: 1, Events: events[:3]}); r.FirstSeq() != 1 || r.LastSeq() != 3 {
		t.Errorf("first %d last %d", r.FirstSeq(), r.LastSeq())
	}
}

func TestEventValidationNamesWhatIsMissing(t *testing.T) {
	const lane = "01JF2SESS10N00000000000000"
	base := func() protocol.Event {
		return protocol.Event{
			Seq: 1, ID: protocol.NewULID(), Type: protocol.EventSessionStopped, OccurredAt: 1765690000000,
			LaneID: lane, Generation: 2, Data: json.RawMessage(`{"mode":"graceful","end_reason":"stopped"}`),
		}
	}
	if err := base().ValidateUpload(); err != nil {
		t.Fatalf("the base event is refused: %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*protocol.Event)
		want   string
	}{
		{"seq", func(e *protocol.Event) { e.Seq = 0 }, "seq"},
		{"id", func(e *protocol.Event) { e.ID = "x" }, "id"},
		{"time", func(e *protocol.Event) { e.OccurredAt = 0 }, "occurred_at"},
		{"lane", func(e *protocol.Event) { e.LaneID = "x" }, "lane_id"},
		{"generation missing", func(e *protocol.Event) { e.Generation = 0 }, "generation"},
		{"generation without lane", func(e *protocol.Event) { e.LaneID = "" }, "no lane"},
		{"data not an object", func(e *protocol.Event) { e.Data = json.RawMessage(`[]`) }, "data"},
		{"data missing", func(e *protocol.Event) { e.Data = nil }, "data"},
		{"unknown type", func(e *protocol.Event) { e.Type = "session.bogus" }, "unknown type session.bogus"},
		{"console type", func(e *protocol.Event) { e.Type = protocol.EventProjectPaused }, "not one a machine uploads"},
		{"derived type", func(e *protocol.Event) { e.Type = protocol.EventSessionStateChanged }, "not one a machine uploads"},
		{"required field", func(e *protocol.Event) { e.Data = json.RawMessage(`{"mode":"graceful"}`) }, "end_reason"},
		{"bad enum", func(e *protocol.Event) { e.Data = json.RawMessage(`{"mode":"polite","end_reason":"stopped"}`) }, "mode"},
		{"wrong type of field", func(e *protocol.Event) { e.Data = json.RawMessage(`{"mode":5}`) }, "malformed"},
	}
	for _, tt := range tests {
		event := base()
		tt.mutate(&event)
		err := event.ValidateUpload()
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error %v, want it to mention %q", tt.name, err, tt.want)
		}
	}
}

func TestUsagePayloadValidation(t *testing.T) {
	cost := -1.0
	tests := []struct {
		name string
		v    validatable
		ok   bool
	}{
		{"session ok", protocol.UsageSession{Generation: 1, Source: "transcript"}, true},
		{"session provider", protocol.UsageSession{Provider: "codex", Generation: 1, Source: "transcript"}, true},
		{"session unknown provider", protocol.UsageSession{Provider: "gemini", Generation: 1, Source: "transcript"}, false},
		{"session source", protocol.UsageSession{Generation: 1, Source: "guess"}, false},
		{"session negative tokens", protocol.UsageSession{Generation: 1, InputTokens: -1, Source: "otel"}, false},
		{"session negative cost", protocol.UsageSession{Generation: 1, CostUSD: &cost, Source: "otel"}, false},
		{"window ok", protocol.UsageWindow{Provider: "codex", WindowName: "m123", UsedPct: 100, Source: "codex_token_count"}, true},
		{"window over 100", protocol.UsageWindow{Provider: "codex", WindowName: "weekly", UsedPct: 100.5, Source: "codex_token_count"}, false},
		{"window name", protocol.UsageWindow{Provider: "claude", WindowName: "Five Hour", UsedPct: 1, Source: "statusline"}, false},
		{"minute ok", protocol.UsageMinute{MinuteAt: 120000, Provider: "claude"}, true},
		{"minute off boundary", protocol.UsageMinute{MinuteAt: 120001, Provider: "claude"}, false},
		{"minute provider", protocol.UsageMinute{MinuteAt: 120000}, false},
		{"marker", protocol.UsageMinute{MinuteAt: 120000, Dropped: true}, true},
		{"marker with data", protocol.UsageMinute{MinuteAt: 120000, Dropped: true, InputTokens: 1}, false},
	}
	for _, tt := range tests {
		if err := tt.v.Validate(); (err == nil) != tt.ok {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
	for minutes, want := range map[int]string{300: "five_hour", 10080: "weekly", 60: "m60", 1440: "m1440"} {
		if got := protocol.WindowNameFor(minutes); got != want {
			t.Errorf("window of %d minutes is %q, want %q", minutes, got, want)
		}
	}
}

func TestSessionNames(t *testing.T) {
	for _, ok := range []string{"w", "fix the login", "config-worker-cfg-42", "é" + strings.Repeat("n", protocol.MaxSessionName-1)} {
		if err := protocol.ValidSessionName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-x", "a\nb", "a\x00", strings.Repeat("n", protocol.MaxSessionName+1)} {
		if err := protocol.ValidSessionName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	launch := protocol.LabLaunch{Machine: "alpha", Provider: "claude", Name: "  fix the login  "}
	if err := launch.Validate(); err != nil {
		t.Errorf("a launch with a padded name: %v", err)
	}
	launch.Name = "-x"
	if err := launch.Validate(); err == nil {
		t.Error("a launch with a name that is an option was accepted")
	}
}

func TestLabAnswerAndLabScreenValidation(t *testing.T) {
	lane := protocol.NewULID()
	for name, in := range map[string]protocol.LabAnswer{
		"a key": {LaneID: lane, Key: "Down"}, "a menu number": {LaneID: lane, Key: "1"}, "keys": {LaneID: lane, Key: "Down Enter"},
		"text with enter": {LaneID: lane, Text: "yes", Enter: true}, "text alone": {LaneID: lane, Text: "yes"},
	} {
		if err := in.Validate(); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	for name, in := range map[string]protocol.LabAnswer{
		"no lane": {Key: "Down"}, "nothing": {LaneID: lane}, "only enter": {LaneID: lane, Enter: true},
		"text and key": {LaneID: lane, Text: "x", Key: "Enter"}, "enter and key": {LaneID: lane, Key: "Enter", Enter: true},
		"no such key": {LaneID: lane, Key: "Fire"}, "control text": {LaneID: lane, Text: "a\x1b[Ab"},
		"long text": {LaneID: lane, Text: strings.Repeat("x", protocol.MaxPaneText+1)},
	} {
		if err := in.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for name, in := range map[string]protocol.LabScreen{"default": {LaneID: lane}, "most": {LaneID: lane, Lines: protocol.MaxScreenLines}} {
		if err := in.Validate(); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	for name, in := range map[string]protocol.LabScreen{
		"no lane": {}, "negative": {LaneID: lane, Lines: -1}, "too many": {LaneID: lane, Lines: protocol.MaxScreenLines + 1},
	} {
		if err := in.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestDesiredStateValidation(t *testing.T) {
	var good protocol.DesiredState
	decodeStrict(t, fixture(t, "desired.json"), &good)
	clone := func() protocol.DesiredState {
		var s protocol.DesiredState
		decodeStrict(t, fixture(t, "desired.json"), &s)
		return s
	}
	tests := []struct {
		name   string
		mutate func(*protocol.DesiredState)
	}{
		{"launch: provider", func(s *protocol.DesiredState) { s.Launches[0].Provider = "gemini" }},
		{"launch: role Observed", func(s *protocol.DesiredState) { s.Launches[0].Role = "Observed" }},
		{"launch: role owner", func(s *protocol.DesiredState) { s.Launches[0].Role = "owner" }},
		{"launch: worktree without spec", func(s *protocol.DesiredState) { s.Launches[0].Worktree = nil }},
		{"launch: checkout with worktree", func(s *protocol.DesiredState) { s.Launches[0].Mode = "checkout" }},
		{"launch: permission mode of the other provider", func(s *protocol.DesiredState) { s.Launches[0].PermissionMode = "acceptEdits" }},
		{"launch: expires before request", func(s *protocol.DesiredState) { s.Launches[0].ExpiresAt = s.Launches[0].RequestedAt }},
		{"launch: project path", func(s *protocol.DesiredState) { s.Launches[0].Project.CheckoutPath = "relative" }},
		{"stop: observed without confirmation", func(s *protocol.DesiredState) { s.Stops[0].Kind, s.Stops[0].ObservedConfirmed = "observed", false }},
		{"stop: mode", func(s *protocol.DesiredState) { s.Stops[0].Mode = "now" }},
		{"message: empty body", func(s *protocol.DesiredState) { s.Messages[0].Body = "" }},
		{"message: huge body", func(s *protocol.DesiredState) { s.Messages[0].Body = strings.Repeat("x", protocol.MaxMessageBody+1) }},
		{"message: kind", func(s *protocol.DesiredState) { s.Messages[0].Kind = "shout" }},
		{"relay: kind", func(s *protocol.DesiredState) { s.Relays[0].Kind = "tunnel" }},
		{"relay: size", func(s *protocol.DesiredState) { s.Relays[0].Cols = 1 }},
		{"relay: no target", func(s *protocol.DesiredState) { s.Relays[0].TmuxTarget = "" }},
		{"removal: path", func(s *protocol.DesiredState) { s.WorktreeRemovals[0].Path = "x" }},
		{"too many messages", func(s *protocol.DesiredState) {
			for len(s.Messages) <= protocol.MaxDesiredMessages {
				s.Messages = append(s.Messages, s.Messages[0])
			}
		}},
	}
	for _, tt := range tests {
		s := clone()
		tt.mutate(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", tt.name)
		}
	}
	live := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayLive, ExpiresAt: 1}
	if err := live.Validate(); err != nil {
		t.Errorf("a live relay needs no pane: %v", err)
	}
	for _, mode := range []string{"default", "acceptEdits", "auto", "manual", "dontAsk", "plan", "bypassPermissions"} {
		if !protocol.ValidPermissionMode("claude", mode) {
			t.Errorf("claude mode %s refused", mode)
		}
	}
	for _, mode := range []string{"default", "full_auto", "bypass", "approve_for_me", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never", "danger-full-access:on-request", "danger-full-access:never"} {
		if !protocol.ValidPermissionMode("codex", mode) {
			t.Errorf("codex mode %s refused", mode)
		}
	}
	if protocol.ValidPermissionMode("codex", "plan") || protocol.ValidPermissionMode("gemini", "default") {
		t.Error("a permission mode of another provider is accepted")
	}
}

func TestDesiredQueryAndSince(t *testing.T) {
	if got := protocol.DesiredQuery(4190); got != "since=4190" {
		t.Errorf("query %q", got)
	}
	for in, want := range map[string]int64{"": 0, "0": 0, "4190": 4190} {
		if got, err := protocol.ParseSince(in); err != nil || got != want {
			t.Errorf("since %q: %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"-1", "x", "1.5"} {
		if _, err := protocol.ParseSince(in); protocol.CodeOf(err) != protocol.CodeInvalid {
			t.Errorf("since %q: %v", in, err)
		}
	}
	if got := string(protocol.WatchHint(4190)); got != "id: 4190\nevent: revision\ndata: {\"rev\":4190}\n\n" {
		t.Errorf("hint %q", got)
	}
	if got := protocol.MachinePath("M", "relays", "R"); got != "/v1/machines/M/relays/R" || protocol.RelayPath("M", "R") != got {
		t.Errorf("path %q", got)
	}
}

func TestSnapshotCadence(t *testing.T) {
	var due []int
	for beat := range 7 {
		if protocol.SnapshotDue(beat) {
			due = append(due, beat)
		}
	}
	if !slices.Equal(due, []int{0, 3, 6}) {
		t.Errorf("snapshots on beats %v, want the first and every third", due)
	}
}

// One malformed item is dropped and logged, and the items beside it still apply.
func TestSanitizeDropsOnlyTheBadItems(t *testing.T) {
	var state protocol.DesiredState
	decodeStrict(t, fixture(t, "desired.json"), &state)
	bad := state.Launches[0]
	bad.Provider = "gemini"
	state.Launches = append(state.Launches, bad)
	state.Stops[0].Mode = "now"
	got, dropped := state.Sanitize()
	if len(dropped) != 2 || len(got.Launches) != 1 || len(got.Stops) != 0 || len(got.Messages) != 1 || len(got.Relays) != 1 {
		t.Errorf("kept %d launches, %d stops, %d messages; dropped %v", len(got.Launches), len(got.Stops), len(got.Messages), dropped)
	}
	if len(state.Launches) != 2 {
		t.Error("Sanitize changed the snapshot it was given")
	}
	unchanged, dropped := protocol.UnchangedState(5).Sanitize()
	if !unchanged.Unchanged || len(dropped) != 0 {
		t.Errorf("unchanged answer sanitized to %+v, %v", unchanged, dropped)
	}
	// Too many messages are cut to the oldest, which come first.
	crowded := state
	crowded.Messages = nil
	for i := range protocol.MaxDesiredMessages + 3 {
		message := state.Messages[0]
		message.AgeMs = int64(i + 1)
		crowded.Messages = append(crowded.Messages, message)
	}
	got, dropped = crowded.Sanitize()
	if len(got.Messages) != protocol.MaxDesiredMessages || got.Messages[0].AgeMs != 1 || len(dropped) == 0 {
		t.Errorf("%d messages kept, first %d; dropped %v", len(got.Messages), got.Messages[0].AgeMs, dropped)
	}
}

func TestInvalidLaneAssignmentsAreIgnoredNotFatal(t *testing.T) {
	good := protocol.LaneAssignment{PID: 5, ProcessStartedAt: 1, LaneID: protocol.NewULID(), Generation: 1}
	lanes := []protocol.LaneAssignment{good, {PID: 0, LaneID: "x"}}
	answer := protocol.HeartbeatResponse{Nonce: "n", Lanes: lanes}
	if err := answer.Check(protocol.HeartbeatRequest{Nonce: "n"}); err != nil {
		t.Errorf("a bad assignment failed the heartbeat: %v", err)
	}
	if got := answer.ValidLanes(); len(got) != 1 || got[0] != good {
		t.Errorf("valid lanes %+v", got)
	}
	if got := (protocol.UploadReply{Lanes: lanes}).ValidLanes(); len(got) != 1 {
		t.Errorf("valid lanes of an upload reply %+v", got)
	}
}

func TestALaneAssignmentMayNameTheLaneItReplaces(t *testing.T) {
	lane, replaced := protocol.NewULID(), protocol.NewULID()
	adoption := protocol.LaneAssignment{PID: 5, ProcessStartedAt: 1, LaneID: lane, Generation: 1, Replaces: replaced}
	if err := adoption.Validate(); err != nil {
		t.Errorf("an assignment that names a valid lane it replaces: %v", err)
	}
	for _, bad := range []string{"not-a-ulid", lane[:10], strings.ToLower(replaced)} {
		a := adoption
		a.Replaces = bad
		if a.Validate() == nil {
			t.Errorf("an assignment that replaces %q passed", bad)
		}
	}
	answer := protocol.HeartbeatResponse{Nonce: "n", Lanes: []protocol.LaneAssignment{adoption, {PID: 6, ProcessStartedAt: 1, LaneID: lane, Generation: 1, Replaces: "x"}}}
	if got := answer.ValidLanes(); len(got) != 1 || got[0] != adoption {
		t.Errorf("an assignment with a bad replaces is dropped like any invalid one: %+v", got)
	}

	// The field is written only when set, so an assignment that replaces nothing is what it always was.
	plain, err := json.Marshal(protocol.LaneAssignment{PID: 5, ProcessStartedAt: 1, LaneID: lane, Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "replaces") {
		t.Errorf("an assignment that replaces no lane carries the field: %s", plain)
	}
	withField, err := json.Marshal(adoption)
	if err != nil {
		t.Fatal(err)
	}

	// A payload with no replaces decodes as before, and a reader that does not know the field ignores it.
	var decoded protocol.LaneAssignment
	if err := json.Unmarshal(plain, &decoded); err != nil || decoded.Replaces != "" || decoded.LaneID != lane {
		t.Errorf("an assignment with no replaces decoded as %+v, %v", decoded, err)
	}
	type earlier struct {
		PID              int    `json:"pid"`
		ProcessStartedAt int64  `json:"process_started_at"`
		LaneID           string `json:"lane_id"`
		Generation       int    `json:"generation"`
	}
	var old earlier
	if err := json.Unmarshal(withField, &old); err != nil || old.LaneID != lane || old.PID != 5 || old.Generation != 1 {
		t.Errorf("a decoder without the field read %+v, %v", old, err)
	}
}

func TestBearerAndEpochHeaders(t *testing.T) {
	request := func(authorization, epoch string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		if epoch != "" {
			r.Header.Set(protocol.HeaderEpoch, epoch)
		}
		return r
	}
	for header, want := range map[string]string{"Bearer abc": "abc", "Bearer  abc ": "abc"} {
		if got, ok := protocol.BearerCredential(request(header, "")); !ok || got != want {
			t.Errorf("%q reads as %q, %v", header, got, ok)
		}
	}
	for _, header := range []string{"", "Bearer", "Bearer ", "Basic abc", "bearer abc", "abc"} {
		if got, ok := protocol.BearerCredential(request(header, "")); ok {
			t.Errorf("%q reads as the credential %q", header, got)
		}
	}
	if epoch, err := protocol.RequestEpoch(request("", "7")); err != nil || epoch != 7 {
		t.Errorf("epoch %d, %v", epoch, err)
	}
	for _, bad := range []string{"", "0", "-3", "x", "1.5"} {
		if _, err := protocol.RequestEpoch(request("", bad)); protocol.CodeOf(err) != protocol.CodeInvalid {
			t.Errorf("epoch %q: %v", bad, err)
		}
	}
	for pattern, want := range map[string]string{
		protocol.PatternHeartbeat: "/v1/machines/M/heartbeat", protocol.PatternRelay: "/v1/machines/M/relays/R",
		protocol.PatternRevokeJoinToken: "/v1/join-tokens/G/revoke",
	} {
		mux := http.NewServeMux()
		var path string
		mux.HandleFunc(pattern, func(_ http.ResponseWriter, r *http.Request) { path = r.URL.Path })
		method, _, _ := strings.Cut(pattern, " ")
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, want, nil))
		if path != want {
			t.Errorf("pattern %q did not route %q", pattern, want)
		}
	}
}

func TestADirectoryLaunchNamesAnAbsoluteCleanDirectory(t *testing.T) {
	for dir, ok := range map[string]bool{
		"/home/user/ws": true, "/": true, "": false, "ws/x": false, "/home/user/ws/": false, "/home/user/../x": false, "/home/\x01": false,
	} {
		if err := protocol.ValidDirectory(dir); (err == nil) != ok {
			t.Errorf("ValidDirectory(%q) = %v, want ok %v", dir, err, ok)
		}
	}
	l := protocol.LabLaunch{Machine: "beta", Provider: "claude", Directory: "/home/user/ws"}
	if err := l.Validate(); err != nil {
		t.Errorf("a directory launch: %v", err)
	}
	l.Mode = protocol.ModeWorktree
	if err := l.Validate(); err == nil {
		t.Error("a directory with the mode worktree was accepted")
	}
}

func TestIssueAliases(t *testing.T) {
	for _, body := range []string{`{"beads_issue":"x"}`, `{"issue_ref":"x"}`, `{"issue_ref":"x","beads_issue":"x"}`} {
		var launch protocol.LabLaunch
		var item protocol.LaunchItem
		var event protocol.SessionLaunchRequested
		var approval protocol.ApprovalRequested
		for _, v := range []any{&launch, &item, &event, &approval} {
			if err := json.Unmarshal([]byte(body), v); err != nil {
				t.Fatal(err)
			}
		}
		both := launch.WithIssueAliases()
		if both.IssueRef != "x" || both.BeadsIssue != "x" || item.Issue() != "x" || event.IssueRef != "x" || approval.IssueRef != "x" {
			t.Errorf("lost issue for %s", body)
		}
	}
	conflict := protocol.LabLaunch{Machine: "box", Provider: "codex", IssueRef: "a", BeadsIssue: "b"}
	if !protocol.IsCode(conflict.Validate(), protocol.CodeInvalid) {
		t.Error("accepted conflicting issue aliases")
	}
}
