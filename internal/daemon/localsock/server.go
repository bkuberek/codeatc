package localsock

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// maxSocketPath is the longest socket path that fits sockaddr_un on macOS (104 bytes with the terminating
// zero) and Linux (108). The shorter limit applies everywhere, so a state directory that works on one machine
// works on all.
const maxSocketPath = 103

// Server is atcd's local socket.
type Server struct {
	path     string
	listener *net.UnixListener
	uid      int
	peer     PeerFunc
	log      *slog.Logger
}

// Option adjusts a Server.
type Option func(*Server)

// WithPeerFunc replaces how the server reads a peer's credentials, for tests of the user check.
func WithPeerFunc(f PeerFunc) Option { return func(s *Server) { s.peer = f } }

// WithUID sets the user ID that may connect. The default is the user ID of this process.
func WithUID(uid int) Option { return func(s *Server) { s.uid = uid } }

// WithLogger sets where the server logs a connection it refused.
func WithLogger(log *slog.Logger) Option { return func(s *Server) { s.log = log } }

// Listen creates the socket at path with mode 0600. The directory that holds it must be mode 0700 and
// the owner's, because the mode of a socket alone is no promise on every system.
func Listen(path string, options ...Option) (*Server, error) {
	s := &Server{path: path, uid: os.Getuid(), peer: PeerOf, log: slog.New(slog.DiscardHandler)}
	for _, option := range options {
		option(s)
	}
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("the socket path %q is %d bytes, and a Unix socket path is at most %d: use a shorter state directory", path, len(path), maxSocketPath)
	}
	if err := checkDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := removeStale(path); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("make %s private: %w", path, err)
	}
	s.listener = listener
	return s, nil
}

// checkDir refuses a directory that other users can enter.
func checkDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("the socket's directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("the socket's directory %s is no directory", dir)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the socket's directory %s is mode %04o, and other users could reach the socket through it: make it 0700", dir, info.Mode().Perm())
	}
	return nil
}

// removeStale removes the socket file that an atcd that did not shut down cleanly left. The caller holds the
// daemon's lock, so no other atcd uses it. Anything else at that path stays, and is an error.
func removeStale(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("check %s: %w", path, err)
	case info.Mode()&os.ModeSocket == 0:
		return fmt.Errorf("%s exists and is no socket: move it away", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove the stale socket %s: %w", path, err)
	}
	return nil
}

// Path returns the socket's path.
func (s *Server) Path() string { return s.path }

type peerKey struct{}

// PeerFrom returns the credentials of the connection that a request came in on.
func PeerFrom(ctx context.Context) (Peer, bool) {
	peer, ok := ctx.Value(peerKey{}).(Peer)
	return peer, ok
}

// peerConn is a connection whose peer was checked at accept.
type peerConn struct {
	net.Conn
	peer Peer
}

// guarded accepts only connections of the owner's user ID. A connection whose peer cannot be read, or is
// another user's, is closed before anything is read from it.
type guarded struct {
	*net.UnixListener
	s *Server
}

func (g guarded) Accept() (net.Conn, error) {
	for {
		conn, err := g.AcceptUnix()
		if err != nil {
			return nil, err
		}
		peer, err := g.s.peer(conn)
		switch {
		case err != nil:
			g.s.log.Warn("refused a local connection: its credentials cannot be read", "error", err)
		case peer.UID != g.s.uid:
			g.s.log.Warn("refused a local connection of another user", "uid", peer.UID, "pid", peer.PID)
		default:
			return &peerConn{Conn: conn, peer: peer}, nil
		}
		_ = conn.Close()
	}
}

// shutdownGrace is how long Serve lets requests in flight finish after its context ends.
const shutdownGrace = 3 * time.Second

// Serve answers on the socket until the context ends, and then shuts down within a grace period and removes
// the socket file. It returns nil after a clean shutdown.
func (s *Server) Serve(ctx context.Context, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			if c, ok := conn.(*peerConn); ok {
				return context.WithValue(ctx, peerKey{}, c.peer)
			}
			return ctx
		},
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(guarded{UnixListener: s.listener, s: s}) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		_ = server.Close()
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Close closes the listener of a server that was never served.
func (s *Server) Close() error { return s.listener.Close() }
