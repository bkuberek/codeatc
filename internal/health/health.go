// Package health evaluates a machine's health from its newest heartbeat report and the minutes of its resource ring
// (metrics.md, "Machine health"). It stores nothing and imports nothing of the console.
package health

import (
	"fmt"
	"math"
	"sort"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The states of a machine's health.
const (
	StateOK       = "ok"
	StateWarning  = "warning"
	StateCritical = "critical"
	StateUnknown  = "unknown"
)

// The metrics a reason marks.
const (
	MetricCPU       = "cpu"
	MetricLoad      = "load"
	MetricMemory    = "memory"
	MetricPressure  = "pressure"
	MetricSwap      = "swap"
	MetricDisk      = "disk"
	MetricHeartbeat = "heartbeat"
)

// The codes of the reasons.
const (
	CodeCPUBusy            = "cpu_busy"
	CodeLoadHigh           = "load_high"
	CodeMemoryAvailableLow = "memory_available_low"
	CodeMemoryPressureHigh = "memory_pressure_high"
	CodeSwapUsedHigh       = "swap_used_high"
	CodeDiskFreeLow        = "disk_free_low"
	CodeUnreachable        = "unreachable"
	CodeRevoked            = "revoked"
	CodeNoReport           = "no_report"
	CodeReportStale        = "report_stale"
)

// The thresholds of metrics.md, "Thresholds". "Below" and "above" are strict.
const (
	CPUBusyPct                  = 90.0 // each minute at or above
	CPUBusyMinutes              = 10
	LoadPerCoreWarning          = 1.5
	LoadPerCoreCritical         = 3.0
	MemoryAvailableWarningPct   = 10.0
	MemoryAvailableCriticalPct  = 5.0
	MemoryPressureWarningAvg60  = 10.0
	MemoryPressureCriticalAvg60 = 25.0
	SwapUsedWarningPct          = 50.0
	SwapUsedCriticalPct         = 80.0
	SwapMemoryShortWarningPct   = 20.0 // memory available below which swap counts for a warning
	SwapMemoryShortCriticalPct  = 10.0 // and for critical
	DiskFreeWarningPct          = 15.0
	DiskFreeCriticalPct         = 5.0
)

// Machine statuses Input.Status takes, as the console's machine view gives them.
const (
	StatusReachable   = "reachable"
	StatusUnreachable = "unreachable"
	StatusRevoked     = "revoked"
)

const minuteMs = int64(60_000)

// Reason is one finding of an evaluation.
type Reason struct {
	Code   string `json:"code"`
	State  string `json:"state"`
	Metric string `json:"metric"`
	Text   string `json:"text"`
	// Path is the volume of a disk_free_low reason.
	Path string `json:"path,omitempty"`
}

// Readings are the numbers the Machines list shows, from the newest report whatever the state; each is nil when the
// report lacks what it needs.
type Readings struct {
	CPUUsedPct     *float64 `json:"cpu_used_pct"`
	LoadPerCore    *float64 `json:"load_per_core"`
	MemoryUsedPct  *float64 `json:"memory_used_pct"`
	SwapUsedPct    *float64 `json:"swap_used_pct"`
	DiskFreePctMin *float64 `json:"disk_free_pct_min"`
}

// Health is the answer of Evaluate.
type Health struct {
	State    string   `json:"state"`
	Reasons  []Reason `json:"reasons"` // never nil
	Readings Readings `json:"readings"`
}

// CPUMinute is one one-minute sample of the ring: its minute and its last cpu_used_pct.
type CPUMinute struct {
	T   int64
	Pct *float64
}

// Input is what Evaluate reads.
type Input struct {
	Status     string                   // StatusReachable, StatusUnreachable or StatusRevoked
	OS         string                   // the machine's os ("linux", "darwin", "" when unknown)
	Report     *protocol.ResourceReport // the newest report; nil without one
	ReportedAt *int64                   // when it was measured, by the console's clock
	Now        int64                    // the console's clock, epoch ms
	CPU        []CPUMinute              // the ring's one-minute samples of the last CPUBusyMinutes minutes, oldest first
}

// Evaluate answers the machine's health (metrics.md, "States", "Thresholds", "Reasons").
func Evaluate(in Input) Health {
	out := Health{Reasons: []Reason{}, Readings: readingsOf(in.Report)}
	if reason, unknown := unknownReason(in); unknown {
		out.State = StateUnknown
		out.Reasons = append(out.Reasons, reason)
		return out
	}
	m := in.Report.Machine
	reasons := out.Reasons
	reasons = appendIf(reasons, cpuBusy(in.CPU))
	reasons = appendIf(reasons, loadHigh(m))
	reasons = appendIf(reasons, memoryAvailableLow(m))
	reasons = appendIf(reasons, memoryPressureHigh(m))
	if in.OS != "darwin" {
		reasons = appendIf(reasons, swapUsedHigh(m))
	}
	reasons = append(reasons, diskFreeLow(m.Volumes)...)
	sort.SliceStable(reasons, func(i, j int) bool {
		if a, b := stateRank(reasons[i].State), stateRank(reasons[j].State); a != b {
			return a < b
		}
		return metricRank(reasons[i].Metric) < metricRank(reasons[j].Metric)
	})
	out.Reasons = reasons
	out.State = StateOK
	for _, r := range reasons {
		if r.State == StateCritical {
			out.State = StateCritical
			break
		}
		out.State = StateWarning
	}
	return out
}

func appendIf(reasons []Reason, r *Reason) []Reason {
	if r == nil {
		return reasons
	}
	return append(reasons, *r)
}

// stateRank orders the states of reasons, the most severe first.
func stateRank(state string) int {
	if state == StateCritical {
		return 0
	}
	return 1
}

// metricRank orders the metrics of reasons within a state.
func metricRank(metric string) int {
	switch metric {
	case MetricCPU:
		return 0
	case MetricLoad:
		return 1
	case MetricMemory:
		return 2
	case MetricPressure:
		return 3
	case MetricSwap:
		return 4
	case MetricDisk:
		return 5
	}
	return 6
}

// unknownReason says why the console cannot tell, the first that applies.
func unknownReason(in Input) (Reason, bool) {
	unknown := func(code, text string) (Reason, bool) {
		return Reason{Code: code, State: StateUnknown, Metric: MetricHeartbeat, Text: text}, true
	}
	switch {
	case in.Status == StatusRevoked:
		return unknown(CodeRevoked, "The machine is revoked.")
	case in.Status != StatusReachable:
		return unknown(CodeUnreachable, "No heartbeat for 30 seconds.")
	case in.Report == nil || (in.Report.Machine.Cores == 0 && in.Report.Machine.MemoryTotalBytes == 0):
		return unknown(CodeNoReport, "No report from atcd yet.")
	case in.ReportedAt == nil || in.Now-*in.ReportedAt > protocol.MachineStaleAfter.Milliseconds():
		return unknown(CodeReportStale, "The newest report is more than 30 seconds old.")
	}
	return Reason{}, false
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }
func round2(x float64) float64 { return math.Round(x*100) / 100 }

// readingsOf derives the readings of a report; all nil without one.
func readingsOf(report *protocol.ResourceReport) Readings {
	var out Readings
	if report == nil {
		return out
	}
	m := report.Machine
	if m.CPUUsedPct != nil {
		out.CPUUsedPct = ptr(round1(*m.CPUUsedPct))
	}
	if m.Cores > 0 {
		out.LoadPerCore = ptr(round2(m.Load5 / float64(m.Cores)))
	}
	if m.MemoryTotalBytes > 0 {
		out.MemoryUsedPct = ptr(round1(100 * float64(m.MemoryTotalBytes-m.MemoryAvailableBytes) / float64(m.MemoryTotalBytes)))
	}
	if m.SwapTotalBytes != nil && *m.SwapTotalBytes > 0 && m.SwapUsedBytes != nil {
		out.SwapUsedPct = ptr(round1(100 * float64(*m.SwapUsedBytes) / float64(*m.SwapTotalBytes)))
	}
	for _, v := range m.Volumes {
		if v.TotalBytes <= 0 {
			continue
		}
		free := 100 * float64(v.FreeBytes) / float64(v.TotalBytes)
		if out.DiskFreePctMin == nil || free < *out.DiskFreePctMin {
			out.DiskFreePctMin = &free
		}
	}
	if out.DiskFreePctMin != nil {
		out.DiskFreePctMin = ptr(round1(*out.DiskFreePctMin))
	}
	return out
}

func ptr[T any](v T) *T { return &v }

// cpuBusy: each of the last CPUBusyMinutes minutes, ending with the newest sample's, has cpu_used_pct at or above the
// threshold.
func cpuBusy(minutes []CPUMinute) *Reason {
	if len(minutes) == 0 {
		return nil
	}
	newest := minutes[len(minutes)-1]
	byMinute := make(map[int64]*float64, len(minutes))
	for _, s := range minutes {
		byMinute[s.T] = s.Pct
	}
	for k := range CPUBusyMinutes {
		pct := byMinute[newest.T-int64(k)*minuteMs]
		if pct == nil || *pct < CPUBusyPct {
			return nil
		}
	}
	return &Reason{
		Code: CodeCPUBusy, State: StateWarning, Metric: MetricCPU,
		Text: fmt.Sprintf("CPU at %g%% or more for the last %d minutes (now %.1f%%).", CPUBusyPct, CPUBusyMinutes, *newest.Pct),
	}
}

func loadHigh(m protocol.MachineReport) *Reason {
	if m.Cores <= 0 {
		return nil
	}
	per := m.Load5 / float64(m.Cores)
	state, limit := StateWarning, LoadPerCoreWarning
	switch {
	case per > LoadPerCoreCritical:
		state, limit = StateCritical, LoadPerCoreCritical
	case per > LoadPerCoreWarning:
	default:
		return nil
	}
	return &Reason{
		Code: CodeLoadHigh, State: state, Metric: MetricLoad,
		Text: fmt.Sprintf("Load %.2f per core over 5 minutes (%.1f on %d cores), above %g.", per, m.Load5, m.Cores, limit),
	}
}

// memoryAvailablePct is the share of memory available, and false when the report has no memory total.
func memoryAvailablePct(m protocol.MachineReport) (float64, bool) {
	if m.MemoryTotalBytes <= 0 {
		return 0, false
	}
	return 100 * float64(m.MemoryAvailableBytes) / float64(m.MemoryTotalBytes), true
}

func memoryAvailableLow(m protocol.MachineReport) *Reason {
	pct, ok := memoryAvailablePct(m)
	if !ok {
		return nil
	}
	state, limit := StateWarning, MemoryAvailableWarningPct
	switch {
	case pct < MemoryAvailableCriticalPct:
		state, limit = StateCritical, MemoryAvailableCriticalPct
	case pct < MemoryAvailableWarningPct:
	default:
		return nil
	}
	return &Reason{
		Code: CodeMemoryAvailableLow, State: state, Metric: MetricMemory,
		Text: fmt.Sprintf("Memory available %.1f%% (%s of %s), below %g%%.", pct, bytes(m.MemoryAvailableBytes), bytes(m.MemoryTotalBytes), limit),
	}
}

// memoryPressureHigh reads the 60-second pressure when the report has it, and the system's level otherwise.
func memoryPressureHigh(m protocol.MachineReport) *Reason {
	reason := func(state, text string) *Reason {
		return &Reason{Code: CodeMemoryPressureHigh, State: state, Metric: MetricPressure, Text: text}
	}
	if avg := m.MemoryPressureSomeAvg60; avg != nil {
		switch {
		case *avg > MemoryPressureCriticalAvg60:
			return reason(StateCritical, fmt.Sprintf("Memory pressure %.1f%% over the last minute, above %g%%.", *avg, MemoryPressureCriticalAvg60))
		case *avg > MemoryPressureWarningAvg60:
			return reason(StateWarning, fmt.Sprintf("Memory pressure %.1f%% over the last minute, above %g%%.", *avg, MemoryPressureWarningAvg60))
		}
		return nil
	}
	switch m.MemoryPressure {
	case protocol.PressureCritical:
		return reason(StateCritical, fmt.Sprintf("The system reports memory pressure %s.", m.MemoryPressure))
	case protocol.PressureWarn:
		return reason(StateWarning, fmt.Sprintf("The system reports memory pressure %s.", m.MemoryPressure))
	}
	return nil
}

// swapUsedHigh counts swap only while memory is short; the caller leaves macOS out.
func swapUsedHigh(m protocol.MachineReport) *Reason {
	if m.SwapTotalBytes == nil || *m.SwapTotalBytes <= 0 || m.SwapUsedBytes == nil {
		return nil
	}
	avail, ok := memoryAvailablePct(m)
	if !ok {
		return nil
	}
	used := 100 * float64(*m.SwapUsedBytes) / float64(*m.SwapTotalBytes)
	var state string
	var limit float64
	switch {
	case used > SwapUsedCriticalPct && avail < SwapMemoryShortCriticalPct:
		state, limit = StateCritical, SwapUsedCriticalPct
	case used > SwapUsedWarningPct && avail < SwapMemoryShortWarningPct:
		state, limit = StateWarning, SwapUsedWarningPct
	default:
		return nil
	}
	return &Reason{
		Code: CodeSwapUsedHigh, State: state, Metric: MetricSwap,
		Text: fmt.Sprintf("Swap %.1f%% used (%s of %s) while memory available is %.1f%%, above %g%%.",
			used, bytes(*m.SwapUsedBytes), bytes(*m.SwapTotalBytes), avail, limit),
	}
}

// diskFreeLow gives one reason per volume below the thresholds, in the volumes' order.
func diskFreeLow(volumes []protocol.Volume) []Reason {
	var out []Reason
	for _, v := range volumes {
		if v.TotalBytes <= 0 {
			continue
		}
		free := 100 * float64(v.FreeBytes) / float64(v.TotalBytes)
		var state string
		var limit float64
		switch {
		case free < DiskFreeCriticalPct:
			state, limit = StateCritical, DiskFreeCriticalPct
		case free < DiskFreeWarningPct:
			state, limit = StateWarning, DiskFreeWarningPct
		default:
			continue
		}
		out = append(out, Reason{
			Code: CodeDiskFreeLow, State: state, Metric: MetricDisk, Path: v.Path,
			Text: fmt.Sprintf("Disk %.1f%% free at %s (%s of %s), below %g%%.", free, v.Path, bytes(v.FreeBytes), bytes(v.TotalBytes), limit),
		})
	}
	return out
}

// bytes writes a size as the UI's bytes unit does: GiB with one decimal, MiB below 1 GiB.
func bytes(n int64) string {
	const gib = int64(1) << 30
	if n >= gib {
		return fmt.Sprintf("%.1f GiB", float64(n)/float64(gib))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/float64(1<<20))
}
