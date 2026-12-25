package console_test

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestMachineRunwayCountExcludesCoordinatorsDrivenAndObservedSessions(t *testing.T) {
	h := newHarness(t)
	machine := h.joined("alpha")
	machine.mustBeat(report(), []protocol.SessionRow{h.row(500)})
	// Pending managed workers consume the cap too; coordinators and driven sessions do not.
	for _, role := range []string{store.RoleWorker, store.RoleCoordinator, store.RoleDriven} {
		if _, _, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{LaunchID: h.st.NewID(), MachineID: machine.machineID, Provider: store.ProviderCodex, Role: role, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor(ownerLogin)}); err != nil {
			t.Fatal(err)
		}
	}
	var list struct {
		Machines []console.MachineView `json:"machines"`
	}
	h.owner().get("/v1/machines").json(t, &list)
	if len(list.Machines) != 1 || list.Machines[0].LiveWorkers != 1 || list.Machines[0].LiveSessions != 4 {
		t.Fatalf("machine counts = %+v", list.Machines)
	}
	var detail console.MachineView
	h.owner().get("/v1/machines/"+machine.machineID).json(t, &detail)
	if detail.LiveWorkers != 1 {
		t.Fatalf("detail worker count = %d", detail.LiveWorkers)
	}
}
