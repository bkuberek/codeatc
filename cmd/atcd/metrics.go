package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/internal/daemon"
	metrics "github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/toolpath"
)

// The configuration of the metrics part of atcd (metrics.md). atcd has no configuration file; its settings
// are these environment variables, which the service units set.
const (
	// envForwardEndpoint is otlp_forward_endpoint: an external collector (RopeShift's ropeshiftd, for one) for
	// redacted OTLP. Off by default.
	envForwardEndpoint = "ATCD_OTLP_FORWARD_ENDPOINT"
	// envForwardLabels is otlp_forward_labels: 1 adds atcd's labels to the forwarded records. Off by default.
	envForwardLabels = "ATCD_OTLP_FORWARD_LABELS"
	// envForwardPassHeaders lists headers (comma-separated), besides every x-* header, that the forward carries
	// over from the received request.
	envForwardPassHeaders = "ATCD_OTLP_FORWARD_PASS_HEADERS"
	// envForwardRequireHeader restricts the forward to requests that carry this header (RopeShift's lane token
	// is x-ropeshift-telemetry).
	envForwardRequireHeader = "ATCD_OTLP_FORWARD_REQUIRE_HEADER"
	// envCcusage is the absolute path of ccusage, which the backfill runs. Off by default.
	envCcusage = "ATCD_CCUSAGE"
	// envCodexProbe is codex_rate_limit_probe: 1 asks the Codex app-server for the account's limits. Off by default.
	envCodexProbe = "ATCD_CODEX_RATE_LIMIT_PROBE"
)

// newMetrics builds the usage collector of a daemon from the environment. A setting that cannot work is an
// error that names the variable, never its value.
func newMetrics(paths daemon.Paths, getenv func(string) string) (*metrics.Collector, error) {
	if err := validateMetrics(getenv); err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("the home directory: %w", err)
	}
	opts := metrics.Options{Machine: machineName(paths), Home: home, StateDir: paths.Dir}
	if endpoint := getenv(envForwardEndpoint); endpoint != "" {
		opts.ForwardEndpoint = endpoint
	}
	opts.ForwardLabels = getenv(envForwardLabels) == "1"
	opts.ForwardRequireHeader = strings.TrimSpace(getenv(envForwardRequireHeader))
	for _, name := range strings.Split(getenv(envForwardPassHeaders), ",") {
		if name = strings.TrimSpace(name); name != "" {
			opts.ForwardPassHeaders = append(opts.ForwardPassHeaders, name)
		}
	}
	if command := getenv(envCcusage); command != "" {
		opts.Backfill = metrics.BackfillOptions{Command: command, Post: metrics.ConsolePoster(paths)}
	}
	if getenv(envCodexProbe) == "1" {
		prober := daemon.NewProber(home)
		opts.Limits.Probe = metrics.CodexProbeOptions{Enabled: true, Command: func() string {
			path, _ := prober.Lookup("codex")
			return path
		}}
	}
	return metrics.New(opts), nil
}

// machineName is the name that labels the machine's telemetry as host.name: the name the machine joined as,
// or its short host name before it has joined.
func machineName(paths daemon.Paths) string {
	if identity, _, err := paths.LoadIdentity(); err == nil && identity.Name != "" {
		return identity.Name
	}
	host, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	short, _, _ := strings.Cut(host, ".")
	return short
}

// ccusageCommand finds ccusage for `atcd backfill` when the environment does not name it: the mise shims and
// the usual tool directories, then the PATH.
func ccusageCommand(getenv func(string) string) string {
	if command := getenv(envCcusage); command != "" {
		return command
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path, _ := toolpath.Look(daemon.ToolDirs(home), "ccusage")
	return path
}

// validateMetrics checks configuration without reading state or creating a collector.
func validateMetrics(getenv func(string) string) error {
	if endpoint := getenv(envForwardEndpoint); endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("%s is an http or https URL", envForwardEndpoint)
		}
	}
	if command := getenv(envCcusage); command != "" && !filepath.IsAbs(command) {
		return fmt.Errorf("%s is an absolute path: a service has a minimal PATH", envCcusage)
	}
	return nil
}
