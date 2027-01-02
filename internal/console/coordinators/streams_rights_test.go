package coordinators_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// streamCoordinator is a session that holds the role coordinator of the project and the stream: a stream's
// coordinator, as slice W3 of proposal 0012 defines it, before W3b starts or adopts one.
func (r *rig) streamCoordinator(m *machine, projectID, streamID string) store.Session {
	r.t.Helper()
	s, _, err := r.st.CreateLaunch(r.t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: projectID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor, StreamID: streamID,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// A stream's coordinator stops, relaunches, commands, reads the screen of and answers only the sessions of its own
// stream, whoever launched them; another stream's and a session without a stream are 403 forbidden. The project's
// coordinator reaches every worker of the project, the stream coordinator's included (coordinators.md, "Who may call
// a tool").
func TestAStreamCoordinatorReachesOnlyItsStream(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	alpha.servePanes()
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 10, "launches_per_hour": 0})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}})
	r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}})
	project := r.coordinator(alpha, p.ID)
	streamCoord := r.streamCoordinator(alpha, p.ID, billing.ID)
	ctx := t.Context()

	worker := func(by, stream, name string) store.Session {
		t.Helper()
		launched, err := alpha.launch(by, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: stream, Name: name, Prompt: "Fix it."})
		if err != nil {
			t.Fatalf("launch %s: %v", name, err)
		}
		return r.started(launched, store.StateWaitingForInput, protocol.StateReasonAwaitingInput)
	}
	// Its own launch without a stream goes into its stream.
	own := worker(streamCoord.LaneID, "", "billing-own")
	if deref(own.StreamID) != billing.ID {
		t.Fatalf("the stream coordinator's launch has stream %v, want billing", own.StreamID)
	}
	targets := map[string]store.Session{
		"its own worker":                     own,
		"the project's worker in its stream": worker(project.LaneID, "billing", "billing-project"),
		"another stream's worker":            worker(project.LaneID, "web", "web-project"),
		"a worker without a stream":          worker(project.LaneID, "", "plain-project"),
	}
	streamReaches := map[string]bool{"its own worker": true, "the project's worker in its stream": true}

	tools := map[string]func(from, lane string) error{
		"atc_command": func(from, lane string) error {
			_, err := alpha.client.LabCommand(ctx, protocol.LabCommandRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: from, Generation: 1},
				LabCommand: protocol.LabCommand{LaneID: lane, Command: protocol.CommandCompact, WhenIdle: true}})
			return err
		},
		"atc_screen": func(from, lane string) error {
			_, err := alpha.client.LabScreen(ctx, protocol.LabScreenRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: from, Generation: 1},
				LabScreen: protocol.LabScreen{LaneID: lane}})
			return err
		},
		"atc_answer": func(from, lane string) error {
			_, err := alpha.client.LabAnswer(ctx, protocol.LabAnswerRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: from, Generation: 1},
				LabAnswer: protocol.LabAnswer{LaneID: lane, Key: "Enter"}})
			return err
		},
	}
	for tool, call := range tools {
		for name, target := range targets {
			t.Run(tool+" by the stream's coordinator on "+name, func(t *testing.T) {
				err := call(streamCoord.LaneID, target.LaneID)
				if streamReaches[name] && err != nil {
					t.Fatalf("= %v, want allowed", err)
				}
				if !streamReaches[name] && codeOf(err) != protocol.CodeForbidden {
					t.Fatalf("= %v, want forbidden", err)
				}
			})
			t.Run(tool+" by the project's coordinator on "+name, func(t *testing.T) {
				if err := call(project.LaneID, target.LaneID); err != nil {
					t.Fatalf("= %v, want allowed", err)
				}
			})
		}
	}

	// atc_stop: the stream's coordinator is refused outside its stream and stops in it; the project's coordinator
	// stops the stream coordinator's worker.
	for name, target := range targets {
		if streamReaches[name] {
			continue
		}
		if _, err := alpha.stop(streamCoord.LaneID, target.LaneID); codeOf(err) != protocol.CodeForbidden {
			t.Errorf("atc_stop by the stream's coordinator on %s = %v, want forbidden", name, err)
		}
	}
	if _, err := alpha.stop(streamCoord.LaneID, targets["the project's worker in its stream"].LaneID); err != nil {
		t.Errorf("atc_stop by the stream's coordinator in its stream = %v", err)
	}
	if _, err := alpha.stop(project.LaneID, own.LaneID); err != nil {
		t.Errorf("atc_stop by the project's coordinator of the stream coordinator's worker = %v", err)
	}
	if _, err := alpha.stop(project.LaneID, targets["another stream's worker"].LaneID); err != nil {
		t.Errorf("atc_stop by the project's coordinator = %v", err)
	}

	// atc_relaunch: the stream's coordinator relaunches its own ended worker; a worker of another stream is refused.
	r.end(own.LaneID)
	r.end(targets["another stream's worker"].LaneID)
	if _, err := alpha.relaunch(streamCoord.LaneID, protocol.LabRelaunch{LaneID: targets["another stream's worker"].LaneID}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("atc_relaunch by the stream's coordinator of another stream's worker = %v, want forbidden", err)
	}
	if _, err := alpha.relaunch(streamCoord.LaneID, protocol.LabRelaunch{LaneID: own.LaneID}); err != nil {
		t.Errorf("atc_relaunch by the stream's coordinator of its own worker = %v", err)
	}
	if s, _ := r.st.GetSession(ctx, own.LaneID); s.Generation != 2 || deref(s.StreamID) != billing.ID {
		t.Errorf("relaunched = generation %d stream %v", s.Generation, s.StreamID)
	}
}

