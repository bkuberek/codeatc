package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func rowKey(r protocol.UsageDailyRow) string { return r.Provider + "/" + r.Day + "/" + r.Model }

func TestClaudeDailyReportBecomesRowsPerModelWhenEveryModelHasACost(t *testing.T) {
	rows, err := ParseDaily("claude", fixture(t, "ccusage-claude-daily.json"))
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]protocol.UsageDailyRow{}
	for _, r := range rows {
		if err := r.Validate(); err != nil {
			t.Errorf("%s: %v", rowKey(r), err)
		}
		byKey[rowKey(r)] = r
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %d: %+v", len(rows), rows)
	}
	opus := byKey["claude/2026-12-12/claude-opus-5-5"]
	if opus.InputTokens != 4000 || opus.OutputTokens != 38000 || opus.CacheCreationTokens != 100000 || opus.CacheReadTokens != 2000000 ||
		opus.CostEstimateUSD == nil || *opus.CostEstimateUSD != 9.1 {
		t.Errorf("opus = %+v", opus)
	}
	// A day whose breakdown has no per-model cost is one row for the whole day, so its cost is not lost.
	day13 := byKey["claude/2026-12-13/all"]
	if day13.InputTokens != 100 || day13.CostEstimateUSD == nil || *day13.CostEstimateUSD != 0.5 {
		t.Errorf("2026-12-13 = %+v", day13)
	}
	// A day with no per-model breakdown at all is "all" as well.
	if day14 := byKey["claude/2026-12-14/all"]; day14.OutputTokens != 8 {
		t.Errorf("2026-12-14 = %+v", day14)
	}
}

func TestCodexDailyReportSubtractsTheCachedInput(t *testing.T) {
	rows, err := ParseDaily("codex", fixture(t, "ccusage-codex-daily.json"))
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]protocol.UsageDailyRow{}
	for _, r := range rows {
		byKey[rowKey(r)] = r
	}
	// Per-model figures have no cost in this report, so the day is one row.
	day12 := byKey["codex/2026-12-12/all"]
	if len(rows) != 2 || day12.InputTokens != 200000 || day12.CacheReadTokens != 700000 || day12.OutputTokens != 30000 ||
		day12.CacheCreationTokens != 0 || day12.CostEstimateUSD == nil || *day12.CostEstimateUSD != 2.4 {
		t.Errorf("rows = %+v", rows)
	}
	if day13 := byKey["codex/2026-12-13/all"]; day13.InputTokens != 600 || day13.CacheReadTokens != 400 {
		t.Errorf("2026-12-13 = %+v", day13)
	}
}

func TestDailyDatesMayBeInTheFormsCcusagePrints(t *testing.T) {
	for in, want := range map[string]string{"2026-12-13": "2026-12-13", "20261213": "2026-12-13", "Dec 13, 2026": "2026-12-13", "2026/12/13": "2026-12-13"} {
		rows, err := ParseDaily("claude", []byte(fmt.Sprintf(`{"daily":[{"date":%q,"inputTokens":1}]}`, in)))
		if err != nil || len(rows) != 1 || rows[0].Day != want {
			t.Errorf("%q: rows = %+v, err = %v", in, rows, err)
		}
	}
	if _, err := ParseDaily("claude", []byte(`{"daily":[{"date":"yesterday"}]}`)); err == nil {
		t.Error("an unreadable date parsed")
	}
	if _, err := ParseDaily("claude", []byte(`nope`)); err == nil {
		t.Error("garbage parsed")
	}
	if rows, err := ParseDaily("claude", []byte(`{"daily":[]}`)); err != nil || len(rows) != 0 {
		t.Errorf("an empty report: %+v, %v", rows, err)
	}
}

// fakeCcusage answers the commands of the backfill from fixtures and records them.
type fakeCcusage struct {
	mu    sync.Mutex
	calls []string
	t     *testing.T
	fail  error
}

