package daemon

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// clockTicks is Linux's USER_HZ, the unit of the times in /proc/<pid>/stat: 100 on every architecture Linux runs
// atcd on.
const clockTicks = 100

// cpuDetail reads what the Machines list tells of a CPU beyond its load (worker-protocol.md, "Heartbeat"): the model,
// read once; on macOS the performance and efficiency cores; on Linux the busiest process names since the previous
// sample and whether the CPU was thermally throttled since then. It reads files and sysctls only, never starts a
// process, and keeps no argument of any process.
type cpuDetail struct {
	// Proc and Sys are the roots of /proc and /sys; empty is the system's. Tests point them at a fake tree.
	Proc, Sys string
	// Now is the clock of the process deltas. The default is time.Now.
	Now func() time.Time

	mu        sync.Mutex
	model     *string
	cores     *coreKinds
	procs     map[int]procTicks
	spare     map[int]procTicks // the previous pass's map, reused for the next read
	buf       []byte            // the read buffer of /proc/<pid>/stat, reused
	procsAt   time.Time
	throttled *uint64
}

// coreKinds are a Mac's performance and efficiency cores.
type coreKinds struct{ performance, efficiency int }

// procTicks is a process as one read of /proc/<pid>/stat gives it: its short name, its user and system time in
// clock ticks, and its start time, which tells a reused pid from the same process.
type procTicks struct {
	name  string
	ticks uint64
	start uint64
}

func (d *cpuDetail) root(sys bool) string {
	switch {
	case sys && d.Sys != "":
		return d.Sys
	case sys:
		return "/sys"
	case d.Proc != "":
		return d.Proc
	}
	return "/proc"
}

func (d *cpuDetail) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// read fills the CPU readings it can give on this system.
func (d *cpuDetail) read(ctx context.Context, r *protocol.MachineReadings) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.model == nil {
		model := protocol.CPUModel(cpuModel(ctx, d))
		d.model = &model
		d.cores = coreKindsOf(ctx)
	}
	r.CPUModel = *d.model
	if d.cores != nil {
		r.PerformanceCores, r.EfficiencyCores = new(d.cores.performance), new(d.cores.efficiency)
	}
	d.readProcesses(r)
	d.readThrottle(r)
}

// readProcesses sets the busiest process names since the previous read; the first read only remembers.
func (d *cpuDetail) readProcesses(r *protocol.MachineReadings) {
	if !hasProcFS {
		return
	}
	cur, err := readProcTicks(d.root(false), d.spare, &d.buf)
	at := d.now()
	if err != nil {
		d.procs = nil
		return
	}
	if d.procs != nil {
		r.TopProcesses = topProcesses(d.procs, cur, at.Sub(d.procsAt))
	}
	d.spare, d.procs, d.procsAt = d.procs, cur, at
}

// readThrottle says whether a thermal throttle counter of any CPU went up since the previous read. A system with no
// counters says nothing; the first read only remembers.
func (d *cpuDetail) readThrottle(r *protocol.MachineReadings) {
	if !hasProcFS {
		return
	}
	count, ok := throttleCount(d.root(true))
	if !ok {
		d.throttled = nil
		return
	}
	if d.throttled != nil {
		r.CPUThrottled = new(count > *d.throttled)
	}
	d.throttled = &count
}

// readProcTicks reads /proc/<pid>/stat of every process into out (cleared first; nil makes a new map), reading
// through *buf, which it grows as needed and keeps for the next call. A process that ends while it is read is left out.
func readProcTicks(proc string, out map[int]procTicks, buf *[]byte) (map[int]procTicks, error) {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = make(map[int]procTicks, len(entries))
	} else {
		clear(out)
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := readStat(filepath.Join(proc, e.Name(), "stat"), buf)
		if err != nil {
			continue
		}
		if p, ok := parsePidStat(string(raw)); ok {
			out[pid] = p
		}
	}
	return out, nil
}

