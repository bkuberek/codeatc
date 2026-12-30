// Package proc reads the process table, a process's flags, working directory and open files, and its CPU
// time. macOS reads them with ps and lsof, Linux from /proc (session-discovery.md, "Operating system
// sources"). A Source is the only door discovery uses, so tests give it a Static one built from fixtures.
package proc

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Proc is one row of the process table.
type Proc struct {
	PID  int
	PPID int
	// Start is the process start time in UTC. It has second resolution on macOS (ps prints seconds) and
	// the resolution of a clock tick on Linux.
	Start time.Time
	// StartKey is the start time in the form the Claude registry writes as procStart: on macOS the UTC
	// lstart text (`Sat Nov  8 16:45:33 2025`), on Linux the starttime of /proc/<pid>/stat in clock ticks.
	StartKey string
	// TTY is the controlling terminal as ps prints it (`ttys018`, `pts/0`), empty for none.
	TTY string
	// Comm is the base name of the executable (`claude`, `codex`, `tmux: server`).
	Comm string
	// Exe is the full path of the executable when the platform gives it.
	Exe string
}

// StartedAt returns the start time in UTC epoch milliseconds, the form of a process key.
func (p Proc) StartedAt() int64 { return p.Start.UnixMilli() }

// Table is a snapshot of the process table.
type Table struct {
	byPID map[int]Proc
}

// NewTable builds a table. A later entry for the same PID replaces an earlier one.
func NewTable(procs []Proc) *Table {
	t := &Table{byPID: make(map[int]Proc, len(procs))}
	for _, p := range procs {
		t.byPID[p.PID] = p
	}
	return t
}

// Len returns the number of processes.
func (t *Table) Len() int { return len(t.byPID) }

// Get returns the process with a PID.
func (t *Table) Get(pid int) (Proc, bool) {
	p, ok := t.byPID[pid]
	return p, ok
}

// All returns every process in ascending PID order.
func (t *Table) All() []Proc {
	all := make([]Proc, 0, len(t.byPID))
	for _, p := range t.byPID {
		all = append(all, p)
	}
	slices.SortFunc(all, func(a, b Proc) int { return a.PID - b.PID })
	return all
}

// Ancestors returns the parents of a process, nearest first, up to limit of them. It stops at PID 1, at a
// parent the table does not hold, and at a loop.
func (t *Table) Ancestors(pid, limit int) []Proc {
	var out []Proc
	seen := map[int]bool{pid: true}
	cur, ok := t.byPID[pid]
	for ok && len(out) < limit {
		if cur.PPID <= 1 || seen[cur.PPID] {
			break
		}
		parent, found := t.byPID[cur.PPID]
		if !found {
			break
		}
		seen[parent.PID] = true
		out = append(out, parent)
		cur = parent
	}
	return out
}

// Descendants returns the PIDs below a process, in ascending order.
func (t *Table) Descendants(pid int) []int {
	children := make(map[int][]int)
	for _, p := range t.byPID {
		children[p.PPID] = append(children[p.PPID], p.PID)
	}
	var out []int
	stack := []int{pid}
	seen := map[int]bool{pid: true}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, child := range children[cur] {
			if seen[child] {
				continue
			}
			seen[child] = true
			out = append(out, child)
			stack = append(stack, child)
		}
	}
	slices.Sort(out)
	return out
}

// Source is what discovery reads of the operating system. Every method is bounded by its context, and a
// method that runs a child process never runs more than one at a time.
type Source interface {
	// Table reads the process table in one call.
	Table(ctx context.Context) (*Table, error)
	// Flags returns the flags of a process's command line, with their values dropped: `--listen unix://`
	// reads as `--listen`, `-a on-request` as `-a`, and `--model=x` as `--model`.
	// The exact first command word app-server or pid-update-loop is retained to identify Codex helpers.
	Flags(ctx context.Context, pid int) ([]string, error)
	// Cwd returns the working directory of a process.
	Cwd(ctx context.Context, pid int) (string, error)
	// Exe returns the OS path of a process's executable. On macOS the table
	// may contain only argv[0], even when that name is absolute.
	Exe(ctx context.Context, pid int) (string, error)
	// OpenFiles returns, for each open file under a directory held by one of the given processes, the PIDs
	// that hold it. On macOS it is one lsof call; on Linux it reads /proc/<pid>/fd of the given processes.
	OpenFiles(ctx context.Context, pids []int, under string) (map[string][]int, error)
	// CPU returns the cumulative CPU time (user and system) of each given process that exists.
	CPU(ctx context.Context, pids []int) (map[int]time.Duration, error)
}

// Prober reads one process by its PID. Discovery probes the process of a session it is about to end, because a
// session ends only on positive evidence that its own process is gone (session-discovery.md, "Merge algorithm",
// step 9): ErrGone says no such process runs, and any other error says nothing.
type Prober interface {
	Probe(ctx context.Context, pid int) (Proc, error)
}

// ErrGone says a process ended before it could be read.
var ErrGone = errors.New("process is gone")

// SameStart says whether a registry's procStart names the start of a process. A string of digits is a
// Linux starttime in clock ticks and must equal the process's StartKey; anything else is a macOS lstart
// in UTC and must name the same second as the process's start time.
func SameStart(procStart string, p Proc) bool {
	if procStart == "" {
		return false
	}
	if isDigits(procStart) {
		return p.StartKey != "" && p.StartKey == procStart
	}
	t, err := ParseLstart(procStart)
	if err != nil {
		return false
	}
	return t.Unix() == p.Start.Unix()
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// LauncherPath proves that the root is a launcher for child. Native Codex
// executables cannot wrap another Codex, even across versioned installations.
// Only provider or Node wrappers may intervene; a shell must exec away first.
func (t *Table) LauncherPath(root, child int) bool {
	native, ok := t.Get(child)
	if !ok || !filepath.IsAbs(native.Exe) {
		return false
	}
	nativeExe := strings.TrimSuffix(native.Exe, " (deleted)")
	for _, parent := range t.Ancestors(child, t.Len()) {
		exe := strings.TrimSuffix(parent.Exe, " (deleted)")
		if exe == nativeExe || filepath.Base(exe) == "codex" || strings.HasPrefix(filepath.Base(exe), "codex-") || exe == "/usr/lib/dyld" {
			return false
		}
		node := parent.Comm == "node" || parent.Comm == "nodejs"
		if !node && !filepath.IsAbs(exe) {
			return false
		}
		if parent.PID == root {
			return true
		}
		switch filepath.Base(exe) {
		case "sh", "bash", "dash", "zsh", "fish", "ksh", "csh", "tcsh":
			return false
		}
		if !node && parent.Comm != "codex" {
			return false
		}
	}
	return false
}
