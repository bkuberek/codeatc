package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// ccusageTimeout bounds one ccusage run. ccusage reads every transcript of a provider, which takes a while on
// a machine with a long history.
const ccusageTimeout = 10 * time.Minute

// ccusageOutputLimit bounds what atcd reads of ccusage's output.
const ccusageOutputLimit = 64 << 20

// Runner runs a command and returns its standard output. The default runs the process with a minimal
// environment; tests replace it.
type Runner func(ctx context.Context, command string, args ...string) ([]byte, error)

// ExecRunner runs a command without a shell, with a bound on its time and its output.
func ExecRunner(ctx context.Context, command string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ccusageTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	var stdout, stderr limitedWriter
	stdout.limit, stderr.limit = ccusageOutputLimit, 4096
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", command, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	if stdout.over {
		return nil, fmt.Errorf("%s printed more than %d bytes", command, ccusageOutputLimit)
	}
	return stdout.buf.Bytes(), nil
}

type limitedWriter struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.limit {
		w.over = true
		p = p[:max(0, w.limit-w.buf.Len())]
	}
	w.buf.Write(p)
	return len(p), nil
}

func (w *limitedWriter) String() string { return w.buf.String() }

var versionPattern = regexp.MustCompile(`\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?`)

// CcusageVersion asks ccusage for its version.
func CcusageVersion(ctx context.Context, run Runner, command string) (string, error) {
	out, err := run(ctx, command, "--version")
	if err != nil {
		return "", err
	}
	if v := versionPattern.FindString(string(out)); v != "" {
		return v, nil
	}
	return "", errors.New("ccusage printed no version")
}

// Daily runs `ccusage <provider> daily --json`, with the days it is limited to as YYYYMMDD ("" for no limit),
// and returns its rows.
func Daily(ctx context.Context, run Runner, command, provider, since, until string) ([]protocol.UsageDailyRow, error) {
	args := []string{provider, "daily", "--json"}
	if since != "" {
		args = append(args, "--since", since)
	}
	if until != "" {
		args = append(args, "--until", until)
	}
	out, err := run(ctx, command, args...)
	if err != nil {
		return nil, err
	}
	return ParseDaily(provider, out)
}

// ccDaily is the JSON of `ccusage <provider> daily --json`. Unverified against ccusage v20: the field names are
// those of ccusage's documented daily report (Claude: modelBreakdowns, cacheCreationTokens, cacheReadTokens,
// totalCost; Codex: models, cachedInputTokens, reasoningOutputTokens, costUSD), and a name the report does not
// carry simply reads as zero.
type ccDaily struct {
	Daily []ccDay `json:"daily"`
}

type ccDay struct {
	Date string `json:"date"`
	ccTokens
	TotalCost       *float64        `json:"totalCost"`
	CostUSD         *float64        `json:"costUSD"`
	ModelBreakdowns []ccModel       `json:"modelBreakdowns"`
	Models          json.RawMessage `json:"models"`
}

type ccTokens struct {
	InputTokens           int64 `json:"inputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	CacheCreationTokens   int64 `json:"cacheCreationTokens"`
	CacheReadTokens       int64 `json:"cacheReadTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
}

type ccModel struct {
	ModelName string `json:"modelName"`
	ccTokens
	Cost    *float64 `json:"cost"`
	CostUSD *float64 `json:"costUSD"`
}

func (m ccModel) cost() *float64 {
	if m.Cost != nil {
		return m.Cost
	}
	return m.CostUSD
}