// A stream's coordinator launches into its own stream only: an omitted stream means its own, for a worker, a role
// session and a queued launch alike; naming another is 403 forbidden and a stream the project lacks 404 not_found,
// before anything is stored. The project's coordinator still launches into any stream, or none.
func TestAStreamCoordinatorLaunchesIntoItsOwnStream(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 10, "launches_per_hour": 0})
	r.role("shop", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "shop", "mode": "worktree", "provider": "other", "max_sessions": 3})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}})
	web := r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}})
	project := r.coordinator(alpha, p.ID)
	streamCoord := r.streamCoordinator(alpha, p.ID, billing.ID)

	streamOf := func(lane string) string {
		t.Helper()
		s, err := r.st.GetSession(t.Context(), lane)
		if err != nil {
			t.Fatal(err)
		}
		return deref(s.StreamID)
	}
	for _, named := range []string{"", billing.ID} {
		got, err := alpha.launch(streamCoord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: named, Prompt: "Fix it."})
		if err != nil || streamOf(got.LaneID) != billing.ID {
			t.Fatalf("launch naming %q = %+v, %v", named, got, err)
		}
	}
	reviewer, err := alpha.launch(streamCoord.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "Review it."})
	if err != nil || streamOf(reviewer.LaneID) != billing.ID {
		t.Fatalf("role launch = %+v, %v", reviewer, err)
	}
	queued, err := alpha.launch(streamCoord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Queue: true, Prompt: "Queue it."})
	if err != nil || queued.LaneID == "" || streamOf(queued.LaneID) != billing.ID {
		t.Fatalf("queued launch = %+v, %v", queued, err)
	}
	// A role session serves only a lane in the stream coordinator's reach.
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 20}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	webWorker, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "web", Prompt: "Restyle it."})
	if err != nil {
		t.Fatal(err)
	}
	plainWorker, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Tidy it."})
	if err != nil {
		t.Fatal(err)
	}
	serving, err := alpha.launch(streamCoord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: queued.LaneID, Prompt: "Review it."})
	if err != nil || streamOf(serving.LaneID) != billing.ID {
		t.Fatalf("role launch serving a billing lane = %+v, %v", serving, err)
	}

	before, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		in   protocol.LabLaunch
		code string
	}{
		{"another stream", protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "web", Prompt: "x"}, protocol.CodeForbidden},
		{"another stream by ID", protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: web.ID, Prompt: "x"}, protocol.CodeForbidden},
		{"another stream, queued", protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "web", Queue: true, Prompt: "x"}, protocol.CodeForbidden},
		{"another stream, a role", protocol.LabLaunch{Role: "reviewer", Stream: "web", Prompt: "x"}, protocol.CodeForbidden},
		{"a role serving another stream's lane", protocol.LabLaunch{Role: "reviewer", ForLane: webWorker.LaneID, Prompt: "x"}, protocol.CodeForbidden},
		{"a role serving a lane without a stream", protocol.LabLaunch{Role: "reviewer", ForLane: plainWorker.LaneID, Prompt: "x"}, protocol.CodeForbidden},
		{"a stream the project lacks", protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "search", Prompt: "x"}, protocol.CodeNotFound},
	} {
		if _, err := alpha.launch(streamCoord.LaneID, c.in); codeOf(err) != c.code {
			t.Errorf("%s = %v, want %s", c.name, err, c.code)
		}
	}
	if after, _ := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID}); after != before {
		t.Errorf("refused launches stored %d sessions", after-before)
	}

	// The project's coordinator names any stream, or none.
	got, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "web", Prompt: "Restyle it."})
	if err != nil || streamOf(got.LaneID) != web.ID {
		t.Fatalf("the project's coordinator into web = %+v, %v", got, err)
	}
	got, err = alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Tidy it."})
	if err != nil || streamOf(got.LaneID) != "" {
		t.Fatalf("the project's coordinator without a stream = %+v, %v", got, err)
	}
}

