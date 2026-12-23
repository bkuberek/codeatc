package link_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

const (
	testMachine    = "01JF4MACH1NE00000000000000"
	testCredential = "abcdefghijklmnopqrstuvwxyz0123456789-_ABCDA"
)

// seen is what the fake console saw of one request.
type seen struct {
	Method, Path, Query, Authorization, Epoch, LastEventID string
}

// fakeConsole answers the routes of the worker protocol with whatever a test sets, and keeps what it saw.
// It uses the protocol package's own helpers for bodies and errors, as the real console does.
type fakeConsole struct {
	mu       sync.Mutex
	requests []seen
	handler  *http.ServeMux
}

func (f *fakeConsole) record(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, seen{
		Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Authorization: r.Header.Get("Authorization"),
		Epoch: r.Header.Get(protocol.HeaderEpoch), LastEventID: r.Header.Get("Last-Event-ID"),
	})
}

func (f *fakeConsole) last(t *testing.T) seen {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		t.Fatal("the console saw no request")
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeConsole) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// handle registers a route and records every request that reaches it.
func (f *fakeConsole) handle(pattern string, h http.HandlerFunc) {
	f.handler.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		h(w, r)
	})
}

func newFakeConsole() *fakeConsole { return &fakeConsole{handler: http.NewServeMux()} }

func (f *fakeConsole) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(f.handler)
	t.Cleanup(srv.Close)
	return srv
}

// newClient returns a client of a test server, with the machine's identity.
func newClient(t *testing.T, url string, options ...link.Option) *link.Client {
	t.Helper()
	client, err := link.New(link.ServerLink{URL: url}, options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client.WithIdentity(testMachine, testCredential)
}

// authority is a certificate authority of a test, and the certificate it issues for 127.0.0.1.
type authority struct {
	caDER []byte
	leaf  tls.Certificate
	pool  *x509.CertPool
}

// fingerprint is the SHA-256 of the authority's certificate in lowercase hex, as a join string pins it.
func (a authority) fingerprint() string {
	sum := sha256.Sum256(a.caDER)
	return hex.EncodeToString(sum[:])
}

func newAuthority(t *testing.T, notAfter time.Time) authority {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "atc test authority"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: now.Add(-time.Hour), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return authority{
		caDER: caDER, pool: pool,
		leaf: tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey},
	}
}

// serveTLS serves a handler in TLS with the authority's certificate chain until the test ends.
func (a authority) serveTLS(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{a.leaf}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}
