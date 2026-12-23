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
	return reading, nil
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
