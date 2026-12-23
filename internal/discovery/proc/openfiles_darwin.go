package proc

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Cwd is `lsof -a -p <pid> -d cwd -Fn`.
func (s psSource) Cwd(ctx context.Context, pid int) (string, error) {
	out, err := s.run(ctx, nil, "lsof", "-w", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn")
	if err != nil && !exitedWithStatus(err) {
		return "", fmt.Errorf("lsof cwd: %w", err)
	}
	for _, names := range ParseLsofNames(string(out)) {
		if len(names) > 0 {
			return names[0], nil
		}
	}
	return "", ErrGone
}

// Exe is `lsof -a -p <pid> -d txt -Fn`, whose first file is the program text of the process.
func (s psSource) Exe(ctx context.Context, pid int) (string, error) {
	out, err := s.run(ctx, nil, "lsof", "-w", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-Fn")
	if err != nil && !exitedWithStatus(err) {
		return "", fmt.Errorf("lsof txt: %w", err)
	}
	for _, names := range ParseLsofNames(string(out)) {
		for _, name := range names {
			if strings.HasPrefix(name, "/") {
				return name, nil
			}
		}
	}
	return "", ErrGone
}

// OpenFiles is one `lsof -p <pids> -Fpn`, which lists every file the given processes hold; the files under
// the directory are the answer. lsof exits 1 when a listed process has ended, and its other output stays
// good.
func (s psSource) OpenFiles(ctx context.Context, pids []int, under string) (map[string][]int, error) {
	if len(pids) == 0 {
		return map[string][]int{}, nil
	}
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	out, err := s.run(ctx, nil, "lsof", "-w", "-p", strings.Join(list, ","), "-Fpn")
	if err != nil && !exitedWithStatus(err) {
		return nil, fmt.Errorf("lsof: %w", err)
	}
	return groupHolders(ParseLsofNames(string(out)), namesOf(under)...), nil
}
