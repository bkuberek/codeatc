package proc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ClockTick is USER_HZ, the unit of the times in /proc/<pid>/stat. It is 100 on every Linux the specs
// name, and Go has no sysconf without cgo.
const ClockTick = 100

// Procfs reads the process table from a /proc tree. The root is a parameter so tests can read a tree of
// their own; production uses "/proc".
type Procfs struct {
	Root string
}

// Table reads /proc/<pid>/stat, comm and exe for every process.
func (p Procfs) Table(ctx context.Context) (*Table, error) {
	btime, err := p.bootTime()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p.Root)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p.Root, err)
	}
	var procs []Proc
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || !e.IsDir() {
			continue
		}
		proc, err := p.read(pid, btime)
		if err != nil {
			continue // the process ended between the listing and the read
		}
		procs = append(procs, proc)
	}
	return NewTable(procs), nil
}

// anyThreadRuns says whether a thread of a process whose leader exited still runs: one in a state other than Z or X.
// The threads of a process killed as a whole can stay listed for a moment, as zombies or dead tasks, after the
// leader became a zombie. A task directory that cannot be read says nothing runs.
func (p Procfs) anyThreadRuns(dir string) bool {
	entries, err := os.ReadDir(filepath.Join(dir, "task"))
	if err != nil {
		return false
	}
	for _, e := range entries {
		text, err := os.ReadFile(filepath.Join(dir, "task", e.Name(), "stat"))
		if err != nil {
			continue
		}
		if stat, err := ParseStat(string(text)); err == nil && !stat.Exited() {
			return true
		}
	}
	return false
}

// Probe reads /proc/<pid>/stat, comm and exe of one process. A process directory that is not there, a process that
// died while it was read, and a zombie are ErrGone.
func (p Procfs) Probe(_ context.Context, pid int) (Proc, error) {
	btime, err := p.bootTime()
	if err != nil {
		return Proc{}, err
	}
	got, err := p.read(pid, btime)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) || errors.Is(err, ErrGone) {
		return Proc{}, ErrGone
	}
	return got, err
}

func (p Procfs) read(pid int, btime int64) (Proc, error) {
	dir := filepath.Join(p.Root, strconv.Itoa(pid))
	statText, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return Proc{}, err
	}
	stat, err := ParseStat(string(statText))
	if err != nil {
		return Proc{}, err
	}
	// A thread group leader that called pthread_exit shows Z while its other threads run: only a process none of
	// whose threads runs has exited.
	if stat.Exited() && !p.anyThreadRuns(dir) {
		return Proc{}, ErrGone
	}
	comm := stat.Comm
	if b, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
		comm = strings.TrimRight(string(b), "\n")
	}
	exe, _ := os.Readlink(filepath.Join(dir, "exe"))
	exe = strings.TrimSuffix(exe, " (deleted)")
	return Proc{
		PID: pid, PPID: stat.PPID,
		Start:    time.Unix(btime, 0).UTC().Add(time.Duration(stat.StartTicks) * time.Second / ClockTick),
		StartKey: strconv.FormatUint(stat.StartTicks, 10),
		TTY:      TTYName(stat.TTYNr), Comm: comm, Exe: exe,
	}, nil
}

func (p Procfs) bootTime() (int64, error) {
	b, err := os.ReadFile(filepath.Join(p.Root, "stat"))
	if err != nil {
		return 0, fmt.Errorf("read %s/stat: %w", p.Root, err)
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "btime "); ok {
			return strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
		}
	}
	return 0, errors.New("no btime in /proc/stat")
}

// Flags reads /proc/<pid>/cmdline and keeps its flags.
func (p Procfs) Flags(_ context.Context, pid int) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(p.Root, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return nil, goneOr(err)
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	return FlagsOf(args), nil
}

// Cwd reads the /proc/<pid>/cwd link.
func (p Procfs) Cwd(_ context.Context, pid int) (string, error) {
	cwd, err := os.Readlink(filepath.Join(p.Root, strconv.Itoa(pid), "cwd"))
	if err != nil {
		return "", goneOr(err)
	}
	return strings.TrimSuffix(cwd, " (deleted)"), nil
}

// Exe reads the /proc/<pid>/exe link.
func (p Procfs) Exe(_ context.Context, pid int) (string, error) {
	exe, err := os.Readlink(filepath.Join(p.Root, strconv.Itoa(pid), "exe"))
	if err != nil {
		return "", goneOr(err)
	}
	return strings.TrimSuffix(exe, " (deleted)"), nil
}

// OpenFiles reads /proc/<pid>/fd of each given process.
func (p Procfs) OpenFiles(ctx context.Context, pids []int, under string) (map[string][]int, error) {
	held := map[int][]string{}
	for _, pid := range pids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := filepath.Join(p.Root, strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // gone, or not ours to read
		}
		for _, e := range entries {
			target, err := os.Readlink(filepath.Join(dir, e.Name()))
			if err == nil {
				held[pid] = append(held[pid], target)
			}
		}
	}
	return groupHolders(held, namesOf(under)...), nil
}

// CPU reads the user and system time of each given process.
func (p Procfs) CPU(_ context.Context, pids []int) (map[int]time.Duration, error) {
	out := make(map[int]time.Duration, len(pids))
	for _, pid := range pids {
		b, err := os.ReadFile(filepath.Join(p.Root, strconv.Itoa(pid), "stat"))
		if err != nil {
			continue
		}
		stat, err := ParseStat(string(b))
		if err != nil {
			continue
		}
		out[pid] = time.Duration(stat.UTime+stat.STime) * time.Second / ClockTick
	}
	return out, nil
}

