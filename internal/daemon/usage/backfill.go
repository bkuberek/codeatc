package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// The schedule of metrics.md, "Backfill with ccusage".
const (
	// NightlyHour and NightlyMinute are 03:30, machine-local time.
	NightlyHour = 3
	// NightlyMinute is the minute of that hour.
	NightlyMinute = 30
	// NightlyDays is how many previous days the nightly run covers.
	NightlyDays = 2
	// backfillRetry is the wait after a failed run.
	backfillRetry = 30 * time.Minute
	// backfillStateFile records that the first, full run happened.
	backfillStateFile = "backfill.json"
)

// Poster sends one request of daily rows to the console.
type Poster func(ctx context.Context, req protocol.UsageBackfill) error

// BackfillOptions configure the backfill.
type BackfillOptions struct {
	// Command is the absolute path of ccusage, from atcd's configuration (ATCD_CCUSAGE): a LaunchAgent and a
	// systemd unit have a minimal PATH. Empty turns the scheduled backfill off.
	Command string
	// Post sends rows to the console.
	Post Poster
	// Run runs commands. The default is ExecRunner.
	Run Runner
	// Location is the machine's time zone, the one ccusage cuts its days in. The default is time.Local.
	Location *time.Location
	// StateDir holds backfill.json. The default is the collector's.
	StateDir string
	// Retry overrides the wait after a failure, for tests.
	Retry time.Duration
}

// Request says which days and providers a backfill covers.
type Request struct {
	// Since and Until are YYYYMMDD, "" for no limit.
	Since, Until string
	// Providers defaults to both.
	Providers []string
}

// RunBackfill runs ccusage for each provider and posts the rows, in requests of at most MaxBackfillRows. It
// returns the number of rows it posted. With a nil Post it only reads, and returns the rows it would have posted.
func RunBackfill(ctx context.Context, opts BackfillOptions, req Request) (int, []protocol.UsageDailyRow, error) {
	if opts.Command == "" {
		return 0, nil, errors.New("no ccusage command is configured (ATCD_CCUSAGE is its absolute path)")
	}
	run := opts.Run
	if run == nil {
		run = ExecRunner
	}
	version, err := CcusageVersion(ctx, run, opts.Command)
	if err != nil {
		return 0, nil, fmt.Errorf("ccusage version: %w", err)
	}
	providers := req.Providers
	if len(providers) == 0 {
		providers = []string{protocol.ProviderClaude, protocol.ProviderCodex}
	}
	var rows []protocol.UsageDailyRow
	for _, provider := range providers {
		got, err := Daily(ctx, run, opts.Command, provider, req.Since, req.Until)
		if err != nil {
			return 0, nil, fmt.Errorf("ccusage %s daily: %w", provider, err)
		}
		rows = append(rows, got...)
	}
	if opts.Post == nil {
		return 0, rows, nil
	}
	posted := 0
	for start := 0; start < len(rows); start += protocol.MaxBackfillRows {
		end := min(start+protocol.MaxBackfillRows, len(rows))
		if err := opts.Post(ctx, protocol.UsageBackfill{CcusageVersion: version, Daily: rows[start:end]}); err != nil {
			return posted, rows, fmt.Errorf("post daily usage: %w", err)
		}
		posted += end - start
	}
	return posted, rows, nil
}

// compactDay writes a day as YYYYMMDD, which is how ccusage takes --since and --until.
func compactDay(t time.Time) string { return t.Format("20060102") }

// NightlyRequest is the request of the nightly run at now: the previous two days, which are the two days before
// today in the machine's zone.
func NightlyRequest(now time.Time) Request {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return Request{Since: compactDay(today.AddDate(0, 0, -NightlyDays)), Until: compactDay(today.AddDate(0, 0, -1))}
}

// NextNightly returns the next 03:30 after now in its zone.
func NextNightly(now time.Time) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), NightlyHour, NightlyMinute, 0, 0, now.Location())
	if !next.After(now) {
		next = time.Date(now.Year(), now.Month(), now.Day()+1, NightlyHour, NightlyMinute, 0, 0, now.Location())
	}
	return next
}

type backfillState struct {
	FullDoneAt int64 `json:"full_done_at"`
}

func (c *Collector) backfillStatePath() string {
	dir := c.opts.Backfill.StateDir
	if dir == "" {
		dir = c.opts.StateDir
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, backfillStateFile)
}

func (c *Collector) fullBackfillDone() bool {
	path := c.backfillStatePath()
	if path == "" {
		return true
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	var state backfillState
	return json.Unmarshal(raw, &state) == nil && state.FullDoneAt > 0
}

func (c *Collector) markFullBackfill() {
	path := c.backfillStatePath()
	if path == "" {
		return
	}
	raw, _ := json.Marshal(backfillState{FullDoneAt: c.now().UnixMilli()})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		c.log().Warn("the backfill state could not be saved; the full backfill will run again", "error", err)
	}
}

// runBackfill runs the full backfill once per machine, at enrollment, and then the nightly run at 03:30 for
// the previous two days. A failed run is tried again after half an hour.
func (c *Collector) runBackfill(ctx context.Context) {
	opts := c.opts.Backfill
	if opts.Command == "" || opts.Post == nil {
		return
	}
	loc := opts.Location
	if loc == nil {
		loc = time.Local
	}
	retry := opts.Retry
	if retry <= 0 {
		retry = backfillRetry
	}
	for !c.fullBackfillDone() {
		posted, _, err := RunBackfill(ctx, opts, Request{})
		if err == nil {
			c.markFullBackfill()
			c.log().Info("the ccusage backfill of all history ran", "rows", posted)
			break
		}
		c.log().Warn("the ccusage backfill failed; it will run again", "error", err)
		if !sleep(ctx, retry) {
			return
		}
	}
	for {
		next := NextNightly(c.now().In(loc))
		if !sleep(ctx, next.Sub(c.now())) {
			return
		}
		for {
			posted, _, err := RunBackfill(ctx, opts, NightlyRequest(c.now().In(loc)))
			if err == nil {
				c.log().Info("the nightly ccusage backfill ran", "rows", posted)
				break
			}
			c.log().Warn("the nightly ccusage backfill failed; it will run again", "error", err)
			if !sleep(ctx, retry) {
				return
			}
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	if d < 0 {
		d = 0
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// ConsolePoster returns a Poster that sends to the console this machine joined, with its credential. It loads
// the identity at each call, so a poster built before `atcd join` still works after it.
func ConsolePoster(paths daemon.Paths) Poster {
	return func(ctx context.Context, req protocol.UsageBackfill) error {
		identity, credential, err := paths.LoadIdentity()
		if err != nil {
			return err
		}
		client, err := link.New(link.ServerLink{URL: identity.ConsoleURL, CASHA256: identity.CASHA256})
		if err != nil {
			return err
		}
		defer client.Close()
		_, err = client.WithIdentity(identity.MachineID, credential).UsageBackfill(ctx, req)
		return err
	}
}
