// Copied from RopeShift internal/api/server_link.go at a830cb4.
// Copied from RopeShift internal/api/tcp_client.go at a830cb4 (refuseRedirect).
// Copied from RopeShift internal/api/tls_client.go at a830cb4 (NewTLSClient).

package link

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// ServerLink is how atcd reaches the console it joined and decides whether to trust it.
type ServerLink struct {
	// URL is the console URL of the join string: an https:// URL, or an http:// URL of a loopback host.
	URL string
	// CASHA256 is the SHA-256 of the console's certificate authority in hexadecimal. With one, atcd trusts the
	// console's certificate when it chains to that authority and covers the host name of the URL, and the system's
	// roots count for nothing. Production joins carry none: the console's address is a `tailscale serve` name
	// with a publicly trusted certificate, so atcd verifies through Roots, which is nil for the system's roots.
	// Pinning stays for tests that run a console with a self-signed authority.
	CASHA256 string
	// Roots is what a link with no fingerprint verifies through. Nil is the system's roots, and a test gives its own.
	Roots *x509.CertPool
}

// newTransport returns the transport of a link: no proxy from the environment, TLS 1.2 at least, and a name that
// ends in .localhost dialed at 127.0.0.1.
func newTransport(config *tls.Config) *http.Transport {
	return &http.Transport{
		Proxy: nil, TLSClientConfig: config, MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second,
		DialContext: dialLocalhost((&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext),
	}
}

// dialLocalhost dials a name that ends in .localhost at 127.0.0.1, which RFC 6761 makes it, rather than asking a
// resolver that may not know it (worker-protocol.md, "Transport and trust"). The request keeps the name in its Host header,
// which the console's Host check under local access compares. Every other address is dialed as it is.
func dialLocalhost(dial func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, port, err := net.SplitHostPort(addr); err == nil && protocol.IsLocalhostName(host) {
			addr = net.JoinHostPort("127.0.0.1", port)
		}
		return dial(ctx, network, addr)
	}
}

// refuseRedirect stops a call at the first redirect. The credential travels in a header that a
// followed redirect carries to its target, and the console never redirects a call it answers.
func refuseRedirect(*http.Request, []*http.Request) error {
	return errors.New("the console redirected a call, and a call of this client follows none")
}

// newHTTPClient builds the HTTP client of a link and its base URL. It refuses a URL atcd may not reach and a
// fingerprint that does not fit it, with a sentence that repeats neither.
func newHTTPClient(link ServerLink) (*http.Client, string, error) {
	switch {
	case strings.HasPrefix(strings.ToLower(link.URL), "http://"):
		if link.CASHA256 != "" {
			return nil, "", errors.New("a fingerprint pins a certificate authority, and an http:// URL has none")
		}
		base, err := protocol.ServerAddress(link.URL)
		if err != nil {
			return nil, "", err
		}
		return &http.Client{Transport: newTransport(nil), CheckRedirect: refuseRedirect}, base, nil
	case strings.HasPrefix(strings.ToLower(link.URL), "https://"):
		base, err := protocol.SecureServerAddress(link.URL)
		if err != nil {
			return nil, "", err
		}
		config := &tls.Config{RootCAs: link.Roots, MinVersion: tls.VersionTLS12}
		if link.CASHA256 != "" {
			raw, err := hex.DecodeString(link.CASHA256)
			if err != nil || len(raw) != sha256.Size {
				return nil, "", errors.New("the fingerprint is not the SHA-256 of a certificate authority in hexadecimal")
			}
			parsed, err := url.Parse(base)
			if err != nil {
				return nil, "", errors.New("the console address is not a URL")
			}
			config = PinnedTLS(hex.EncodeToString(raw), parsed.Hostname())
		}
		return &http.Client{Transport: newTransport(config), CheckRedirect: refuseRedirect}, base, nil
	}
	return nil, "", errors.New("the console address is an https:// URL, or an http:// URL of a loopback host")
}

// ErrPinRefused says the console's certificate does not chain to the certificate authority atcd pinned: the
// console sent no authority, sent one whose fingerprint is not the pin, or sent a certificate that authority did not
// sign. It names neither the pin nor what the console sent.
var ErrPinRefused = errors.New("the console's certificate does not chain to the certificate authority this machine pinned")

// PinnedTLS is the TLS config of a client that trusts one certificate authority, named by the SHA-256 fingerprint
// of its certificate, and no root of the system's. The console sends its certificate and the authority's, and the
// client finds the certificate in the chain whose fingerprint is the pin, and verifies the console's certificate
// against that one alone, for the host name and the time. The authority's certificate is public, so what proves
// the console is that the pinned authority signed its certificate, and a chain that holds the pinned certificate
// beside another's leaf proves nothing.
func PinnedTLS(fingerprint, host string) *tls.Config {
	want := []byte(strings.ToLower(fingerprint))
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The chain is verified in VerifyConnection, against the pinned certificate alone.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) < 2 {
				return ErrPinRefused
			}
			var pinned *x509.Certificate
			for _, cert := range state.PeerCertificates[1:] {
				sum := sha256.Sum256(cert.Raw)
				if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), want) == 1 {
					pinned = cert
					break
				}
			}
			if pinned == nil {
				return ErrPinRefused
			}
			authority, others := x509.NewCertPool(), x509.NewCertPool()
			authority.AddCert(pinned)
			for _, cert := range state.PeerCertificates[1:] {
				if cert != pinned {
					others.AddCert(cert)
				}
			}
			_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{
				Roots: authority, Intermediates: others, DNSName: host, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})
			var name x509.HostnameError
			var invalid x509.CertificateInvalidError
			switch {
			case err == nil:
				return nil
			case errors.As(err, &name), errors.As(err, &invalid):
				return err
			}
			return ErrPinRefused
		},
	}
}

// TrustFailure says in a sentence why a console was not trusted, when that is why a call to it failed: the pin did
// not hold, the system's roots do not vouch for the certificate, the certificate does not cover the host name atcd
// was given, or it has ended. The sentence names no fingerprint.
func TrustFailure(err error) (string, bool) {
	var name x509.HostnameError
	var invalid x509.CertificateInvalidError
	var unknown x509.UnknownAuthorityError
	var refused *tls.CertificateVerificationError
	switch {
	case errors.Is(err, ErrPinRefused):
		return ErrPinRefused.Error(), true
	case errors.As(err, &name):
		return "the console's certificate does not cover the host name " + name.Host, true
	case errors.As(err, &invalid):
		if invalid.Reason == x509.Expired {
			return "the console's certificate has expired, or is not yet valid", true
		}
		return "the console's certificate is not valid for a server", true
	case errors.As(err, &unknown), errors.As(err, &refused):
		// The verifier of macOS refuses a chain it does not trust with an error of its own text rather than an
		// x509.UnknownAuthorityError, so a verification that failed with no class above is the roots' refusal.
		return "the console's certificate is not trusted by this machine's system roots", true
	}
	return "", false
}