// row builds a daily row from counters. For Codex, ccusage's input includes the cached part, so the cached
// tokens are subtracted from the input and reported as cache reads, as for the rollups (metrics.md, "Rollups").
func (t ccTokens) row(provider, day, model string, cost *float64) protocol.UsageDailyRow {
	row := protocol.UsageDailyRow{
		Provider: provider, Day: day, Model: model, InputTokens: t.InputTokens, OutputTokens: t.OutputTokens,
		CacheReadTokens: t.CacheReadTokens, CacheCreationTokens: t.CacheCreationTokens, CostEstimateUSD: cost,
	}
	if provider == protocol.ProviderCodex {
		row.CacheReadTokens = t.CachedInputTokens
		row.CacheCreationTokens = 0
		row.InputTokens = max(t.InputTokens-t.CachedInputTokens, 0)
	}
	return row
}

// dateLayouts are the day formats ccusage prints: ISO, compact, and its table form.
var dateLayouts = []string{time.DateOnly, "20060102", "Jan 2, 2006", "2006/01/02"}

func parseDay(text string) (string, bool) {
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, strings.TrimSpace(text)); err == nil {
			return t.Format(time.DateOnly), true
		}
	}
	return "", false
}

// ParseDaily turns the JSON of `ccusage <provider> daily --json` into daily rows. A day with a per-model
// breakdown in which every model has its own cost becomes one row per model; any other day becomes one row with
// the model "all" and the day's totals, so the day's cost is never dropped or counted twice.
func ParseDaily(provider string, raw []byte) ([]protocol.UsageDailyRow, error) {
	var report ccDaily
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("ccusage daily output is not JSON: %w", err)
	}
	var rows []protocol.UsageDailyRow
	for _, d := range report.Daily {
		day, ok := parseDay(d.Date)
		if !ok {
			return nil, fmt.Errorf("ccusage daily output has a day this reader cannot parse (%q)", d.Date)
		}
		dayCost := d.TotalCost
		if dayCost == nil {
			dayCost = d.CostUSD
		}
		models := d.models()
		if len(models) > 0 && allCosted(models) {
			for _, m := range models {
				rows = append(rows, m.row(provider, day, m.ModelName, m.cost()))
			}
			continue
		}
		rows = append(rows, d.row(provider, day, protocol.BackfillModelAll, dayCost))
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Day != rows[j].Day {
			return rows[i].Day < rows[j].Day
		}
		return rows[i].Model < rows[j].Model
	})
	return mergeRows(rows), nil
}

// models returns the per-model figures of a day: Claude's list, or Codex's object keyed by model name.
func (d ccDay) models() []ccModel {
	if len(d.ModelBreakdowns) > 0 {
		out := make([]ccModel, 0, len(d.ModelBreakdowns))
		for _, m := range d.ModelBreakdowns {
			if m.ModelName != "" {
				out = append(out, m)
			}
		}
		return out
	}
	var byName map[string]ccModel
	if len(d.Models) == 0 || json.Unmarshal(d.Models, &byName) != nil {
		return nil
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ccModel, 0, len(names))
	for _, name := range names {
		m := byName[name]
		m.ModelName = name
		out = append(out, m)
	}
	return out
}

func allCosted(models []ccModel) bool {
	for _, m := range models {
		if m.cost() == nil {
			return false
		}
	}
	return true
}

// mergeRows adds rows that share a day and a model, so a model that ccusage lists twice is one row.
func mergeRows(rows []protocol.UsageDailyRow) []protocol.UsageDailyRow {
	var out []protocol.UsageDailyRow
	for _, row := range rows {
		if n := len(out); n > 0 && out[n-1].Day == row.Day && out[n-1].Model == row.Model && out[n-1].Provider == row.Provider {
			last := &out[n-1]
			last.InputTokens += row.InputTokens
			last.OutputTokens += row.OutputTokens
			last.CacheReadTokens += row.CacheReadTokens
			last.CacheCreationTokens += row.CacheCreationTokens
			if row.CostEstimateUSD != nil {
				sum := *row.CostEstimateUSD
				if last.CostEstimateUSD != nil {
					sum += *last.CostEstimateUSD
				}
				last.CostEstimateUSD = &sum
			}
			continue
		}
		out = append(out, row)
	}
	return out
}