func (f *fakeCcusage) run(_ context.Context, command string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, command+" "+strings.Join(args, " "))
	if f.fail != nil {
		return nil, f.fail
	}
	switch {
	case len(args) == 1 && args[0] == "--version":
		return []byte("ccusage 20.1.2\n"), nil
	case len(args) >= 3 && args[0] == "claude" && args[1] == "daily":
		return fixture(f.t, "ccusage-claude-daily.json"), nil
	case len(args) >= 3 && args[0] == "codex" && args[1] == "daily":
		return fixture(f.t, "ccusage-codex-daily.json"), nil
	}
	return nil, fmt.Errorf("unexpected command %v", args)
}

func TestTheBackfillRunsBothProvidersAndPostsTheRows(t *testing.T) {
	f := &fakeCcusage{t: t}
	var posted []protocol.UsageBackfill
	opts := BackfillOptions{
		Command: "/opt/mise/bin/ccusage", Run: f.run,
		Post: func(_ context.Context, req protocol.UsageBackfill) error {
			if err := req.Validate(); err != nil {
				t.Errorf("the console would refuse the request: %v", err)
			}
			posted = append(posted, req)
			return nil
		},
	}
	n, rows, err := RunBackfill(context.Background(), opts, Request{Since: "20261211", Until: "20261213"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 6 || len(rows) != 6 || len(posted) != 1 || posted[0].CcusageVersion != "20.1.2" {
		t.Fatalf("posted %d rows in %d requests, version %v", n, len(posted), posted)
	}
	want := []string{
		"/opt/mise/bin/ccusage --version",
		"/opt/mise/bin/ccusage claude daily --json --since 20261211 --until 20261213",
		"/opt/mise/bin/ccusage codex daily --json --since 20261211 --until 20261213",
	}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Errorf("commands = %v", f.calls)
	}
	// A full backfill passes no days.
	f.calls = nil
	if _, _, err := RunBackfill(context.Background(), opts, Request{Providers: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if f.calls[1] != "/opt/mise/bin/ccusage claude daily --json" {
		t.Errorf("commands = %v", f.calls)
	}
}

func TestADryRunPostsNothing(t *testing.T) {
	f := &fakeCcusage{t: t}
	n, rows, err := RunBackfill(context.Background(), BackfillOptions{Command: "/x/ccusage", Run: f.run}, Request{})
	if err != nil || n != 0 || len(rows) != 6 {
		t.Errorf("posted %d, rows %d, err %v", n, len(rows), err)
	}
}

func TestTheBackfillPostsInRequestsOfAtMostOneThousandRows(t *testing.T) {
	var days []string
	for i := 0; i < 2300; i++ {
		days = append(days, fmt.Sprintf(`{"date":%q,"inputTokens":1}`, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(time.DateOnly)))
	}
	big := []byte(`{"daily":[` + strings.Join(days, ",") + `]}`)
	run := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "--version" {
			return []byte("20.0.0"), nil
		}
		return big, nil
	}
	var sizes []int
	opts := BackfillOptions{Command: "/x/ccusage", Run: run, Post: func(_ context.Context, req protocol.UsageBackfill) error {
		sizes = append(sizes, len(req.Daily))
		return nil
	}}
	n, _, err := RunBackfill(context.Background(), opts, Request{Providers: []string{"claude"}})
	if err != nil || n != 2300 || fmt.Sprint(sizes) != "[1000 1000 300]" {
		t.Errorf("posted %d in %v, err %v", n, sizes, err)
	}
}

func TestTheBackfillFailsCleanly(t *testing.T) {
	if _, _, err := RunBackfill(context.Background(), BackfillOptions{}, Request{}); err == nil || !strings.Contains(err.Error(), "ATCD_CCUSAGE") {
		t.Errorf("no command: %v", err)
	}
	f := &fakeCcusage{t: t, fail: errors.New("exec: not found")}
	if _, _, err := RunBackfill(context.Background(), BackfillOptions{Command: "/x/ccusage", Run: f.run}, Request{}); err == nil {
		t.Error("a missing ccusage succeeded")
	}
	g := &fakeCcusage{t: t}
	opts := BackfillOptions{Command: "/x/ccusage", Run: g.run, Post: func(context.Context, protocol.UsageBackfill) error { return errors.New("console down") }}
	if n, _, err := RunBackfill(context.Background(), opts, Request{}); err == nil || n != 0 || !strings.Contains(err.Error(), "console down") {
		t.Errorf("a refused post: n = %d, err = %v", n, err)
	}
}

func TestTheNightlyRunCoversThePreviousTwoDaysAt0330(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("no tzdata")
	}
	now := time.Date(2026, 12, 13, 3, 31, 0, 0, paris)
	if got := NextNightly(now); !got.Equal(time.Date(2026, 12, 14, 3, 30, 0, 0, paris)) {
		t.Errorf("next after 03:31 = %v", got)
	}
	if got := NextNightly(time.Date(2026, 12, 13, 1, 0, 0, 0, paris)); !got.Equal(time.Date(2026, 12, 13, 3, 30, 0, 0, paris)) {
		t.Errorf("next before 03:30 = %v", got)
	}
	if got := NextNightly(time.Date(2026, 3, 28, 12, 0, 0, 0, paris)); got.Hour() != 3 || got.Minute() != 30 || got.Day() != 29 {
		t.Errorf("across the DST change = %v", got)
	}
	req := NightlyRequest(time.Date(2026, 12, 14, 3, 30, 0, 0, paris))
	if req.Since != "20261212" || req.Until != "20261213" {
		t.Errorf("request = %+v", req)
	}
	// Across a month end.
	req = NightlyRequest(time.Date(2026, 3, 1, 3, 30, 0, 0, paris))
	if req.Since != "20260227" || req.Until != "20260228" {
		t.Errorf("month end = %+v", req)
	}
}

func TestTheFullBackfillRunsOncePerMachine(t *testing.T) {
	f := &fakeCcusage{t: t}
	var mu sync.Mutex
	posts := 0
	r := newRig(t, func(o *Options) {
		o.Backfill = BackfillOptions{
			Command: "/x/ccusage", Run: f.run, Retry: time.Millisecond, Location: time.UTC,
			Post: func(context.Context, protocol.UsageBackfill) error { mu.Lock(); posts++; mu.Unlock(); return nil },
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.c.runBackfill(ctx); close(done) }()
	waitFor(t, "the full backfill", func() bool { mu.Lock(); defer mu.Unlock(); return posts == 1 })
	cancel()
	<-done
	raw, err := os.ReadFile(r.stateDir + "/backfill.json")
	if err != nil {
		t.Fatal(err)
	}
	var state backfillState
	if err := json.Unmarshal(raw, &state); err != nil || state.FullDoneAt == 0 {
		t.Errorf("state = %s, %v", raw, err)
	}
	// A second start with the state present runs no full backfill: it waits for 03:30.
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { r.c.runBackfill(ctx2); close(done2) }()
	time.Sleep(50 * time.Millisecond)
	cancel2()
	<-done2
	mu.Lock()
	defer mu.Unlock()
	if posts != 1 {
		t.Errorf("posts = %d: the full backfill ran twice", posts)
	}
}

func TestAFailedFullBackfillIsTriedAgain(t *testing.T) {
	f := &fakeCcusage{t: t}
	var mu sync.Mutex
	attempts := 0
	r := newRig(t, func(o *Options) {
		o.Backfill = BackfillOptions{
			Command: "/x/ccusage", Run: f.run, Retry: time.Millisecond, Location: time.UTC,
			Post: func(context.Context, protocol.UsageBackfill) error {
				mu.Lock()
				defer mu.Unlock()
				attempts++
				if attempts < 3 {
					return errors.New("console unreachable")
				}
				return nil
			},
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.c.runBackfill(ctx); close(done) }()
	waitFor(t, "the third attempt", func() bool { return r.c.fullBackfillDone() })
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if attempts != 3 {
		t.Errorf("attempts = %d", attempts)
	}
}

func TestExecRunnerBoundsItsOutputAndReportsFailures(t *testing.T) {
	out, err := ExecRunner(context.Background(), "/bin/echo", "hello")
	if err != nil || strings.TrimSpace(string(out)) != "hello" {
		t.Errorf("out = %q, err = %v", out, err)
	}
	if _, err := ExecRunner(context.Background(), "/bin/sh", "-c", "echo oops >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("err = %v", err)
	}
	if _, err := ExecRunner(context.Background(), "/nonexistent/ccusage"); err == nil {
		t.Error("a missing command ran")
	}
}
