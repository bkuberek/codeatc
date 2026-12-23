package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// team makes the scene's Codex session (gamma) a project's coordinator and its working Claude session (alpha) a
// worker that coordinator launched. The harness launches no managed session, so the roles are written to the
// console's database directly, as a launch by the coordinator would have left them.
func (s *messagingScene) team(alphaLane, gammaLane string) store.Project {
	s.t.Helper()
	ctx := context.Background()
	p, err := s.console.st.CreateProject(ctx, store.NewProject{
		Slug: "lab", Name: "lab", Repositories: []store.NewRepository{{Slug: "lab", RepoURL: "git@github.com:example/lab.git"}},
	}, ownerLogin)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, set := range []struct {
		lane, role  string
		coordinator *string
	}{{gammaLane, store.RoleCoordinator, nil}, {alphaLane, store.RoleWorker, &gammaLane}} {
		storetest.Exec(s.t, s.console.dbURL, "UPDATE sessions SET project_id = $2, role = $3, coordinator_lane_id = $4 WHERE lane_id = $1",
			set.lane, p.ID, set.role, set.coordinator)
	}
	return p
}

// queued is whether the fake codex was asked to queue a text that holds want.
func (s *messagingScene) queued(want string) bool {
	for _, call := range codexCalls(s.codexDir) {
		if strings.Contains(strings.Join(call, "\x00"), want) {
			return true
		}
	}
	return false
}

// A worker asks with atc ask from its pane, its coordinator escalates with atc request escalate, the owner answers
// on the Approvals page's route, and the worker's pane receives the answer's line in the request's thread while
// the coordinator receives the copy (owner-requests.md, "Tests").
func TestAWorkersRequestIsEscalatedAndTheOwnersAnswerReachesItsPane(t *testing.T) {
	s := newMessagingScene(t, sceneOptions{alphaHasNoSocket: true})
	alphaLane, _, gammaLane := s.lanes()
	s.team(alphaLane, gammaLane)

	asked := s.alphaCtl.run(s.env(), s.atc, "ask", "--json", "--kind", "decision", "--option", "Postgres", "--option", "SQLite",
		"--detail", "The cache needs **one** store.", "Which store should the cache use?")
	if asked.status != 0 {
		t.Fatalf("atc ask exited %d:\n%s", asked.status, asked.output)
	}
	var reply protocol.AskReply
	if err := json.Unmarshal([]byte(strings.TrimSpace(asked.output)), &reply); err != nil {
		t.Fatalf("atc ask --json printed %q: %v", asked.output, err)
	}
	if reply.To != "coordinator:lab" || reply.State != protocol.RequestStateAtCoordinator || reply.ThreadID != reply.RequestID {
		t.Fatalf("the ask's answer = %+v", reply)
	}
	id := reply.RequestID
	eventually(t, "the request to reach the coordinator through codex queue", func() bool { return s.queued("[request " + id + " · decision") })

	// The owner at a shell answers nothing.
	if refused := runOnTerminal(t, s.env(), s.atc, "request", "answer", id, "SQLite"); refused.status == 0 ||
		!strings.Contains(refused.output, "Approvals page") {
		t.Fatalf("the owner's atc request answer: status %d\n%s", refused.status, refused.output)
	}

	escalated := s.gammaCtl.run(s.env(), s.atc, "request", "escalate", "--note", "this is the owner's call", id)
	if escalated.status != 0 {
		t.Fatalf("atc request escalate exited %d:\n%s", escalated.status, escalated.output)
	}

	var answered struct {
		Request struct {
			State  string
			Answer struct{ Option string }
		}
	}
	s.owner.do(http.MethodPost, protocol.PathRequests+"/"+id+"/answer", protocol.RequestAnswerBody{Option: "sqlite"}, &answered)
	if answered.Request.State != protocol.RequestStateAnswered || answered.Request.Answer.Option != "SQLite" {
		t.Fatalf("the owner's answer = %+v", answered)
	}

	// alpha is at work: its pane gets the lines once it is idle.
	s.home.setStatus(s.alpha, "idle")
	line := "[answer " + id + "] SQLite"
	var pane string
	eventually(t, "the answer to be typed into the worker's pane", func() bool {
		pane = s.tmux.output("capture-pane", "-p", "-J", "-S", "-200", "-t", "alpha:")
		return strings.Contains(pane, line)
	})
	if !strings.Contains(pane, "Answered by the owner.") {
		t.Errorf("the worker's pane:\n%s", pane)
	}
	eventually(t, "the coordinator's copy of the answer", func() bool { return s.queued(line) })

	var thread struct {
		Messages []struct {
			Body     string `json:"body"`
			ThreadID string `json:"thread_id"`
		} `json:"messages"`
	}
	s.owner.do(http.MethodGet, protocol.PathThreads+"/"+id, nil, &thread)
	found := false
	for _, m := range thread.Messages {
		if strings.HasPrefix(m.Body, line+"\n") && m.ThreadID == id {
			found = true
		}
	}
	if !found {
		t.Errorf("the answer is not in the request's thread: %+v", thread.Messages)
	}
}
