package tmux

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	labtmux "github.com/bkuberek/codeatc/internal/tmux"
)

func TestProbeTimeoutFallsThroughToTmux(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "called")
	binary := filepath.Join(dir, "tmux")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n: > '"+marker+"'\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	source := &observerSource{options: labtmux.Options{Binary: binary}, dial: func(context.Context, string, string) (net.Conn, error) { return nil, context.DeadlineExceeded }}
	_, err := source.ListPanes(context.Background(), filepath.Join(dir, "socket"))
	if errors.Is(err, ErrNoServer) {
		t.Fatalf("timeout classified as absent: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("tmux fallback was not invoked: %v", err)
	}
}
