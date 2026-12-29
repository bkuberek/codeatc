package terminal_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestManagedStopEndsDetachedChildren(t *testing.T) {
	for _, mode := range []string{protocol.StopGraceful, protocol.StopKill, "already-exited"} {
		t.Run(mode, func(t *testing.T) {
			r := newRig(t, func(o *rigOptions) { o.timing.StopGrace = 200 * time.Millisecond })
			r.writeEnv(map[string]string{fakeModeEnv: "daemon-child"})
			item := r.launchItem(r.newRepo("example"))
			started := r.launched(item)
			var child fakeRecord
			var childStart int64
			waitFor(t, "detached child record", func() bool {
				raw, err := os.ReadFile(filepath.Join(r.state, "fake-record.json.child"))
				if err != nil || json.Unmarshal(raw, &child) != nil || child.PID <= 0 {
					return false
				}
				table, err := proc.System().Table(t.Context())
				if err != nil {
					return false
				}
				p, ok := table.Get(child.PID)
				childStart = p.StartedAt()
				return ok
			})
			t.Cleanup(func() {
				table, err := proc.System().Table(context.Background())
				if err != nil {
					return
				}
				if p, ok := table.Get(child.PID); ok && p.StartedAt() == childStart {
					_ = syscall.Kill(child.PID, syscall.SIGKILL)
				}
			})
			if pgid, err := syscall.Getpgid(child.PID); err != nil || pgid != child.PID {
				t.Fatalf("child did not detach: pgid=%d err=%v", pgid, err)
			}
			if mode == "already-exited" {
				if err := syscall.Kill(started.PID, syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "parent to exit", func() bool {
					table, err := proc.System().Table(t.Context())
					if err != nil {
						return false
					}
					_, alive := table.Get(started.PID)
					return !alive
				})
				mode = protocol.StopGraceful
			}
			r.applyStop(stopItem(item, started, mode))
			r.waitEvent(protocol.EventSessionStopped, 1)
			table, err := proc.System().Table(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, alive := table.Get(child.PID); alive {
				t.Fatal("stop reported completion while its detached child still runs")
			}
		})
	}
}
