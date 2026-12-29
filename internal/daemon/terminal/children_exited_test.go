package terminal

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

func TestUnreadableChildExitErrors(t *testing.T) {
	h := &Handler{}
	for _, err := range []error{proc.ErrGone, syscall.ESRCH, os.ErrNotExist} {
		if got := h.unreadableChild(context.Background(), 50, fmt.Errorf("owner: %w", err), "unreadable owner"); got != "already exited" {
			t.Errorf("classification = %q", got)
		}
	}
}

func TestUnreadableChildProbe(t *testing.T) {
	for _, reason := range []string{"unreadable owner", "unreadable command line"} {
		for _, gone := range []bool{false, true} {
			source := &proc.Static{Procs: proc.NewTable([]proc.Proc{{PID: 50}})}
			want := reason
			if gone {
				source.ProbeErr = proc.ErrGone
				want = "already exited"
			}
			h := &Handler{cfg: Config{Procs: source}}
			if got := h.unreadableChild(context.Background(), 50, syscall.EACCES, reason); got != want {
				t.Errorf("gone=%v: %q, want %q", gone, got, want)
			}
		}
	}
}
