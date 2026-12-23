package daemon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/bkuberek/codeatc/internal/localapi"
)

// Paths are the files of atcd's state directory, ~/.local/state/atcd by default (worker-protocol.md,
// "Register"; architecture.md, "Failure behavior").
type Paths struct {
	// Dir is the state directory, mode 0700.
	Dir string
	// Credential holds the machine's credential and nothing else, mode 0600.
	Credential string
	// Identity holds console_url, ca_sha256, machine_id and name, mode 0600.
	Identity string
	// Lock is held for the life of an atcd process, so that two never run on one machine.
	Lock string
	// Socket is the local socket of `atc`.
	Socket string
	// Journal is the durable event queue.
	Journal string
}

// PathsIn returns the paths of a state directory.
func PathsIn(dir string) Paths {
	return Paths{
		Dir:        dir,
		Credential: filepath.Join(dir, localapi.CredentialFile),
		Identity:   filepath.Join(dir, localapi.IdentityFile),
		Lock:       filepath.Join(dir, "atcd.lock"),
		Socket:     filepath.Join(dir, localapi.SocketFile),
		Journal:    filepath.Join(dir, "journal.db"),
	}
}

// DefaultPaths returns the paths of this machine's state directory: ATCD_STATE_DIR, or ~/.local/state/atcd.
func DefaultPaths() (Paths, error) {
	dir, err := localapi.StateDir()
	if err != nil {
		return Paths{}, err
	}
	return PathsIn(dir), nil
}

// EnsureDir creates the state directory with mode 0700, and makes one that exists private as well: the
// credential and the socket in it are only as private as it is.
func (p Paths) EnsureDir() error {
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return fmt.Errorf("create the state directory %s: %w", p.Dir, err)
	}
	info, err := os.Stat(p.Dir)
	if err != nil {
		return fmt.Errorf("check the state directory %s: %w", p.Dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("the state directory %s is no directory", p.Dir)
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(p.Dir, 0o700); err != nil {
			return fmt.Errorf("make the state directory %s private (it is mode %04o): %w", p.Dir, info.Mode().Perm(), err)
		}
	}
	return nil
}

// ErrAlreadyRunning says another atcd process of this machine holds the daemon's lock.
var ErrAlreadyRunning = errors.New("another atcd is already running on this machine")

// lock is the daemon's flock on atcd.lock.
type lock struct{ file *os.File }

// acquireLock takes the daemon's lock without waiting. The lock lasts as long as the process does, and the file
// is close-on-exec, so no child (a tmux server among them) holds it past atcd.
func acquireLock(path string) (*lock, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the lock file %s: %w", path, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	// The PID is for the owner who wonders which process holds the lock; the lock itself is the flock.
	if err := file.Truncate(0); err == nil {
		_, _ = fmt.Fprintf(file, "%d\n", os.Getpid())
	}
	return &lock{file: file}, nil
}

func (l *lock) release() { _ = l.file.Close() }

// The lock and the socket of labd, atcd's name before the rename to CodeATC (deployment.md, "Old directories").
const (
	OldLockFile   = "labd.lock"
	OldSocketFile = localapi.OldSocketFile
)

// checkOldLock says ErrAlreadyRunning when a process holds the lock at path, which it never creates, and lets go
// of it at once.
func checkOldLock(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the lock file %s: %w", path, err)
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrAlreadyRunning
		}
		return fmt.Errorf("lock %s: %w", path, err)
	}
	return nil
}

// linkOldSocket makes labd.sock in the state directory a link to atcd's socket, so that a lab mcp started before the
// rename, which dials ~/.local/state/labd/labd.sock, reaches atcd through the old directory's link. Whatever was
// there, a dead labd's socket or an earlier link, is replaced.
func linkOldSocket(p Paths) error {
	old := filepath.Join(p.Dir, OldSocketFile)
	if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(filepath.Base(p.Socket), old)
}

// exists says whether a file is there.
func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
