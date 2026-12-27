package daemon

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func (systemProbe) Device(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, fmt.Errorf("stat %s: %w", path, err)
	}
	return st.Dev, nil
}

// readFile reads a file of /proc, which has no size.
func readFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	return string(raw), err
}

// readLoad reads /proc/loadavg.
func readLoad(context.Context) (l1, l5, l15 float64, err error) {
	text, err := readFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0, err
	}
	return parseLoadavg(text)
}

// readMemory reads MemTotal, MemAvailable and the swap of /proc/meminfo, and the pressure of /proc/pressure/memory. A
// kernel without pressure files says unknown.
func readMemory(context.Context) (memoryReading, error) {
	text, err := readFile("/proc/meminfo")
	if err != nil {
		return memoryReading{}, err
	}
	info, err := parseMeminfo(text)
	if err != nil {
		return memoryReading{}, err
	}
	reading := memoryReading{Total: info.Total, Available: info.Available, Pressure: protocol.PressureUnknown}
	if info.HasSwap {
		total, used := info.SwapTotal, max(0, info.SwapTotal-info.SwapFree)
		reading.SwapTotal, reading.SwapUsed = &total, &used
	}
	pressure, err := readFile("/proc/pressure/memory")
	if err != nil {
		// A kernel without pressure files, or one that does not let this user read them, says unknown.
		return reading, nil
	}
	if some, err := parsePressure(pressure); err == nil {
		reading.Pressure, reading.SomeAvg10, reading.SomeAvg60 = pressureLevel(some.Avg10), &some.Avg10, &some.Avg60
	}
	return reading, nil
}

// readCPU reads /proc/stat and answers the busy share since the previous call; absent on the first call.
func readCPU(_ context.Context, st *cpuState) (*float64, error) {
	text, err := readFile("/proc/stat")
	if err != nil {
		return nil, err
	}
	times, err := parseProcStat(text)
	if err != nil {
		return nil, err
	}
	return st.step(times), nil
}

// readPressures reads /proc/pressure/cpu and /proc/pressure/io. A file that is missing or unreadable leaves its
// pointer nil.
func readPressures(context.Context) (cpu, io *pressureSome) {
	read := func(path string) *pressureSome {
		text, err := readFile(path)
		if err != nil {
			return nil
		}
		some, err := parsePressure(text)
		if err != nil {
			return nil
		}
		return &some
	}
	return read("/proc/pressure/cpu"), read("/proc/pressure/io")
}

// readUptime reads /proc/uptime.
func readUptime(context.Context) (*int64, error) {
	text, err := readFile("/proc/uptime")
	if err != nil {
		return nil, err
	}
	uptimeMs, err := parseUptime(text)
	if err != nil {
		return nil, err
	}
	return &uptimeMs, nil
}

// osVersion returns the name of the Linux distribution, as /etc/os-release gives it.
func osVersion(context.Context) string {
	text, err := readFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(text, "\n") {
		if value, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return ""
}
