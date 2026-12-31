package daemon

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The capacity thresholds of worker-protocol.md, "Heartbeat".
const (
	// memoryLowBytes is the available memory below which a machine takes no workers.
	memoryLowBytes = 4 << 30
	// diskLowBytes is the free space of the home volume below which a machine takes no workers.
	diskLowBytes = 10 << 30
	// pressureWarnAvg10 and pressureCriticalAvg10 are the thresholds of Linux's "some avg10" memory pressure.
	pressureWarnAvg10     = 10.0
	pressureCriticalAvg10 = 40.0
)

const (
	// diskDeadline is how long the disk part of a measurement may take (worker-protocol.md, "Heartbeat").
	diskDeadline = 2 * time.Second
	// maxRootPaths is how many distinct registry paths atcd looks at for volumes.
	maxRootPaths = 64
)

// Sample is one measurement of the machine, which atcd turns into the resource report.
type Sample struct {
	Cores    int
	Load     protocol.MachineLoad
	Readings protocol.MachineReadings
	Volumes  []protocol.Volume
}

// Sampler measures the machine.
type Sampler interface {
	Sample(ctx context.Context) (Sample, error)
}

// SystemSampler measures this machine: load, CPU, memory, swap, pressure and uptime from the system, and the free
// space of the volumes that hold the home directory, the worktrees and the checkouts.
type SystemSampler struct {
	// Home is the home directory, whose volume is the one that capacity looks at.
	Home string
	// Worktrees is the default worktree root, <home>/development/.worktrees, and WorktreeRoot the machine's root of
	// desired state, which takes its place when it names one (terminal.md, "Worktrees").
	Worktrees    string
	WorktreeRoot func() string
	// Roots returns the checkout and folder paths of the project registry; nil reads none.
	Roots func() []string

	probe     fsProbe // nil means systemProbe{}
	cpu       cpuState
	cpuDetail cpuDetail
	disk      diskStep
}

// NewSystemSampler returns the sampler of this machine.
func NewSystemSampler(home string) *SystemSampler {
	return &SystemSampler{Home: home, Worktrees: protocol.WorktreeRoot(home)}
}

// Sample reads load, CPU, memory, swap, pressure, uptime and disks. A measure that cannot be read is absent from
// the sample (load, memory and disks stay at zero), and a memory that cannot be read says its pressure is unknown;
// the error names what failed, and the sample is still worth sending.
func (s *SystemSampler) Sample(ctx context.Context) (Sample, error) {
	sample := Sample{Cores: runtime.NumCPU()}
	var errs []error
	load1, load5, load15, err := readLoad(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("load: %w", err))
	}
	sample.Load.Load1, sample.Load.Load5, sample.Load.Load15 = load1, load5, load15
	memory, err := readMemory(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("memory: %w", err))
		memory.Pressure = protocol.PressureUnknown
	}
	sample.Load.MemoryTotalBytes, sample.Load.MemoryAvailableBytes = memory.Total, memory.Available
	sample.Load.MemoryPressure, sample.Load.MemoryPressureSomeAvg10 = memory.Pressure, memory.SomeAvg10
	readings := &sample.Readings
	readings.SwapTotalBytes, readings.SwapUsedBytes, readings.MemoryPressureSomeAvg60 = memory.SwapTotal, memory.SwapUsed, memory.SomeAvg60
	if readings.CPUUsedPct, err = readCPU(ctx, &s.cpu); err != nil {
		errs = append(errs, fmt.Errorf("cpu: %w", err))
	}
	cpu, io := readPressures(ctx)
	if cpu != nil {
		readings.CPUPressureSomeAvg10, readings.CPUPressureSomeAvg60 = &cpu.Avg10, &cpu.Avg60
		if cpu.HasAvg300 {
			readings.CPUPressureSomeAvg300 = &cpu.Avg300
		}
	}
	if io != nil {
		readings.IOPressureSomeAvg10, readings.IOPressureSomeAvg60 = &io.Avg10, &io.Avg60
		if io.HasAvg300 {
			readings.IOPressureSomeAvg300 = &io.Avg300
		}
	}
	s.cpuDetail.read(ctx, readings)
	if readings.UptimeMs, err = readUptime(ctx); err != nil {
		errs = append(errs, fmt.Errorf("uptime: %w", err))
	}
	volumes, err := s.disk.measure(diskDeadline, func() ([]protocol.Volume, error) {
		var roots []string
		if s.Roots != nil {
			roots = s.Roots()
		}
		probe := s.probe
		if probe == nil {
			probe = systemProbe{}
		}
		worktrees := s.Worktrees
		if s.WorktreeRoot != nil {
			if root := s.WorktreeRoot(); root != "" {
				worktrees = root
			}
		}
		return volumesOf(volumeCandidates(s.Home, worktrees, roots), probe)
	})
	if err != nil {
		errs = append(errs, fmt.Errorf("disk: %w", err))
	}
	sample.Volumes = volumes
	return sample, errors.Join(errs...)
}

