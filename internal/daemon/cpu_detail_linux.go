package daemon

import (
	"context"
	"os"
	"path/filepath"
)

// hasProcFS says that the process and throttle readings come from /proc and /sys.
const hasProcFS = true

// cpuModel reads the model of /proc/cpuinfo.
func cpuModel(_ context.Context, d *cpuDetail) string {
	raw, err := os.ReadFile(filepath.Join(d.root(false), "cpuinfo"))
	if err != nil {
		return ""
	}
	return parseCPUInfo(string(raw))
}

// coreKindsOf is nil on Linux, which tells no performance from efficiency cores.
func coreKindsOf(context.Context) *coreKinds { return nil }
