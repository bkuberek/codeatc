package discovery_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// retiredCase is one way a Claude generation can end while its transcript scan is unfinished.
type retiredCase struct {
	subagent bool
	// previous reports the generation's usage once before its transcript grows.
	previous bool
	exit     bool
	// clearExit ends the process after the generation was cleared.
	clearExit bool
	// afterClear changes the old transcript once the generation ended.
	afterClear func(t *testing.T, path string, body []byte)
	restart    bool
	// restartDone restarts the daemon again once the final scan finished.
	restartDone bool
	// abandoned says the final scan cannot finish: no final report, and the pending scan is given up.
	abandoned bool
}

func TestClearDuringBackscanKeepsFinalUsage(t *testing.T) {
	remove := func(t *testing.T, path string, _ []byte) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	unreadable := func(t *testing.T, path string, _ []byte) {
		if os.Geteuid() == 0 {
			t.Skip("root reads files whatever their mode")
		}
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
	}
	truncate := func(t *testing.T, path string, body []byte) {
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]retiredCase{
		"clear":                    {},
		"subagent":                 {subagent: true},
		"restart":                  {restart: true},
		"exit":                     {exit: true},
		"exit-restart":             {exit: true, restart: true},
		"clear-exit":               {clearExit: true},
		"previous-report":          {previous: true},
		"previous-report-restart":  {previous: true, restart: true, restartDone: true},
		"restart-after-completion": {restartDone: true},
		"missing":                  {afterClear: remove, abandoned: true},
		"missing-restart":          {afterClear: remove, restart: true, abandoned: true},
		"unreadable":               {afterClear: unreadable, abandoned: true},
		"unreadable-restart":       {afterClear: unreadable, restart: true, abandoned: true},
		"truncated-restart":        {afterClear: truncate, restart: true},
	} {
		t.Run(name, func(t *testing.T) { testRetiredBackscan(t, c) })
	}
}

// backscan is a Claude session whose transcript is too long to scan in one cycle.
type backscan struct {
	r       *rig
	regPath string
	reg     map[string]any
	project string
	oldID   string
}

func newBackscan(t *testing.T, tweak func(*discovery.Config)) *backscan {
	b := &backscan{r: newRigWith(t, caseNamed(t, claudeIdle), tweak)}
	b.regPath = filepath.Join(b.r.home, ".claude", "sessions", "207.json")
	raw, err := os.ReadFile(b.regPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &b.reg); err != nil {
		t.Fatal(err)
	}
	b.project = filepath.Join(b.r.home, ".claude", "projects", claude.EncodeProjectDir(b.reg["cwd"].(string)))
	b.oldID = b.reg["sessionId"].(string)
	return b
}

func (b *backscan) transcript() string { return filepath.Join(b.project, b.oldID+".jsonl") }

// grow writes enough non-usage lines to path, with flags, to need several scan cycles, then body.
func grow(t *testing.T, path string, flags int, body []byte) {
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"type":"attachment","timestamp":"2025-11-08T16:00:00Z","padding":"` + strings.Repeat("x", 900) + `"}` + "\n"
	for range 40 << 10 {
		if _, err := file.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := file.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

const newSessionID = "11111111-2222-4333-8444-555555555555"

// clear binds the process to a new provider session, as /clear does, and runs a cycle.
func (b *backscan) clear(t *testing.T) []protocol.Event {
	r := b.r
	b.reg["sessionId"] = newSessionID
	b.reg["updatedAt"] = r.now.Add(3 * time.Second).UnixMilli()
	raw, err := json.Marshal(b.reg)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, b.regPath, string(raw))
	mustWrite(t, filepath.Join(b.project, newSessionID+".jsonl"), `{"type":"assistant","timestamp":"`+r.now.Format(time.RFC3339Nano)+`","message":{"id":"msg_new","model":"claude-haiku-5-5","stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":5}}}`+"\n")
	return r.step(3 * time.Second)
}

// restart flushes the daemon's state and starts a new engine over it.
func (b *backscan) restart(t *testing.T) {
	r := b.r
	r.engine.Flush()
	state := filepath.Join(r.home, ".local", "state", "atcd")
	info, err := os.Stat(filepath.Join(state, "lanes.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("pending scan cache permissions: %v, %v", info, err)
	}
	r.engine = engineOver(t, r, r.procs, r.tmux, state)
}

// persistedPending counts the pending final scans lanes.json holds after a flush.
func (b *backscan) persistedPending(t *testing.T) int {
	b.r.engine.Flush()
	raw, err := os.ReadFile(filepath.Join(b.r.home, ".local", "state", "atcd", "lanes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		PendingUsage []json.RawMessage `json:"pending_usage"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return len(file.PendingUsage)
}

