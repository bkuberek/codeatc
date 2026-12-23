package otel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// ErrNotLoopback refuses an address that is not on the loopback interface. The receiver never listens on another.
var ErrNotLoopback = errors.New("the telemetry receiver listens on a loopback address only")

// Listen opens the receiver's TCP listener. The address must be a loopback IP and a port, or localhost and
// a port (which binds 127.0.0.1); any other host, and an address with no host, is refused with ErrNotLoopback
// before a socket opens. When the bind fails, atcd keeps running, logs the error, and raises the machine warning
// otlp_unavailable.
func Listen(addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("the receiver's address is a host and a port: %w", err)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, ErrNotLoopback
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	if tcp, ok := listener.Addr().(*net.TCPAddr); !ok || !tcp.IP.IsLoopback() {
		_ = listener.Close()
		return nil, ErrNotLoopback
	}
	return listener, nil
}

// shutdownGrace is how long Serve lets requests in flight finish after its context ends.
const shutdownGrace = 5 * time.Second

// Serve answers on the listener until the context ends, then shuts down within a grace period. It returns nil
// after a clean shutdown.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		_ = server.Close()
		return err
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
