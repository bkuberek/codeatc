package daemon

import (
	"context"

	"golang.org/x/sys/unix"
)

// hasProcFS is false: macOS has no /proc, and its process list would need a process or cgo.
const hasProcFS = false

// cpuModel reads machdep.cpu.brand_string ("Apple M1 Pro").
func cpuModel(context.Context, *cpuDetail) string {
	model, err := unix.Sysctl("machdep.cpu.brand_string")
	if err != nil {
		return ""
	}
	return model
}

// coreKindsOf reads the logical CPUs of hw.perflevel0 (performance) and hw.perflevel1 (efficiency); nil on a Mac
// without them (an Intel Mac).
func coreKindsOf(context.Context) *coreKinds {
	p, err := unix.SysctlUint32("hw.perflevel0.logicalcpu")
	if err != nil {
		return nil
	}
	e, err := unix.SysctlUint32("hw.perflevel1.logicalcpu")
	if err != nil {
		e = 0
	}
	return &coreKinds{performance: int(p), efficiency: int(e)}
}
