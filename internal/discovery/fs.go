package discovery

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"
)

// FileInfo is what discovery uses of a stat.
type FileInfo struct {
	Size    int64
	ModTime time.Time
	// Inode identifies the file, so a replaced one is told from a grown one.
	Inode uint64
	IsDir bool
}

// FS is the only door through which discovery touches files. A read opens the file, reads the bytes it
// asked for and closes it, so no transcript or rollout stays open between cycles (session-discovery.md,
// "Resource limits"). Tests wrap it to count opens and bytes.
type FS interface {
	Stat(path string) (FileInfo, error)
	ReadDir(path string) ([]fs.DirEntry, error)
	// ReadRange reads up to n bytes at offset off. A short read at the end of the file is not an error.
	ReadRange(path string, off int64, n int) ([]byte, error)
}

// OS is the FS of the real file system.
type OS struct{}

// Stat stats a path.
func (OS) Stat(path string) (FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileInfo{}, err
	}
	fi := FileInfo{Size: info.Size(), ModTime: info.ModTime(), IsDir: info.IsDir()}
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		fi.Inode = toUint64(sys.Ino)
	}
	return fi, nil
}

// ReadDir lists a directory.
func (OS) ReadDir(path string) ([]fs.DirEntry, error) { return os.ReadDir(path) }

// ReadRange opens a file, reads at an offset and closes it.
func (OS) ReadRange(path string, off int64, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, n)
	read, err := f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:read], nil
}

// toUint64 widens an inode number, which is 32 bits wide on some platforms.
func toUint64[T ~uint32 | ~uint64](v T) uint64 { return uint64(v) }
