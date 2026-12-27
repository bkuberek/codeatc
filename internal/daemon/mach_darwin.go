package daemon

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

// atcd calls Mach through libSystem without cgo, the way golang.org/x/sys/unix calls libc on macOS: the linker imports
// each function from the library, a trampoline in mach_darwin.s jumps to it, and the runtime's syscall.syscall6 calls
// the trampoline on the system stack.

//go:cgo_import_dynamic libc_mach_host_self mach_host_self "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_host_statistics host_statistics "/usr/lib/libSystem.B.dylib"

// The addresses of the trampolines, which mach_darwin.s gives.
var (
	machHostSelfTrampolineAddr   uintptr
	hostStatisticsTrampolineAddr uintptr
)

// syscall6 calls a libSystem function with up to six arguments; the runtime implements it. With uintptrescapes, what
// a pointer argument points to lives on the heap, which never moves, so the address stays good for the whole call.
//
//go:linkname syscall6 syscall.syscall6
//go:uintptrescapes
func syscall6(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err syscall.Errno)

const (
	// hostCPULoadInfo is HOST_CPU_LOAD_INFO, the flavor of host_statistics that gives host_cpu_load_info.
	hostCPULoadInfo = 3
	// hostCPULoadInfoCount is HOST_CPU_LOAD_INFO_COUNT, the size of host_cpu_load_info in integer_t.
	hostCPULoadInfoCount = 4
)

// hostPort is the send right to the host port that mach_host_self gives, asked for once: each call adds a reference to
// the right.
var hostPort = sync.OnceValue(func() uint32 {
	port, _, _ := syscall6(machHostSelfTrampolineAddr, 0, 0, 0, 0, 0, 0)
	return uint32(port)
})

// hostCPUTicks asks host_statistics for HOST_CPU_LOAD_INFO: the ticks of each CPU state since boot, summed over the
// cores. It starts no process and takes microseconds.
func hostCPUTicks() (machCPUTicks, error) {
	port := hostPort()
	if port == 0 {
		return machCPUTicks{}, errors.New("mach_host_self gave no host port")
	}
	var ticks machCPUTicks
	count := uint32(hostCPULoadInfoCount)
	kr, _, _ := syscall6(hostStatisticsTrampolineAddr, uintptr(port), hostCPULoadInfo,
		uintptr(unsafe.Pointer(&ticks[0])), uintptr(unsafe.Pointer(&count)), 0, 0)
	if code := int32(kr); code != 0 {
		return machCPUTicks{}, fmt.Errorf("host_statistics: kern_return_t %d", code)
	}
	if count != hostCPULoadInfoCount {
		return machCPUTicks{}, fmt.Errorf("host_statistics gave %d of the %d numbers of host_cpu_load_info", count, hostCPULoadInfoCount)
	}
	return ticks, nil
}