// memoryReading is what the system says of memory.
type memoryReading struct {
	Total, Available int64
	Pressure         string
	// SomeAvg10 and SomeAvg60 are absent on macOS, where only the level exists.
	SomeAvg10, SomeAvg60 *float64
	// SwapTotal and SwapUsed are absent when the system does not say.
	SwapTotal, SwapUsed *int64
}

// cpuTimes are cumulative CPU times in clock ticks: those of /proc/stat's cpu line, or Mach's carried on to 64 bits.
type cpuTimes struct{ busy, total uint64 }

// cpuState keeps the previous CPU reading between two measurements.
type cpuState struct {
	mu   sync.Mutex
	prev *cpuTimes
}

// step stores a reading and answers the busy share since the previous one; nil on the first reading and when the
// counters did not move forward.
func (c *cpuState) step(next cpuTimes) *float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stepLocked(next)
}

// stepMach takes a reading of Mach's CPU ticks with read and answers as step does; an error of read stores nothing.
// read runs under the state's lock, so concurrent callers store their readings in the order they took them: an older
// reading stored after a newer one would look like a wrap of every counter. The counters wrap at 2^32, and each is
// carried on from the previous reading, so a wrap between two readings counts as the ticks it took; two readings less
// than 2^32 ticks apart, which a heartbeat interval always is, give the right share.
func (c *cpuState) stepMach(read func() (machCPUTicks, error)) (*float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ticks, err := read()
	if err != nil {
		return nil, err
	}
	busy, total := ticks.times()
	next := cpuTimes{busy: uint64(busy), total: uint64(total)}
	if c.prev != nil {
		next = cpuTimes{busy: carry32(c.prev.busy, busy), total: carry32(c.prev.total, total)}
	}
	return c.stepLocked(next), nil
}

// carry32 is the 64-bit value of a counter that wraps at 2^32: prev is its previous 64-bit value and next its new
// 32-bit one.
func carry32(prev uint64, next uint32) uint64 { return prev + uint64(next-uint32(prev)) }

// stepLocked is step with c.mu held.
func (c *cpuState) stepLocked(next cpuTimes) *float64 {
	prev := c.prev
	c.prev = &next
	if prev == nil {
		return nil
	}
	if share, ok := cpuShare(*prev, next); ok {
		return &share
	}
	return nil
}

// parseProcStat reads the cpu line of /proc/stat: busy is user+nice+system+irq+softirq+steal, total adds idle+iowait
// (fields 1-8; guest and guest_nice are already in user and nice).
func parseProcStat(text string) (cpuTimes, error) {
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(line, "cpu ")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 4 {
			return cpuTimes{}, errors.New("the cpu line of stat has fewer than four numbers")
		}
		var v [8]uint64
		for i := 0; i < len(v) && i < len(fields); i++ {
			n, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				return cpuTimes{}, fmt.Errorf("stat: %w", err)
			}
			v[i] = n
		}
		user, nice, system, idle, iowait, irq, softirq, steal := v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]
		busy := user + nice + system + irq + softirq + steal
		return cpuTimes{busy: busy, total: busy + idle + iowait}, nil
	}
	return cpuTimes{}, errors.New("stat has no cpu line")
}

