//go:build linux

// Package processguard applies process-level hardening before daemon command dispatch.
package processguard

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Harden disables core dumps and same-user process inspection on Linux.
func Harden() error {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("disable process dumpability: %w", err)
	}
	return nil
}
