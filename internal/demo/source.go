package demo

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/pricing"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// source is the session discovery of one demo machine (demo.md, "Discovery"). It is the one part of atcd the demo
// replaces: rather than read the process table and the providers' files, it reports the sessions the machine's
// terminal handler launched, in the state the director gives each, with token counters that grow while a session
// works. Everything after it, the journal, the uploads, the heartbeat and the local socket, is atcd's own.
type source struct {
	machine  string
	tmux     string // the tmux binary
	socket   string // the path of the machine's managed tmux server
	director *director
	prices   *pricing.Table
	now      func() time.Time

	mu   sync.Mutex
	rows map[string]*liveRow
	host daemon.Host
}

// liveRow is one session the source reports.
type liveRow struct {
	row         protocol.SessionRow
	sent        protocol.SessionRow // the row as last emitted
	ended       bool
	usage       usageCounters
	contextBase int64
	minute      usageCounters // the counters at the start of the open minute
	minuteT     int64
	// sessionAt is when usage.session was last emitted, and sessionSent the counters it carried.
	sessionAt   time.Time
	sessionSent usageCounters
}

// usageCounters are the cumulative tokens and cost of a generation.
type usageCounters struct {
	Input, Output, CacheRead, CacheCreation int64
	Cost                                    float64
	ActiveMs                                int64
	Requests                                int
}

var (
	_ daemon.SessionSource = (*source)(nil)
	_ terminal.Discovery   = (*source)(nil)
)

func newSource(machine, tmuxBin, socket string, d *director) *source {
	return &source{machine: machine, tmux: tmuxBin, socket: socket, director: d, prices: pricing.Default(), now: time.Now, rows: map[string]*liveRow{}}
}

// NoteLaunch is told of each managed launch by the terminal handler, before the session's first row.
func (s *source) NoteLaunch(l terminal.Launch) {
	now := s.now()
	row := protocol.SessionRow{
		LaneID: protocol.NullString(l.LaneID), Generation: l.Generation, Provider: l.Provider, Kind: protocol.KindManaged,
		PID: l.PID, ProcessStartedAt: l.ProcessStartedAt, ProviderSessionID: l.ProviderSessionID,
		TmuxSocket: s.socket, TmuxConsole: true, TerminalKind: protocol.TerminalTmux,
		State: protocol.StateStarting, StateSource: protocol.SourceProcess, StateAt: now.UnixMilli(), StartedAt: now.UnixMilli(),
		LastActivityAt: now.UnixMilli(), CLIVersion: cliVersion(l.Provider),
		Entrypoint: "cli",
	}
	if l.Provider == protocol.ProviderCodex {
		row.ProviderSessionID = threadOf(l.LaneID)
	}
	s.mu.Lock()
	s.rows[l.LaneID] = &liveRow{row: row, minuteT: minuteOf(now)}
	s.mu.Unlock()
	s.director.noteLane(l.LaneID, s)
}

// update changes the row of a lane, as the director's scripts do; the next tick reports it.
func (s *source) update(lane string, change func(*protocol.SessionRow)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.rows[lane]; ok && !r.ended {
		change(&r.row)
	}
}

// Run reports the rows until ctx ends: every half second it emits what changed, ends the sessions whose process
// is gone, counts tokens and closes usage minutes.
func (s *source) Run(ctx context.Context, host daemon.Host) error {
	s.mu.Lock()
	s.host = host
	s.mu.Unlock()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		s.cycle(ctx, host)
		select {
		case <-ctx.Done():
			s.closeMinutes(ctx, host, true)
			return nil
		case <-tick.C:
		}
	}
}

func (s *source) cycle(ctx context.Context, host daemon.Host) {
	targets := s.paneTargets(ctx)
	now := s.now()
	var emit []daemon.EventSpec
	s.mu.Lock()
	for _, r := range s.rows {
		if r.ended {
			continue
		}
		if t, ok := targets[r.row.PID]; ok {
			r.row.TmuxTarget = t
		}
		if r.row.TmuxTarget == "" {
			// A row with tmux_console needs its target, which the pane listing has not given yet.
			continue
		}
		lane, generation := string(r.row.LaneID), r.row.Generation
		if lane == "" {
			generation = 0
		}
		if !alive(r.row.PID) {
			r.ended = true
			r.row.State, r.row.StateAt = protocol.StateEnded, now.UnixMilli()
			code := 0
			emit = append(emit, daemon.EventSpec{Type: protocol.EventSessionEnded, At: now, LaneID: lane, Generation: generation,
				Data: protocol.SessionEnded{SessionRow: r.row, SessionEndInfo: protocol.SessionEndInfo{EndReason: protocol.EndExited, ExitCode: &code}}})
			emit = append(emit, s.usageSession(r, now, true)...)
			continue
		}
		if r.row.State == protocol.StateWorking {
			s.addUsage(r, now)
		}
		if !reflect.DeepEqual(r.row, r.sent) {
			r.sent = r.row
			emit = append(emit, daemon.EventSpec{Type: protocol.EventSessionUpdated, At: now, LaneID: lane, Generation: generation, Data: r.row})
		}
		emit = append(emit, s.usageMinute(r, now, false)...)
		emit = append(emit, s.usageSession(r, now, false)...)
	}
	s.mu.Unlock()
	for _, e := range emit {
		if _, err := host.Emit(ctx, e); err != nil && !errors.Is(err, context.Canceled) {
			host.Logger().Warn("demo: an event was not journaled", "type", e.Type, "error", err)
		}
	}
}