// cpuShare is the busy share between two readings, 0 to 100, rounded to one decimal; false when total did not grow
// or a counter went backwards.
func cpuShare(prev, next cpuTimes) (float64, bool) {
	if next.total <= prev.total || next.busy < prev.busy {
		return 0, false
	}
	share := 100 * float64(next.busy-prev.busy) / float64(next.total-prev.total)
	return min(100, round1(share)), true
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// meminfo is what /proc/meminfo says of memory and swap, in bytes.
type meminfo struct {
	Total, Available    int64
	SwapTotal, SwapFree int64
	// HasSwap is true when SwapTotal and SwapFree were both present.
	HasSwap bool
}

// parseMeminfo reads MemTotal, MemAvailable, SwapTotal and SwapFree of /proc/meminfo.
func parseMeminfo(text string) (meminfo, error) {
	var out meminfo
	var haveTotal, haveAvailable, haveSwapTotal, haveSwapFree bool
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		name, rest, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		kb, parseErr := strconv.ParseInt(fields[0], 10, 64)
		if parseErr != nil {
			continue
		}
		switch name {
		case "MemTotal":
			out.Total, haveTotal = kb*1024, true
		case "MemAvailable":
			out.Available, haveAvailable = kb*1024, true
		case "SwapTotal":
			out.SwapTotal, haveSwapTotal = kb*1024, true
		case "SwapFree":
			out.SwapFree, haveSwapFree = kb*1024, true
		}
	}
	if !haveTotal || !haveAvailable {
		return meminfo{}, errors.New("meminfo has no MemTotal or MemAvailable")
	}
	out.HasSwap = haveSwapTotal && haveSwapFree
	return out, nil
}

// pressureSome is the "some" line of a /proc/pressure file: the share of time at least one task stalled, over 10 and
// 60 seconds.
// pressureSome is the "some" line of a pressure file; Avg300 is absent (HasAvg300 false) from a line without it.
type pressureSome struct {
	Avg10, Avg60, Avg300 float64
	HasAvg300            bool
}

// parsePressure reads the "some" line of a /proc/pressure file.
func parsePressure(text string) (pressureSome, error) {
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(line, "some ")
		if !ok {
			continue
		}
		var out pressureSome
		var have10, have60 bool
		for _, field := range strings.Fields(rest) {
			if value, ok := strings.CutPrefix(field, "avg10="); ok {
				v, err := strconv.ParseFloat(value, 64)
				if err != nil {
					return pressureSome{}, err
				}
				out.Avg10, have10 = v, true
			}
			if value, ok := strings.CutPrefix(field, "avg60="); ok {
				v, err := strconv.ParseFloat(value, 64)
				if err != nil {
					return pressureSome{}, err
				}
				out.Avg60, have60 = v, true
			}
			if value, ok := strings.CutPrefix(field, "avg300="); ok {
				if v, err := strconv.ParseFloat(value, 64); err == nil && v >= 0 && v <= 100 {
					out.Avg300, out.HasAvg300 = v, true
				}
			}
		}
		if have10 && have60 {
			return out, nil
		}
	}
	return pressureSome{}, errors.New("the pressure file has no some avg10 and avg60")
}

// parseUptime reads the first number of /proc/uptime, in milliseconds.
func parseUptime(text string) (int64, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return 0, errors.New("uptime is empty")
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return 0, fmt.Errorf("uptime %q is not a duration", fields[0])
	}
	return int64(math.Round(seconds * 1000)), nil
}

// machCPUTicks is Mach's host_cpu_load_info, which host_statistics gives for HOST_CPU_LOAD_INFO: the ticks the cores
// spent in each state since boot, summed over the cores, in the order CPU_STATE_USER, CPU_STATE_SYSTEM,
// CPU_STATE_IDLE, CPU_STATE_NICE. Each is a natural_t, 32 bits, and wraps.
type machCPUTicks [4]uint32

// times are busy (user + system + nice) and total (busy + idle), modulo 2^32 like the counters.
func (t machCPUTicks) times() (busy, total uint32) {
	busy = t[0] + t[1] + t[3]
	return busy, busy + t[2]
}

// decodeSwapUsage decodes struct xsw_usage { u_int64_t xsu_total, xsu_avail, xsu_used; u_int32_t xsu_pagesize;
// boolean_t xsu_encrypted; } as sysctl vm.swapusage gives it (native endian, at least 24 bytes).
func decodeSwapUsage(raw []byte) (total, used int64, err error) {
	const want = 3 * 8
	if len(raw) < want {
		return 0, 0, fmt.Errorf("vm.swapusage is %d bytes, want at least %d", len(raw), want)
	}
	t, u := binary.NativeEndian.Uint64(raw[0:8]), binary.NativeEndian.Uint64(raw[16:24])
	if t > math.MaxInt64 || u > math.MaxInt64 {
		return 0, 0, errors.New("vm.swapusage is out of range")
	}
	return int64(t), int64(u), nil
}

// volumeCandidate is a path to look at for a volume, and the role the path gives it.
type volumeCandidate struct{ path, role string }

