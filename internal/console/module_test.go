package console_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// testModule stands for the features that come after the core: it adds routes of both kinds, contributes to
// desired state and hears of a revocation, all through the interfaces of the console package.
type testModule struct {
	mu      sync.Mutex
	revoked []string
	// entered hears of each request of GET /v1/x/wait, when it is set.
	entered chan struct{}
}

func (m *testModule) Register(r *console.Routes) error {
	r.Owner("GET /v1/x/owner", func(w http.ResponseWriter, _ *http.Request, owner console.Owner) error {
		protocol.WriteJSON(w, http.StatusOK, map[string]string{"login": owner.Login})
		return nil
	})
	r.Owner("POST /v1/x/owner", func(w http.ResponseWriter, _ *http.Request, _ console.Owner) error {
		protocol.WriteJSON(w, http.StatusCreated, map[string]bool{"ok": true})
		return nil
	})
	r.Owner("GET /v1/x/errors/{kind}", func(_ http.ResponseWriter, req *http.Request, _ console.Owner) error {
		switch req.PathValue("kind") {
		case "missing":
			return store.ErrNotFound
		case "conflict":
			return store.ErrConflict
		case "unavailable":
			return &net.OpError{Op: "dial", Err: errors.New("connection refused")}
		case "panic":
			panic("boom: super-secret-token")
		case "canceled":
			// A cancel that the request did not have is a failure of the console like any other.
			return context.Canceled
		}
		return errors.New("failed with super-secret-token inside")
	})
	r.Owner("GET /v1/x/wait", func(_ http.ResponseWriter, req *http.Request, _ console.Owner) error {
		if m.entered != nil {
			m.entered <- struct{}{}
		}
		<-req.Context().Done()
		return req.Context().Err()
	})
	r.Owner("GET /v1/x/stream", func(w http.ResponseWriter, req *http.Request, _ console.Owner) error {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(": open\n\n"))
		w.(http.Flusher).Flush()
		select {
		case <-req.Context().Done():
		case <-r.Closing():
		}
		return nil
	}, console.Streaming())
	r.Machine("GET /v1/machines/{id}/x", func(w http.ResponseWriter, _ *http.Request, machine store.Machine) error {
		protocol.WriteJSON(w, http.StatusOK, map[string]string{"machine": machine.Name})
		return nil
	}, console.EpochHeader())
	r.Machine("POST /v1/machines/{id}/x", func(w http.ResponseWriter, _ *http.Request, machine store.Machine) error {
		protocol.WriteJSON(w, http.StatusOK, map[string]string{"machine": machine.Name})
		return nil
	})
	return nil
}

func (m *testModule) Desired(_ context.Context, _ store.Machine, d *protocol.DesiredState) error {
	d.Relays = append(d.Relays, protocol.RelayItem{
		RelayID: protocol.NewULID(), Kind: protocol.RelayLive, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
	})
	return nil
}

func (m *testModule) MachineRevoked(machineID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revoked = append(m.revoked, machineID)
}

