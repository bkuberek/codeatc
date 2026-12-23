package link_test

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// healthy answers a heartbeat so a test can tell a trusted console from a refused one.
func healthy(t *testing.T) http.Handler {
	t.Helper()
	console := newFakeConsole()
	console.handle(protocol.PatternHeartbeat, func(w http.ResponseWriter, _ *http.Request) { reply(t, w, "heartbeat_response.json") })
	return console.handler
}

func heartbeat(t *testing.T, client *link.Client) error {
	t.Helper()
	var beat protocol.HeartbeatRequest
	load(t, "heartbeat_request.json", &beat)
	_, err := client.Heartbeat(t.Context(), beat)
	return err
}

func linkTo(t *testing.T, server ServerAddr, config link.ServerLink) *link.Client {
	t.Helper()
	config.URL = server.URL
	client, err := link.New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client.WithIdentity(testMachine, testCredential)
}

// ServerAddr is the part of an httptest server a test needs.
type ServerAddr struct{ URL string }

// A console that is its own authority is trusted when it chains to the pinned authority, and only then.
func TestAPinnedAuthorityIsTheOnlyTrust(t *testing.T) {
	good := newAuthority(t, time.Now().Add(time.Hour))
	other := newAuthority(t, time.Now().Add(time.Hour))
	server := good.serveTLS(t, healthy(t))

	if err := heartbeat(t, linkTo(t, ServerAddr{server.URL}, link.ServerLink{CASHA256: good.fingerprint()})); err != nil {
		t.Errorf("the pinned authority is refused: %v", err)
	}
	// An upper-case fingerprint names the same authority.
	if err := heartbeat(t, linkTo(t, ServerAddr{server.URL}, link.ServerLink{CASHA256: strings.ToUpper(good.fingerprint())})); err != nil {
		t.Errorf("an upper-case pin is refused: %v", err)
	}

	err := heartbeat(t, linkTo(t, ServerAddr{server.URL}, link.ServerLink{CASHA256: other.fingerprint()}))
	if err == nil {
		t.Fatal("a console that does not chain to the pinned authority was trusted")
	}
	if sentence, ok := link.TrustFailure(err); !ok || !strings.Contains(sentence, "pinned") {
		t.Errorf("trust failure %q, %v for %v", sentence, ok, err)
	}
	if strings.Contains(err.Error(), other.fingerprint()) || strings.Contains(err.Error(), good.fingerprint()) {
		t.Errorf("the failure names a fingerprint: %v", err)
	}
	if link.Classify(err).Action != link.ActionRetry {
		t.Errorf("a trust failure is a failed call: %+v", link.Classify(err))
	}
}

// Pinning means no root of the system counts, even when the system's roots would have vouched.
func TestAPinIgnoresRoots(t *testing.T) {
	served := newAuthority(t, time.Now().Add(time.Hour))
	server := served.serveTLS(t, healthy(t))
	other := newAuthority(t, time.Now().Add(time.Hour))
	client := linkTo(t, ServerAddr{server.URL}, link.ServerLink{CASHA256: other.fingerprint(), Roots: served.pool})
	if err := heartbeat(t, client); err == nil {
		t.Error("the roots vouched for a console the pin refused")
	}
}

func TestAnExpiredCertificateUnderAPinIsRefused(t *testing.T) {
	expired := newAuthority(t, time.Now().Add(-time.Minute))
	server := expired.serveTLS(t, healthy(t))
	err := heartbeat(t, linkTo(t, ServerAddr{server.URL}, link.ServerLink{CASHA256: expired.fingerprint()}))
	sentence, ok := link.TrustFailure(err)
	if !ok || !strings.Contains(sentence, "expired") {
		t.Errorf("expired certificate: %q, %v for %v", sentence, ok, err)
	}
}

// Without a pin (the production case) atcd verifies through roots: the test's own, or the system's.
func TestWithoutAPinTheRootsDecide(t *testing.T) {
	served := newAuthority(t, time.Now().Add(time.Hour))
	server := served.serveTLS(t, healthy(t))
	if err := heartbeat(t, linkTo(t, ServerAddr{server.URL}, link.ServerLink{Roots: served.pool})); err != nil {
		t.Errorf("a console under the given roots is refused: %v", err)
	}
	err := heartbeat(t, linkTo(t, ServerAddr{server.URL}, link.ServerLink{}))
	if err == nil {
		t.Fatal("a console under no known authority was trusted through the system's roots")
	}
	if sentence, ok := link.TrustFailure(err); !ok || !strings.Contains(sentence, "system roots") {
		t.Errorf("trust failure %q, %v for %v", sentence, ok, err)
	}
}

// The link requires TLS 1.2 or later.
func TestTheLinkRefusesOldTLS(t *testing.T) {
	served := newAuthority(t, time.Now().Add(time.Hour))
	legacy := tls.Config{Certificates: []tls.Certificate{served.leaf}, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &legacy)
	if err != nil {
		t.Skipf("this Go cannot serve TLS 1.1: %v", err)
	}
	defer listener.Close()
	go func() { _ = (&http.Server{Handler: healthy(t), ReadHeaderTimeout: time.Second}).Serve(listener) }()
	client := linkTo(t, ServerAddr{"https://" + listener.Addr().String()}, link.ServerLink{Roots: served.pool})
	if err := heartbeat(t, client); err == nil {
		t.Error("a TLS 1.1 console was trusted")
	}
}

func TestPinnedTLSNeedsTheAuthorityInTheChain(t *testing.T) {
	served := newAuthority(t, time.Now().Add(time.Hour))
	// A server that sends only its leaf gives the client nothing to match the pin against.
	leafOnly := served.leaf
	leafOnly.Certificate = leafOnly.Certificate[:1]
	srv := newTLSServerWith(t, leafOnly, healthy(t))
	err := heartbeat(t, linkTo(t, ServerAddr{srv}, link.ServerLink{CASHA256: served.fingerprint()}))
	if !errors.Is(err, link.ErrPinRefused) {
		t.Errorf("a chain without the pinned authority: %v", err)
	}
}

func newTLSServerWith(t *testing.T, cert tls.Certificate, handler http.Handler) string {
	t.Helper()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return "https://" + listener.Addr().String()
}

func TestTrustFailureIsSilentAboutOtherErrors(t *testing.T) {
	if sentence, ok := link.TrustFailure(errors.New("connection refused")); ok {
		t.Errorf("an unrelated error reads as a trust failure: %q", sentence)
	}
	if sentence, ok := link.TrustFailure(x509.HostnameError{Host: "alpha.example.ts.net"}); !ok || !strings.Contains(sentence, "alpha.example.ts.net") {
		t.Errorf("hostname failure: %q, %v", sentence, ok)
	}
}

// A console at a name that ends in .localhost is dialed at 127.0.0.1, with no resolver asked, and the request keeps
// the name in its Host header, which the local provider's Host check compares.
func TestALocalhostNameIsDialedAtLoopbackAndKeptInHost(t *testing.T) {
	inner := healthy(t)
	hosts := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hosts <- r.Host:
		default:
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	url := "http://lab-test-nowhere.localhost:" + port
	if err := heartbeat(t, linkTo(t, ServerAddr{url}, link.ServerLink{})); err != nil {
		t.Fatalf("heartbeat to %s: %v", url, err)
	}
	if got := <-hosts; got != "lab-test-nowhere.localhost:"+port {
		t.Errorf("Host = %q, want the .localhost name", got)
	}
}
