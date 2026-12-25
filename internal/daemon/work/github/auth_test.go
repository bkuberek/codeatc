package github

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type authTransport func(*http.Request) (*http.Response, error)

func (f authTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func credentialCLI(t *testing.T, body string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(name, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return name
}

type endlessResponse struct {
	read   int
	closed bool
}

func (b *endlessResponse) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	b.read += len(p)
	return len(p), nil
}

func (b *endlessResponse) Close() error { b.closed = true; return nil }

func TestGhCredentialUsesBoundedHTTPTransport(t *testing.T) {
	bin := credentialCLI(t, "printf 'test-placeholder\\n'\n")
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			body := &endlessResponse{}
			calls := 0
			client := &http.Client{Transport: authTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != protocol.GitHubAPIBase+"/graphql" || req.Header.Get("Authorization") != "Bearer test-placeholder" {
					t.Fatal("credential sent outside the fixed API request")
				}
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) > remote.RequestTimeout || time.Until(deadline) <= 0 {
					t.Fatal("request has no bounded deadline")
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://other.example.com/redirect"}}, Body: body}, nil
			})}
			r, err := New("example/repo", protocol.TrackerConfig{}, Env{HTTP: client, GhPath: func() (string, bool) { return bin, true }})
			if err != nil {
				t.Fatal(err)
			}
			_, err = r.Item(t.Context(), "#1")
			var failure *remote.Error
			if !errors.As(err, &failure) || failure.Code != "response_too_large" {
				t.Fatal("oversized response did not fail safely")
			}
			if calls != 1 || body.read != remote.MaxResponseBytes+1 || !body.closed {
				t.Fatalf("response was followed or not cut off: calls=%d bytes=%d closed=%v", calls, body.read, body.closed)
			}
		})
	}
	client := remote.NewHTTPClient()
	defer client.CloseIdleConnections()
	if client.Transport.(*http.Transport).Proxy != nil || client.Jar != nil {
		t.Fatal("default tracker transport uses environment proxies or cookies")
	}
}

func TestGhLookupStripsNetworkAndDebugEnvironment(t *testing.T) {
	r := Reader{env: Env{Environ: []string{"PATH=/usr/bin:/bin", "GH_DEBUG=api", "GH_HOST=other.example.com", "https_proxy=https://proxy.example.com", "HTTP_PROXY=http://proxy.example.com", "ALL_PROXY=http://proxy.example.com", "NO_PROXY=*"}}}
	for _, entry := range r.ghEnviron() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.Contains(strings.ToUpper(key), "PROXY") || key == "GH_DEBUG" {
			t.Fatal("network proxy or debug setting reached credential lookup")
		}
	}
}

func TestGhCredentialOutputOverflowCancelsProcess(t *testing.T) {
	bin := credentialCLI(t, "while :; do printf '%01024d' 0; done\n")
	r := Reader{}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := r.ghToken(ctx, bin)
	var failure *remote.Error
	if !errors.As(err, &failure) || failure.Code != "credential_refused" || ctx.Err() != nil {
		t.Fatal("credential output overflow did not cancel the process before its deadline")
	}
}

func TestGhCredentialLookupHonorsCancellation(t *testing.T) {
	bin := credentialCLI(t, "while :; do :; done\n")
	r := Reader{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := r.ghToken(ctx, bin)
	var failure *remote.Error
	if !errors.As(err, &failure) || failure.Code != "unreachable" {
		t.Fatal("canceled credential lookup did not fail safely")
	}
}
