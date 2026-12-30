package proc

import (
	"bufio"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// LstartLayout is the format of `ps -o lstart`, and of the registry's procStart on macOS.
const LstartLayout = "Mon Jan _2 15:04:05 2006"

// ParseLstart reads an lstart string as UTC. Runs of spaces count as one, because ps pads a one-digit
// day with a space.
func ParseLstart(s string) (time.Time, error) {
	t, err := time.ParseInLocation(LstartLayout, normalizeSpaces(s), time.UTC)
	if err != nil {
		return time.Time{}, fmt.Errorf("lstart %q: %w", s, err)
	}
	return t, nil
}

// FormatLstart writes a time in the lstart form, in UTC.
func FormatLstart(t time.Time) string { return t.UTC().Format(LstartLayout) }

func normalizeSpaces(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 5 && len(fields[2]) == 1 {
		fields[2] = " " + fields[2]
	}
	return strings.Join(fields, " ")
}

var psLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(\w{3}\s+\w{3}\s+\d{1,2}\s+\d\d:\d\d:\d\d\s+\d{4})\s+(\S+)\s+(.+?)\s*$`)

// ParsePS reads the output of `TZ=UTC ps -axo pid=,ppid=,lstart=,tty=,comm=`. A line that does not read is
// skipped, and the count of those is returned so a caller can see drift.
func ParsePS(out string) (procs []Proc, skipped int) {
	for line := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := psLine.FindStringSubmatch(line)
		if m == nil {
			skipped++
			continue
		}
		pid, _ := strconv.Atoi(m[1])
		ppid, _ := strconv.Atoi(m[2])
		start, err := ParseLstart(m[3])
		if err != nil {
			skipped++
			continue
		}
		exe := ""
		if strings.HasPrefix(m[5], "/") {
			exe = m[5]
		}
		procs = append(procs, Proc{
			PID: pid, PPID: ppid, Start: start, StartKey: FormatLstart(start),
			TTY: cleanTTY(m[4]), Comm: baseName(m[5]), Exe: exe,
		})
	}
	return procs, skipped
}

func cleanTTY(tty string) string {
	switch tty {
	case "??", "?", "-", "":
		return ""
	}
	return strings.TrimPrefix(tty, "/dev/")
}

// baseName is the last element of an executable path; a name with no slash stays as it is.
func baseName(comm string) string {
	if strings.HasPrefix(comm, "/") {
		return filepath.Base(comm)
	}
	return comm
}

// ParseTable reads the process table of a fixture: one process per line, with tab-separated columns pid,
// ppid, start, tty, comm and, when present, flags (space-separated) and the start key. The start is an
// lstart in UTC. The Go capture tool writes it, and the fixtures of spike S2 are normalized to it.
func ParseTable(text string) ([]Proc, error) {
	var procs []Proc
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 5 {
			return nil, fmt.Errorf("process table line %q has %d columns, want at least 5", line, len(cols))
		}
		pid, err1 := strconv.Atoi(cols[0])
		ppid, err2 := strconv.Atoi(cols[1])
		if err := errors.Join(err1, err2); err != nil {
			return nil, fmt.Errorf("process table line %q: %w", line, err)
		}
		start, err := ParseLstart(cols[2])
		if err != nil {
			return nil, err
		}
		p := Proc{PID: pid, PPID: ppid, Start: start, StartKey: FormatLstart(start), TTY: cleanTTY(cols[3]), Comm: cols[4]}
		if len(cols) > 6 && cols[6] != "" {
			p.StartKey = cols[6]
		}
		procs = append(procs, p)
	}
	return procs, sc.Err()
}

// ParseTableFlags reads the flags column of a fixture process table into a map by PID.
func ParseTableFlags(text string) map[int][]string {
	flags := map[int][]string{}
	for line := range strings.SplitSeq(text, "\n") {
		cols := strings.Split(line, "\t")
		if len(cols) < 6 || strings.TrimSpace(cols[5]) == "" {
			continue
		}
		pid, err := strconv.Atoi(cols[0])
		if err != nil {
			continue
		}
		flags[pid] = strings.Fields(cols[5])
	}
	return flags
}

// FormatTable writes a process table as ParseTable reads it. Flags and start keys are looked up by PID
// and may be missing.
func FormatTable(procs []Proc, flags map[int][]string) string {
	var b strings.Builder
	for _, p := range procs {
		startKey := ""
		if p.StartKey != "" && p.StartKey != FormatLstart(p.Start) {
			startKey = p.StartKey
		}
		cols := []string{strconv.Itoa(p.PID), strconv.Itoa(p.PPID), FormatLstart(p.Start), p.TTY, p.Comm,
			strings.Join(flags[p.PID], " "), startKey}
		for len(cols) > 5 && cols[len(cols)-1] == "" {
			cols = cols[:len(cols)-1]
		}
		b.WriteString(strings.Join(cols, "\t"))
		b.WriteByte('\n')
	}
	return b.String()
}

// FlagsOf keeps the flags of a command line and drops their values and the program name. A word that
// starts with a hyphen is a flag; `--name=value` keeps `--name`; a lone `--` and a lone `-` are dropped.
// Only the first command word app-server or pid-update-loop survives the positional argument filter.
func FlagsOf(args []string) []string {
	var flags []string
	for i, arg := range args {
		if i == 1 && (arg == "app-server" || arg == "pid-update-loop") {
			flags = append(flags, arg)
			continue
		}
		if i == 0 || !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
			continue
		}
		if name, _, ok := strings.Cut(arg, "="); ok {
			arg = name
		}
		flags = append(flags, arg)
	}
	return flags
}

// ParseCPUTime reads the TIME column of ps: `[[dd-]hh:]mm:ss[.ff]`.
func ParseCPUTime(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	var days int
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, fmt.Errorf("cpu time %q", s)
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("cpu time %q", s)
	}
	var total time.Duration
	for i, part := range parts {
		if i == len(parts)-1 {
			sec, err := strconv.ParseFloat(part, 64)
			if err != nil || sec < 0 {
				return 0, fmt.Errorf("cpu time %q", s)
			}
			total += time.Duration(sec * float64(time.Second))
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("cpu time %q", s)
		}
		unit := time.Minute
		if len(parts) == 3 && i == 0 {
			unit = time.Hour
		}
		total += time.Duration(n) * unit
	}
	return total + time.Duration(days)*24*time.Hour, nil
}

// ParseLsofNames reads `lsof -Fpn` output into the files each process holds: a `p<pid>` line starts a
// process and each `n<name>` line names a file it holds.
func ParseLsofNames(out string) map[int][]string {
	held := map[int][]string{}
	cur := 0
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			cur, _ = strconv.Atoi(line[1:])
		case 'n':
			if cur > 0 {
				held[cur] = append(held[cur], line[1:])
			}
		}
	}
	return held
}

// groupHolders turns what each process holds into the holders of each file under any of the directories.
func groupHolders(held map[int][]string, under ...string) map[string][]int {
	holders := map[string][]int{}
	prefixes := make([]string, len(under))
	for i, dir := range under {
		prefixes[i] = strings.TrimSuffix(dir, "/") + "/"
	}
	for pid, names := range held {
		for _, name := range names {
			if slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
				holders[name] = append(holders[name], pid)
			}
		}
	}
	for _, pids := range holders {
		slices.Sort(pids)
	}
	return holders
}

// namesOf returns a directory as the caller names it and as the system names it. The system reports an open file by
// its real path (lsof and /proc do), so a directory that lies behind a symbolic link, such as a home directory on
// another volume or a ~/.codex that a tool links, is found by the second.
func namesOf(dir string) []string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		return []string{dir, resolved}
	}
	return []string{dir}
}

// psNoMatch is the status ps exits with when no process matches its -p list, printing nothing under `-o <field>=`.
const psNoMatch = 1

// ProbeOutcome reads what `ps -o pid=,ppid=,lstart=,tty=,comm= -p <pid>` answered. Only ps's own answer that nothing
// matched (status 1 and no output) says the process is gone, as ErrGone; any other failure (another status, ps ended
// by a signal, a timeout) is no evidence and comes back as an error, because a session ends only on positive evidence
// that its process is gone (session-discovery.md, "Merge algorithm", step 9).
func ProbeOutcome(pid int, out []byte, err error) (Proc, error) {
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit) && exit.Exited() && exit.ExitCode() == psNoMatch && strings.TrimSpace(string(out)) == "":
		return Proc{}, ErrGone
	default:
		return Proc{}, fmt.Errorf("ps: %w", err)
	}
	procs, _ := ParsePS(string(out))
	for _, p := range procs {
		if p.PID == pid {
			return p, nil
		}
	}
	return Proc{}, fmt.Errorf("ps named no process %d", pid)
}
