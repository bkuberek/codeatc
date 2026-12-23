package usage

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// snippet returns the fenced block that follows the marker `<!-- snippet:<name> -->` in metrics.md.
func snippet(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/specs/metrics.md")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile("(?s)<!-- snippet:" + regexp.QuoteMeta(name) + " -->\n```[a-z]*\n(.*?)\n```")
	m := re.FindSubmatch(raw)
	if m == nil {
		t.Fatalf("metrics.md has no snippet %q", name)
	}
	return string(m[1])
}

// TestSpecSnippets checks the copy-ready settings of metrics.md against what the receiver and the collector
// are built on.
func TestSpecSnippets(t *testing.T) {
	t.Run("claude env", func(t *testing.T) {
		var settings struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(snippet(t, "claude-env")), &settings); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"CLAUDE_CODE_ENABLE_TELEMETRY": "1", "OTEL_METRICS_EXPORTER": "otlp", "OTEL_LOGS_EXPORTER": "otlp",
			"OTEL_EXPORTER_OTLP_PROTOCOL": "http/json", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://" + otel.DefaultAddr,
			"OTEL_METRIC_EXPORT_INTERVAL": "10000",
		}
		for k, v := range want {
			if settings.Env[k] != v {
				t.Errorf("%s = %q, want %q", k, settings.Env[k], v)
			}
		}
		for _, name := range contentVariables {
			if _, set := settings.Env[name]; set {
				t.Errorf("the settings set %s, which must stay unset", name)
			}
		}
		if _, set := settings.Env["OTEL_METRICS_INCLUDE_SESSION_ID"]; set {
			t.Error("OTEL_METRICS_INCLUDE_SESSION_ID must stay at its default")
		}
	})
	t.Run("codex otel", func(t *testing.T) {
		text := snippet(t, "codex-otel")
		for _, line := range []string{
			"[otel]", "log_user_prompt = false",
			`exporter = { otlp-http = { endpoint = "http://` + otel.DefaultAddr + `/v1/logs", protocol = "json" } }`,
			`metrics_exporter = { otlp-http = { endpoint = "http://` + otel.DefaultAddr + `/v1/metrics", protocol = "json" } }`,
			`trace_exporter = "none"`,
		} {
			if !strings.Contains(text, line) {
				t.Errorf("the Codex settings lack %q", line)
			}
		}
	})
	t.Run("status line step", func(t *testing.T) {
		if _, err := exec.LookPath("jq"); err != nil {
			t.Skip("jq is not installed")
		}
		home := t.TempDir()
		limits := filepath.Join(home, ".local", "state", "atcd", "claude-limits")
		if err := os.MkdirAll(limits, 0o700); err != nil {
			t.Fatal(err)
		}
		const sid = "6f0c2c1e-0000-4000-8000-0000000000bb"
		reset := time.Now().Add(3 * time.Hour).Unix()
		input := `{"session_id":"` + sid + `","cwd":"/home/user/repo","model":{"id":"claude-opus-5-5"},"rate_limits":{"five_hour":{"used_percentage":41.5,"resets_at":` +
			itoa(reset) + `},"seven_day":{"used_percentage":12,"resets_at":` + itoa(reset+86400) + `}},"cost":{"total_cost_usd":3.21},"context_window":{"used_percentage":23}}`
		run := func(in string) {
			t.Helper()
			cmd := exec.Command("bash", "-c", snippet(t, "statusline-step"))
			cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "input=" + in}
			if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
				t.Fatalf("the step failed or printed: %v %q", err, out)
			}
		}
		run(input)
		run(`{"session_id":"../evil"}`)
		run(`not json`)
		entries, err := os.ReadDir(limits)
		if err != nil || len(entries) != 1 || entries[0].Name() != sid+".json" {
			t.Fatalf("directory = %v, %v: only the one file, and no temporary file, may be left", entries, err)
		}
		info, _ := entries[0].Info()
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v", info.Mode().Perm())
		}
		scan, err := ScanDropDir(limits, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		got := windowsByName(scan)
		if got["five_hour"].Window.UsedPct != 41.5 || got["five_hour"].Window.ResetsAt != reset*1000 || got["weekly"].Window.UsedPct != 12 || scan.Costs[sid].USD != 3.21 {
			t.Errorf("the reader found %+v, costs %+v", scan.Windows, scan.Costs)
		}
		for _, w := range scan.Windows {
			if err := w.Window.Validate(); err != nil {
				t.Errorf("%s: %v", w.Window.WindowName, err)
			}
			if w.Window.Source != protocol.WindowSourceStatusline {
				t.Errorf("source = %q", w.Window.Source)
			}
		}
		// A machine without atcd has no directory, and the step then writes nothing.
		bare := t.TempDir()
		cmd := exec.Command("bash", "-c", snippet(t, "statusline-step"))
		cmd.Env = []string{"HOME=" + bare, "PATH=" + os.Getenv("PATH"), "input=" + input}
		if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
			t.Fatalf("%v %q", err, out)
		}
		if entries, _ := os.ReadDir(bare); len(entries) != 0 {
			t.Errorf("the step created %v on a machine without atcd", entries)
		}
	})
}

func itoa(n int64) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}
