package localsock

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

// PeerOf reads the credentials of the process that connected, from SO_PEERCRED.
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
		cred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			inside = fmt.Errorf("SO_PEERCRED: %w", err)
			return
		}
		peer = Peer{PID: int(cred.Pid), UID: int(cred.Uid)}
	}); err != nil {
		return Peer{}, fmt.Errorf("read the peer credentials: %w", err)
	}
	if inside != nil {
		return Peer{}, fmt.Errorf("read the peer credentials: %w", inside)
	}
	return peer, nil
}
