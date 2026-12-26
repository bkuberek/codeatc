package proc

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"
)

// Static is a Source over fixed data, for tests and fixtures. It counts its calls, so a test can check
// how much work a cycle did (session-discovery.md, "Resource limits").
type Static struct {
	Procs *Table
	// FlagsOf, CwdOf and CPUOf are looked up by PID.
	FlagsOf map[int][]string
	CwdOf   map[int]string
	ExeOf   map[int]string
	CPUOf   map[int]time.Duration
	// Held is what each process holds open.
	Held map[int][]string
	// ProbeErr makes every Probe fail with it.
	ProbeErr error

	// Calls counts each method.
	Calls struct {
		Table, Flags, Cwd, Exe, OpenFiles, CPU, Probe atomic.Int64
	}
}

// Table returns the fixed table.
func (s *Static) Table(context.Context) (*Table, error) {
	s.Calls.Table.Add(1)
	if s.Procs == nil {
		return NewTable(nil), nil
	}
	return s.Procs, nil
}

// Probe returns a process of the table, or ErrGone. ProbeErr, when set, is returned instead, as a probe that failed.
func (s *Static) Probe(_ context.Context, pid int) (Proc, error) {
	s.Calls.Probe.Add(1)
	if s.ProbeErr != nil {
		return Proc{}, s.ProbeErr
	}
	if s.Procs == nil {
		return Proc{}, ErrGone
	}
	p, ok := s.Procs.Get(pid)
	if !ok {
		return Proc{}, ErrGone
	}
	return p, nil
}

// Flags returns the flags of a process in the table.
func (s *Static) Flags(_ context.Context, pid int) ([]string, error) {
	s.Calls.Flags.Add(1)
	if !s.alive(pid) {
		return nil, ErrGone
	}
	return s.FlagsOf[pid], nil
}

// Cwd returns the working directory of a process in the table.
func (s *Static) Cwd(_ context.Context, pid int) (string, error) {
	s.Calls.Cwd.Add(1)
	cwd, ok := s.CwdOf[pid]
	if !ok {
		return "", ErrGone
	}
	return cwd, nil
}

// Exe returns the executable of a process, when the data has one.
func (s *Static) Exe(_ context.Context, pid int) (string, error) {
	s.Calls.Exe.Add(1)
	exe, ok := s.ExeOf[pid]
	if !ok {
		return "", ErrGone
	}
	return exe, nil
}

// OpenFiles groups what the given processes hold under a directory.
func (s *Static) OpenFiles(_ context.Context, pids []int, under string) (map[string][]int, error) {
	s.Calls.OpenFiles.Add(1)
	held := map[int][]string{}
	for _, pid := range pids {
		if s.alive(pid) {
			held[pid] = s.Held[pid]
		}
	}
	return groupHolders(held, under), nil
}

// CPU returns the CPU time of each given process that has one.
func (s *Static) CPU(_ context.Context, pids []int) (map[int]time.Duration, error) {
	s.Calls.CPU.Add(1)
	out := map[int]time.Duration{}
	for _, pid := range pids {
		if d, ok := s.CPUOf[pid]; ok {
			out[pid] = d
		}
	}
	return out, nil
}

func (s *Static) alive(pid int) bool {
	if s.Procs == nil {
		return false
	}
	_, ok := s.Procs.Get(pid)
	return ok
}

// Children returns the number of calls that would have run a child process on macOS.
func (s *Static) Children() int64 {
	return s.Calls.Table.Load() + s.Calls.Flags.Load() + s.Calls.Cwd.Load() + s.Calls.Exe.Load() + s.Calls.OpenFiles.Load() + s.Calls.CPU.Load()
}

// String summarizes the call counts, for a test's failure message.
func (s *Static) String() string {
	return fmt.Sprintf("table=%d flags=%d cwd=%d exe=%d open_files=%d cpu=%d", s.Calls.Table.Load(), s.Calls.Flags.Load(),
		s.Calls.Cwd.Load(), s.Calls.Exe.Load(), s.Calls.OpenFiles.Load(), s.Calls.CPU.Load())
}
