package coordinators_test

import (
	"context"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestSelfCommandClaimsBeforeDispatch(t *testing.T) {
	for _, outcome := range []string{"ambiguous", "pre-dispatch", "replacement", "ended", "generation"} {
		t.Run(outcome, func(t *testing.T) {
			r := newRig(t, coordinators.WithTick(time.Hour))
			alpha := r.machine("alpha")
			pane := alpha.servePanes()
			p := r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
			coord := r.coordinator(alpha, p.ID)
			r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateWorking, "")
			coordinators.StopSupervisor(r.coord)
			if _, err := alpha.command(coord.LaneID, protocol.LabCommand{LaneID: coord.LaneID, Command: "/compact"}); err != nil {
				t.Fatal(err)
			}
			rows, err := r.st.ListSelfCommands(t.Context())
			if err != nil || len(rows) != 1 {
				t.Fatalf("queue: %+v %v", rows, err)
			}
			fresh := coordinators.RestartSelfCommands(r.coord)
			r.state(coord.LaneID, store.StateIdle, "")
			before := len(alpha.desiredMessages())
			switch outcome {
			case "replacement":
				replacement := rows[0]
				replacement.Text = "/compact newer"
				if _, _, err := r.st.QueueSelfCommand(t.Context(), replacement); err != nil {
					t.Fatal(err)
				}
			case "ended":
				if _, _, err := r.st.EndSession(t.Context(), coord.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
					t.Fatal(err)
				}
			case "generation":
				if _, err := r.st.StartGeneration(t.Context(), coord.LaneID, store.GenerationStart{Reason: store.StartClear, ProviderSessionID: "next-provider-session", Actor: store.SystemActor}); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			coordinators.DispatchSelfCommands(ctx, fresh, rows, func(context.Context, string, protocol.PaneInput, bool) error {
				calls++
				remaining, err := r.st.ListSelfCommands(t.Context())
				if err != nil || len(remaining) != 0 {
					t.Fatalf("not claimed: %+v %v", remaining, err)
				}
				cancel()
				if outcome == "pre-dispatch" {
					return &terminal.CommandError{Stage: terminal.CommandNotTyped, Err: protocol.NewError(protocol.CodeMachineUnreachable, "machine is disconnected")}
				}
				return terminal.ErrCommandDispatched
			})
			remaining, err := r.st.ListSelfCommands(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			switch outcome {
			case "ambiguous":
				if calls != 1 || len(remaining) != 0 {
					t.Fatalf("calls=%d rows=%+v", calls, remaining)
				}
				coordinators.TypeSelfCommands(t.Context(), coordinators.RestartSelfCommands(fresh))
				if len(alpha.desiredMessages()) <= before {
					t.Fatal("missing unconfirmed notice")
				}
			case "pre-dispatch":
				if calls != 1 || len(remaining) != 1 || remaining[0].RequestedAt != rows[0].RequestedAt {
					t.Fatalf("retry: calls=%d rows=%+v", calls, remaining)
				}
				coordinators.TypeSelfCommands(t.Context(), coordinators.RestartSelfCommands(fresh))
				if len(pane.typed()) != 1 {
					t.Fatalf("retry typed=%+v", pane.typed())
				}
				return
			case "replacement":
				if calls != 0 || len(remaining) != 1 || remaining[0].Text != "/compact newer" {
					t.Fatalf("stale claim: calls=%d rows=%+v", calls, remaining)
				}
			default:
				if calls != 0 || len(remaining) != 0 || len(alpha.desiredMessages()) != before {
					t.Fatalf("silent drop: calls=%d rows=%+v", calls, remaining)
				}
			}
			if len(pane.typed()) != 0 {
				t.Fatalf("unexpected typing: %+v", pane.typed())
			}
		})
	}
}
