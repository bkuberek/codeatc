package localsock

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// SystemProcs reads processes from the kernel with sysctl kern.proc.pid, with no process to run.
func SystemProcs() ProcReader { return darwinProcs{} }

type darwinProcs struct{}

// Read returns the parent, the start time and the controlling terminal of a process.
func (darwinProcs) Read(pid int) (ProcInfo, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.EIO) || errors.Is(err, unix.EINVAL) {
		// The kernel answers a PID that no process holds with one of these, by how far out of range it is.
		return ProcInfo{}, fmt.Errorf("read process %d: %w", pid, ErrNoProcess)
	}
	if err != nil {
		return ProcInfo{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	// An unused slot answers with an empty record.
	if int(kp.Proc.P_pid) != pid {
		return ProcInfo{}, fmt.Errorf("read process %d: %w", pid, ErrNoProcess)
	}
	start := kp.Proc.P_starttime
	// kinfo_proc holds no session ID (e_sess is a kernel address), so getsid reads it. 0 when the process is gone
	// by then, which the resolver takes as unknown and never as the owner.
	sid, err := unix.Getsid(pid)
	if err != nil {
		sid = 0
	}
	// getsid is a second call: the PID may have been reused since the sysctl read, which would pair this start time
	// with another process's session. Read the record again and take the session ID as unknown when it changed.
	if sid != 0 {
		again, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if err != nil || int(again.Proc.P_pid) != pid || again.Proc.P_starttime != start {
			sid = 0
		}
	}
	return ProcInfo{
		PID:         pid,
		PPID:        int(kp.Eproc.Ppid),
		StartedAtMs: start.Sec*1000 + int64(start.Usec)/1000,
		// A process with no controlling terminal has e_tdev of NODEV (-1), or 0.
		HasTTY: kp.Eproc.Tdev != 0 && kp.Eproc.Tdev != -1,
		SID:    sid,
	}, nil
}
