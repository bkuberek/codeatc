package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/fixtures/upstream"
)

// `atcd fixtures versions` prints the latest releases next to the tested versions, and exits 1 when a source
// fails (session-discovery.md, "Test fixtures").
func TestFixturesVersionsListsLatestNextToTested(t *testing.T) {
	newest := func(provider string) string {
		best := ""
		for _, v := range discovery.TestedVersions {
			if v.Provider == provider && (best == "" || upstream.Compare(v.Version, best) > 0) {
				best = v.Version
			}
		}
		return best
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/npm":
			_, _ = w.Write([]byte(`{"version":"999.0.1"}`))
		case "/gh":
			_, _ = w.Write([]byte(`{"tag_name":"rust-v` + newest("codex") + `"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := upstreamClient
	upstreamClient = upstream.Client{ClaudeURL: srv.URL + "/npm", CodexURL: srv.URL + "/gh"}
	t.Cleanup(func() { upstreamClient = old })

	var stdout, stderr bytes.Buffer
	if code := runFixtures([]string{"versions"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	out := strings.Join(strings.Fields(stdout.String()), " ")
	for _, want := range []string{"claude 999.0.1 darwin", "claude 999.0.1 linux", "newer", "to certify: claude 999.0.1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "to certify: claude 999.0.1, codex") {
		t.Errorf("a tested Codex is named for certification:\n%s", out)
	}

	upstreamClient = upstream.Client{ClaudeURL: srv.URL + "/none", CodexURL: srv.URL + "/gh"}
	stdout.Reset()
	stderr.Reset()
	if code := runFixtures([]string{"versions"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "claude: latest version unavailable") {
		t.Errorf("a failed source: exit %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "codex") {
		t.Errorf("Codex is missing after Claude failed:\n%s", stdout.String())
	}

	if code := runFixtures([]string{"versions", "extra"}, &stdout, &stderr); code != 2 {
		t.Errorf("an extra argument: exit %d", code)
	}
}