// A stream's max_workers binds beside the project's: a launch into a full stream is limit_reached naming the stream,
// another stream and no stream still launch up to the project's cap, a supervised launch is refused before its
// approval, and a relaunch into a full stream is refused in its transaction (coordinators.md, "Limits").
func TestAStreamsCapBindsBesideTheProjects(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 3, "launches_per_hour": 0})
	r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "max_workers": 1})
	r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}})
	coord := r.coordinator(alpha, p.ID)
	launch := func(stream string) (protocol.LabLaunchReply, error) {
		return alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: stream, Prompt: "Fix it."})
	}

	first, err := launch("billing")
	if err != nil {
		t.Fatal(err)
	}
	_, err = launch("billing")
	if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "stream billing") {
		t.Fatalf("a second launch into billing = %v, want limit_reached naming the stream", err)
	}
	if _, err := launch("web"); err != nil {
		t.Fatalf("a launch into web = %v", err)
	}
	plain, err := launch("")
	if err != nil {
		t.Fatalf("a launch without a stream = %v", err)
	}
	// The project's cap binds every stream: three workers are live.
	if _, err := launch("web"); codeOf(err) != protocol.CodeLimitReached || strings.Contains(err.Error(), "stream") {
		t.Fatalf("a launch past the project's cap = %v, want the project's limit", err)
	}

	// A relaunch of the ended billing worker while another billing worker is live is refused in its transaction.
	r.end(first.LaneID)
	r.end(plain.LaneID)
	second, err := launch("billing")
	if err != nil {
		t.Fatalf("billing has room again: %v", err)
	}
	if _, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: first.LaneID}); codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "stream billing") {
		t.Fatalf("a relaunch into a full stream = %v", err)
	}
	r.end(second.LaneID)
	if _, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: first.LaneID}); err != nil {
		t.Fatalf("a relaunch into a stream with room = %v", err)
	}

	// A supervised project's launch into a full stream makes no approval.
	q := roleProject(r, "cart", "supervised", map[string]any{"max_workers": 3, "launches_per_hour": 0})
	r.stream("cart", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "max_workers": 0})
	supervisor := r.coordinator(alpha, q.ID)
	_, err = alpha.launch(supervisor.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Prompt: "Fix it."})
	if codeOf(err) != protocol.CodeLimitReached || !strings.Contains(err.Error(), "stream billing") {
		t.Fatalf("a supervised launch into a full stream = %v", err)
	}
	if approvals, err := r.st.ListApprovals(t.Context(), store.ApprovalFilter{ProjectID: q.ID}); err != nil || len(approvals) != 0 {
		t.Fatalf("approvals made = %d, %v", len(approvals), err)
	}
	if n := r.noticesWith(", for the stream Billing (billing)"); n != 0 {
		t.Fatalf("approvals asked = %d", n)
	}
}

