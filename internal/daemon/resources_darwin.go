package daemon

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// readLoad reads vm.loadavg: three fixed-point numbers that share a scale.
func readLoad(context.Context) (l1, l5, l15 float64, err error) {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil {
		return 0, 0, 0, err
	}
	return decodeLoadavg(raw)
}

// vmStatCommand and sysctl names are the macOS sources of memory.
const vmStatCommand = "/usr/bin/vm_stat"

// readMemory reads hw.memsize, vm_stat and kern.memorystatus_vm_pressure_level: 1 is normal, 2 warn and 4
// critical. Unverified: the pressure sysctl answers on macOS 12.7; a machine where it does not says unknown.
func readMemory(ctx context.Context) (memoryReading, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return memoryReading{}, err
	}
	reading := memoryReading{Total: int64(total), Pressure: protocol.PressureUnknown}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, vmStatCommand).Output()
	if err != nil {
		return reading, fmt.Errorf("vm_stat: %w", err)
	}
	if reading.Available, err = parseVMStat(string(out)); err != nil {
		return reading, err
	}
	if level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level"); err == nil {
		reading.Pressure = pressureOfLevel(level)
	}
	// A swap that cannot be read stays absent; it is not an error of the sample.
	if raw, err := unix.SysctlRaw("vm.swapusage"); err == nil {
		if total, used, err := decodeSwapUsage(raw); err == nil {
			reading.SwapTotal, reading.SwapUsed = &total, &used
		}
	}
	return reading, nil
}

// topCommand gives the CPU use of macOS.
const topCommand = "/usr/bin/top"

// readCPU runs top for two samples one second apart and reads the idle share of the second. Unverified: the first
// sample of top -l counts since boot, which is why the second is read.
func readCPU(ctx context.Context, _ *cpuState) (*float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, topCommand, "-l", "2", "-n", "0", "-s", "1").Output()
	if err != nil {
		return nil, fmt.Errorf("top: %w", err)
	}
	pct, err := parseTopCPU(string(out))
	if err != nil {
		return nil, err
	}
	return &pct, nil
}

// readPressures answers none: macOS has only the memory level.
func readPressures(context.Context) (cpu, io *pressureSome) { return nil, nil }

// readUptime is the time since kern.boottime.
func readUptime(context.Context) (*int64, error) {
	boot, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return nil, err
	}
	uptimeMs := time.Since(time.Unix(boot.Sec, int64(boot.Usec)*1000)).Milliseconds()
	if uptimeMs < 0 {
		return nil, nil
	}
	return &uptimeMs, nil
}

// osVersion returns "macOS <product version>".
func osVersion(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return "macOS " + strings.TrimSpace(string(out))
}
