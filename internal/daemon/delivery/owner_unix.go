//go:build unix

package delivery

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedByUs says whether a file belongs to the user atcd runs as.
func ownedByUs(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return !ok || int(stat.Uid) == os.Getuid()
}