// Concurrent launches into a stream at its cap admit one: the stream's count is read in the serialized launch
// transaction, so the checks before it cannot both pass (coordinators.md, "Limits").
func TestConcurrentLaunchesIntoAStreamAdmitOne(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 10, "launches_per_hour": 0})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "max_workers": 1})
	streamCoord := r.streamCoordinator(alpha, p.ID, billing.ID)
	start := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			_, err := alpha.launch(streamCoord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Fix it."})
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	admitted := 0
	for err := range errs {
		switch codeOf(err) {
		case "":
			if err != nil {
				t.Fatal(err)
			}
			admitted++
		case protocol.CodeLimitReached:
		default:
			t.Fatalf("unexpected refusal: %v", err)
		}
	}
	live, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, StreamID: billing.ID, Role: store.RoleWorker, Live: true})
	if admitted != 1 || err != nil || live != 1 {
		t.Fatalf("admitted %d, live workers of the stream %d: %v", admitted, live, err)
	}
}

// A stream's coordinator lists and cancels only the queued launches into its own stream: another stream's and a
// launch without a stream are not listed, and canceling one is 403 forbidden and leaves it queued. The project's
// coordinator lists and cancels every queued launch of the project (coordinators.md, "Launch queue").
func TestAStreamCoordinatorSeesOnlyItsStreamsQueue(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha")
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 10, "launches_per_hour": 0})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}})
	r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}})
	project := r.coordinator(alpha, p.ID)
	streamCoord := r.streamCoordinator(alpha, p.ID, billing.ID)
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 0}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	enqueue := func(by, stream string) string {
		t.Helper()
		got, err := alpha.launch(by, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: stream, Queue: true, TTL: "15m", Prompt: "Queue it."})
		if err != nil || !got.Queued {
			t.Fatalf("queue into %q = %+v, %v", stream, got, err)
		}
		return got.QueueID
	}
	inBilling := enqueue(streamCoord.LaneID, "")
	inBillingByProject := enqueue(project.LaneID, billing.Slug)
	inWeb := enqueue(project.LaneID, "web")
	plain := enqueue(project.LaneID, "")

	queue := func(lane, id string) (protocol.QueueReply, error) {
		return alpha.client.LabQueue(t.Context(), protocol.LabQueueRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane},
			LabQueue: protocol.LabQueue{ID: id}})
	}
	ids := func(reply protocol.QueueReply) []string {
		var out []string
		for _, e := range reply.Entries {
			out = append(out, e.ID)
		}
		slices.Sort(out)
		return out
	}
	sorted := func(s ...string) []string { slices.Sort(s); return s }

	listed, err := queue(streamCoord.LaneID, "")
	if err != nil || !slices.Equal(ids(listed), sorted(inBilling, inBillingByProject)) {
		t.Fatalf("the stream's coordinator lists %v, %v; want only billing's", ids(listed), err)
	}
	listed, err = queue(project.LaneID, "")
	if err != nil || !slices.Equal(ids(listed), sorted(inBilling, inBillingByProject, inWeb, plain)) {
		t.Fatalf("the project's coordinator lists %v, %v; want all four", ids(listed), err)
	}

	for name, id := range map[string]string{"another stream's": inWeb, "a launch without a stream": plain} {
		if _, err := queue(streamCoord.LaneID, id); codeOf(err) != protocol.CodeForbidden {
			t.Errorf("the stream's coordinator cancels %s = %v, want forbidden", name, err)
		}
		if entry, err := r.st.GetQueuedLaunch(t.Context(), id); err != nil || entry.State != "queued" {
			t.Errorf("%s after a refused cancel = %q, %v", name, entry.State, err)
		}
	}
	for _, id := range []string{inBilling, inBillingByProject} {
		if got, err := queue(streamCoord.LaneID, id); err != nil || !got.Canceled {
			t.Errorf("the stream's coordinator cancels its stream's launch = %+v, %v", got, err)
		}
	}
	for _, id := range []string{inWeb, plain} {
		if got, err := queue(project.LaneID, id); err != nil || !got.Canceled {
			t.Errorf("the project's coordinator cancels = %+v, %v", got, err)
		}
	}
}
