package access

import (
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	envProxyIdentityHeader   = "ATC_TOWER_PROXY_IDENTITY_HEADER"
	envProxyTrustedAddresses = "ATC_TOWER_PROXY_TRUSTED_ADDRESSES"
)

type proxyHeader struct {
	owner, header string
	peers         map[netip.Addr]struct{}
}

func newProxyHeader(s Settings) (Provider, Check) {
	var check Check
	require := func(ok bool, name, message string) {
		if !ok {
			check.Problems = append(check.Problems, fmt.Sprintf("%s %s", name, message))
		}
	}
	require(s.OwnerLogin != "" && !strings.Contains(s.OwnerLogin, ","), envOwnerLogin, "must be nonempty and contain no comma for proxy-header access")
	u, err := url.Parse(s.BaseURL)
	require(err == nil && u != nil && u.Scheme == "https" && u.Host != "" && u.User == nil, envBaseURL, "must be an explicit HTTPS URL for proxy-header access")
	require(validIdentityHeader(s.ProxyIdentityHeader), envProxyIdentityHeader, "must be an X- HTTP token other than X-Forwarded-* or X-Real-IP")
	peers := make(map[netip.Addr]struct{})
	for _, raw := range strings.Split(s.ProxyTrustedAddresses, ",") {
		ip, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || ip.Zone() != "" || !ip.Unmap().IsLoopback() {
			require(false, envProxyTrustedAddresses, "must be a nonempty comma-separated list of literal loopback IPs")
			break
		}
		peers[ip.Unmap()] = struct{}{}
	}
	if len(check.Problems) > 0 {
		return nil, check
	}
	return proxyHeader{owner: s.OwnerLogin, header: http.CanonicalHeaderKey(s.ProxyIdentityHeader), peers: peers}, check
}

func validIdentityHeader(name string) bool {
	lower := strings.ToLower(name)
	if !strings.HasPrefix(lower, "x-") || len(name) <= 2 || strings.HasPrefix(lower, "x-forwarded-") || lower == "x-real-ip" {
		return false
	}
	for _, c := range name {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", c) {
			continue
		}
		return false
	}
	return true
}

func (proxyHeader) Name() string { return NameProxyHeader }

func proxyRefusal() error {
	return protocol.NewError(protocol.CodeForbidden, "this console answers its owner only through a trusted authenticating proxy")
}

// Admit uses only the transport peer; forwarding headers are never evidence of trust.
func (p proxyHeader) Admit(r *http.Request) error {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || peer.Addr().Zone() != "" {
		return proxyRefusal()
	}
	if _, ok := p.peers[peer.Addr().Unmap()]; !ok {
		return proxyRefusal()
	}
	return nil
}

func (p proxyHeader) Identity(r *http.Request) (string, error) {
	if err := p.Admit(r); err != nil {
		return "", err
	}
	values := r.Header.Values(p.header)
	if len(values) != 1 || strings.Contains(values[0], ",") || !SameLogin(values[0], p.owner) {
		return "", proxyRefusal()
	}
	return p.owner, nil
}
