package localsock

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync"
)

// clockTicksPerSecond is USER_HZ, which is 100 on every Linux architecture atcd runs on.
const clockTicksPerSecond = 100

// SystemProcs reads processes from /proc.
func SystemProcs() ProcReader { return &linuxProcs{root: "/proc"} }

type linuxProcs struct {
	root string

	once     sync.Once
	bootTime int64 // epoch seconds
	bootErr  error
}

// Read returns the parent, the start time and the controlling terminal of a process.
func (p *linuxProcs) Read(pid int) (ProcInfo, error) {
	raw, err := os.ReadFile(fmt.Sprintf("%s/%d/stat", p.root, pid))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ProcInfo{}, fmt.Errorf("read process %d: %w", pid, ErrNoProcess)
		}
		return ProcInfo{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	stat, err := parseStat(string(raw))
	if err != nil {
		return ProcInfo{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	p.once.Do(func() { p.bootTime, p.bootErr = readBootTime(p.root) })
	if p.bootErr != nil {
		return ProcInfo{}, fmt.Errorf("read process %d: %w", pid, p.bootErr)
	}
	return ProcInfo{
		PID:         pid,
		PPID:        stat.ppid,
		StartedAtMs: p.bootTime*1000 + stat.startTicks*1000/clockTicksPerSecond,
		HasTTY:      stat.ttyNr != 0,
		SID:         stat.sid,
	}, nil
}

// readBootTime reads btime of /proc/stat, in epoch seconds.
func readBootTime(root string) (int64, error) {
	raw, err := os.ReadFile(root + "/stat")
	if err != nil {
		return 0, fmt.Errorf("read the boot time: %w", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			btime, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				break
			}
			return btime, nil
		}
	}
	return 0, errors.New("read the boot time: /proc/stat has no btime")
}
