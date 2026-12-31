package localsock

import (
	"errors"
	"strconv"
	"strings"
)

// procStat is the part of /proc/<pid>/stat that the walk reads.
type procStat struct {
	ppid       int
	sid        int
	ttyNr      int
	startTicks int64
}

// parseStat reads /proc/<pid>/stat. The command name is in parentheses and may hold spaces and parentheses,
// so the fields are counted from the last closing one.
func parseStat(text string) (procStat, error) {
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return procStat{}, errors.New("the stat line has no command name")
	}
	fields := strings.Fields(text[end+1:])
	// fields[0] is the state (field 3), fields[1] the parent (4), fields[3] the session (6), fields[4] the
	// terminal (7), fields[19] the start (22).
	if len(fields) < 20 {
		return procStat{}, errors.New("the stat line is short")
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procStat{}, errors.New("the stat line has no parent")
	}
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		return procStat{}, errors.New("the stat line has no session")
	}
	tty, err := strconv.Atoi(fields[4])
	if err != nil {
		return procStat{}, errors.New("the stat line has no terminal")
	}
	start, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return procStat{}, errors.New("the stat line has no start time")
	}
	return procStat{ppid: ppid, sid: sid, ttyNr: tty, startTicks: start}, nil
}