// fsProbe answers what volumes need of a path; tests fake it.
type fsProbe interface {
	// Device is the device that holds the path (st_dev).
	Device(path string) (uint64, error)
	// Space is the free bytes an unprivileged user can still write (f_bavail) and the filesystem's size (f_blocks),
	// each times f_bsize.
	Space(path string) (free, total int64, err error)
}

// systemProbe asks the operating system.
type systemProbe struct{}

func (systemProbe) Space(path string) (free, total int64, err error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	// Bsize is int64 on Linux and uint32 on macOS, and Bavail and Blocks are uint64 on both.
	block := uint64(fs.Bsize) //nolint:gosec // a block size is positive
	return int64(fs.Bavail * block), int64(fs.Blocks * block), nil
}

// volumeCandidates is home, the worktree root (or its nearest existing parent up to home), then the registry paths,
// absolute only, deduplicated by string, at most maxRootPaths of them.
func volumeCandidates(home, worktrees string, roots []string) []volumeCandidate {
	cands := []volumeCandidate{{home, protocol.VolumeRoleHome}}
	if worktrees != "" {
		path := worktrees
		for path != home {
			if _, err := os.Stat(path); err == nil {
				break
			}
			parent := filepath.Dir(path)
			if parent == path {
				path = home
				break
			}
			path = parent
		}
		cands = append(cands, volumeCandidate{path, protocol.VolumeRoleWorktrees})
	}
	seen := map[string]bool{}
	for _, root := range roots {
		if !filepath.IsAbs(root) || seen[root] {
			continue
		}
		if len(seen) == maxRootPaths {
			break
		}
		seen[root] = true
		cands = append(cands, volumeCandidate{root, protocol.VolumeRoleProjects})
	}
	return cands
}

// projectRoots lists the checkout and folder paths of the registry in its order: per project, CheckoutPath, then each
// Repositories[].CheckoutPath, then each Folders[].Path; empty strings skipped.
func projectRoots(projects []protocol.ProjectRef) []string {
	var roots []string
	add := func(path string) {
		if path != "" {
			roots = append(roots, path)
		}
	}
	for _, p := range projects {
		add(p.CheckoutPath)
		for _, r := range p.Repositories {
			add(r.CheckoutPath)
		}
		for _, f := range p.Folders {
			add(f.Path)
		}
	}
	return roots
}

// volumesOf turns candidates into volumes: a path that does not exist is skipped (the home's absence is an error);
// one volume per device, with the first path and each role once; at most protocol.MaxVolumes.
func volumesOf(cands []volumeCandidate, probe fsProbe) ([]protocol.Volume, error) {
	var volumes []protocol.Volume
	index := map[uint64]int{}
	for i, cand := range cands {
		dev, err := probe.Device(cand.path)
		if err != nil {
			if i == 0 {
				return nil, err
			}
			continue
		}
		at, known := index[dev]
		if !known {
			if len(volumes) == protocol.MaxVolumes {
				continue
			}
			free, total, err := probe.Space(cand.path)
			if err != nil {
				if i == 0 {
					return nil, err
				}
				continue
			}
			at = len(volumes)
			index[dev] = at
			volumes = append(volumes, protocol.Volume{Path: cand.path, Roles: []string{}, FreeBytes: free, TotalBytes: total})
		}
		if !slices.Contains(volumes[at].Roles, cand.role) {
			volumes[at].Roles = append(volumes[at].Roles, cand.role)
		}
	}
	if len(volumes) == 0 {
		return nil, errors.New("the home directory is not on any volume")
	}
	return volumes, nil
}

// diskStep runs the disk part of a measurement at most once at a time, with a deadline.
type diskStep struct {
	mu      sync.Mutex
	running bool
	last    []protocol.Volume
}

// measure runs fn unless a run is still going; it waits up to deadline. On time it stores and returns fn's
// volumes (and its error). Late, or while an earlier run goes on, it returns the last stored volumes and no error;
// the late run stores its volumes when it returns.
func (d *diskStep) measure(deadline time.Duration, fn func() ([]protocol.Volume, error)) ([]protocol.Volume, error) {
	d.mu.Lock()
	if d.running {
		last := d.last
		d.mu.Unlock()
		return last, nil
	}
	d.running = true
	d.mu.Unlock()

	type result struct {
		volumes []protocol.Volume
		err     error
	}
	done := make(chan result, 1)
	go func() {
		volumes, err := fn()
		d.mu.Lock()
		d.last, d.running = volumes, false
		d.mu.Unlock()
		done <- result{volumes, err}
	}()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.volumes, r.err
	case <-timer.C:
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.last, nil
	}
}

