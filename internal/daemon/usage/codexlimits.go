package usage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The Codex rollout readings (rate_limits of the newest token_count event) are read by session discovery, which
// tails the rollouts. This file is the other source, `account/rateLimits/read` of the app-server, for the time
// when no Codex session has run recently (metrics.md, "Codex rollout readings"). It is off unless the
// configuration says so.

// CodexProbeEvery is the least time between two probes.
const CodexProbeEvery = 10 * time.Minute

// codexProbeTimeout bounds one probe: starting the proxy, the handshake and the read.
const codexProbeTimeout = 15 * time.Second

// CodexProbeOptions configure the probe.
type CodexProbeOptions struct {
	// Enabled is codex_rate_limit_probe: ATCD_CODEX_RATE_LIMIT_PROBE=1.
	Enabled bool
	// Command returns the path of the Codex CLI, or "" when there is none.
	Command func() string
	// Every overrides CodexProbeEvery.
	Every time.Duration
	// Call replaces the call to the app-server, for tests. It returns the `result` of the response.
	Call func(ctx context.Context) ([]byte, error)
}

// codexProbe runs the probe at most once per interval.
type codexProbe struct {
	opts CodexProbeOptions
	c    *Collector
	last time.Time
}

func newCodexProbe(opts CodexProbeOptions, c *Collector) *codexProbe {
	if opts.Every <= 0 {
		opts.Every = CodexProbeEvery
	}
	return &codexProbe{opts: opts, c: c}
}

// maybe probes when the interval has passed. A failure is logged at debug level, because it is the normal answer
// of a machine whose Codex daemon does not run, and is tried again after the interval.
func (p *codexProbe) maybe(ctx context.Context) {
	if !p.opts.Enabled {
		return
	}
	now := p.c.now()
	if !p.last.IsZero() && now.Sub(p.last) < p.opts.Every {
		return
	}
	p.last = now
	call := p.opts.Call
	if call == nil {
		command := ""
		if p.opts.Command != nil {
			command = p.opts.Command()
		}
		if command == "" {
			p.c.log().Debug("the Codex rate limit probe has no codex command to run")
			return
		}
		env, err := p.c.opts.Env()
		if err != nil {
			p.c.log().Debug("the Codex rate limit probe waits for the env file")
			return
		}
		call = func(ctx context.Context) ([]byte, error) { return callAppServer(ctx, command, env) }
	}
	ctx, cancel := context.WithTimeout(ctx, codexProbeTimeout)
	defer cancel()
	raw, err := call(ctx)
	if err != nil {
		p.c.log().Debug("the Codex rate limit probe failed", "error", err)
		return
	}
	windows, err := ParseCodexRateLimits(raw)
	if err != nil {
		p.c.log().Warn("the Codex rate limit answer is not what atcd reads", "error", err)
		return
	}
	readings := make([]Reading, 0, len(windows))
	for _, w := range windows {
		readings = append(readings, Reading{Window: w, ObservedAt: now.UnixMilli()})
	}
	p.c.emitWindows(ctx, p.c.limits.due(readings, now))
}

// codexRateLimitsResult is the `result` of account/rateLimits/read: GetAccountRateLimitsResponse of the
// app-server's schema (`codex app-server generate-json-schema`, 0.177.3). Only the default bucket is read.
type codexRateLimitsResult struct {
	RateLimits struct {
		PlanType  string           `json:"planType"`
		Primary   *codexRateWindow `json:"primary"`
		Secondary *codexRateWindow `json:"secondary"`
	} `json:"rateLimits"`
}

type codexRateWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins *int64  `json:"windowDurationMins"`
	ResetsAt           *int64  `json:"resetsAt"`
}

// ParseCodexRateLimits reads the answer of account/rateLimits/read into window readings: each non-null window
// that names its duration, named by that duration. resetsAt is epoch seconds. The source is codex_token_count,
// which the console accepts for every reading of the Codex family.
func ParseCodexRateLimits(raw []byte) ([]protocol.UsageWindow, error) {
	var result codexRateLimitsResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("account/rateLimits/read result: %w", err)
	}
	var out []protocol.UsageWindow
	for _, w := range []*codexRateWindow{result.RateLimits.Primary, result.RateLimits.Secondary} {
		if w == nil || w.WindowDurationMins == nil || *w.WindowDurationMins <= 0 {
			continue
		}
		minutes := int(*w.WindowDurationMins)
		window := protocol.UsageWindow{
			Provider: protocol.ProviderCodex, WindowName: protocol.WindowNameFor(minutes), UsedPct: w.UsedPercent,
			WindowMinutes: minutes, PlanType: result.RateLimits.PlanType, Source: protocol.WindowSourceCodex,
		}
		if w.ResetsAt != nil {
			window.ResetsAt = secondsToMillis(float64(*w.ResetsAt))
		}
		if err := window.Validate(); err != nil {
			continue
		}
		out = append(out, window)
	}
	return out, nil
}

// callAppServer asks the running Codex app-server for the account's rate limits through
// `codex app-server proxy`, which relays standard input and output to its control socket. It sends the
// handshake (initialize and initialized) and the read, one JSON object per line, and returns the result of the
// read. Unverified: that the proxy relays JSON lines and not a framed protocol, and that the daemon
// answers without further setup; a failure is the probe's normal outcome and is tried again later.
func callAppServer(ctx context.Context, command string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, command, "app-server", "proxy")
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex app-server proxy: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	return exchange(ctx, stdin, stdout)
}

// exchange speaks the handshake and the read over one pair of streams. It is separate from the process so a test
// runs it over a pipe.
func exchange(ctx context.Context, w io.Writer, r io.Reader) ([]byte, error) {
	type answer struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	// The reader starts first, so a server that answers while it is still being written to is never stuck.
	found := make(chan answer, 1)
	failed := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for scanner.Scan() {
			var a answer
			if json.Unmarshal(scanner.Bytes(), &a) == nil && a.ID == 2 {
				found <- a
				return
			}
		}
		if err := scanner.Err(); err != nil {
			failed <- err
			return
		}
		failed <- errors.New("the app-server closed without answering")
	}()
	requests := []map[string]any{
		{"id": 1, "method": "initialize", "params": map[string]any{"clientInfo": map[string]any{"name": "atcd", "version": "1"}}},
		{"method": "initialized"},
		{"id": 2, "method": "account/rateLimits/read"},
	}
	writeErr := make(chan error, 1)
	go func() {
		for _, request := range requests {
			line, err := json.Marshal(request)
			if err == nil {
				_, err = w.Write(append(line, '\n'))
			}
			if err != nil {
				writeErr <- fmt.Errorf("write to the app-server: %w", err)
				return
			}
		}
	}()
	select {
	case a := <-found:
		if a.Error != nil {
			return nil, fmt.Errorf("the app-server refused the read: %s", a.Error.Message)
		}
		return a.Result, nil
	case err := <-failed:
		return nil, err
	case err := <-writeErr:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ensureDir creates a directory with mode 0700 and makes one that exists private.
func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}