// rates are the tokens a second a working session spends, by provider.
var rates = map[string]usageCounters{
	protocol.ProviderClaude: {Input: 38, Output: 61, CacheRead: 2900, CacheCreation: 140},
	protocol.ProviderCodex:  {Input: 210, Output: 48, CacheRead: 1900},
}

// addUsage adds half a second of work to a row's counters. The rows' lanes make the rates vary a little, so the
// sessions do not climb in step.
func (s *source) addUsage(r *liveRow, now time.Time) {
	rate := rates[r.row.Provider]
	f := 0.75 + float64(r.row.PID%7)/14
	add := usageCounters{
		Input: int64(float64(rate.Input) * f / 2), Output: int64(float64(rate.Output) * f / 2),
		CacheRead: int64(float64(rate.CacheRead) * f / 2), CacheCreation: int64(float64(rate.CacheCreation) * f / 2),
		ActiveMs: 500,
	}
	if now.UnixMilli()%7 == 0 {
		add.Requests = 1
	}
	if cost, ok := s.prices.Cost(r.row.Provider, modelName(r.row.Provider, r.row.Model), pricing.Tokens{
		Input: add.Input, Output: add.Output, CacheRead: add.CacheRead, CacheCreation: add.CacheCreation,
	}); ok {
		add.Cost = cost
	} else {
		add.Cost = float64(add.Input)*3e-6 + float64(add.Output)*15e-6 + float64(add.CacheRead)*0.3e-6 + float64(add.CacheCreation)*3.75e-6
	}
	r.usage.Input += add.Input
	r.usage.Output += add.Output
	r.usage.CacheRead += add.CacheRead
	r.usage.CacheCreation += add.CacheCreation
	r.usage.Cost += add.Cost
	r.usage.ActiveMs += add.ActiveMs
	r.usage.Requests += add.Requests
	r.row.LastActivityAt = now.UnixMilli()
}

// usageMinute closes the open minute of a row once it is over, as atcd's collector does 20 seconds after a minute
// ends (metrics.md, "Rollups"), or at once when force is set.
func (s *source) usageMinute(r *liveRow, now time.Time, force bool) []daemon.EventSpec {
	if r.row.LaneID == "" {
		return nil
	}
	if !force && now.UnixMilli() < r.minuteT+80_000 {
		return nil
	}
	d := r.usage
	d.Input -= r.minute.Input
	d.Output -= r.minute.Output
	d.CacheRead -= r.minute.CacheRead
	d.CacheCreation -= r.minute.CacheCreation
	d.Cost -= r.minute.Cost
	d.ActiveMs -= r.minute.ActiveMs
	d.Requests -= r.minute.Requests
	at := r.minuteT
	r.minute, r.minuteT = r.usage, minuteOf(now)
	if d.Input+d.Output+d.CacheRead+d.CacheCreation == 0 {
		return nil
	}
	cost := d.Cost
	detail := map[string]any{"request_ms_sum": d.ActiveMs / 3}
	if r.row.Provider == protocol.ProviderClaude {
		detail["lines_added"] = d.Output / 40
		detail["lines_removed"] = d.Output / 110
	}
	return []daemon.EventSpec{{Type: protocol.EventUsageMinute, At: time.UnixMilli(at + 59_999), LaneID: string(r.row.LaneID), Generation: r.row.Generation,
		Data: protocol.UsageMinute{
			MinuteAt: at, Provider: r.row.Provider, ProviderSessionID: r.row.ProviderSessionID, Generation: r.row.Generation,
			ProjectID: s.director.projectSlug(r.row.ProjectID), Model: modelName(r.row.Provider, r.row.Model),
			InputTokens: d.Input, OutputTokens: d.Output, CacheReadTokens: d.CacheRead, CacheCreationTokens: d.CacheCreation,
			CostUSD: &cost, ActiveMs: d.ActiveMs, RequestCount: max(d.Requests, 1), Detail: detail,
		}}}
}