func testRetiredBackscan(t *testing.T, c retiredCase) {
	b := newBackscan(t, nil)
	r := b.r
	path := b.transcript()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.subagent {
		path = filepath.Join(b.project, b.oldID, "subagents", "agent-alpha.jsonl")
		mustMkdir(t, filepath.Dir(path))
		body = []byte(`{"type":"assistant","timestamp":"2025-11-08T16:00:00Z","message":{"id":"msg_sub","model":"claude-haiku-5-5","usage":{"input_tokens":7,"output_tokens":11}}}` + "\n")
	}
	original := body
	var events []protocol.Event
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if c.previous {
		events = append(r.step(0), r.step(2*time.Second)...)
		flags = os.O_WRONLY | os.O_APPEND
		body = []byte(`{"type":"assistant","timestamp":"2025-11-08T16:00:00Z","message":{"id":"msg_late","model":"claude-haiku-5-5","usage":{"input_tokens":7,"output_tokens":11}}}` + "\n")
	}
	grow(t, path, flags, body)
	first := r.step(0)
	if len(ofType(first, protocol.EventUsageSession)) != 0 {
		t.Fatal("old scan unexpectedly finished")
	}
	events = append(events, first...)
	if c.exit {
		r.procs.Procs = nil
	}
	events = append(events, b.clear(t)...)
	if c.clearExit {
		r.procs.Procs = nil
		events = append(events, r.step(3*time.Second)...)
	}
	if c.afterClear != nil {
		c.afterClear(t, path, original)
	}
	if c.restart {
		b.restart(t)
	}
	for range 30 {
		events = append(events, r.step(time.Second)...)
	}
	if c.abandoned {
		if got := r.engine.PendingUsage(); got != 1 {
			t.Fatalf("pending final scans=%d before the limit, want 1", got)
		}
		events = append(events, r.step(discovery.PendingUsageMaxAge)...)
	}
	if got := r.engine.PendingUsage(); got != 0 {
		t.Errorf("pending final scans=%d, want none", got)
	}
	if got := b.persistedPending(t); got != 0 {
		t.Errorf("lanes.json keeps %d pending final scans, want none", got)
	}
	if c.restartDone {
		b.restart(t)
		for range 5 {
			events = append(events, r.step(time.Second)...)
		}
	}

	var oldTotal, newTotal int64
	oldReports := 0
	for _, event := range ofType(events, protocol.EventUsageSession) {
		u := decode[protocol.UsageSession](t, event)
		if event.Generation == 1 {
			oldTotal = u.OutputTokens
			oldReports++
			if string(event.LaneID) != laneOf(207) || u.Generation != 1 {
				t.Errorf("final usage has wrong lane or generation: %+v", event)
			}
		}
		if event.Generation == 2 {
			newTotal = u.OutputTokens
		}
	}
	exited := c.exit
	if !exited && newTotal != 5 {
		t.Fatalf("next generation not observed: %d", newTotal)
	}
	want, wantReports := int64(140), 1
	switch {
	case c.abandoned:
		want, wantReports = 0, 0
	case c.subagent:
		want += 11
	case c.previous:
		want += 11
		wantReports++
	}
	if oldReports != wantReports {
		t.Errorf("usage reports=%d, want %d", oldReports, wantReports)
	}
	if oldTotal != want {
		t.Errorf("generation 1 final output=%d, want %d", oldTotal, want)
	}
}

