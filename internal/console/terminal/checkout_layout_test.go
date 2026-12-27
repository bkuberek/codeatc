package terminal_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A launch on a machine with no path of its own takes the coordinator machine's layout below its own home
// (data-model.md, "Checkout paths"), and a machine's own path still wins.
func TestALaunchFollowsTheCoordinatorsCheckoutLayout(t *testing.T) {
	e := newEnv(t)
	alpha := e.join("alpha", newHome(t))
	beta := e.join("beta", newHome(t))
	p := alpha.project("demo")
	if err := e.st.SetRepositoryCheckout(e.ctx(), *p.HomeRepositoryID, alpha.id, filepath.Join(alpha.home, "work", "demo"), ""); err != nil {
		t.Fatal(err)
	}
	allowed := []string{alpha.id, beta.id}
	if _, err := e.st.UpdateProject(e.ctx(), p.ID, store.ProjectUpdate{CoordinatorMachineID: &alpha.id, AllowedMachineIDs: &allowed}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	owner := e.owner()
	checkoutOf := func(machine string) string {
		t.Helper()
		r := owner.post(terminal.PathLaunches, map[string]any{"machine": machine, "project": "demo", "provider": "claude", "mode": "checkout"})
		var made struct {
			LaneID string `json:"lane_id"`
		}
		r.json(t, &made)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("launch on %s = %d %s", machine, r.StatusCode, r.Body)
		}
		s, err := e.st.GetSession(e.ctx(), made.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		var item protocol.LaunchItem
		if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
			t.Fatal(err)
		}
		return item.Project.CheckoutPath
	}
	if got, want := checkoutOf("beta"), filepath.Join(beta.home, "work", "demo"); got != want {
		t.Errorf("beta's checkout = %q, want %q", got, want)
	}
	if err := e.st.SetRepositoryCheckout(e.ctx(), *p.HomeRepositoryID, beta.id, "/srv/demo", ""); err != nil {
		t.Fatal(err)
	}
	if got := checkoutOf("beta"); got != "/srv/demo" {
		t.Errorf("beta's own path = %q", got)
	}
}
