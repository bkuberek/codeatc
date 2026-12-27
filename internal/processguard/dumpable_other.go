//go:build !linux

package processguard

// Harden is a no-op on platforms without Linux's dumpability control.
func Harden() error { return nil }
