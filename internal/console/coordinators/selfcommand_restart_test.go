package coordinators_test

import (
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestSelfCommandSurvivesModuleRestart(t *testing.T) {
	for _, expire := range []bool{false, true} {
		name := "typed"
		if expire {
			name = "expired"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour))
			// Finish the initial tick before queueing; later ticks are driven explicitly.
			eventually(t, "the initial module tick", func() bool { return coordinators.CommandReads(r.coord) > 0 })
			alpha := r.machine("alpha")
			pane := alpha.servePanes()
			p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
			coord := r.coordinator(alpha, p.ID)
			r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateWorking, "")
			if reply, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact"}); err != nil || !reply.Queued {
				t.Fatalf("queue: %+v, %v", reply, err)
			}
			rows, err := r.st.ListSelfCommands(t.Context())
			if err != nil || len(rows) != 1 {
				t.Fatalf("stored: %+v, %v", rows, err)
			}
			coordinators.StopSupervisor(r.coord)
			fresh := coordinators.RestartSelfCommands(r.coord)
			if expire {
				r.clock.Advance(coordinators.SelfCommandTTL + time.Millisecond)
			} else {
				r.state(coord.LaneID, store.StateIdle, "")
			}
			coordinators.TypeSelfCommands(t.Context(), fresh)
			rows, err = r.st.ListSelfCommands(t.Context())
			if err != nil || len(rows) != 0 {
				t.Fatalf("settled: %+v, %v", rows, err)
			}
			coordinators.TypeSelfCommands(t.Context(), fresh)
			inputs := pane.typed()
			if expire {
				if len(inputs) != 0 {
					t.Fatalf("expired command typed: %+v", inputs)
				}
				notices := 0
				for _, message := range alpha.desiredMessages() {
					if message.LaneID == coord.LaneID && strings.Contains(message.Body, "/compact was not typed") {
						notices++
					}
				}
				if notices != 1 {
					t.Fatalf("expiry notices = %d", notices)
				}
			} else if len(inputs) != 1 || inputs[0].Text != "/compact" || !inputs[0].Command || strings.Join(inputs[0].Keys, ",") != "Enter" {
				t.Fatalf("typed: %+v", inputs)
			}
		})
	}
}
