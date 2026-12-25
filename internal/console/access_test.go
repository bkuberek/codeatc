package console_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// localBase is the base URL of a console under local access in these tests. httptest listens on a port of its own,
// and ATC_TOWER_LISTEN on port 0 lets the Host check take the base URL as given.
const localBase = "http://codeatc.localhost:5555"

func localHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, map[string]string{
		console.EnvMode: "local", console.EnvListen: "127.0.0.1:0", console.EnvBaseURL: localBase,
	})
}

// asLocal sends a request as the owner's browser does under local access: the base URL's host, its origin, and no
// identity header.
func asLocal(host string) func(*http.Request) {
	return func(r *http.Request) {
		r.Host = host
		r.Header.Del(console.HeaderTailscaleLogin)
		if r.Header.Get("Origin") != "" {
			r.Header.Set("Origin", localBase)
		}
	}
}

// Under local access every route checks the Host before anything else, the daemon's and /healthz included, and the
// owner token alone signs in.
func TestLocalAccessChecksTheHostOfEveryRequest(t *testing.T) {
	h := localHarness(t)
	b := h.browser()
	const host = "codeatc.localhost:5555"

	for _, wrong := range []string{h.srv.Listener.Addr().String(), "localhost:5555", "127.0.0.1:5555", "evil.example.com:5555", "codeatc.localhost:5556"} {
		for _, path := range []string{"/healthz", "/sign-in", "/v1/machines"} {
			got := b.send(http.MethodGet, path, nil, asLocal(wrong))
			if got.StatusCode != http.StatusForbidden || got.code() != protocol.CodeForbidden || !strings.Contains(string(got.Body), "open the console at "+localBase) {
				t.Errorf("GET %s with Host %s = %d %s", path, wrong, got.StatusCode, got.Body)
			}
		}
		if got := b.send(http.MethodPost, "/v1/machines/register", map[string]any{}, asLocal(wrong)); got.StatusCode != http.StatusForbidden {
			t.Errorf("register with Host %s = %d %s", wrong, got.StatusCode, got.Body)
		}
	}
	if got := b.send(http.MethodGet, "/healthz", nil, asLocal("CodeATC.localhost:5555")); got.StatusCode != http.StatusOK {
		t.Errorf("healthz with the base URL's Host = %d %s", got.StatusCode, got.Body)
	}

	// The owner token alone signs in, with no identity header; the cookie is not Secure on http://.
	in := b.send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, asLocal(host))
	if in.StatusCode != http.StatusOK || len(in.Cookies()) != 1 || in.Cookies()[0].Secure || !in.Cookies()[0].HttpOnly ||
		in.Cookies()[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("sign-in = %d %s %+v", in.StatusCode, in.Body, in.Cookies())
	}
	var session console.SessionInfo
	in.json(t, &session)
	if session.Login != ownerLogin {
		t.Errorf("login = %q", session.Login)
	}
	b.cookie = in.Cookies()[0]
	if got := b.send(http.MethodGet, "/v1/session", nil, asLocal(host)); got.StatusCode != http.StatusOK {
		t.Errorf("read the session = %d %s", got.StatusCode, got.Body)
	}
	if got := b.send(http.MethodGet, "/v1/session", nil, asLocal("127.0.0.1:5555")); got.StatusCode != http.StatusForbidden {
		t.Errorf("the cookie on another Host = %d", got.StatusCode)
	}
	// The Origin check compares with the base URL's origin.
	cross := func(r *http.Request) { asLocal(host)(r); r.Header.Set("Origin", "http://127.0.0.1:5555") }
	if got := b.send(http.MethodDelete, "/v1/session", nil, cross); got.StatusCode != http.StatusForbidden {
		t.Errorf("sign-out from another origin = %d", got.StatusCode)
	}
	if got := b.send(http.MethodDelete, "/v1/session", nil, asLocal(host)); got.StatusCode != http.StatusNoContent {
		t.Errorf("sign-out = %d %s", got.StatusCode, got.Body)
	}
}

// A wrong owner token is answered after a delay; the right one never waits, whatever came before; and while 16
// wrong ones wait, the next is answered 429 at once.
func TestTheSignInDelay(t *testing.T) {
	const delay = 400 * time.Millisecond
	entered := make(chan time.Duration, 32)
	release := make(chan struct{})
	h := newHarness(t, console.WithSignInDelays(delay, delay), console.WithSignInWait(func(ctx context.Context, duration time.Duration) error {
		entered <- duration
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}))
	t.Cleanup(func() { close(release) })
	b := h.browser()
	waitEntered := func() {
		t.Helper()
		select {
		case got := <-entered:
			if got != delay {
				t.Errorf("delay=%v want=%v", got, delay)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the wrong-token request never entered its delay")
		}
	}
	first := make(chan reply, 1)
	go func() { first <- b.post("/v1/session", map[string]string{"token": "wrong"}) }()
	waitEntered()
	select {
	case <-first:
		t.Fatal("wrong token answered before its delay completed")
	default:
	}
	release <- struct{}{}
	if got := <-first; got.StatusCode != http.StatusUnauthorized || got.code() != protocol.CodeBadCredential {
		t.Fatalf("wrong token = %d %s", got.StatusCode, got.Body)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if got := b.post("/v1/session", map[string]string{"token": "wrong"}); got.StatusCode != http.StatusUnauthorized {
				t.Errorf("waiting wrong token = %d %s", got.StatusCode, got.Body)
			}
		})
	}
	for range 16 {
		waitEntered()
	}
	refused := b.post("/v1/session", map[string]string{"token": "wrong"})
	if refused.StatusCode != http.StatusTooManyRequests || refused.code() != protocol.CodeTooManyAttempts || refused.Header.Get("Retry-After") != "1" {
		t.Errorf("17th request = %d %s", refused.StatusCode, refused.Body)
	}
	right := b.post("/v1/session", map[string]string{"token": ownerToken})
	if right.StatusCode != http.StatusOK {
		t.Errorf("right token while 16 wait = %d %s", right.StatusCode, right.Body)
	}
	// Both responses arrived while every admitted wrong-token delay remains held.
	for range 16 {
		release <- struct{}{}
	}
	wg.Wait()
	if strings.Contains(h.log.String(), "wrong") && strings.Contains(h.log.String(), `"token"`) {
		t.Error("the log holds a token")
	}
}
