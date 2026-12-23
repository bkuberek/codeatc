package localsock

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

// PeerOf reads the credentials of the process that connected: its PID from LOCAL_PEERPID and its user ID from
// LOCAL_PEERCRED.
func PeerOf(conn *net.UnixConn) (Peer, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return Peer{}, fmt.Errorf("read the peer credentials: %w", err)
	}
	var (
		peer   Peer
		inside error
	)
	if err := raw.Control(func(fd uintptr) {
		pid, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		if err != nil {
			inside = fmt.Errorf("LOCAL_PEERPID: %w", err)
			return
		}
		cred, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if err != nil {
			inside = fmt.Errorf("LOCAL_PEERCRED: %w", err)
			return
		}
		peer = Peer{PID: pid, UID: int(cred.Uid)}
	}); err != nil {
		return Peer{}, fmt.Errorf("read the peer credentials: %w", err)
	}
	if inside != nil {
		return Peer{}, fmt.Errorf("read the peer credentials: %w", inside)
	}
	return peer, nil
}
