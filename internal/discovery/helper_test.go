package discovery_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

func TestCodexHelpersAreNotSessions(t *testing.T) {
	for _, command := range []string{"app-server", "pid-update-loop"} {
		t.Run(command, func(t *testing.T) {
			r := newRig(t, caseNamed(t, codexIdle))
			var helper proc.Proc
			for _, p := range r.procs.Procs.All() {
				if p.Comm == "codex" {
					helper = p
					break
				}
			}
			if helper.PID == 0 {
				t.Fatal("fixture has no Codex process")
			}
			helper.PPID = 1
			r.procs.Procs = proc.NewTable([]proc.Proc{helper})
			r.procs.FlagsOf[helper.PID] = proc.FlagsOf([]string{"codex", command})
			r.procs.Held = nil
			r.engine.Step(t.Context())
			if rows := r.engine.Snapshot().Rows; len(rows) != 0 {
				t.Fatalf("helper adopted as a session: %+v", rows)
			}
		})
	}
}