// Capacity says whether the machine can take workers, with the reasons it cannot (worker-protocol.md,
// "Heartbeat"). Memory the sampler could not read gives no reason.
func Capacity(sample Sample, tmuxPresent bool) protocol.Capacity {
	reasons := []string{}
	if sample.Load.MemoryTotalBytes > 0 && sample.Load.MemoryAvailableBytes < memoryLowBytes {
		reasons = append(reasons, protocol.ReasonMemoryLow)
	}
	if sample.Load.MemoryPressure == protocol.PressureCritical {
		reasons = append(reasons, protocol.ReasonMemoryPressure)
	}
	for _, volume := range sample.Volumes {
		if hasRole(volume, "home") && volume.FreeBytes < diskLowBytes {
			reasons = append(reasons, protocol.ReasonDiskLow)
		}
	}
	if !tmuxPresent {
		reasons = append(reasons, protocol.ReasonTmuxMissing)
	}
	return protocol.Capacity{Available: len(reasons) == 0, Reasons: reasons}
}

func hasRole(v protocol.Volume, role string) bool {
	for _, r := range v.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// pressureLevel maps Linux's "some avg10" memory pressure to a level: below 10 is normal, 10 to 40 is warn,
// above 40 is critical.
func pressureLevel(avg10 float64) string {
	switch {
	case avg10 > pressureCriticalAvg10:
		return protocol.PressureCritical
	case avg10 >= pressureWarnAvg10:
		return protocol.PressureWarn
	}
	return protocol.PressureNormal
}

// parseLoadavg reads the three load averages of /proc/loadavg.
func parseLoadavg(text string) (l1, l5, l15 float64, err error) {
	fields := strings.Fields(text)
	if len(fields) < 3 {
		return 0, 0, 0, errors.New("loadavg has fewer than three numbers")
	}
	out := make([]float64, 3)
	for i := range out {
		if out[i], err = strconv.ParseFloat(fields[i], 64); err != nil {
			return 0, 0, 0, fmt.Errorf("loadavg: %w", err)
		}
	}
	return out[0], out[1], out[2], nil
}

// parseVMStat reads macOS's vm_stat: the pages that are free, inactive or speculative are memory that a program can
// have at once, which is what MemAvailable means on Linux.
func parseVMStat(text string) (available int64, err error) {
	pageSize := int64(0)
	pages := map[string]int64{}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "Mach Virtual Memory Statistics") {
			if _, rest, ok := strings.Cut(line, "page size of "); ok {
				if size, _, ok := strings.Cut(rest, " "); ok {
					pageSize, _ = strconv.ParseInt(size, 10, 64)
				}
			}
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		count, parseErr := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
		if parseErr == nil {
			pages[strings.TrimSpace(name)] = count
		}
	}
	free, hasFree := pages["Pages free"]
	if pageSize <= 0 || !hasFree {
		return 0, errors.New("vm_stat has no page size or free pages")
	}
	return (free + pages["Pages inactive"] + pages["Pages speculative"]) * pageSize, nil
}

// decodeLoadavg decodes struct loadavg { fixpt_t ldavg[3]; long fscale; }: three uint32 values, padding to
// the alignment of the long, and the scale.
func decodeLoadavg(raw []byte) (l1, l5, l15 float64, err error) {
	const want = 3*4 + 4 + 8
	if len(raw) < want {
		return 0, 0, 0, fmt.Errorf("vm.loadavg is %d bytes, want %d", len(raw), want)
	}
	scale := float64(binary.NativeEndian.Uint64(raw[16:24]))
	if scale <= 0 {
		return 0, 0, 0, fmt.Errorf("vm.loadavg has no scale")
	}
	at := func(i int) float64 { return float64(binary.NativeEndian.Uint32(raw[4*i:])) / scale }
	return at(0), at(1), at(2), nil
}

// pressureOfLevel maps macOS's kern.memorystatus_vm_pressure_level to a level: 1 is normal, 2 warn and 4 critical.
func pressureOfLevel(level uint32) string {
	switch level {
	case 1:
		return protocol.PressureNormal
	case 2:
		return protocol.PressureWarn
	case 4:
		return protocol.PressureCritical
	}
	return protocol.PressureUnknown
}
