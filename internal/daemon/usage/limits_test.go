package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

const dropSID = "6f0c2c1e-0000-4000-8000-0000000000aa"

// drop writes a drop file as a status line does: schema 1, atomic, mode 0600.
func drop(t *testing.T, dir, sid string, mutate func(map[string]any)) string {
	t.Helper()
	body := map[string]any{
		"schema": 1, "source": "claude-statusline", "written_at": float64(t0.Unix()), "ppid": 17869, "session_id": sid,
		"cwd": "/home/user/development/owner/repo", "version": "2.1.332",
		"model": map[string]any{"id": "claude-opus-5-5", "display_name": "Opus 5.5"},
		"rate_limits": map[string]any{
			"five_hour": map[string]any{"used_percentage": 41.5, "resets_at": t0.Add(3 * time.Hour).Unix()},
			"seven_day": map[string]any{"used_percentage": 12.0, "resets_at": t0.Add(48 * time.Hour).Unix()},
		},
		"cost":           map[string]any{"total_cost_usd": 3.21},
		"context_window": map[string]any{"used_percentage": 23, "context_window_size": 200000},
	}
	if mutate != nil {
		mutate(body)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, sid+".json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func windowsByName(s Scan) map[string]Reading {
	out := map[string]Reading{}
	for _, w := range s.Windows {
		if old, seen := out[w.Window.WindowName]; !seen || w.ObservedAt > old.ObservedAt {
			out[w.Window.WindowName] = w
		}
	}
	return out
}

func TestTheDropFileOfTheContractIsRead(t *testing.T) {
	dir := t.TempDir()
	drop(t, dir, dropSID, nil)
	scan, err := ScanDropDir(dir, t0)
	if err != nil {
		t.Fatal(err)
	}
	got := windowsByName(scan)
	five, weekly := got["five_hour"], got["weekly"]
	if five.Window.UsedPct != 41.5 || five.Window.WindowMinutes != 300 || five.Window.Provider != "claude" ||
		five.Window.Source != protocol.WindowSourceStatusline || five.Window.ResetsAt != t0.Add(3*time.Hour).UnixMilli() ||
		five.ObservedAt != t0.UnixMilli() {
		t.Errorf("five_hour = %+v", five)
	}
	if weekly.Window.UsedPct != 12 || weekly.Window.WindowMinutes != 10080 || weekly.Window.ResetsAt != t0.Add(48*time.Hour).UnixMilli() {
		t.Errorf("weekly = %+v", weekly)
	}
	if cost := scan.Costs[dropSID]; cost.USD != 3.21 || cost.At != t0.UnixMilli() {
		t.Errorf("cost = %+v", cost)
	}
	for _, w := range scan.Windows {
		if err := w.Window.Validate(); err != nil {
			t.Errorf("%s does not validate: %v", w.Window.WindowName, err)
		}
	}
}

func TestOnlyTheWindowsThatArePresentAreReported(t *testing.T) {
	// The three newest records on gamma had seven_day without five_hour: a missing window is absent, never 0%.
	dir := t.TempDir()
	drop(t, dir, dropSID, func(b map[string]any) {
		b["rate_limits"] = map[string]any{"seven_day": map[string]any{"used_percentage": 7.0, "resets_at": t0.Add(24 * time.Hour).Unix()}}
	})
	scan, _ := ScanDropDir(dir, t0)
	got := windowsByName(scan)
	if len(got) != 1 || got["weekly"].Window.UsedPct != 7 {
		t.Errorf("windows = %+v", scan.Windows)
	}
	// No rate limits at all (before the first reply, or on an API key): nothing, and the cost is still read.
	drop(t, dir, dropSID, func(b map[string]any) { b["rate_limits"] = nil })
	scan, _ = ScanDropDir(dir, t0)
	if len(scan.Windows) != 0 || scan.Costs[dropSID].USD != 3.21 {
		t.Errorf("scan = %+v", scan)
	}
	// A window without a percentage is not a reading.
	drop(t, dir, dropSID, func(b map[string]any) {
		b["rate_limits"] = map[string]any{"five_hour": map[string]any{"resets_at": t0.Add(time.Hour).Unix()}}
	})
	if scan, _ = ScanDropDir(dir, t0); len(scan.Windows) != 0 {
		t.Errorf("windows = %+v", scan.Windows)
	}
}

func TestResetTimesMayBeSecondsOrRFC3339(t *testing.T) {
	reset := t0.Add(2 * time.Hour)
	for name, value := range map[string]any{
		"seconds":        reset.Unix(),
		"float seconds":  float64(reset.Unix()) + 0.5,
		"rfc3339":        reset.Format(time.RFC3339),
		"rfc3339 offset": reset.In(time.FixedZone("EST", -5*3600)).Format(time.RFC3339),
		"milliseconds":   reset.UnixMilli(),
	} {
		dir := t.TempDir()
		drop(t, dir, dropSID, func(b map[string]any) {
			b["rate_limits"] = map[string]any{"five_hour": map[string]any{"used_percentage": 10.0, "resets_at": value}}
		})
		scan, _ := ScanDropDir(dir, t0)
		got := windowsByName(scan)["five_hour"].Window.ResetsAt
		if d := got - reset.UnixMilli(); d < 0 || d > 1000 {
			t.Errorf("%s: resets_at = %d, want %d", name, got, reset.UnixMilli())
		}
	}
	// An unreadable reset time leaves the window without one, and the reading stands.
	dir := t.TempDir()
	drop(t, dir, dropSID, func(b map[string]any) {
		b["rate_limits"] = map[string]any{"five_hour": map[string]any{"used_percentage": 10.0, "resets_at": "tomorrow"}}
	})
	scan, _ := ScanDropDir(dir, t0)
	if w := windowsByName(scan)["five_hour"].Window; w.UsedPct != 10 || w.ResetsAt != 0 {
		t.Errorf("window = %+v", w)
	}
}

func TestTheNewestReadingOfEachWindowWins(t *testing.T) {
	dir := t.TempDir()
	older := "11111111-0000-4000-8000-000000000001"
	newer := "22222222-0000-4000-8000-000000000002"
	other := "33333333-0000-4000-8000-000000000003"
	set := func(pct float64, written time.Time, windows ...string) func(map[string]any) {
		return func(b map[string]any) {
			b["written_at"] = float64(written.Unix())
			limits := map[string]any{}
			for _, w := range windows {
				limits[w] = map[string]any{"used_percentage": pct, "resets_at": t0.Add(4 * time.Hour).Unix()}
			}
			b["rate_limits"] = limits
		}
	}
	drop(t, dir, older, set(30, t0.Add(-10*time.Minute), "five_hour", "seven_day"))
	drop(t, dir, newer, set(35, t0.Add(-time.Minute), "five_hour"))
	drop(t, dir, other, set(5, t0.Add(-2*time.Minute), "seven_day"))
	scan, _ := ScanDropDir(dir, t0)
	got := windowsByName(scan)
	if got["five_hour"].Window.UsedPct != 35 || got["five_hour"].SessionID != newer {
		t.Errorf("five_hour = %+v", got["five_hour"])
	}
	if got["weekly"].Window.UsedPct != 5 || got["weekly"].SessionID != other {
		t.Errorf("weekly = %+v", got["weekly"])
	}
}

func TestDropFilesThatBreakTheContractAreIgnored(t *testing.T) {
	dir := t.TempDir()
	good := "aaaaaaaa-0000-4000-8000-000000000001"
	drop(t, dir, good, nil)
	// A file the script is still writing.
	if err := os.WriteFile(filepath.Join(dir, ".bbbb.json.tmp.123"), []byte(`{"schema":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Wrong schema; a session_id that is not the name; a name outside the pattern; not JSON; too large.
	drop(t, dir, "wrong-schema", func(b map[string]any) { b["schema"] = 2 })
	drop(t, dir, "mismatch", func(b map[string]any) { b["session_id"] = "someone-else" })
	drop(t, dir, "no-time", func(b map[string]any) { delete(b, "written_at") })
	if err := os.WriteFile(filepath.Join(dir, "not json.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "garbage.json"), []byte(`{{{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(`x`), 0o600); err != nil {
		t.Fatal(err)
	}
	big := drop(t, dir, "big", func(b map[string]any) { b["padding"] = strings.Repeat("x", MaxDropBytes) })
	if info, _ := os.Stat(big); info.Size() <= MaxDropBytes {
		t.Fatalf("the oversize file is only %d bytes", info.Size())
	}
	// A symlink is not a regular file, even when it points to a good one.
	if err := os.Symlink(filepath.Join(dir, good+".json"), filepath.Join(dir, "linked.json")); err != nil {
		t.Fatal(err)
	}
	// A percentage out of range is no reading.
	drop(t, dir, "range", func(b map[string]any) {
		b["rate_limits"] = map[string]any{"five_hour": map[string]any{"used_percentage": 140.0, "resets_at": t0.Unix() + 3600}}
	})

	scan, err := ScanDropDir(dir, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Costs) != 3 { // good, range (valid file, bad window), and linked is not read
		t.Logf("costs: %v", scan.Costs)
	}
	got := windowsByName(scan)
	if got["five_hour"].SessionID != good || scan.Costs[good].USD != 3.21 {
		t.Errorf("the good file was not read: %+v", scan)
	}
	for _, sid := range []string{"wrong-schema", "mismatch", "no-time", "big", "linked"} {
		if _, ok := scan.Costs[sid]; ok {
			t.Errorf("%s was read", sid)
		}
	}
	if scan.Ignored < 5 {
		t.Errorf("ignored = %d", scan.Ignored)
	}
}

func TestDropFilesOlderThanSevenDaysAreDeleted(t *testing.T) {
	dir := t.TempDir()
	old := drop(t, dir, "old-session", nil)
	fresh := drop(t, dir, "fresh-session", nil)
	aged := t0.Add(-DropMaxAge - time.Hour)
	if err := os.Chtimes(old, aged, aged); err != nil {
		t.Fatal(err)
	}
	scan, err := ScanDropDir(dir, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) || scan.Deleted != 1 {
		t.Errorf("the old file stayed (deleted %d, stat %v)", scan.Deleted, err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("the fresh file went: %v", err)
	}
	// A file whose written_at is old is not read, though its modification time is fresh.
	stale := drop(t, dir, "stale-session", func(b map[string]any) { b["written_at"] = float64(t0.Add(-DropMaxAge - time.Hour).Unix()) })
	scan, _ = ScanDropDir(dir, t0)
	if _, ok := scan.Costs["stale-session"]; ok {
		t.Error("a record written 7 days ago was read")
	}
	_ = stale
}

func TestAMissingDropDirectoryIsNotAnError(t *testing.T) {
	scan, err := ScanDropDir(filepath.Join(t.TempDir(), "nothing"), t0)
	if err != nil || len(scan.Windows) != 0 {
		t.Errorf("scan = %+v, err = %v", scan, err)
	}
}

func TestEnsureLimitsDirMakesItPrivate(t *testing.T) {
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, LimitsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := EnsureLimitsDir(state)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v, err = %v", info.Mode().Perm(), err)
	}
}

// --- the policy of what is reported ---

func TestWindowReadingsAreReportedOnChangeAndRefreshedWhileFresh(t *testing.T) {
	r := newRig(t)
	dir := filepath.Join(r.stateDir, LimitsDirName)
	write := func(pct float64, written time.Time) {
		drop(t, dir, dropSID, func(b map[string]any) {
			b["written_at"] = float64(written.Unix())
			b["rate_limits"] = map[string]any{"five_hour": map[string]any{"used_percentage": pct, "resets_at": r.clock.Now().Add(3 * time.Hour).Unix()}}
		})
	}
	count := func() int { return len(r.host.ofType(protocol.EventUsageWindow)) }
	poll := func() { r.c.pollLimits(context.Background()) }

	write(10, r.clock.Now())
	poll()
	if count() != 1 {
		t.Fatalf("first reading: %d events", count())
	}
	ev := r.host.ofType(protocol.EventUsageWindow)[0]
	if w := ev.Data.(protocol.UsageWindow); w.WindowName != "five_hour" || w.UsedPct != 10 || ev.At.UnixMilli() != r.clock.Now().Truncate(time.Second).UnixMilli() {
		t.Errorf("event = %+v at %v", ev.Data, ev.At)
	}

	// The same reading, polled again: nothing.
	r.clock.Advance(10 * time.Second)
	poll()
	if count() != 1 {
		t.Errorf("an unchanged reading was reported again: %d", count())
	}
	// A change inside the minimum gap waits, and is reported once the gap has passed.
	write(12, r.clock.Now())
	poll()
	if count() != 1 {
		t.Errorf("a change inside the gap was reported: %d", count())
	}
	r.clock.Advance(WindowMinGap)
	poll()
	if count() != 2 {
		t.Fatalf("the change after the gap: %d events", count())
	}
	// Unchanged but newer, after the refresh interval: reported again so the console keeps it fresh.
	r.clock.Advance(WindowRefresh)
	write(12, r.clock.Now())
	poll()
	if count() != 3 {
		t.Errorf("the refresh: %d events", count())
	}
	// Unchanged and not rewritten: the status line stopped, so the reading is not refreshed.
	r.clock.Advance(WindowRefresh)
	poll()
	if count() != 3 {
		t.Errorf("a reading nobody rewrote was refreshed: %d", count())
	}
}

func TestAnExpiredWindowIsNotRefreshed(t *testing.T) {
	r := newRig(t)
	dir := filepath.Join(r.stateDir, LimitsDirName)
	resets := r.clock.Now().Add(2 * time.Minute)
	write := func() {
		drop(t, dir, dropSID, func(b map[string]any) {
			b["written_at"] = float64(r.clock.Now().Unix())
			b["rate_limits"] = map[string]any{"five_hour": map[string]any{"used_percentage": 90.0, "resets_at": resets.Unix()}}
		})
	}
	write()
	r.c.pollLimits(context.Background())
	r.clock.Advance(WindowRefresh + time.Minute) // past the reset
	write()
	r.c.pollLimits(context.Background())
	if got := len(r.host.ofType(protocol.EventUsageWindow)); got != 1 {
		t.Errorf("events = %d: a reading whose reset has passed must not look fresh again", got)
	}
}

func TestSessionCostComesFromTheStatusLineForClaudeOnly(t *testing.T) {
	r := newRig(t)
	drop(t, filepath.Join(r.stateDir, LimitsDirName), dropSID, nil)
	r.c.pollLimits(context.Background())
	if cost, ok := r.c.SessionCost("claude", dropSID); !ok || cost != 3.21 {
		t.Errorf("cost = %v, %v", cost, ok)
	}
	if _, ok := r.c.SessionCost("codex", dropSID); ok {
		t.Error("a codex session has a status line cost")
	}
	if _, ok := r.c.SessionCost("claude", "unknown"); ok {
		t.Error("an unknown session has a cost")
	}
}

func TestSessionContextComesFromTheStatusLineForClaudeOnly(t *testing.T) {
	r := newRig(t)
	dir := filepath.Join(r.stateDir, LimitsDirName)
	drop(t, dir, dropSID, nil)
	drop(t, dir, "long", func(b map[string]any) {
		b["model"] = map[string]any{"id": "claude-opus-5-5[1m]"}
		b["context_window"] = nil
	})
	r.c.pollLimits(context.Background())
	got := r.c.SessionContext("claude", dropSID)
	if got == nil || got.WindowTokens != 200000 || got.UsedPct != 23 {
		t.Errorf("context = %+v, want the file's window of 200000 at 23%%", got)
	}
	if long := r.c.SessionContext("claude", "long"); long == nil || long.WindowTokens != 1_000_000 || long.UsedPct >= 0 {
		t.Errorf("a [1m] model with no window size = %+v, want 1M and no percentage", long)
	}
	if r.c.SessionContext("codex", dropSID) != nil || r.c.SessionContext("claude", "unknown") != nil {
		t.Error("a Codex or unknown session has a status line context")
	}
}

// The drop file Claude Code 2.1.346 wrote on alpha for an Opus 5.5 session at 18% of 1M. Discovery asks before the
// first poll of the directory, as it does when atcd starts, and still gets the reading.
func TestSessionContextReadsCurrentUsageBeforeTheFirstPoll(t *testing.T) {
	r := newRig(t)
	drop(t, filepath.Join(r.stateDir, LimitsDirName), dropSID, func(b map[string]any) {
		b["version"] = "2.1.346"
		b["written_at"] = float64(t0.UnixMilli()) / 1000
		b["context_window"] = map[string]any{
			"total_input_tokens": 177742, "total_output_tokens": 242, "context_window_size": 1000000,
			"current_usage": map[string]any{
				"input_tokens": 2, "output_tokens": 242, "cache_creation_input_tokens": 492, "cache_read_input_tokens": 177248,
			},
			"used_percentage": 18, "remaining_percentage": 82,
		}
	})
	got := r.c.SessionContext("claude", dropSID)
	if got == nil || got.WindowTokens != 1_000_000 || got.UsedTokens != 177_742 || got.UsedPct != 18 || !got.At.Equal(t0) {
		t.Fatalf("context = %+v, want 177742 tokens of 1M at 18%%, written at %v", got, t0)
	}
	if usd, ok := r.c.SessionCost("claude", dropSID); !ok || usd != 3.21 {
		t.Errorf("cost = %v %v, want the file's 3.21", usd, ok)
	}
}

// --- Codex ---

// codexSampleResult is a result of account/rateLimits/read in the shape of the app-server's schema
// (generated with `codex app-server generate-json-schema` on 0.177.3): the plus plan seen on gamma.
const codexSampleResult = `{
  "accountId": null, "ordinaryUsageAllowed": true, "rateLimitResetCredits": {"availableCount": 0, "credits": null}, "rateLimitUpsell": null,
  "rateLimits": {
    "limitId": "codex", "limitName": null, "planType": "plus",
    "primary":   {"usedPercent": 37, "windowDurationMins": 300,   "resetsAt": 1797196800},
    "secondary": {"usedPercent": 9,  "windowDurationMins": 10080, "resetsAt": 1797638400}
  },
  "rateLimitsByLimitId": {}
}`

func TestCodexRateLimitsAreNamedByDuration(t *testing.T) {
	windows, err := ParseCodexRateLimits([]byte(codexSampleResult))
	if err != nil || len(windows) != 2 {
		t.Fatalf("windows = %+v, err = %v", windows, err)
	}
	if w := windows[0]; w.WindowName != "five_hour" || w.UsedPct != 37 || w.WindowMinutes != 300 || w.PlanType != "plus" ||
		w.ResetsAt != 1797196800_000 || w.Provider != "codex" || w.Source != protocol.WindowSourceCodex {
		t.Errorf("primary = %+v", w)
	}
	if w := windows[1]; w.WindowName != "weekly" || w.UsedPct != 9 {
		t.Errorf("secondary = %+v", w)
	}
	// The prolite shape: a 10,080-minute primary and no secondary.
	prolite := `{"rateLimits":{"planType":"prolite","primary":{"usedPercent":3,"windowDurationMins":10080,"resetsAt":1797638400},"secondary":null}}`
	windows, err = ParseCodexRateLimits([]byte(prolite))
	if err != nil || len(windows) != 1 || windows[0].WindowName != "weekly" || windows[0].PlanType != "prolite" {
		t.Errorf("prolite = %+v, %v", windows, err)
	}
	// A window with no duration cannot be named, and an odd duration is named by its minutes.
	odd := `{"rateLimits":{"primary":{"usedPercent":3},"secondary":{"usedPercent":4,"windowDurationMins":60}}}`
	windows, _ = ParseCodexRateLimits([]byte(odd))
	if len(windows) != 1 || windows[0].WindowName != "m60" {
		t.Errorf("odd = %+v", windows)
	}
	if _, err := ParseCodexRateLimits([]byte(`[`)); err == nil {
		t.Error("garbage parsed")
	}
}

func TestTheCodexProbeIsOffUnlessConfiguredAndAtMostOncePerInterval(t *testing.T) {
	calls := 0
	r := newRig(t, func(o *Options) {
		o.Limits.Probe = CodexProbeOptions{Enabled: true, Every: 10 * time.Minute, Call: func(context.Context) ([]byte, error) {
			calls++
			return []byte(codexSampleResult), nil
		}}
	})
	probe := newCodexProbe(r.c.opts.Limits.Probe, r.c)
	probe.maybe(context.Background())
	probe.maybe(context.Background())
	if calls != 1 || len(r.host.ofType(protocol.EventUsageWindow)) != 2 {
		t.Errorf("calls = %d, events = %d", calls, len(r.host.ofType(protocol.EventUsageWindow)))
	}
	r.clock.Advance(11 * time.Minute)
	probe.maybe(context.Background())
	if calls != 2 {
		t.Errorf("calls after the interval = %d", calls)
	}

	off := newRig(t, func(o *Options) {
		o.Limits.Probe = CodexProbeOptions{Call: func(context.Context) ([]byte, error) { t.Error("the probe ran while off"); return nil, nil }}
	})
	newCodexProbe(off.c.opts.Limits.Probe, off.c).maybe(context.Background())
}

func TestAFailingCodexProbeReportsNothing(t *testing.T) {
	r := newRig(t, func(o *Options) {
		o.Limits.Probe = CodexProbeOptions{Enabled: true, Call: func(context.Context) ([]byte, error) { return nil, errors.New("no daemon") }}
	})
	newCodexProbe(r.c.opts.Limits.Probe, r.c).maybe(context.Background())
	if len(r.host.ofType(protocol.EventUsageWindow)) != 0 {
		t.Error("a failed probe reported windows")
	}
}

func TestTheAppServerExchange(t *testing.T) {
	// A fake app-server on a pipe: it reads the three lines and answers the read.
	var compact strings.Builder
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(codexSampleResult)); err != nil {
		t.Fatal(err)
	}
	compact.Write(buf.Bytes())
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	go func() {
		defer serverOut.Close()
		var methods []string
		buf := make([]byte, 0, 4096)
		chunk := make([]byte, 512)
		for len(methods) < 3 {
			n, err := serverIn.Read(chunk)
			if err != nil {
				return
			}
			buf = append(buf, chunk[:n]...)
			for {
				i := strings.IndexByte(string(buf), '\n')
				if i < 0 {
					break
				}
				var req struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(buf[:i], &req)
				buf = buf[i+1:]
				methods = append(methods, req.Method)
				switch req.Method {
				case "initialize":
					_, _ = fmt.Fprintf(serverOut, `{"id":1,"result":{"userAgent":"codex"}}`+"\n")
				case "account/rateLimits/read":
					_, _ = fmt.Fprintf(serverOut, `{"method":"account/rateLimits/updated","params":{}}`+"\n"+`{"id":2,"result":%s}`+"\n", compact.String())
				}
			}
		}
		if strings.Join(methods, ",") != "initialize,initialized,account/rateLimits/read" {
			t.Errorf("the client sent %v", methods)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := exchange(ctx, clientOut, clientIn)
	if err != nil {
		t.Fatal(err)
	}
	if windows, err := ParseCodexRateLimits(raw); err != nil || len(windows) != 2 {
		t.Errorf("windows = %+v, %v", windows, err)
	}
}

func TestTheAppServerExchangeFailsOnAnErrorOrASilentServer(t *testing.T) {
	// An error answer.
	in, out := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, in) }()
	answers := strings.NewReader(`{"id":2,"error":{"message":"not signed in"}}` + "\n")
	if _, err := exchange(context.Background(), out, answers); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Errorf("err = %v", err)
	}
	// A server that closes without answering.
	if _, err := exchange(context.Background(), out, strings.NewReader("")); err == nil {
		t.Error("a closed server was an answer")
	}
	// A server that never answers: the context ends the wait.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	blocked, _ := io.Pipe()
	if _, err := exchange(ctx, out, blocked); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}

// A live Claude session that discovery follows for SilentStatusLineAfter with no drop file means the status line
// writes none for atcd: atcd warns once, and again only after SilentStatusLineEvery. A session with a file, a Codex
// session and a session discovery stopped asking about do not count.
func TestASilentStatusLineIsWarnedAboutAtMostOnceEverySixHours(t *testing.T) {
	r := newRig(t)
	logs := &bytes.Buffer{}
	r.host.logger = slog.New(slog.NewTextHandler(&lockedWriter{w: logs}, nil))
	dir := filepath.Join(r.stateDir, LimitsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const silentSID, gone = "6f0c2c1e-0000-4000-8000-0000000000bb", "6f0c2c1e-0000-4000-8000-0000000000cc"
	warnings := func() int { return strings.Count(logs.String(), "no status line drop file") }
	// run moves the clock in steps of a minute, with discovery asking about the sessions it follows at each step.
	run := func(d time.Duration, asked ...string) {
		t.Helper()
		for end := r.clock.Now().Add(d); r.clock.Now().Before(end); {
			r.clock.Advance(time.Minute)
			for _, psid := range asked {
				r.c.SessionContext(protocol.ProviderClaude, psid)
			}
			r.c.SessionContext(protocol.ProviderCodex, codexSID)
			drop(t, dir, dropSID, func(b map[string]any) { b["written_at"] = float64(r.clock.Now().Unix()) })
			r.c.pollLimits(context.Background())
		}
	}

	// Discovery stops asking about gone after ten minutes: it is forgotten, and never counts.
	run(10*time.Minute, dropSID, silentSID, gone)
	run(SilentStatusLineAfter-10*time.Minute, dropSID, silentSID) // silentSID was first asked about a minute in
	if warnings() != 0 {
		t.Fatalf("warned before %v: %s", SilentStatusLineAfter, logs)
	}
	run(time.Minute, dropSID, silentSID)
	if warnings() != 1 || !strings.Contains(logs.String(), "sessions=1") || !strings.Contains(logs.String(), dir) {
		t.Fatalf("after %v: %d warnings: %s", SilentStatusLineAfter, warnings(), logs)
	}
	run(SilentStatusLineEvery-time.Minute, dropSID, silentSID)
	if warnings() != 1 {
		t.Fatalf("warned again within %v: %s", SilentStatusLineEvery, logs)
	}
	run(time.Minute, dropSID, silentSID)
	if warnings() != 2 {
		t.Fatalf("not warned again after %v: %s", SilentStatusLineEvery, logs)
	}

	// Once the status line writes the session's file, nothing is missing any more.
	drop(t, dir, silentSID, nil)
	run(SilentStatusLineEvery+time.Minute, dropSID, silentSID)
	if warnings() != 2 {
		t.Fatalf("warned about a session with a file: %s", logs)
	}
}
