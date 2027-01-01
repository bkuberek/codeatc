package upstream

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery"
)

var tested = []discovery.TestedVersion{
	{Provider: "claude", Version: "2.1.353", OS: "darwin"},
	{Provider: "claude", Version: "2.1.332", OS: "darwin"},
	{Provider: "claude", Version: "2.1.353", OS: "linux"},
	{Provider: "codex", Version: "0.177.3", OS: "darwin"},
	{Provider: "codex", Version: "0.180.0", OS: "darwin"},
	{Provider: "codex", Version: "0.180.0", OS: "linux"},
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"2.1.358", "2.1.353", 1},
		{"2.1.99", "2.1.353", -1}, // numeric, not text
		{"0.180.0", "0.180", 0},
		{"0.180.0", "0.180.0", 0},
		{"1.0.0", "0.999.9", 1},
	} {
		got := Compare(c.a, c.b)
		if (got > 0) != (c.want > 0) || (got < 0) != (c.want < 0) {
			t.Errorf("Compare(%q, %q) = %d, want sign %d", c.a, c.b, got, c.want)
		}
	}
}

func TestRowsStatus(t *testing.T) {
	cases := []struct {
		provider, latest, os, want string
		listed                     string
	}{
		{"claude", "2.1.358", "darwin", StatusNewer, "2.1.332, 2.1.353"},
		{"claude", "2.1.353", "linux", StatusTested, "2.1.353"},
		{"claude", "2.1.340", "darwin", StatusUntested, "2.1.332, 2.1.353"},
		{"codex", "0.181.0", "linux", StatusNewer, "0.180.0"},
		{"codex", "0.177.3", "linux", StatusUntested, "0.180.0"},
		{"codex", "0.180.0", "darwin", StatusTested, "0.177.3, 0.180.0"},
	}
	for _, c := range cases {
		rows := Rows(map[string]string{c.provider: c.latest}, tested)
		var got *Row
		for i := range rows {
			if rows[i].OS == c.os {
				got = &rows[i]
			}
		}
		if got == nil {
			t.Fatalf("no row for %s on %s", c.provider, c.os)
		}
		if got.Status != c.want || strings.Join(got.Tested, ", ") != c.listed {
			t.Errorf("%s %s on %s: status %q, tested %q; want %q and %q", c.provider, c.latest, c.os, got.Status, strings.Join(got.Tested, ", "), c.want, c.listed)
		}
	}
}

func TestRowsLeaveOutAProviderWithNoLatestVersion(t *testing.T) {
	rows := Rows(map[string]string{"codex": "0.180.0"}, tested)
	for _, r := range rows {
		if r.Provider != "codex" {
			t.Errorf("row for %s without a latest version", r.Provider)
		}
	}
	if len(rows) != len(OSes) {
		t.Errorf("%d rows, want one per OS", len(rows))
	}
}

func TestWriteNamesWhatToCertify(t *testing.T) {
	var out bytes.Buffer
	rows := Rows(map[string]string{"claude": "2.1.358", "codex": "0.180.0"}, tested)
	if err := Write(&out, rows); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"claude", "2.1.358", "newer", "codex", "0.180.0", "tested", "to certify: claude 2.1.358\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "codex 0.180.0\n") {
		t.Errorf("a tested Codex is listed for certification:\n%s", text)
	}

	out.Reset()
	if err := Write(&out, Rows(map[string]string{"claude": "2.1.353", "codex": "0.180.0"}, tested[:0:0])); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "-") || !strings.Contains(out.String(), "to certify: claude 2.1.353, codex 0.180.0") {
		t.Errorf("no fixtures at all:\n%s", out.String())
	}

	out.Reset()
	if err := Write(&out, Rows(map[string]string{"claude": "2.1.353"}, tested[:3])); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "\nnothing newer\n") {
		t.Errorf("all tested:\n%s", out.String())
	}
}

// sources serves a fake npm registry and a fake GitHub releases API.
func sources(t *testing.T, claude, codex string, status int) Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			http.Error(w, "nope", status)
			return
		}
		switch r.URL.Path {
		case "/npm/latest":
			_, _ = w.Write([]byte(claude))
		case "/gh/latest":
			_, _ = w.Write([]byte(codex))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return Client{ClaudeURL: srv.URL + "/npm/latest", CodexURL: srv.URL + "/gh/latest"}
}

func TestLatestReadsBothSources(t *testing.T) {
	c := sources(t, `{"name":"@anthropic-ai/claude-code","version":"2.1.358"}`, `{"tag_name":"rust-v0.180.0","prerelease":false}`, 0)
	for provider, want := range map[string]string{"claude": "2.1.358", "codex": "0.180.0"} {
		got, err := c.Latest(context.Background(), provider)
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", provider, got, err, want)
		}
	}
	if _, err := c.Latest(context.Background(), "gemini"); err == nil {
		t.Error("an unknown provider has a latest version")
	}
}

func TestLatestRefusesWhatIsNotAReleaseVersion(t *testing.T) {
	for _, body := range []string{
		`{"tag_name":"rust-v0.181.0-alpha.1"}`,
		`{"tag_name":"nightly"}`,
		`{"tag_name":""}`,
		`{"version":"0.180.0"}`,
		`not json`,
	} {
		c := sources(t, body, body, 0)
		if got, err := c.Latest(context.Background(), "codex"); err == nil {
			t.Errorf("%s: read %q", body, got)
		}
	}
	if got, err := sources(t, `{"version":"2.1.358-beta.1"}`, "", 0).Latest(context.Background(), "claude"); err == nil {
		t.Errorf("a pre-release npm version was read as %q", got)
	}
}

func TestReportKeepsTheOtherProviderWhenOneSourceFails(t *testing.T) {
	c := sources(t, `{"version":"2.1.358"}`, `{"tag_name":"latest"}`, 0)
	var out bytes.Buffer
	err := Report(context.Background(), c, tested, &out)
	if err == nil || !strings.Contains(err.Error(), "codex: latest version unavailable") {
		t.Fatalf("error %v, want codex named", err)
	}
	if !strings.Contains(out.String(), "to certify: claude 2.1.358") || strings.Contains(out.String(), "codex") {
		t.Errorf("report:\n%s", out.String())
	}

	out.Reset()
	err = Report(context.Background(), sources(t, "", "", http.StatusForbidden), tested, &out)
	if err == nil || !strings.Contains(err.Error(), "403") || out.Len() != 0 {
		t.Errorf("both sources refused: %v, output %q", err, out.String())
	}
}

func TestWriteNeverCertifiesAnOlderUntestedRelease(t *testing.T) {
	var out bytes.Buffer
	rows := Rows(map[string]string{"codex": "0.179.0"}, tested)
	for _, r := range rows {
		if r.Status != StatusUntested {
			t.Fatalf("codex 0.179.0 on %s: status %q, want %q", r.OS, r.Status, StatusUntested)
		}
	}
	if err := Write(&out, rows); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), StatusUntested) {
		t.Errorf("the untested release is not in the table:\n%s", out.String())
	}
	if !strings.HasSuffix(out.String(), "\nnothing newer\n") {
		t.Errorf("an older untested release is a candidate:\n%s", out.String())
	}
}
