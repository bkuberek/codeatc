//go:build !darwin && !linux

package localsock

import "net"

// PeerOf is not available on this operating system.
func PeerOf(*net.UnixConn) (Peer, error) { return Peer{}, ErrUnsupported }
