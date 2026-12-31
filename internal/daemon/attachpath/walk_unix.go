//go:build linux || darwin

package attachpath

import (
	"errors"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// openNoLinks opens the regular file at target, an absolute real path, without following a symbolic link at any
// element: each directory from the root down is opened relative to the one before with O_NOFOLLOW, and must be a
// directory, and the file itself is opened the same way. A link swapped in for any element after the check is
// errLinked, not followed. It answers the open file and the directories it went through, the root first.
func openNoLinks(target string) (*os.File, []step, error) {
	if !strings.HasPrefix(target, "/") {
		return nil, nil, errors.New("not an absolute path")
	}
	dir, err := unix.Open("/", dirFlags, 0)
	if err != nil {
		return nil, nil, &os.PathError{Op: "open", Path: "/", Err: err}
	}
	defer func() { _ = unix.Close(dir) }()
	first, err := stepOf("/", dir)
	if err != nil {
		return nil, nil, err
	}
	steps := []step{first}
	parts := strings.Split(strings.Trim(target, "/"), "/")
	for _, name := range parts[:len(parts)-1] {
		next, err := unix.Openat(dir, name, dirFlags, 0)
		if err != nil {
			return nil, nil, walkErr(target, err)
		}
		_ = unix.Close(dir)
		dir = next
		s, err := stepOf(name, dir)
		if err != nil {
			return nil, nil, err
		}
		steps = append(steps, s)
	}
	fd, err := unix.Openat(dir, parts[len(parts)-1], unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, walkErr(target, err)
	}
	// O_NONBLOCK only keeps a FIFO swapped in from blocking the open; the file is read in blocking mode.
	if err := unix.SetNonblock(fd, false); err != nil {
		_ = unix.Close(fd)
		return nil, nil, &os.PathError{Op: "open", Path: target, Err: err}
	}
	return os.NewFile(uintptr(fd), target), steps, nil
}

// stepOf is one directory of the walk, checked to be a directory.
func stepOf(name string, fd int) (step, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return step{}, &os.PathError{Op: "fstat", Path: name, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return step{}, errLinked
	}
	return step{name: name, id: fileID{dev: uint64(st.Dev), ino: uint64(st.Ino)}}, nil //nolint:gosec,unconvert // Dev is signed on darwin
}

// walkErr is an open's error: a link where a directory or the file was is errLinked.
func walkErr(target string, err error) error {
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		return errLinked
	}
	return &os.PathError{Op: "open", Path: target, Err: err}
}

// idOf is the device and inode of a file's information.
func idOf(info os.FileInfo) (fileID, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true //nolint:gosec,unconvert // Dev is signed on darwin
}
