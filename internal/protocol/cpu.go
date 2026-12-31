package protocol

import (
	"errors"
	"strings"
)

// Bounds of the CPU readings of a resource report (worker-protocol.md, "Heartbeat").
const (
	// MaxCPUModelLen bounds the CPU model.
	MaxCPUModelLen = 96
	// MaxProcessNameLen bounds a process name: Linux keeps 15 bytes of it.
	MaxProcessNameLen = 32
	// MaxTopProcesses is how many process names a report holds at most.
	MaxTopProcesses = 3
	// maxCoreCount bounds a count of cores.
	maxCoreCount = 4096
	// MaxProcessCPUPct bounds a top process's cpu_pct: every one of the most cores a report holds, fully busy.
	MaxProcessCPUPct = 100 * maxCoreCount
)

// TopProcess is one of the busiest process names of a machine and its CPU since the previous report, as a share of
// one thread: 200 is two threads' worth. The name is the kernel's short name of the program (Linux's comm), never its
// arguments, which can hold prompts; processes of one name are summed.
type TopProcess struct {
	Name   string  `json:"name"`
	CPUPct float64 `json:"cpu_pct"`
}

// printable keeps the printable ASCII of s, with each run of spaces as one space and none at the ends, cut to limit
// bytes. Anything else a system or a process reports (control characters, other bytes) goes.
func printable(s string, limit int) string {
	var b strings.Builder
	space := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			space = b.Len() > 0
		case c > ' ' && c < 0x7f:
			if space {
				b.WriteByte(' ')
				space = false
			}
			b.WriteByte(c)
		}
		if b.Len() >= limit {
			break
		}
	}
	return strings.TrimSpace(b.String()[:min(b.Len(), limit)])
}

// CPUModel returns a CPU model as a report carries it: printable ASCII, spaces collapsed, at most MaxCPUModelLen bytes.
func CPUModel(s string) string { return printable(s, MaxCPUModelLen) }

// ProcessName returns a process name as a report carries it: printable ASCII, spaces collapsed, at most
// MaxProcessNameLen bytes. "" means the name has nothing to show.
func ProcessName(s string) string { return printable(s, MaxProcessNameLen) }

// CleanTopProcesses drops, in place, each top process a report may not carry (an empty or unclean name, a cpu_pct
// outside 0 to MaxProcessCPUPct or not a number) and the entries past MaxTopProcesses, so that one bad entry an atcd
// measured wrongly never costs the whole report. It reports whether it dropped any.
func (r *MachineReadings) CleanTopProcesses() bool {
	kept := r.TopProcesses[:0]
	for _, p := range r.TopProcesses {
		if p.Name != "" && p.Name == ProcessName(p.Name) && p.CPUPct >= 0 && p.CPUPct <= MaxProcessCPUPct && len(kept) < MaxTopProcesses {
			kept = append(kept, p)
		}
	}
	dropped := len(kept) != len(r.TopProcesses)
	if len(kept) == 0 {
		kept = nil
	}
	r.TopProcesses = kept
	return dropped
}

func (r MachineReadings) validateCPU() error {
	if r.CPUModel != CPUModel(r.CPUModel) {
		return errors.New("cpu_model is printable ASCII of at most 96 bytes")
	}
	for _, n := range []*int{r.PerformanceCores, r.EfficiencyCores} {
		if n != nil && (*n < 0 || *n > maxCoreCount) {
			return errors.New("performance_cores and efficiency_cores are from 0 to 4096")
		}
	}
	if len(r.TopProcesses) > MaxTopProcesses {
		return errors.New("top_processes holds at most 3")
	}
	for _, p := range r.TopProcesses {
		if p.Name == "" || p.Name != ProcessName(p.Name) {
			return errors.New("a top process name is printable ASCII of 1 to 32 bytes")
		}
		if !(p.CPUPct >= 0 && p.CPUPct <= MaxProcessCPUPct) {
			return errors.New("a top process cpu_pct is from 0 to 100 per thread")
		}
	}
	return nil
}
