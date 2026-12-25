package main

import (
	"net"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/access"
)

// Setup's readiness probe must pass the same peer gate as the proxy. Configuration
// validation has already checked every address; choose one the listener can receive.
func proxyProbeSource(cfg console.Config) *net.TCPAddr {
	if cfg.Access != access.NameProxyHeader {
		return nil
	}
	host, _, _ := net.SplitHostPort(cfg.Listen)
	listener := net.ParseIP(host)
	for _, raw := range strings.Split(cfg.ProxyTrustedAddresses, ",") {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if listener == nil || (listener.To4() != nil) == (ip.To4() != nil) {
			return &net.TCPAddr{IP: ip}
		}
	}
	return nil
}
