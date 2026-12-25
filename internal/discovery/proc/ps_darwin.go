package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// utc makes ps print lstart in UTC, which is how the registry writes procStart on macOS.
var utc = []string{"TZ=UTC"}

// psSource reads macOS with ps and lsof, one child process per call (session-discovery.md, "Operating
// system sources").
type psSource struct {
	run Runner
}

// System returns the Source for this machine: ps and lsof on macOS.
func System() Source { return psSource{run: ExecRunner} }

// NewPS returns a Source over a Runner, for tests that supply canned ps and lsof output.
func NewPS(run Runner) Source { return psSource{run: run} }

// Table is one `TZ=UTC ps -axo pid=,ppid=,lstart=,tty=,comm=`.
func (s psSource) Table(ctx context.Context) (*Table, error) {
	out, err := s.run(ctx, utc, "ps", "-axo", "pid=,ppid=,lstart=,tty=,comm=")
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	procs, skipped := ParsePS(string(out))
	if len(procs) == 0 && skipped > 0 {
		return nil, fmt.Errorf("ps: no line of its output read (%d skipped)", skipped)
	}
	return NewTable(procs), nil
}

// Flags is `ps -o args= -p <pid>`, with the values dropped.
func (s psSource) Flags(ctx context.Context, pid int) ([]string, error) {
	out, err := s.run(ctx, nil, "ps", "-o", "args=", "-p", strconv.Itoa(pid))
	if err != nil && !exitedWithStatus(err) {
		return nil, fmt.Errorf("ps args: %w", err)
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return nil, ErrGone
	}
	return FlagsOf(strings.Fields(line)), nil
}

// CPU is `ps -o pid=,time= -p <pids>`.
func (s psSource) CPU(ctx context.Context, pids []int) (map[int]time.Duration, error) {
	if len(pids) == 0 {
		return nil, nil
	}
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	out, err := s.run(ctx, nil, "ps", "-o", "pid=,time=", "-p", strings.Join(list, ","))
	if err != nil && !exitedWithStatus(err) {
		return nil, fmt.Errorf("ps time: %w", err)
	}
	times := make(map[int]time.Duration, len(pids))
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		d, err2 := ParseCPUTime(fields[1])
		if err1 == nil && err2 == nil {
			times[pid] = d
		}
	}
	return times, nil
}

// exitedWithStatus says whether err is a child that ran and returned a status, which for lsof and ps
// means "nothing matched" and not a failure to run.
func exitedWithStatus(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit)
}

// TestProcess keeps ps environment output local and returns only the marker decision.
func (s psSource) TestProcess(ctx context.Context, pid int) bool {
	out, err := s.run(ctx, nil, "ps", "eww", "-o", "command=", "-p", strconv.Itoa(pid))
	if err != nil {
		return false
	}
	// ps prints command arguments before the environment. Only the environment
	// suffix after its first assignment is inspected.
	fields := strings.Fields(string(out))
	for i, field := range fields {
		if strings.HasPrefix(field, "PATH=") || strings.HasPrefix(field, "HOME=") || strings.HasPrefix(field, "ATC_FAKE_AGENT=") || strings.HasPrefix(field, "TMUX=") {
			return TestEnvironment(strings.Join(fields[i:], " "))
		}
	}
	return false
}

// LaneEnvironment first checks ownership; ps environment output never leaves this method.
func (s psSource) LaneEnvironment(ctx context.Context, pid int) (LaneEnvironment, error) {
	uid, err := s.run(ctx, nil, "ps", "-o", "uid=", "-p", strconv.Itoa(pid))
	if err != nil {
		return LaneEnvironment{}, ErrGone
	}
	if strings.TrimSpace(string(uid)) != strconv.Itoa(os.Getuid()) {
		return LaneEnvironment{}, os.ErrPermission
	}
	out, err := s.run(ctx, nil, "ps", "eww", "-o", "command=", "-p", strconv.Itoa(pid))
	if err != nil {
		return LaneEnvironment{}, ErrGone
	}
	args, err := s.run(ctx, nil, "ps", "-o", "args=", "-p", strconv.Itoa(pid))
	if err != nil {
		return LaneEnvironment{}, ErrGone
	}
	return ParsePSLaneEnvironment(string(out), string(args)), nil
}
