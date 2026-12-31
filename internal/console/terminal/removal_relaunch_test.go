package terminal_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A worktree removal the owner asked for while the lane was ended leaves desired state when the lane is relaunched:
// the relaunch reuses the worktree, and a removal that reached atcd after it would remove the directory the new
// generation runs in (terminal.md, "Worktrees").
func TestARelaunchDropsTheLanesPendingWorktreeRemoval(t *testing.T) {
	e := newEnv(t)
	m := e.join("alpha", "/home/user")
	m.openSession([]string{protocol.FeatureLaunchOptions})
	m.heartbeat()
	_, p := sharedProjects(t, e)
	lane, worktree := startedWorktreeLane(t, e, m, p, 8300)
	if _, _, err := e.st.EndSession(e.ctx(), lane, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mod.RemoveWorktree(e.ctx(), lane, true); err != nil {
		t.Fatal(err)
	}
	removals := m.desired().WorktreeRemovals
	if len(removals) != 1 || removals[0].LaneID != lane || removals[0].Path != worktree || removals[0].Generation != 1 || !removals[0].Force {
		t.Fatalf("worktree_removals before the relaunch = %+v", removals)
	}

	relaunched, err := e.mod.Relaunch(e.ctx(), lane, terminal.RelaunchRequest{}, store.OwnerActor(ownerLogin))
	if err != nil {
		t.Fatal(err)
	}
	if relaunched.Generation != 2 {
		t.Fatalf("relaunched generation = %d", relaunched.Generation)
	}
	d := m.desired()
	if len(d.WorktreeRemovals) != 0 {
		t.Errorf("a relaunched lane's removal is still in desired state: %+v", d.WorktreeRemovals)
	}
	var relaunch *protocol.LaunchItem
	for i := range d.Launches {
		if d.Launches[i].LaneID == lane {
			relaunch = &d.Launches[i]
		}
	}
	if relaunch == nil || relaunch.Worktree == nil || relaunch.Worktree.Path != worktree {
		t.Fatalf("the relaunch is not in desired state in the lane's worktree: %+v", relaunch)
	}
}
