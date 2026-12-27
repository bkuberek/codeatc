// The trampolines of mach_darwin.go: each jumps to the libSystem function it names. The same text assembles for amd64
// and arm64.

#include "textflag.h"

TEXT libc_mach_host_self_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_mach_host_self(SB)
GLOBL	·machHostSelfTrampolineAddr(SB), RODATA, $8
DATA	·machHostSelfTrampolineAddr(SB)/8, $libc_mach_host_self_trampoline<>(SB)

TEXT libc_host_statistics_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_host_statistics(SB)
GLOBL	·hostStatisticsTrampolineAddr(SB), RODATA, $8
DATA	·hostStatisticsTrampolineAddr(SB)/8, $libc_host_statistics_trampoline<>(SB)
