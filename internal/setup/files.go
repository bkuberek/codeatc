package setup

import (
	"bufio"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/internal/compat"
)

// markerLines is how many lines from the top the comment of setup may be on: the first, or in a LaunchAgent the one
// after the XML declaration.
const markerLines = 2

// Owned reports whether a file exists and whether it is setup's own: one of its first lines names marker
// ("Written by atc-tower setup").
func Owned(path, marker string) (exists, owned bool, err error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, Failf("read %s: %v", path, err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	old := compat.OldMarker(marker)
	for i := 0; i < markerLines && scanner.Scan(); i++ {
		// A file the setup of the binary's old name wrote is setup's own too, until v1.0.0 (deployment.md, "Old
		// service units").
		if line := scanner.Text(); strings.Contains(line, marker) || old != "" && strings.Contains(line, old) {
			return true, true, nil
		}
	}
	return true, false, nil
}

// NotOurs is the error of a file that setup did not write: setup and teardown leave it in place.
func NotOurs(path, writer string) *Error {
	err := Failf("%s was not written by %s, so it is left as it is: move it away first, then run the command again", path, writer)
	err.notOurs = true
	return err
}

// CheckOwned refuses a file that exists and is not setup's own.
func CheckOwned(path, marker, writer string) error {
	exists, owned, err := Owned(path, marker)
	if err != nil {
		return err
	}
	if exists && !owned {
		return NotOurs(path, writer)
	}
	return nil
}

// WriteFile writes content to path when the file does not hold it already, and reports whether it wrote. The file
// is a new one renamed into place, so it is whole or absent, with mode; a missing directory is made with dirMode. A
// file that holds content but has another mode gets mode, which is not a write.
func WriteFile(path string, content []byte, mode, dirMode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, content) {
		if info, err := os.Stat(path); err == nil && info.Mode().Perm() != mode {
			if err := os.Chmod(path, mode); err != nil {
				return false, Failf("set the mode of %s: %v", path, err)
			}
		}
		return false, nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return false, Failf("make %s: %v", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return false, Failf("write %s: %v", path, err)
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return false, Failf("write %s: %v", path, err)
	}
	if _, err := tmp.Write(content); err != nil {
		return false, Failf("write %s: %v", path, err)
	}
	if err := tmp.Sync(); err != nil {
		return false, Failf("write %s: %v", path, err)
	}
	if err := tmp.Close(); err != nil {
		return false, Failf("write %s: %v", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, Failf("write %s: %v", path, err)
	}
	done = true
	return true, nil
}

// PrivateDir makes dir with mode 0700, and makes one that exists private: the env files in it are only as private
// as it is.
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Failf("make %s: %v", dir, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return Failf("check %s: %v", dir, err)
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return Failf("make %s private: %v", dir, err)
		}
	}
	return nil
}

// RemoveFile removes the file at path, of any kind but a directory, and reports whether there was one.
func RemoveFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, Failf("remove %s: %v", path, err)
	}
	if info.IsDir() {
		return false, Failf("remove %s: it is a directory, so it is left as it is", path)
	}
	if err := os.Remove(path); err != nil {
		return false, Failf("remove %s: %v", path, err)
	}
	return true, nil
}

// RemoveGlob removes the files that a pattern of filepath.Glob matches, and returns how many it removed.
func RemoveGlob(pattern string) (int, error) {
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return 0, Failf("remove %s: %v", pattern, err)
	}
	n := 0
	for _, path := range paths {
		removed, err := RemoveFile(path)
		if err != nil {
			return n, err
		}
		if removed {
			n++
		}
	}
	return n, nil
}

// RemoveTree removes, below dir, the files a program of this project made there: files at most depth levels down,
// and then each directory it emptied, dir included. Anything deeper, or a directory it could not empty, stays, and
// is returned, so that a directory set to a wrong path loses nothing but such files.
//
// It never follows a symbolic link. One below dir is removed as the entry it is. One where a directory is walked, dir
// itself included, stays and is returned, as anything that is not a directory there does: what it points to is not
// the program's to remove. Each directory is opened relative to the one above it (os.Root) and checked to be the one
// that was looked at, so a link swapped in while it runs is not followed either.
func RemoveTree(dir string, depth int) (kept []string, err error) {
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, Failf("read %s: %v", filepath.Dir(dir), err)
	}
	defer func() { _ = parent.Close() }()
	return removeTreeIn(parent, filepath.Base(dir), dir, depth)
}

// removeTreeIn is RemoveTree of the directory name in parent, which path names.
func removeTreeIn(parent *os.Root, name, path string, depth int) (kept []string, err error) {
	info, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, Failf("read %s: %v", path, err)
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, Failf("read %s: %v", path, err)
	}
	defer func() { _ = root.Close() }()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		return []string{path}, nil
	}
	entries, err := readRoot(root)
	if err != nil {
		return nil, Failf("read %s: %v", path, err)
	}
	for _, entry := range entries {
		child := filepath.Join(path, entry.Name())
		switch {
		case !entry.IsDir():
			if err := root.Remove(entry.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return kept, Failf("remove %s: %v", child, err)
			}
		case depth > 1:
			more, err := removeTreeIn(root, entry.Name(), child, depth-1)
			kept = append(kept, more...)
			if err != nil {
				return kept, err
			}
		default:
			kept = append(kept, child)
		}
	}
	if len(kept) > 0 {
		return kept, nil
	}
	if entries, err := readRoot(root); err != nil {
		return kept, Failf("read %s: %v", path, err)
	} else if len(entries) > 0 {
		return kept, nil
	}
	if err := parent.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return kept, Failf("remove %s: %v", path, err)
	}
	return kept, nil
}

// readRoot lists the directory root is.
func readRoot(root *os.Root) ([]fs.DirEntry, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.ReadDir(-1)
}

// RemoveDirIfEmpty removes dir when it holds nothing, and reports whether it did.
func RemoveDirIfEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, Failf("read %s: %v", dir, err)
	}
	if len(entries) > 0 {
		return false, nil
	}
	if err := os.Remove(dir); err != nil {
		return false, Failf("remove %s: %v", dir, err)
	}
	return true, nil
}
