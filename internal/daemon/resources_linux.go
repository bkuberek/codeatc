package daemon

import (
	"context"
	"os"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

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

// readMemory reads MemTotal and MemAvailable of /proc/meminfo, and the pressure of /proc/pressure/memory. A
// kernel without pressure files says unknown.
func readMemory(context.Context) (memoryReading, error) {
	text, err := readFile("/proc/meminfo")
	if err != nil {
		return memoryReading{}, err
	}
	total, available, err := parseMeminfo(text)
	if err != nil {
		return memoryReading{}, err
	}
	reading := memoryReading{Total: total, Available: available, Pressure: protocol.PressureUnknown}
	pressure, err := readFile("/proc/pressure/memory")
	if err != nil {
		// A kernel without pressure files, or one that does not let this user read them, says unknown.
		return reading, nil
	}
	if avg10, err := parsePressure(pressure); err == nil {
		reading.Pressure, reading.SomeAvg10 = pressureLevel(avg10), &avg10
	}
	return reading, nil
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
