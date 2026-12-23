package console_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A machine that holds the revision it asks about gets the short answer; any other revision, and 0, gets the whole.
func TestDesiredStateIsUnchangedOnlyForTheRevisionTheMachineHolds(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	h.launch(d, "codex")
	full := d.desired()
	if full.Unchanged || full.Rev < 1 || len(full.Launches) != 1 {
		t.Fatalf("full snapshot = %+v", full)
	}

	same, err := d.client.Desired(h.ctx(), d.epoch, full.Rev)
	if err != nil || !same.Unchanged || same.Rev != full.Rev || len(same.Launches) != 0 {
		t.Errorf("current revision = %+v, %v", same, err)
	}
	for _, since := range []int64{full.Rev - 1, full.Rev + 1000} {
		got, err := d.client.Desired(h.ctx(), d.epoch, since)
		if err != nil || got.Unchanged || len(got.Launches) != 1 {
			t.Errorf("since %d = %+v, %v", since, got, err)
		}
	}
	// 0 asks for a snapshot even of a machine whose revision is 0.
	fresh := h.joined("alpha")
	if got := fresh.desired(); got.Unchanged || got.Rev != 0 {
		t.Errorf("snapshot of a machine at revision 0 = %+v", got)
	}
	// The snapshot is valid as it stands, and every list is there, empty or not.
	if err := full.Validate(); err != nil {
		t.Errorf("the snapshot does not validate: %v", err)
	}
	raw, _ := json.Marshal(fresh.desired())
	for _, key := range []string{`"projects":[]`, `"launches":[]`, `"stops":[]`, `"messages":[]`, `"relays":[]`, `"worktree_removals":[]`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("the snapshot lacks %s: %s", key, raw)
		}
	}
	if _, err := d.client.Desired(h.ctx(), d.epoch, -1); err == nil {
		t.Error("a negative revision was accepted")
	}
}

// The registry reaches atcd with every repository's checkout path for its machine: the stored one, or the default
// below the home directory the machine reported. A repository the console cannot place yet is left out, and so is a
// project with none.
func TestDesiredStateCarriesTheRegistryWithCheckoutPaths(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	plain, custom := h.project("plain"), h.project("custom")
	archived := h.project("archived")
	customHome, err := h.st.HomeRepository(h.ctx(), custom)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.SetRepositoryCheckout(h.ctx(), customHome.ID, d.machineID, "/srv/work/custom", ""); err != nil {
		t.Fatal(err)
	}
	site, err := h.st.CreateRepository(h.ctx(), custom.ID, store.NewRepository{RepoURL: "git@github.com:example/custom-site.git"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.ArchiveProject(h.ctx(), archived.ID, ownerLogin); err != nil {
		t.Fatal(err)
	}

	// Before the first report there is no home directory, so only the repository with a stored path can be placed.
	got := d.desired().Projects
	if len(got) != 1 || got[0].ID != custom.ID || got[0].CheckoutPath != "/srv/work/custom" || got[0].DefaultBranch != "main" ||
		got[0].Repository != "custom" || len(got[0].Repositories) != 1 {
		t.Fatalf("projects before a report = %+v", got)
	}

	d.mustBeat(report(), nil)
	byID := map[string]protocol.ProjectRef{}
	for _, p := range d.desired().Projects {
		byID[p.ID] = p
	}
	if len(byID) != 2 || byID[plain.ID].CheckoutPath != "/home/user/development/example/plain" || byID[plain.ID].Slug != "plain" ||
		byID[plain.ID].RepoURL != "git@github.com:example/plain.git" || byID[custom.ID].CheckoutPath != "/srv/work/custom" {
		t.Errorf("projects after a report = %+v", byID)
	}
	repos := byID[custom.ID].Repositories
	if len(repos) != 2 || repos[1].ID != site.ID || repos[1].CheckoutPath != "/home/user/development/example/custom-site" {
		t.Errorf("repositories of custom = %+v", repos)
	}
}

// One malformed item must not hold back the others: the console leaves out a launch that does not validate and
// says why in its log.
func TestAnItemThatDoesNotValidateIsLeftOutOfDesiredState(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	d.mustBeat(report(), nil)
	good := h.launch(d, "codex")
	for _, spec := range []string{`[1, 2]`, `{"provider":"codex"}`} {
		if _, _, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{
			LaunchID: h.st.NewID(), MachineID: d.machineID, Provider: "codex", Role: store.RoleWorker,
			Spec: json.RawMessage(spec), RequestedBy: store.OwnerActor(ownerLogin),
		}); err != nil {
			t.Fatal(err)
		}
	}
	bad := h.project("bad")
	broken := h.launchItem(bad, "codex")
	broken.PermissionMode = "dangerously-everything"
	raw, _ := json.Marshal(broken)
	if _, _, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{
		LaunchID: h.st.NewID(), MachineID: d.machineID, ProjectID: bad.ID, Provider: "codex", Role: store.RoleWorker,
		Spec: raw, RequestedBy: store.OwnerActor(ownerLogin),
	}); err != nil {
		t.Fatal(err)
	}

	got := d.desired()
	if len(got.Launches) != 1 || got.Launches[0].LaneID != good.LaneID {
		t.Errorf("launches = %+v", got.Launches)
	}
	if !strings.Contains(h.log.String(), "launch item left out of desired state") {
		t.Errorf("the log does not say why: %s", h.log.String())
	}
}
