package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// The coordinator launches an on-demand reviewer for a worker's lane, and the reviewer answers in its thread (roles.md,
// "Tests"): alpha, a Claude Code session, is the project's coordinator; charlie, a Claude Code session, the worker
// whose pull request is reviewed; and gamma, a Codex session, stands for the reviewer. `atc launch --role` from the
// coordinator's pane makes the launch: the role's session, of the provider charlie is not, launched by the
// coordinator, with the role's brief and the lane it serves. The harness's atcd launches no process, so gamma, a live
// Codex session in a real tmux pane, takes the role in the console's database, as the launch would have left it, and
// the coordinator's `atc send reviewer:<project>` reaches it; its answer comes back to the coordinator in the thread.
func TestTheCoordinatorLaunchesAReviewerThatAnswersInItsThread(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{})
	alphaLane, charlieLane, gammaLane := s.lanes()
	ctx := context.Background()
	st := s.console.st
	p, err := st.CreateProject(ctx, store.NewProject{
		Slug: "lab", Name: "lab", Repositories: []store.NewRepository{{Slug: "lab", RepoURL: "git@github.com:example/lab.git"}},
		AllowedMachineIDs: []string{s.id}, MergePolicy: store.MergeCoordinatorAfterReview,
	}, ownerLogin)
	if err != nil {
		t.Fatal(err)
	}
	if p, err = st.SetAutonomy(ctx, p.ID, store.AutonomyAutonomous, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRole(ctx, p.ID, store.NewRole{
		Slug: "reviewer", Name: "Reviewer", Description: "Reviews pull requests as the other provider.", Lifecycle: protocol.LifecycleOnDemand,
		HomeKind: protocol.HomeRepository, HomeID: *p.HomeRepositoryID, Mode: protocol.ModeWorktree, Provider: protocol.ProviderOther,
		Reviews: true, MaxSessions: 2,
	}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	s.owner.do(http.MethodPost, "/v1/machines/"+s.id+"/allow-workers", map[string]bool{"allow_workers": true}, nil)
	for _, set := range []struct {
		lane, role  string
		coordinator *string
	}{{alphaLane, store.RoleCoordinator, nil}, {charlieLane, store.RoleWorker, &alphaLane}} {
		storetest.Exec(t, s.console.dbURL, "UPDATE sessions SET project_id = $2, role = $3, coordinator_lane_id = $4 WHERE lane_id = $1",
			set.lane, p.ID, set.role, set.coordinator)
	}
	charlie := s.handleOf(charlieLane)

	// The coordinator launches the reviewer for charlie's work, from its pane.
	launched := s.alphaCtl.run(s.env(), s.atc, "launch", "--json", "--role", "reviewer", "--for-lane", charlie, "Review the pull request #7 of", charlie+".")
	if launched.status != 0 {
		t.Fatalf("atc launch --role exited %d:\n%s", launched.status, launched.output)
	}
	var reply protocol.LabLaunchReply
	if err := json.Unmarshal([]byte(strings.TrimSpace(launched.output)), &reply); err != nil {
		t.Fatalf("atc launch --json printed %q: %v", launched.output, err)
	}
	reviewer, err := st.GetSession(ctx, reply.LaneID)
	if err != nil {
		t.Fatal(err)
	}
	if reviewer.Role != "reviewer" || reviewer.Provider != protocol.ProviderCodex || reviewer.Kind != store.KindManaged ||
		reviewer.CoordinatorLaneID == nil || *reviewer.CoordinatorLaneID != alphaLane || reply.Machine != "omega" {
		t.Fatalf("the reviewer's launch = %+v (reply %+v)", reviewer, reply)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(reviewer.LaunchSpec, &item); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"This session serves " + charlie, "Review the pull request #7", "reviewer:lab"} {
		if !strings.Contains(item.Prompt, want) {
			t.Errorf("the reviewer's opening prompt lacks %q:\n%s", want, item.Prompt)
		}
	}
	if item.Role != "reviewer" || item.Mode != protocol.ModeWorktree || item.Worktree == nil {
		t.Errorf("the reviewer's launch item = role %s mode %s worktree %+v", item.Role, item.Mode, item.Worktree)
	}
	// gamma stands for the launched reviewer: the role's session, launched by the coordinator.
	storetest.Exec(t, s.console.dbURL, "UPDATE sessions SET project_id = $2, role = 'reviewer', coordinator_lane_id = $3 WHERE lane_id = $1",
		gammaLane, p.ID, alphaLane)
	if _, _, err := st.EndSession(ctx, reviewer.LaneID, store.EndParams{Reason: store.EndStopped, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	sent := s.alphaCtl.run(s.env(), s.atc, "send", "--to", "reviewer:lab", "Review the pull request #7 of "+charlie+".")
	id := sentID(t, sent)
	if stored := s.message(id); stored.To.ID != gammaLane || stored.Address != "reviewer:lab" {
		t.Fatalf("the message to reviewer:atc = %+v", stored)
	}
	eventually(t, "the request to reach the reviewer through codex queue", func() bool { return s.queued("Review the pull request #7") })

	// The reviewer answers in the thread, and the coordinator reads it at its socket.
	answer := s.gammaCtl.run(s.env(), s.atc, "send", "--reply", id, "[review approve] #7")
	answerID := sentID(t, answer)
	eventually(t, "the review at the coordinator's socket", func() bool {
		for _, text := range s.alphaSock.contents(t) {
			if strings.Contains(text, "thread "+id+"]") && strings.HasSuffix(text, "\n\n[review approve] #7") {
				return true
			}
		}
		return false
	})
	var thread struct {
		Messages []messaging.MessageView `json:"messages"`
	}
	s.owner.do(http.MethodGet, "/v1/threads/"+id, nil, &thread)
	if len(thread.Messages) != 2 || thread.Messages[1].ID != answerID || thread.Messages[1].To.ID != alphaLane ||
		thread.Messages[1].From.ID != gammaLane {
		t.Fatalf("thread = %+v", thread.Messages)
	}
}