// A cost-only correction of the retired generation's status line reaches its deferred final report, and the
// next generation keeps its own cost.
func TestDeferredFinalUsageCarriesCostOnlyCorrection(t *testing.T) {
	oldCost := 10.0
	var oldID string
	b := newBackscan(t, func(c *discovery.Config) {
		c.SessionCost = func(_, id string) (float64, bool) {
			switch id {
			case oldID:
				return oldCost, true
			case newSessionID:
				return 3.0, true
			}
			return 0, false
		}
	})
	oldID = b.oldID
	r := b.r
	events := append(r.step(0), r.step(2*time.Second)...)
	reported := ofType(events, protocol.EventUsageSession)
	if len(reported) != 1 {
		t.Fatalf("first report: %v", types(events))
	}
	firstReport := decode[protocol.UsageSession](t, reported[0])
	if firstReport.CostUSD == nil || *firstReport.CostUSD != 10 {
		t.Fatalf("first report = %+v", firstReport)
	}
	grow(t, b.transcript(), os.O_WRONLY|os.O_APPEND, nil)
	events = append(events, r.step(0)...)
	oldCost = 20
	events = append(events, b.clear(t)...)
	if r.engine.PendingUsage() != 1 {
		t.Fatal("final scan was not deferred")
	}
	for range 30 {
		events = append(events, r.step(time.Second)...)
	}
	var old []protocol.UsageSession
	var newCost *float64
	for _, event := range ofType(events, protocol.EventUsageSession) {
		u := decode[protocol.UsageSession](t, event)
		switch event.Generation {
		case 1:
			old = append(old, u)
		case 2:
			newCost = u.CostUSD
		}
	}
	if len(old) != 2 {
		t.Fatalf("generation 1 reports=%d, want the first and the corrected final", len(old))
	}
	final := old[1]
	if final.CostUSD == nil || *final.CostUSD != 20 {
		t.Fatalf("final report cost=%v, want the corrected 20", final.CostUSD)
	}
	if final.OutputTokens != firstReport.OutputTokens || final.InputTokens != firstReport.InputTokens {
		t.Fatalf("counters changed: first %+v, final %+v", firstReport, final)
	}
	if newCost == nil || *newCost != 3 {
		t.Fatalf("generation 2 cost=%v, want its own 3", newCost)
	}
}

// Pending final scans past the count limit go oldest first, and the rest expire, so lanes.json stays bounded.
func TestPendingFinalScansAreBounded(t *testing.T) {
	b := newBackscan(t, nil)
	r := b.r
	state := filepath.Join(r.home, ".local", "state", "atcd")
	type entry struct {
		PID               int    `json:"pid"`
		StartedAt         int64  `json:"process_started_at"`
		Generation        int    `json:"generation"`
		ProviderSessionID string `json:"provider_session_id"`
		CWD               string `json:"cwd"`
		DeferredAt        int64  `json:"deferred_at"`
	}
	var pending []entry
	for i := range discovery.MaxPendingUsage + 8 {
		pending = append(pending, entry{
			PID: 40000 + i, StartedAt: 1, Generation: 1, CWD: "/home/user/example/repo",
			ProviderSessionID: "00000000-0000-4000-8000-0000000000" + string(rune('a'+i/26)) + string(rune('a'+i%26)),
			DeferredAt:        r.now.UnixMilli(),
		})
	}
	raw, err := json.Marshal(map[string]any{"version": 1, "lanes": []any{}, "pending_usage": pending})
	if err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, state)
	if err := os.WriteFile(filepath.Join(state, "lanes.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	r.engine = engineOver(t, r, r.procs, r.tmux, state)
	r.step(0)
	if got := b.persistedPending(t); got != discovery.MaxPendingUsage {
		t.Fatalf("pending final scans=%d, want the limit %d", got, discovery.MaxPendingUsage)
	}
	r.step(discovery.PendingUsageMaxAge)
	if got := b.persistedPending(t); got != 0 {
		t.Fatalf("pending final scans=%d after they expired, want none", got)
	}
}
