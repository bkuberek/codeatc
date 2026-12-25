package notifications

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var errDestination = errors.New("invalid or forbidden notification destination")
var metadataPrefixes = []netip.Prefix{netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("fd20:ce::254/128"), netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("100.100.100.200/32"), netip.MustParsePrefix("fd00:ec2::254/128"), netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("fec0::/10"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15")}

var tailnetPrefix = netip.MustParsePrefix("100.64.0.0/10")

func privateAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || tailnetPrefix.Contains(ip)
}

func allowedAddress(ip netip.Addr, private bool) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	for _, prefix := range metadataPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	if privateAddress(ip) {
		return private
	}
	return ip.IsGlobalUnicast()
}
func pushHost(host string) bool {
	return strings.HasSuffix(host, ".notify.windows.com") || host == "fcm.googleapis.com" || host == "updates.push.services.mozilla.com" || host == "web.push.apple.com" || strings.HasSuffix(host, ".push.apple.com") || host == "updates-autopush.stage.mozaws.net"
}
func validateURL(raw, provider string, private bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(raw, "\r\n\x00") {
		return nil, errDestination
	}
	if (provider != "email" || u.Scheme != "smtp") && u.Scheme != "https" && (u.Scheme != "http" || !private) {
		return nil, errDestination
	}
	if provider == "email" && (u.Scheme != "smtp" || u.Path != "" || u.RawQuery != "" || u.ForceQuery) {
		return nil, errDestination
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, "%") || host == "metadata.google.internal" || host == "metadata.goog" {
		return nil, errDestination
	}
	port := u.Port()
	if port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return nil, errDestination
		}
	}
	switch provider {
	case "webpush":
		if !pushHost(host) || u.Scheme != "https" || port != "" && port != "443" {
			return nil, errDestination
		}
	case "discord":
		if host != "discord.com" || !strings.HasPrefix(u.Path, "/api/webhooks/") || u.Scheme != "https" || port != "" && port != "443" {
			return nil, errDestination
		}
	case "slack":
		if host != "hooks.slack.com" || !strings.HasPrefix(u.Path, "/services/") || u.Scheme != "https" || port != "" && port != "443" {
			return nil, errDestination
		}
	case "google_chat":
		if host != "chat.googleapis.com" || !strings.HasPrefix(u.Path, "/v1/spaces/") || u.Scheme != "https" || port != "" && port != "443" {
			return nil, errDestination
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil && !allowedAddress(ip, private) {
		return nil, errDestination
	}
	return u, nil
}
func destinationClient(u *url.URL, private bool) *http.Client {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
		if u.Scheme == "smtp" {
			port = "587"
		}
	}
	transport := &http.Transport{Proxy: nil, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 8192, DisableKeepAlives: true}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		h, p, err := net.SplitHostPort(address)
		if err != nil || !strings.EqualFold(h, host) || p != port {
			return nil, errDestination
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errDestination
		}
		for _, ip := range ips {
			if !allowedAddress(ip, private) || (u.Scheme == "http" && !privateAddress(ip)) {
				return nil, errDestination
			}
		}
		dial := net.Dialer{Timeout: 5 * time.Second}
		var conn net.Conn
		for _, ip := range ips {
			conn, err = dial.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, errDestination
	}
	return &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