// usageSession emits a generation's counters at most once a minute while they change, and when it ends.
func (s *source) usageSession(r *liveRow, now time.Time, final bool) []daemon.EventSpec {
	if r.row.LaneID == "" {
		return nil
	}
	if r.usage == r.sessionSent || (!final && now.Sub(r.sessionAt) < 30*time.Second) {
		return nil
	}
	r.sessionAt, r.sessionSent = now, r.usage
	cost := r.usage.Cost
	window := contextWindow(r.row.Provider)
	used := min(window-1, max(18_000, r.contextBase)+r.usage.CacheRead/40)
	pct := float64(used) * 100 / float64(window)
	return []daemon.EventSpec{{Type: protocol.EventUsageSession, At: now, LaneID: string(r.row.LaneID), Generation: r.row.Generation,
		Data: protocol.UsageSession{
			Generation: r.row.Generation, Model: modelName(r.row.Provider, r.row.Model),
			InputTokens: r.usage.Input, OutputTokens: r.usage.Output, CacheReadTokens: r.usage.CacheRead, CacheCreationTokens: r.usage.CacheCreation,
			CostUSD: &cost, Source: "transcript", ContextTokens: &used, ContextUsedTokens: &used, ContextWindowTokens: &window, ContextPct: &pct,
		}}}
}

// closeMinutes closes every open minute, as a graceful stop of atcd does.
func (s *source) closeMinutes(ctx context.Context, host daemon.Host, force bool) {
	now := s.now()
	var emit []daemon.EventSpec
	s.mu.Lock()
	for _, r := range s.rows {
		if !r.ended {
			emit = append(emit, s.usageMinute(r, now, force)...)
		}
	}
	s.mu.Unlock()
	for _, e := range emit {
		_, _ = host.Emit(context.WithoutCancel(ctx), e)
	}
}

// Snapshot returns the live rows. The source knows every session it launched, so it is always complete.
func (s *source) Snapshot() ([]protocol.SessionRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]protocol.SessionRow, 0, len(s.rows))
	for _, r := range s.rows {
		if !r.ended && r.row.TmuxTarget != "" {
			rows = append(rows, r.row)
		}
	}
	return rows, true
}

// Summary returns the live counters of every session.
func (s *source) Summary() []protocol.SummarySession {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.SummarySession, 0, len(s.rows))
	for lane, r := range s.rows {
		if r.ended || r.row.LaneID == "" {
			continue
		}
		cost := r.usage.Cost
		out = append(out, protocol.SummarySession{
			LaneID: lane, Generation: r.row.Generation, State: r.row.State, LastActivityAt: r.row.LastActivityAt,
			InputTokens: r.usage.Input, OutputTokens: r.usage.Output, CacheReadTokens: r.usage.CacheRead,
			CacheCreationTokens: r.usage.CacheCreation, CostUSD: &cost,
		})
	}
	return out
}

// AssignLanes gives observed helpers the identity assigned by the console.
func (s *source) AssignLanes(assignments []protocol.LaneAssignment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range assignments {
		for key, r := range s.rows {
			if r.row.Kind != protocol.KindObserved || r.row.PID != a.PID || r.row.ProcessStartedAt != a.ProcessStartedAt {
				continue
			}
			delete(s.rows, key)
			r.row.LaneID, r.row.Generation = protocol.NullString(a.LaneID), a.Generation
			s.rows[a.LaneID] = r
			break
		}
	}
}

// paneTargets maps the PID of each pane of the machine's managed tmux server to its target.
func (s *source) paneTargets(ctx context.Context) map[int]string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, s.tmux, "-S", s.socket, "list-panes", "-a", "-F", "#{pane_pid} #{session_name}:#{window_id}.#{pane_id}").Output()
	if err != nil {
		return nil
	}
	targets := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		pid, target, ok := strings.Cut(line, " ")
		if n, err := strconv.Atoi(pid); ok && err == nil {
			targets[n] = target
		}
	}
	return targets
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func minuteOf(t time.Time) int64 { return t.UnixMilli() / 60_000 * 60_000 }

// modelName is the model a row's short model name stands for, as the price table and the charts name it.
func modelName(provider, model string) string {
	switch {
	case provider == protocol.ProviderClaude && model == "opus":
		return "claude-opus-5-5"
	case provider == protocol.ProviderClaude && model == "sonnet":
		return "claude-sonnet-5-5"
	case provider == protocol.ProviderClaude && model == "haiku":
		return "claude-haiku-5-5"
	case model == "":
		if provider == protocol.ProviderCodex {
			return "gpt-5.5"
		}
		return "claude-sonnet-5-5"
	}
	return model
}

func contextWindow(provider string) int64 {
	if provider == protocol.ProviderCodex {
		return 272_000
	}
	return 200_000
}

func cliVersion(provider string) string {
	if provider == protocol.ProviderCodex {
		return "0.191.0"
	}
	return "2.4.18"
}
