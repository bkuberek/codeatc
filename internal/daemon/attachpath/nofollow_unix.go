//go:build unix

package attachpath

import "syscall"

// noFollow makes open refuse a path whose last element is a symbolic link.
const noFollow = syscall.O_NOFOLLOW
