// Copied from RopeShift internal/api/tcp_client.go at a830cb4 (ServerAddress, ErrServerOffLoopback).
// Copied from RopeShift internal/api/tls_client.go at a830cb4 (SecureServerAddress).
// Copied from RopeShift internal/api/joinstring.go at a830cb4 (CheckWorkerURL, as CheckConsoleURL).

package protocol

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// ErrServerOffLoopback refuses an address a daemon would send a credential to over a network no
// one encrypts: an http:// address is a loopback address, because a credential sent over http://
// stays on the machine only on loopback. A console off loopback is reached over https://.
var ErrServerOffLoopback = errors.New("an http:// address is a loopback host (a loopback address, localhost, or a name that ends in .localhost), because a credential sent over http:// stays on the machine only on loopback: a console off loopback is reached over https://")

// LocalhostSuffix ends the names that are loopback by definition (RFC 6761), such as the local provider's
// codeatc.localhost. atcd dials them at 127.0.0.1 itself rather than asking a resolver that may not know them.
const LocalhostSuffix = ".localhost"

// IsLocalhostName says whether a host name ends in .localhost, with a label before it. Case does not matter.
func IsLocalhostName(host string) bool {
	host = strings.ToLower(host)
	return len(host) > len(LocalhostSuffix) && strings.HasSuffix(host, LocalhostSuffix)
}

// IsLoopbackHost says whether a host is a loopback host: a loopback address, localhost, or a name that ends in
// .localhost. Case does not matter.
func IsLoopbackHost(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || IsLocalhostName(host) {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// CheckConsoleURL says whether atcd may reach a console at a URL, and returns it in the one form atcd
// keeps: an https:// URL with its host in lowercase and its port, or an http:// URL of a loopback
// host. Its errors name what is wrong and carry none of the URL.
func CheckConsoleURL(raw string) (string, error) {
	switch {
	case strings.HasPrefix(strings.ToLower(raw), "https://"):
		return SecureServerAddress(raw)
	case strings.HasPrefix(strings.ToLower(raw), "http://"):
		return ServerAddress(raw)
	}
	return "", errors.New("the console URL is an https:// URL, or an http:// URL of a loopback host")
}

// ServerAddress checks a plain-HTTP server address and returns the base URL a client calls: the
// address with the loopback name `localhost` spelled as the address it stands for, a name that ends in
// .localhost kept in lowercase, and a trailing slash taken off. atcd keeps this form, so two spellings of one
// console are one.
func ServerAddress(server string) (string, error) {
	u, err := url.Parse(server)
	if err != nil {
		return "", errors.New("the server address is not a URL")
	}
	switch {
	case u.User != nil:
		return "", errors.New("the server address carries credentials, which an address never does")
	case u.Scheme != "http":
		return "", errors.New("this version reaches a server only over http:// on a loopback host")
	case u.Hostname() == "":
		return "", errors.New("the server address names no host")
	case (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "":
		return "", errors.New("the server address is a host and a port, and nothing after them")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		host = "127.0.0.1"
	}
	if !IsLoopbackHost(host) {
		return "", ErrServerOffLoopback
	}
	port := "80"
	if given := u.Port(); given != "" {
		number, err := strconv.Atoi(given)
		if err != nil || number < 1 || number > 65535 {
			return "", errors.New("the server address has no usable port")
		}
		port = given
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

// SecureServerAddress checks an https server address and returns the base URL a client calls: the
// host in lowercase, with its port, which is 443 when the address names none, and no trailing
// slash. An address that carries credentials, a path, a query, or a fragment is refused.
func SecureServerAddress(server string) (string, error) {
	u, err := url.Parse(server)
	if err != nil {
		return "", errors.New("the server address is not a URL")
	}
	switch {
	case u.User != nil:
		return "", errors.New("the server address carries credentials, which an address never does")
	case u.Scheme != "https":
		return "", errors.New("the server address is an https:// URL")
	case u.Hostname() == "":
		return "", errors.New("the server address names no host")
	case (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "":
		return "", errors.New("the server address is a host and a port, and nothing after them")
	}
	port := "443"
	if given := u.Port(); given != "" {
		number, err := strconv.Atoi(given)
		if err != nil || number < 1 || number > 65535 {
			return "", errors.New("the server address has no usable port")
		}
		port = given
	}
	return "https://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port), nil
}
