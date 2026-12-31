package attachpath

import "golang.org/x/sys/unix"

// dirFlags open a directory of the walk only to go through it and fstat it: O_SEARCH (a directory, for search only)
// needs no read permission.
const dirFlags = unix.O_SEARCH | unix.O_NOFOLLOW | unix.O_CLOEXEC
