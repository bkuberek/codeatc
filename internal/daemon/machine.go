package daemon

import (
	"context"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// providerProbeEvery is how often atcd asks the provider CLIs for their versions (worker-protocol.md,
// "Heartbeat"): at session open, and then every 10 minutes.
const providerProbeEvery = 10 * time.Minute

// Machine is what atcd knows of its own machine: the manifest it advertises at session open, the resource report
// the heartbeat carries, and the warnings that discovery and the receiver raise. It is safe for concurrent use.
type Machine struct {
	prober  *Prober
	sampler Sampler
	now     func() time.Time
	log     *slog.Logger

	mu        sync.Mutex
	tmux      protocol.TmuxInfo
	providers []protocol.ProviderInfo
	probedAt  time.Time
	// checkedAt is when the provider CLIs were last asked, by the periodic probe or by Recheck.
	checkedAt   time.Time
	pending     *measured
	counter     int64
	warnings    map[string]bool
	rejects     int
	available   *bool
	osVersionIs string
	// facts, when set, replace what the manifest says of the host (Config.Facts).
	facts *Facts
	// checkouts is the last check of each repository of the registry, nil before the first (SetCheckouts).
	checkouts []checkedCheckout
	// worktrees is the last count of the worktree root, nil before the first (SetWorktrees), and worktreesAt when it
	// ran.
	worktrees   *protocol.WorktreeUsage
	worktreesAt time.Time
}

// checkedCheckout is a repository's checkout as atcd last found it, and when.
type checkedCheckout struct {
	status protocol.CheckoutStatus
	at     time.Time
}

// SetCheckouts keeps the last check of the registry's checkouts for the reports.
func (m *Machine) SetCheckouts(statuses []protocol.CheckoutStatus, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.checkouts = make([]checkedCheckout, len(statuses))
	for i, s := range statuses {
		m.checkouts[i] = checkedCheckout{status: s, at: at}
	}
}

// SetWorktrees keeps the count of the worktree root that ran at at, for the next reports.
func (m *Machine) SetWorktrees(usage protocol.WorktreeUsage, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.worktrees, m.worktreesAt = &usage, at
}

// worktreesChecked returns the last count of the worktree root with its age at now; nil before the first. The caller
// holds the lock.
func (m *Machine) worktreesChecked(now time.Time) *protocol.WorktreeUsage {
	if m.worktrees == nil {
		return nil
	}
	usage := *m.worktrees
	usage.CheckedAgeMs = max(now.Sub(m.worktreesAt).Milliseconds(), 0)
	return &usage
}

// checkoutsChecked returns the checkouts with their check age at now; nil before the first check. The caller holds
// the lock.
func (m *Machine) checkoutsChecked(now time.Time) []protocol.CheckoutStatus {
	if m.checkouts == nil {
		return nil
	}
	out := make([]protocol.CheckoutStatus, len(m.checkouts))
	for i, c := range m.checkouts {
		out[i] = c.status
		out[i].CheckedAgeMs = max(now.Sub(c.at).Milliseconds(), 0)
	}
	return out
}

// Facts are what a manifest says of the host: its name, system and architecture. Only the demo sets them (demo.md,
// "Machines"), so that several daemons on one host present the invented machines of its fleet.
type Facts struct {
	Hostname, OS, OSVersion, Arch string
}

// measured is a report that the console has not acknowledged.
type measured struct {
	id     int64
	at     time.Time
	report protocol.ResourceReport
}

// NewMachine returns the machine of a prober and a sampler.
func NewMachine(prober *Prober, sampler Sampler, now func() time.Time, log *slog.Logger) *Machine {
	if now == nil {
		now = time.Now
	}
	return &Machine{prober: prober, sampler: sampler, now: now, log: log, warnings: map[string]bool{}}
}

// manifestProbeAge is how old a probe may be when a session opens. A session that cannot open is tried again with
// backoff, and each try need not start every tool again.
const manifestProbeAge = time.Minute

// probe asks tmux and the provider CLIs what they are, unless that was done within maxAge.
func (m *Machine) probe(ctx context.Context, maxAge time.Duration) {
	m.mu.Lock()
	fresh := !m.probedAt.IsZero() && m.now().Sub(m.probedAt) < maxAge
	m.mu.Unlock()
	if fresh {
		return
	}
	tmux := m.prober.Tmux(ctx)
	providers := []protocol.ProviderInfo{
		m.prober.Provider(ctx, protocol.ProviderClaude),
		m.prober.Provider(ctx, protocol.ProviderCodex),
	}
	m.SetWarning(protocol.WarnEnvRefused, m.prober.EnvRefused(ctx))
	m.mu.Lock()
	m.tmux, m.providers, m.probedAt, m.checkedAt = tmux, providers, m.now(), m.now()
	if m.osVersionIs == "" {
		m.osVersionIs = osVersion(ctx)
	}
	m.mu.Unlock()
}

// Recheck asks the provider CLIs again now, whatever the age of the last probe, and keeps the answer for the next
// report (terminal.md, "Provider sign-in"). It returns what it found, each with a check age of zero.
func (m *Machine) Recheck(ctx context.Context) []protocol.ProviderInfo {
	providers := []protocol.ProviderInfo{
		m.prober.Provider(ctx, protocol.ProviderClaude),
		m.prober.Provider(ctx, protocol.ProviderCodex),
	}
	m.SetWarning(protocol.WarnEnvRefused, m.prober.EnvRefused(ctx))
	m.mu.Lock()
	m.providers, m.checkedAt = providers, m.now()
	m.mu.Unlock()
	out := slices.Clone(providers)
	zero := int64(0)
	for i := range out {
		out[i].CheckedAgeMs = &zero
	}
	return out
}

// providersChecked returns the providers with their check age at now. The caller holds the lock.
func (m *Machine) providersChecked(now time.Time) []protocol.ProviderInfo {
	out := slices.Clone(m.providers)
	if m.checkedAt.IsZero() {
		return out
	}
	age := max(now.Sub(m.checkedAt).Milliseconds(), 0)
	for i := range out {
		out[i].CheckedAgeMs = &age
	}
	return out
}

// Manifest probes the tools and returns what the session open advertises.
func (m *Machine) Manifest(ctx context.Context) protocol.Manifest {
	m.probe(ctx, manifestProbeAge)
	hostname, err := ShortHostName()
	if err != nil || hostname == "" {
		hostname = "unknown"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	manifest := protocol.Manifest{
		Hostname: hostname, OS: runtime.GOOS, OSVersion: m.osVersionIs, Arch: runtime.GOARCH,
		Tmux: m.tmux, Providers: slices.Clone(m.providers),
	}
	if f := m.facts; f != nil {
		manifest.Hostname, manifest.OS, manifest.OSVersion, manifest.Arch = f.Hostname, f.OS, f.OSVersion, f.Arch
	}
	return manifest
}

// Availability is the machine's capacity, and whether it changed since atcd last looked.
type Availability struct {
	Capacity protocol.Capacity
	// Changed is true the first time the machine is found unavailable and whenever the capacity flips; a machine that
	// is available from the start changes nothing, because the console assumes it is.
	Changed bool
}

// Measure samples the machine and keeps a report for the next heartbeat. A sample that failed in part still
// makes a report (its measures that failed are zero and its memory pressure is unknown).
func (m *Machine) Measure(ctx context.Context, interval time.Duration, sessionsRunning int) Availability {
	m.probe(ctx, providerProbeEvery)
	sample, err := m.sampler.Sample(ctx)
	if err != nil {
		m.log.Warn("the machine could not be measured in full", "error", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	capacity := Capacity(sample, m.tmux.Present)
	report := protocol.ResourceReport{
		IntervalMs:      interval.Milliseconds(),
		Machine:         protocol.MachineReport{Cores: sample.Cores, MachineLoad: sample.Load, MachineReadings: sample.Readings, Volumes: nonNilVolumes(sample.Volumes)},
		Providers:       m.providersChecked(m.now()),
		SessionsRunning: sessionsRunning,
		Capacity:        capacity,
		Warnings:        m.warningList(),
		ParseRejects:    m.rejects,
		Checkouts:       m.checkoutsChecked(m.now()),
		Worktrees:       m.worktreesChecked(m.now()),
	}
	m.counter++
	m.pending = &measured{id: m.counter, at: m.now(), report: report}

	// A machine that is available from the start changes nothing, because the console assumes it is.
	changed := !capacity.Available
	if m.available != nil {
		changed = *m.available != capacity.Available
	}
	available := capacity.Available
	m.available = &available
	return Availability{Capacity: capacity, Changed: changed}
}

func nonNilVolumes(v []protocol.Volume) []protocol.Volume {
	if v == nil {
		return []protocol.Volume{}
	}
	return v
}

// PendingReport returns the report that the console has not acknowledged, dated as the heartbeat that carries it
// will be: AgeMs is how long ago it was measured. The id says which report it is, for ReportDelivered. It returns
// nil when nothing was measured since the last answered heartbeat.
func (m *Machine) PendingReport() (*protocol.ResourceReport, int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		return nil, 0
	}
	report := m.pending.report
	report.AgeMs = max(0, m.now().Sub(m.pending.at).Milliseconds())
	// Warnings and rejects may have changed since the measurement.
	report.Warnings, report.ParseRejects = m.warningList(), m.rejects
	return &report, m.pending.id
}

// ReportDelivered says the console kept the report with this id. A report measured since stays pending.
func (m *Machine) ReportDelivered(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending != nil && m.pending.id == id {
		m.pending = nil
	}
}

// warningList returns the raised warnings in a stable order. The caller holds the lock.
func (m *Machine) warningList() []string {
	var list []string
	for code, on := range m.warnings {
		if on {
			list = append(list, code)
		}
	}
	slices.Sort(list)
	return list
}

// SetWarning raises or clears a machine warning.
func (m *Machine) SetWarning(code string, active bool) {
	if !protocol.ValidWarning(code) {
		m.log.Warn("ignored a malformed machine warning", "code", code)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if active {
		m.warnings[code] = true
	} else {
		delete(m.warnings, code)
	}
}

// Warnings returns the warnings that are raised now.
func (m *Machine) Warnings() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.warningList()
}

// SetParseRejects sets the count of records discovery rejected in the last hour.
func (m *Machine) SetParseRejects(count int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rejects = max(0, count)
}