func goneOr(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrGone
	}
	return err
}

// Stat is what discovery reads of /proc/<pid>/stat.
type Stat struct {
	Comm string
	// State is the one-letter state of field 3: R, S, D, Z (a zombie: exited, not yet reaped) and the others.
	State      string
	PPID       int
	TTYNr      int
	UTime      uint64
	STime      uint64
	StartTicks uint64
}

// Exited says the process (or the thread whose stat this is) has exited, though its parent has not reaped it yet: a
// zombie (Z) or a dead process (X) is never a session, so the table leaves it out and its session ends
// (session-discovery.md, "Process identification" and "Merge algorithm", step 9).
func (s Stat) Exited() bool { return s.State == "Z" || s.State == "X" }

// ParseStat reads /proc/<pid>/stat. The command name sits in parentheses and may hold spaces and
// parentheses, so the fields after it start at the last closing one: state is field 3, ppid 4, tty_nr 7,
// utime 14, stime 15 and starttime 22 (proc_pid_stat(5)).
func ParseStat(text string) (Stat, error) {
	open := strings.IndexByte(text, '(')
	closing := strings.LastIndexByte(text, ')')
	if open < 0 || closing < open {
		return Stat{}, errors.New("stat has no command name")
	}
	fields := strings.Fields(text[closing+1:])
	if len(fields) < 20 {
		return Stat{}, fmt.Errorf("stat has %d fields after the command, want 20", len(fields))
	}
	var s Stat
	s.Comm, s.State = text[open+1:closing], fields[0]
	var err error
	if s.PPID, err = strconv.Atoi(fields[1]); err != nil {
		return Stat{}, fmt.Errorf("stat ppid: %w", err)
	}
	if s.TTYNr, err = strconv.Atoi(fields[4]); err != nil {
		return Stat{}, fmt.Errorf("stat tty_nr: %w", err)
	}
	if s.UTime, err = strconv.ParseUint(fields[11], 10, 64); err != nil {
		return Stat{}, fmt.Errorf("stat utime: %w", err)
	}
	if s.STime, err = strconv.ParseUint(fields[12], 10, 64); err != nil {
		return Stat{}, fmt.Errorf("stat stime: %w", err)
	}
	if s.StartTicks, err = strconv.ParseUint(fields[19], 10, 64); err != nil {
		return Stat{}, fmt.Errorf("stat starttime: %w", err)
	}
	return s, nil
}

// TTYName names the terminal of a tty_nr as ps does for the two kinds a session runs on: a pseudo-terminal
// slave (`pts/N`, major 136 to 143) and a virtual console (`ttyN`, major 4). Anything else, and no
// terminal, is empty.
func TTYName(ttyNr int) string {
	if ttyNr <= 0 {
		return ""
	}
	major := (ttyNr >> 8) & 0xfff
	minor := (ttyNr & 0xff) | ((ttyNr >> 12) & 0xfff00)
	switch {
	case major >= 136 && major <= 143:
		return fmt.Sprintf("pts/%d", minor+(major-136)*256)
	case major == 4:
		return fmt.Sprintf("tty%d", minor)
	}
	return ""
}

// TestProcess reduces the local environment to a test-only decision.
func (p Procfs) TestProcess(ctx context.Context, pid int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Snapshot before the environment: exec can replace the executable between these reads. The old tmux
	// executable still proves that an unmarked environment may belong to the server, not the pane program.
	exe, exeErr := p.Exe(ctx, pid)
	data, err := os.ReadFile(filepath.Join(p.Root, strconv.Itoa(pid), "environ"))
	if err != nil {
		return false, err
	}
	if len(data) == 0 {
		return false, ErrEnvironmentPending
	}
	if TestEnvironment(string(data)) {
		return true, nil
	}
	if exeErr != nil {
		return false, exeErr
	}
	if filepath.Base(exe) == "tmux" {
		return false, p.tmuxChildEnvironment(ctx, pid, exe)
	}
	return false, nil
}

// tmuxChildEnvironment cannot decide from a forked child's inherited environment: tmux supplies its global
// environment only at exec. A different executable means exec has already happened, even for another tmux binary.
func (p Procfs) tmuxChildEnvironment(ctx context.Context, pid int, exe string) error {
	data, err := os.ReadFile(filepath.Join(p.Root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return goneOr(err)
	}
	stat, err := ParseStat(string(data))
	if err != nil {
		return err
	}
	parentExe, err := p.Exe(ctx, stat.PPID)
	if err != nil {
		return err
	}
	if exe == parentExe {
		return ErrEnvironmentPending
	}
	return nil
}

// LaneEnvironment reads only processes belonging to the daemon's user.
func (p Procfs) LaneEnvironment(ctx context.Context, pid int) (LaneEnvironment, error) {
	if err := ctx.Err(); err != nil {
		return LaneEnvironment{}, err
	}
	path := filepath.Join(p.Root, strconv.Itoa(pid), "environ")
	info, err := os.Stat(path)
	if err != nil {
		return LaneEnvironment{}, goneOr(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) {
		return LaneEnvironment{}, os.ErrPermission
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return LaneEnvironment{}, goneOr(err)
	}
	return ParseLaneEnvironment(string(data)), nil
}

// Owner is the user that owns /proc/<pid>, the process's effective user.
func (p Procfs) Owner(_ context.Context, pid int) (int, error) {
	info, err := os.Stat(filepath.Join(p.Root, strconv.Itoa(pid)))
	if err != nil {
		return 0, goneOr(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("no owner for process %d", pid)
	}
	return int(stat.Uid), nil
}
