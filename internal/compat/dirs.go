package compat

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Dir is a directory of a binary under its name before and after the rename (deployment.md, "Old directories").
type Dir struct{ Old, New string }

// DaemonConfigDir is atcd's configuration directory below home, with its old path.
func DaemonConfigDir(home string) Dir {
	return Dir{filepath.Join(home, ".config", "labd"), filepath.Join(home, ".config", "atcd")}
}

// DaemonStateDir is atcd's default state directory below home, with its old path.
func DaemonStateDir(home string) Dir {
	return Dir{filepath.Join(home, ".local", "state", "labd"), filepath.Join(home, ".local", "state", "atcd")}
}

// ConsoleConfigDir is atc-tower's configuration directory below home, with its old path.
func ConsoleConfigDir(home string) Dir {
	return Dir{filepath.Join(home, ".config", "lab-console"), filepath.Join(home, ".config", "atc-tower")}
}

// ConsoleDataDir is atc-tower's default data directory below home, with its old path.
func ConsoleDataDir(home string) Dir {
	return Dir{filepath.Join(home, ".local", "share", "lab-console"), filepath.Join(home, ".local", "share", "atc-tower")}
}

// Move moves d.Old to d.New when d.Old is a directory and d.New does not exist, with one rename, and then makes
// d.Old a symbolic link to d.New, so that a unit, an env file or a running process that names the old path still
// finds its files. It says what it did, for the binary to print: nothing when there is nothing to move or d.Old is
// a link already; a warning when both exist, which leaves both as they are.
func (d Dir) Move() (string, error) {
	if !MayTouch(d.Old) || !MayTouch(d.New) {
		return "", nil
	}
	old, err := os.Lstat(d.Old)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("look at %s: %w", d.Old, err)
	}
	if !old.IsDir() {
		return "", nil // a link made by an earlier move, or a file that is not ours
	}
	switch _, err := os.Lstat(d.New); {
	case err == nil:
		return fmt.Sprintf("%s is left as it is: it holds files from before the rename to CodeATC, and %s is used", d.Old, d.New), nil
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("look at %s: %w", d.New, err)
	}
	if err := os.MkdirAll(filepath.Dir(d.New), 0o700); err != nil {
		return "", fmt.Errorf("move %s: %w", d.Old, err)
	}
	if err := os.Rename(d.Old, d.New); err != nil {
		return "", fmt.Errorf("move %s to %s: %w", d.Old, d.New, err)
	}
	if err := os.Symlink(d.New, d.Old); err != nil {
		return "", fmt.Errorf("moved %s to %s, but could not link the old path to it: %w", d.Old, d.New, err)
	}
	return fmt.Sprintf("moved %s to %s, and left a link at the old path", d.Old, d.New), nil
}

// MoveAll moves each directory, writing what it did to say, and stops at the first error.
func MoveAll(say func(string), dirs ...Dir) error {
	for _, d := range dirs {
		msg, err := d.Move()
		if err != nil {
			return err
		}
		if msg != "" && say != nil {
			say(msg)
		}
	}
	return nil
}

// RemoveLink removes d.Old when it is the link a move left, for a teardown that purges d.New.
func (d Dir) RemoveLink() error {
	if !MayTouch(d.Old) {
		return nil
	}
	target, err := os.Readlink(d.Old)
	if err != nil || target != d.New {
		return nil // no link, or not ours
	}
	if err := os.Remove(d.Old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the link %s: %w", d.Old, err)
	}
	return nil
}

// MayTouch says whether a move, or a dial of an old socket, may touch path: always in a binary, and in a test binary only below the temporary
// directory, so that no test ever moves the directories of the person who runs it, whatever HOME it was given.
func MayTouch(path string) bool {
	if !testing.Testing() {
		return true
	}
	rel, err := filepath.Rel(os.TempDir(), path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
