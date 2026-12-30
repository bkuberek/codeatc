package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

func TestUnreadableChildExitErrors(t *testing.T) {
	h := &Handler{}
	for _, err := range []error{proc.ErrGone, syscall.ESRCH} {
		if got := h.unreadableChild(context.Background(), 50, fmt.Errorf("owner: %w", err), "unreadable owner"); got != "already exited" {
			t.Errorf("%v: classification = %q", err, got)
		}
	}
}

func TestUnreadableChildProbe(t *testing.T) {
	// A read error that does not itself say the process is gone (a permission error, or a missing file such as a
	// missing ps) is "already exited" only when a fresh probe says the process is gone; a live process, or a probe that
	// fails for another reason, keeps the reason so the stop logs it as left running.
	for _, readErr := range []error{syscall.EACCES, fmt.Errorf("ps: %w", os.ErrNotExist)} {
		for _, reason := range []string{"unreadable owner", "unreadable command line"} {
			for _, probeErr := range []error{nil, proc.ErrGone, syscall.EPERM} {
				source := &proc.Static{Procs: proc.NewTable([]proc.Proc{{PID: 50}}), ProbeErr: probeErr}
				want := reason
				if errors.Is(probeErr, proc.ErrGone) {
					want = "already exited"
				}
				h := &Handler{cfg: Config{Procs: source}}
				if got := h.unreadableChild(context.Background(), 50, readErr, reason); got != want {
					t.Errorf("read %v, probe %v: %q, want %q", readErr, probeErr, got, want)
				}
			}
		}
	}
}
