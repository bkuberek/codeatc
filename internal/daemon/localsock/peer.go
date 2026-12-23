// Package localsock serves atcd's local socket and identifies who is at the other end of it
// (security.md, "Local socket"; messaging.md, "Sending").
//
// Three things are checked, in this order:
//
//   - The socket is mode 0600 in a 0700 directory, so only the owner's processes can connect at all.
//   - The peer credentials of each connection (LOCAL_PEERPID and LOCAL_PEERCRED on macOS, SO_PEERCRED on
//     Linux) must name the owner's user ID. A connection from any other user is closed before it is read.
//   - The caller is the process that connected. Resolver walks up its process tree to a process that discovery
//     knows as a session, so an agent can never choose its own identity: whatever it connects through, its
//     ancestors are its own.
package localsock

import (
	"errors"
	"net"
)

// Peer is the process at the other end of a connection, as the kernel reports it when the connection is made.
type Peer struct {
	PID int
	UID int
}

// PeerFunc reads the credentials of a connection's peer.
type PeerFunc func(*net.UnixConn) (Peer, error)

// ErrUnsupported says this operating system gives no peer credentials, which atcd needs.
var ErrUnsupported = errors.New("peer credentials are read on macOS and Linux only")
