//go:build !darwin && !linux

package localsock

// SystemProcs reads no process on this operating system: every read fails.
func SystemProcs() ProcReader {
	return ProcReaderFunc(func(int) (ProcInfo, error) { return ProcInfo{}, ErrUnsupported })
}
