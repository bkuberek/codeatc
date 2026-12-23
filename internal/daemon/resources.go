package daemon

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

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

// Sample is one measurement of the machine, which atcd turns into the resource report.
type Sample struct {
	Cores   int
	Load    protocol.MachineLoad
	Volumes []protocol.Volume
}

// Sampler measures the machine.
type Sampler interface {
	Sample(ctx context.Context) (Sample, error)
}

// SystemSampler measures this machine: load and memory from the kernel, and the free space of the volumes
// that hold the home directory and the worktrees.
type SystemSampler struct {
	// Home is the home directory, whose volume is the one that capacity looks at.
	Home string
	// Worktrees is where worktrees live; its volume is listed apart when it is not the home volume.
	Worktrees string
}

// NewSystemSampler returns the sampler of this machine.
func NewSystemSampler(home string) *SystemSampler {
	return &SystemSampler{Home: home, Worktrees: filepath.Join(home, "development")}
}

// Sample reads load, memory and disks. A measure that cannot be read leaves its field at zero, and a memory
// that cannot be read says its pressure is unknown; the error names what failed, and the sample is still
// worth sending.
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
	volumes, err := volumesOf(s.Home, s.Worktrees)
	if err != nil {
		errs = append(errs, fmt.Errorf("disk: %w", err))
	}
	sample.Volumes = volumes
	return sample, errors.Join(errs...)
}

// memoryReading is what the kernel says of memory.
type memoryReading struct {
	Total, Available int64
	Pressure         string
	// SomeAvg10 is absent on macOS, where only the level exists.
	SomeAvg10 *float64
}

// volumesOf returns the volume of the home directory, with the roles home and worktrees when the worktrees
// are on it too, and the volume of the worktrees apart when they are not.
func volumesOf(home, worktrees string) ([]protocol.Volume, error) {
	homeVolume, homeDev, err := volumeOf(home)
	if err != nil {
		return nil, err
	}
	homeVolume.Roles = []string{"home"}
	wt, wtDev, err := volumeOf(worktrees)
	if err != nil || wtDev == homeDev {
		// Worktrees under the home directory, or a directory that is not there yet, live on the home volume.
		homeVolume.Roles = append(homeVolume.Roles, "worktrees")
		return []protocol.Volume{homeVolume}, nil
	}
	wt.Roles = []string{"worktrees"}
	return []protocol.Volume{homeVolume, wt}, nil
}

// volumeOf returns the free and total bytes of the volume that holds a path, and the device that names it.
func volumeOf(path string) (protocol.Volume, int64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return protocol.Volume{}, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return protocol.Volume{}, 0, fmt.Errorf("stat %s: %w", path, err)
	}
	// Bsize is int64 on Linux and uint32 on macOS, and Bavail and Blocks are uint64 on both.
	block := uint64(fs.Bsize)
	return protocol.Volume{
		Path:       path,
		FreeBytes:  int64(fs.Bavail * block),
		TotalBytes: int64(fs.Blocks * block),
	}, int64(st.Dev), nil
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

// parseMeminfo reads MemTotal and MemAvailable of /proc/meminfo, in bytes.
func parseMeminfo(text string) (total, available int64, err error) {
	var haveTotal, haveAvailable bool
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
			total, haveTotal = kb*1024, true
		case "MemAvailable":
			available, haveAvailable = kb*1024, true
		}
	}
	if !haveTotal || !haveAvailable {
		return 0, 0, errors.New("meminfo has no MemTotal or MemAvailable")
	}
	return total, available, nil
}

// parsePressure reads "some avg10=" of /proc/pressure/memory.
func parsePressure(text string) (float64, error) {
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(line, "some ")
		if !ok {
			continue
		}
		for _, field := range strings.Fields(rest) {
			if value, ok := strings.CutPrefix(field, "avg10="); ok {
				return strconv.ParseFloat(value, 64)
			}
		}
	}
	return 0, errors.New("the pressure file has no some avg10")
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
