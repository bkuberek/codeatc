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

	"golang.org/x/sys/unix"
)

// utc makes ps print lstart in UTC, which is how the registry writes procStart on macOS.
var utc = []string{"TZ=UTC"}

// psSource reads macOS process metadata with ps and lsof and reads environments through sysctl.
type psSource struct {
	run        Runner
	sysctlInfo func(string, ...int) (*unix.KinfoProc, error)
	sysctlRaw  func(string, ...int) ([]byte, error)
}

// System returns the Source for this machine: ps and lsof on macOS.
func System() Source { return NewPS(ExecRunner) }

// NewPS returns a Source over a Runner, for tests that supply canned ps and lsof output.
func NewPS(run Runner) Source {
	return psSource{run: run, sysctlInfo: unix.SysctlKinfoProc, sysctlRaw: unix.SysctlRaw}
}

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

// Probe is `TZ=UTC ps -o pid=,ppid=,lstart=,tty=,comm= -p <pid>`, read by ProbeOutcome.
func (s psSource) Probe(ctx context.Context, pid int) (Proc, error) {
	out, err := s.run(ctx, utc, "ps", "-o", "pid=,ppid=,lstart=,tty=,comm=", "-p", strconv.Itoa(pid))
	return ProbeOutcome(pid, out, err)
}

// Flags reads argv from kern.procargs2 at its exact argc boundaries, so a quoted prompt that holds spaces stays one
// argument, and keeps its flags. A process the kernel does not let this user read falls back to
// `ps -o args= -p <pid>`, split at whitespace.
func (s psSource) Flags(ctx context.Context, pid int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if data, err := s.sysctlRaw("kern.procargs2", pid); err == nil {
		if args, err := processArgs(data); err == nil {
			return FlagsOf(args), nil
		}
	}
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

// processEnvironment checks ownership before reading exact kernel argv/env boundaries.
func (s psSource) processEnvironment(ctx context.Context, pid int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := s.sysctlInfo("kern.proc.pid", pid)
	if err != nil {
		return nil, err
	}
	uid := uint32(os.Getuid())
	if info.Eproc.Ucred.Uid != uid {
		return nil, os.ErrPermission
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A forked tmux child still exposes the server's environment, which need not contain the pane's markers.
	// Kernel command names are read before the environment, without spawning ps or inspecting task arguments.
	comm := unix.ByteSliceToString(info.Proc.P_comm[:])
	if comm == "tmux" || comm == "tmux: server" {
		parent, err := s.sysctlInfo("kern.proc.pid", int(info.Eproc.Ppid))
		if err != nil {
			return nil, err
		}
		if unix.ByteSliceToString(parent.Proc.P_comm[:]) == comm {
			return nil, ErrEnvironmentPending
		}
	}
	data, err := s.sysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, err
	}
	return processArgsEnvironment(data)
}

// environment reduces a single kernel read to the only data the production cache retains.
func (s psSource) environment(ctx context.Context, pid int) (environmentObservation, error) {
	data, err := s.processEnvironment(ctx, pid)
	if err != nil {
		return environmentObservation{}, err
	}
	if len(data) == 0 {
		return environmentObservation{}, ErrEnvironmentPending
	}
	return environmentObservation{test: TestEnvironment(string(data)), lane: ParseLaneEnvironment(string(data)), laneKnown: true}, nil
}

// TestProcess shares the exact environment reader with nested attribution.
func (s psSource) TestProcess(ctx context.Context, pid int) (bool, error) {
	observation, err := s.environment(ctx, pid)
	return observation.test, err
}

// LaneEnvironment retains only the managed lane allowlist, without ps subprocesses.
func (s psSource) LaneEnvironment(ctx context.Context, pid int) (LaneEnvironment, error) {
	observation, err := s.environment(ctx, pid)
	return observation.lane, err
}

// Owner is the effective user of a process, from its kernel credentials.
func (s psSource) Owner(ctx context.Context, pid int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	info, err := s.sysctlInfo("kern.proc.pid", pid)
	if err != nil {
		return 0, err
	}
	return int(info.Eproc.Ucred.Uid), nil
}