// readStat reads a small file into *buf (up to 4 KiB, more than any stat line) and answers the bytes read.
func readStat(path string, buf *[]byte) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if cap(*buf) < 4096 {
		*buf = make([]byte, 4096)
	}
	b := (*buf)[:cap(*buf)]
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b[:n], nil
}

// parsePidStat reads the short name (field 2, in parentheses, which may hold spaces and parentheses), utime and stime
// (fields 14 and 15) and starttime (field 22) of a /proc/<pid>/stat line.
func parsePidStat(line string) (procTicks, bool) {
	open, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if open < 0 || end < open {
		return procTicks{}, false
	}
	fields := strings.Fields(line[end+1:]) // fields[0] is field 3, the state
	if len(fields) < 20 {
		return procTicks{}, false
	}
	utime, err1 := strconv.ParseUint(fields[11], 10, 64)
	stime, err2 := strconv.ParseUint(fields[12], 10, 64)
	start, err3 := strconv.ParseUint(fields[19], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return procTicks{}, false
	}
	return procTicks{name: line[open+1 : end], ticks: utime + stime, start: start}, true
}

// topProcesses sums the CPU each process name used between two reads, as a share of one thread, and answers the
// MaxTopProcesses busiest with at least 1%, busiest first. A process that is new since the previous read (its pid
// was not there, or was reused by a process with another start time) started inside the interval, so all its ticks
// belong to it, counted from its start and bounded by the interval; a name above protocol.MaxProcessCPUPct is dropped.
func topProcesses(prev, cur map[int]procTicks, elapsed time.Duration) []protocol.TopProcess {
	if elapsed <= 0 {
		return nil
	}
	seconds := elapsed.Seconds()
	window := uint64(seconds*clockTicks + 0.5) // the clock ticks of the interval
	byName := map[string]uint64{}
	for pid, p := range cur {
		used := min(p.ticks, window) // new: its ticks since its start, which is inside the interval
		if old, ok := prev[pid]; ok && old.start == p.start && old.ticks <= p.ticks {
			used = p.ticks - old.ticks
		}
		if name := protocol.ProcessName(p.name); name != "" && used > 0 {
			byName[name] += used
		}
	}
	out := make([]protocol.TopProcess, 0, len(byName))
	for name, ticks := range byName {
		pct := float64(ticks) / clockTicks / seconds * 100
		if pct >= 1 && pct <= protocol.MaxProcessCPUPct {
			out = append(out, protocol.TopProcess{Name: name, CPUPct: float64(int(pct*10+0.5)) / 10})
		}
	}
	slices.SortFunc(out, func(a, b protocol.TopProcess) int {
		if c := cmp.Compare(b.CPUPct, a.CPUPct); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	if len(out) > protocol.MaxTopProcesses {
		out = out[:protocol.MaxTopProcesses]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseCPUInfo returns the CPU model of /proc/cpuinfo: the first "model name" (x86), else "Hardware" or "Model"
// (Arm boards), else "".
func parseCPUInfo(text string) string {
	found := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if _, seen := found[key]; !seen {
			found[key] = strings.TrimSpace(value)
		}
	}
	for _, key := range []string{"model name", "Hardware", "Model"} {
		if v := found[key]; v != "" {
			return v
		}
	}
	return ""
}

// throttleCount sums the thermal throttle counters of every CPU under sys (devices/system/cpu/cpu*/thermal_throttle,
// which Intel CPUs have). false when there is none.
func throttleCount(sys string) (uint64, bool) {
	dirs, _ := filepath.Glob(filepath.Join(sys, "devices", "system", "cpu", "cpu[0-9]*", "thermal_throttle"))
	var sum uint64
	found := false
	for _, dir := range dirs {
		for _, name := range []string{"core_throttle_count", "package_throttle_count"} {
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			if n, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil {
				sum, found = sum+n, true
			}
		}
	}
	return sum, found
}