func TestAModuleAddsRoutesBehindTheSameGates(t *testing.T) {
	module := &testModule{}
	h := newHarness(t, console.WithModules(module))
	owner := h.owner()
	d := h.joined("beta")

	// An owner route has the owner's gate: identity, session, and the origin of a request that changes state.
	if r := owner.get("/v1/x/owner"); r.StatusCode != http.StatusOK || !strings.Contains(string(r.Body), ownerLogin) {
		t.Errorf("owner route = %d %s", r.StatusCode, r.Body)
	}
	if r := h.browser().get("/v1/x/owner"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("no session = %d", r.StatusCode)
	}
	if r := owner.send(http.MethodGet, "/v1/x/owner", nil, func(r *http.Request) { r.Header.Del(console.HeaderTailscaleLogin) }); r.StatusCode != http.StatusForbidden {
		t.Errorf("no identity = %d", r.StatusCode)
	}
	if r := owner.send(http.MethodPost, "/v1/x/owner", nil, func(r *http.Request) { r.Header.Del("Origin") }); r.StatusCode != http.StatusForbidden {
		t.Errorf("no origin = %d", r.StatusCode)
	}
	if r := owner.post("/v1/x/owner", nil); r.StatusCode != http.StatusCreated {
		t.Errorf("post = %d", r.StatusCode)
	}

	// A machine route has the daemon's: the credential of the machine in the path, and the epoch where asked.
	other := h.joined("alpha")
	if _, err := d.client.WithIdentity(d.machineID, other.credential).Desired(h.ctx(), d.epoch, 0); protocol.CodeOf(err) != protocol.CodeBadCredential {
		t.Errorf("another machine's credential = %v", err)
	}
	get := func(epoch string, bearer string) int {
		req, _ := http.NewRequestWithContext(h.ctx(), http.MethodGet, h.srv.URL+protocol.MachinePath(d.machineID, "x"), nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		if epoch != "" {
			req.Header.Set(protocol.HeaderEpoch, epoch)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := get("1", d.credential); got != http.StatusOK {
		t.Errorf("machine route = %d", got)
	}
	if got := get("9", d.credential); got != http.StatusConflict {
		t.Errorf("stale epoch = %d", got)
	}
	if got := get("", d.credential); got != http.StatusBadRequest {
		t.Errorf("no epoch = %d", got)
	}
	if got := get("1", other.credential); got != http.StatusUnauthorized {
		t.Errorf("another credential = %d", got)
	}

	// A module adds its items to desired state, and hears of a revocation.
	if relays := d.desired().Relays; len(relays) != 1 || relays[0].Kind != protocol.RelayLive {
		t.Errorf("relays = %+v", relays)
	}
	if r := owner.post("/v1/machines/"+d.machineID+"/revoke", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("revoke = %d", r.StatusCode)
	}
	module.mu.Lock()
	defer module.mu.Unlock()
	if len(module.revoked) != 1 || module.revoked[0] != d.machineID {
		t.Errorf("the module heard %v", module.revoked)
	}
}

// What a handler returns is mapped to the protocol's refusals without repeating its text, and a panic is one
// answer, not the end of the process.
func TestHandlerErrorsBecomeProtocolRefusals(t *testing.T) {
	h := newHarness(t, console.WithModules(&testModule{}))
	owner := h.owner()
	tests := []struct {
		kind       string
		status     int
		code       string
		retryAfter string
	}{
		{"missing", http.StatusNotFound, protocol.CodeNotFound, ""},
		{"conflict", http.StatusBadRequest, protocol.CodeInvalid, ""},
		{"unavailable", http.StatusServiceUnavailable, protocol.CodeUnavailable, "5"},
		{"other", http.StatusInternalServerError, protocol.CodeInternal, ""},
		{"panic", http.StatusInternalServerError, protocol.CodeInternal, ""},
		{"canceled", http.StatusInternalServerError, protocol.CodeInternal, ""},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			r := owner.get("/v1/x/errors/" + tt.kind)
			if r.StatusCode != tt.status || r.code() != tt.code || r.Header.Get("Retry-After") != tt.retryAfter {
				t.Errorf("answer = %d %s (Retry-After %q)", r.StatusCode, r.Body, r.Header.Get("Retry-After"))
			}
			if strings.Contains(string(r.Body), "super-secret-token") {
				t.Errorf("the answer repeats the error: %s", r.Body)
			}
		})
	}
	if r := owner.get("/v1/machines"); r.StatusCode != http.StatusOK {
		t.Errorf("the console after a panic = %d", r.StatusCode)
	}
}

// A request whose caller goes away before the answer is no failure of the console: nothing is answered, and the
// log says so at debug level instead of as an internal error.
func TestARequestItsCallerAbandonsIsNoConsoleFailure(t *testing.T) {
	m := &testModule{entered: make(chan struct{}, 1)}
	h := newHarness(t, console.WithModules(m))
	owner := h.owner()
	ctx, cancel := context.WithCancel(h.ctx())
	defer cancel()
	sent := make(chan error, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.srv.URL+"/v1/x/wait", nil)
		if err != nil {
			sent <- err
			return
		}
		req.Header.Set(console.HeaderTailscaleLogin, owner.login)
		req.AddCookie(owner.cookie)
		resp, err := owner.client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		sent <- err
	}()
	select {
	case <-m.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the request never reached its handler")
	}
	cancel()
	if err := <-sent; !errors.Is(err, context.Canceled) {
		t.Fatalf("the abandoned request ended with %v", err)
	}

	line := ""
	deadline := time.Now().Add(10 * time.Second)
	for line == "" {
		for l := range strings.SplitSeq(h.log.String(), "\n") {
			if strings.Contains(l, "msg=request ") && strings.Contains(l, `route="GET /v1/x/wait"`) {
				line = l
			}
		}
		if line == "" && time.Now().After(deadline) {
			t.Fatalf("the console never logged the request:\n%s", h.log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(line, "level=DEBUG") || !strings.Contains(line, "status=0") {
		t.Errorf("the abandoned request was logged as %s", line)
	}
	for l := range strings.SplitSeq(h.log.String(), "\n") {
		if strings.Contains(l, "/v1/x/wait") && (strings.Contains(l, "level=ERROR") || strings.Contains(l, "code=internal")) {
			t.Errorf("the abandoned request was logged as a failure: %s", l)
		}
	}
}

func TestAStreamingRouteHasNoBudgetAndEndsWhenTheConsoleCloses(t *testing.T) {
	h := newHarness(t, console.WithModules(&testModule{}))
	_, frames := openEventStream(t, h.owner(), "/v1/x/stream")
	if f := <-frames; f.Event != "comment" || f.Data != "open" {
		t.Fatalf("first frame = %+v", f)
	}
	h.con.Close()
	select {
	case _, open := <-frames:
		if open {
			t.Fatal("the stream went on after the console closed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the stream did not end when the console closed")
	}
}

type brokenModule struct{}

func (brokenModule) Register(*console.Routes) error { return errors.New("no routes today") }

func TestAModuleThatFailsToRegisterStopsTheConsole(t *testing.T) {
	st := newHarness(t).st
	cfg, err := console.LoadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := console.New(cfg, st, console.WithModules(brokenModule{})); err == nil || !strings.Contains(err.Error(), "no routes today") {
		t.Errorf("New = %v", err)
	}
}
