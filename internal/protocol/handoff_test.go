package protocol_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestManagedProcessHandoffValidation(t *testing.T) {
	row := protocol.SessionRow{LaneID: protocol.NullString(protocol.NewULID()), LaunchID: protocol.NewULID(), Generation: 1, Provider: protocol.ProviderCodex, Kind: protocol.KindManaged, PID: 200, ProcessStartedAt: 2000, State: protocol.StateWorking, StateAt: 3000, TmuxConsole: true, TmuxTarget: "example:@1.%1", ReplacesProcess: &protocol.ProcessKey{PID: 100, ProcessStartedAt: 1000}}
	if err := row.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*protocol.SessionRow){
		"ended":             func(r *protocol.SessionRow) { r.State = protocol.StateEnded },
		"observed":          func(r *protocol.SessionRow) { r.Kind = protocol.KindObserved },
		"missing-launch":    func(r *protocol.SessionRow) { r.LaunchID = "" },
		"missing-old-start": func(r *protocol.SessionRow) { r.ReplacesProcess = &protocol.ProcessKey{PID: 100} },
		"same-key":          func(r *protocol.SessionRow) { key := r.ProcessKey(); r.ReplacesProcess = &key },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := row
			change(&invalid)
			if invalid.Validate() == nil {
				t.Fatal("invalid handoff accepted")
			}
		})
	}
}
