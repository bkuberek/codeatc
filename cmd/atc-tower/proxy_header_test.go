package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/setup"
)

func TestSetupProxyHeaderConfiguration(t *testing.T) {
	setupSandbox(t)
	args := []string{"console", "--access", "proxy-header", "--base-url", "https://console.example.com", "--owner-login", "owner@example.com", "--proxy-identity-header", "X-Authenticated-User", "--proxy-trusted-addresses", "127.0.0.1,::1", "--machine", "alpha"}
	o, err := parseSetup(args, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	host, err := setup.NewHost()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	in := &installer{o: o, host: host, stdout: &out, stderr: io.Discard}
	if err := in.composeEnv(); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{console.EnvAccess: "proxy-header", console.EnvProxyIdentityHeader: "X-Authenticated-User", console.EnvProxyTrustedAddresses: "127.0.0.1,::1"} {
		got, _ := in.env.Get(key)
		if got != want {
			t.Errorf("%s = %q", key, got)
		}
	}
	in.report()
	if strings.Contains(out.String(), "tailscale serve") || !strings.Contains(out.String(), "https://console.example.com") {
		t.Fatal("proxy setup report has wrong address or provider")
	}
	// A rerun reads the managed settings from the saved env file.
	if _, err := in.env.Save(); err != nil {
		t.Fatal(err)
	}
	rerun, err := parseSetup([]string{"console", "--machine", "alpha"}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	next := &installer{o: rerun, host: host, stdout: io.Discard, stderr: io.Discard}
	if err := next.composeEnv(); err != nil {
		t.Fatal(err)
	}
	if next.cfg.Access != "proxy-header" || next.cfg.ProxyTrustedAddresses != "127.0.0.1,::1" {
		t.Fatal("rerun lost proxy settings")
	}
}

func TestProxyProbeSource(t *testing.T) {
	for _, test := range []struct{ listen, peers, want string }{
		{"127.0.0.1:8741", "::1,127.0.0.2", "127.0.0.2"},
		{"[::1]:8741", "127.0.0.2,::1", "::1"},
		{"localhost:8741", "::1,127.0.0.2", "::1"},
	} {
		got := proxyProbeSource(console.Config{Access: "proxy-header", Listen: test.listen, ProxyTrustedAddresses: test.peers})
		if got == nil || got.IP.String() != test.want {
			t.Fatalf("%s with %s: %v", test.listen, test.peers, got)
		}
	}
	if got := proxyProbeSource(console.Config{Access: "local"}); got != nil {
		t.Fatal("local access source must be automatic")
	}
}
