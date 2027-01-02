package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// leadPrompt is the opening prompt a launch stored for its session.
func (r *rig) leadPrompt(lane string) string {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil {
		r.t.Fatal(err)
	}
	return item.Prompt
}

// session reads a session the test made.
func (r *rig) session(lane string) store.Session {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// The project's coordinator launches an on-demand lead into a stream with lead on_demand: a session with the
// coordinator role, the stream and lead 1, which does not count against max_workers. Every other caller, a stream
// without on_demand, leads turned off and the caps are refused, with nothing stored (coordinators.md, "Leads").
func TestTheProjectsCoordinatorLaunchesALead(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 1, "launches_per_hour": 0})
	r.leadSettings(p.ID, map[string]any{"max_leads": 2})
	r.role("shop", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "shop", "mode": "worktree", "provider": "other", "max_sessions": 3})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "lead": "on_demand"})
	r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}, "lead": "on_demand"})
	r.stream("shop", map[string]any{"name": "Search", "paths": []string{"services/search/"}, "lead": "on_demand"})
	docs := r.stream("shop", map[string]any{"name": "Docs", "paths": []string{"docs/"}})
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 20}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	project := r.coordinator(alpha, p.ID)
	standing := r.streamCoordinator(alpha, p.ID, docs.ID)
	lead := func(from, stream string) (protocol.LabLaunchReply, error) {
		return alpha.launch(from, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: stream, Lead: true, Prompt: "Take BIL-1 to BIL-4."})
	}

	launched, err := lead(project.LaneID, "billing")
	if err != nil {
		t.Fatal(err)
	}
	got := r.session(launched.LaneID)
	if got.Role != store.RoleCoordinator || got.Lead != 1 || deref(got.StreamID) != billing.ID || deref(got.CoordinatorLaneID) != project.LaneID ||
		!strings.Contains(got.Handle, "lead") {
		t.Fatalf("lead = role %s lead %d stream %v coordinator %v handle %s", got.Role, got.Lead, got.StreamID, got.CoordinatorLaneID, got.Handle)
	}
	prompt := r.leadPrompt(launched.LaneID)
	for _, want := range []string{"You are the on-demand lead of the stream Billing (billing) of the project shop.", "Report to coordinator:shop",
		"You launch no lead.", "- services/api/billing/", "Take BIL-1 to BIL-4."} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the lead's prompt lacks %q:\n%s", want, prompt)
		}
	}
	// The lead is not one of the project's workers: max_workers 1 still takes one.
	worker, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Tidy it."})
	if err != nil {
		t.Fatalf("a worker beside the lead = %v", err)
	}
	// The lead launches its stream's workers and role sessions, into its stream.
	r.end(worker.LaneID)
	ownWorker, err := alpha.launch(launched.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Fix BIL-1."})
	if err != nil || deref(r.session(ownWorker.LaneID).StreamID) != billing.ID {
		t.Fatalf("the lead's worker = %+v, %v", ownWorker, err)
	}
	if _, err := alpha.launch(launched.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "Review BIL-1."}); err != nil {
		t.Fatalf("the lead's reviewer = %v", err)
	}

	before, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, from, stream, code, says string
	}{
		{"a lead at lead_depth 2", launched.LaneID, "", protocol.CodeForbidden, "lead_depth 2"},
		{"a stream's standing coordinator", standing.LaneID, "", protocol.CodeForbidden, "only the project's coordinator"},
		{"a worker", ownWorker.LaneID, "billing", protocol.CodeForbidden, ""},
		{"no stream", project.LaneID, "", protocol.CodeInvalid, "name it"},
		{"a stream without on_demand", project.LaneID, "docs", protocol.CodeForbidden, "not on_demand"},
		{"a second lead of a stream", project.LaneID, "billing", protocol.CodeLimitReached, "the stream billing has 1 live leads"},
	} {
		if _, err := lead(c.from, c.stream); codeOf(err) != c.code || !strings.Contains(errString(err), c.says) {
			t.Errorf("%s = %v, want %s saying %q", c.name, err, c.code, c.says)
		}
	}
	if after, _ := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID}); after != before {
		t.Errorf("refused lead launches stored %d sessions", after-before)
	}

	// max_leads counts every live lead of the project.
	if _, err := lead(project.LaneID, "web"); err != nil {
		t.Fatalf("a lead of web = %v", err)
	}
	if _, err := lead(project.LaneID, "search"); codeOf(err) != protocol.CodeLimitReached || !strings.Contains(errString(err), "max_leads is 2") {
		t.Fatalf("a lead past max_leads = %v", err)
	}

	// The project's coordinator stops a lead; another lead does not.
	if _, err := alpha.stop(standing.LaneID, launched.LaneID); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("a stream's coordinator stopping a lead = %v, want forbidden", err)
	}
	if _, err := alpha.stop(project.LaneID, launched.LaneID); err != nil {
		t.Fatalf("the project's coordinator stopping its lead = %v", err)
	}

	// With leads off, the call is forbidden whatever the caps.
	if got := r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"leads_allowed": false}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	r.end(launched.LaneID)
	if _, err := lead(project.LaneID, "billing"); codeOf(err) != protocol.CodeForbidden || !strings.Contains(errString(err), "does not allow leads") {
		t.Fatalf("a lead with leads off = %v", err)
	}
	// The owner launches no lead, and a lead is never queued.
	if _, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabLaunch: protocol.LabLaunch{Project: "shop", Machine: "alpha", Provider: "claude", Stream: "billing", Lead: true, Prompt: "x"}}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("the owner's lead = %v, want invalid", err)
	}
	if _, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Lead: true, Queue: true, Prompt: "x"}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("a queued lead = %v, want invalid", err)
	}
}

// At lead_depth 3 a lead launches a sub-lead into its own stream, under max_leads_per_stream, which counts sub-leads;
// the sub-lead reports to the lead, launches workers only, and its lead stops it (coordinators.md, "Leads").
func TestALeadLaunchesASubLeadAtDepthThree(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 5, "launches_per_hour": 0})
	r.leadSettings(p.ID, map[string]any{"lead_depth": 3, "max_leads_per_stream": 2})
	r.role("shop", map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "shop", "mode": "worktree", "provider": "other", "max_sessions": 3})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "lead": "on_demand"})
	r.stream("shop", map[string]any{"name": "Web", "paths": []string{"services/web/"}, "lead": "on_demand"})
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 20}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	project := r.coordinator(alpha, p.ID)
	lead, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Lead: true, Prompt: "Take the batch."})
	if err != nil {
		t.Fatal(err)
	}
	if prompt := r.leadPrompt(lead.LaneID); !strings.Contains(prompt, "You may launch one level of sub-lead into your stream") {
		t.Errorf("the depth 3 lead's prompt:\n%s", prompt)
	}
	if _, err := alpha.launch(lead.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "web", Lead: true, Prompt: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("a sub-lead into another stream = %v, want forbidden", err)
	}
	sub, err := alpha.launch(lead.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Lead: true, Prompt: "Take BIL-3."})
	if err != nil {
		t.Fatal(err)
	}
	got := r.session(sub.LaneID)
	if got.Lead != 2 || got.Role != store.RoleCoordinator || deref(got.StreamID) != billing.ID || deref(got.CoordinatorLaneID) != lead.LaneID {
		t.Fatalf("sub-lead = lead %d role %s stream %v coordinator %v", got.Lead, got.Role, got.StreamID, got.CoordinatorLaneID)
	}
	if prompt := r.leadPrompt(sub.LaneID); !strings.Contains(prompt, "You are a sub-lead of the stream Billing (billing)") ||
		!strings.Contains(prompt, "Report to "+lead.Handle) {
		t.Errorf("the sub-lead's prompt:\n%s", prompt)
	}
	// The stream holds two leads now, its max_leads_per_stream.
	if _, err := alpha.launch(lead.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Lead: true, Prompt: "x"}); codeOf(err) != protocol.CodeLimitReached {
		t.Errorf("a third lead of billing = %v, want limit_reached", err)
	}
	// The sub-lead launches workers only.
	if _, err := alpha.launch(sub.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Fix BIL-3."}); err != nil {
		t.Errorf("the sub-lead's worker = %v", err)
	}
	if _, err := alpha.launch(sub.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Lead: true, Prompt: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("a sub-lead's lead = %v, want forbidden", err)
	}
	if _, err := alpha.launch(sub.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "x"}); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("a sub-lead's role session = %v, want forbidden", err)
	}
	// The sub-lead stops no lead; its lead stops it.
	if _, err := alpha.stop(sub.LaneID, lead.LaneID); codeOf(err) != protocol.CodeForbidden {
		t.Errorf("the sub-lead stopping its lead = %v, want forbidden", err)
	}
	if _, err := alpha.stop(lead.LaneID, sub.LaneID); err != nil {
		t.Errorf("the lead stopping its sub-lead = %v", err)
	}
}

// A lead counts on its machine's cap and in the project's launch rate, as a role session does (coordinators.md,
// "Leads").
func TestALeadCountsOnTheMachineCapAndInTheLaunchRate(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 5, "launches_per_hour": 0})
	r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "lead": "on_demand"})
	project := r.coordinator(alpha, p.ID)
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 1}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	lead, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Lead: true, Prompt: "Take the batch."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Tidy it."}); codeOf(err) != protocol.CodeLimitReached ||
		!strings.Contains(errString(err), "its cap") {
		t.Fatalf("a worker beside the lead on a machine capped at 1 = %v", err)
	}
	r.end(lead.LaneID)
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 5}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	if got := r.do(http.MethodPatch, "/v1/projects/"+p.ID, map[string]any{"launches_per_hour": 1}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	if _, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "Tidy it."}); codeOf(err) != protocol.CodeLimitReached ||
		!strings.Contains(errString(err), "launched 1 workers in the last hour") {
		t.Fatalf("a worker after the lead's launch at launches_per_hour 1 = %v", err)
	}
}

// A supervised project's lead launch asks the owner with an approval that names the stream, and the approval starts a
// lead; a launch past the caps makes no approval (coordinators.md, "Leads").
func TestASupervisedLeadLaunchAsksForApproval(t *testing.T) {
	r := newRig(t)
	r.approvalsInInbox(true)
	alpha := r.machine("alpha")
	p := roleProject(r, "shop", "supervised", map[string]any{"max_workers": 3, "launches_per_hour": 0})
	billing := r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "lead": "on_demand"})
	project := r.coordinator(alpha, p.ID)
	in := protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Lead: true, Prompt: "Take the batch."}
	reply, err := alpha.launch(project.LaneID, in)
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("supervised lead = %+v, %v", reply, err)
	}
	if n := r.noticesWith("the coordinator asks to start a claude lead of the stream Billing (billing) on alpha"); n != 1 {
		t.Fatalf("approval notices naming the stream = %d", n)
	}
	// The pending approval holds no lead yet, so a second asks too; the owner's approval starts the first as a lead.
	approved := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", map[string]string{"note": "Go."})
	if approved.status != http.StatusOK {
		t.Fatal(string(approved.body))
	}
	sessions, err := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Leads: true})
	if err != nil || len(sessions) != 1 || sessions[0].Lead != 1 || deref(sessions[0].StreamID) != billing.ID || sessions[0].Role != store.RoleCoordinator {
		t.Fatalf("approved leads = %+v, %v", sessions, err)
	}
	// The stream's one lead is live: the next lead is refused before an approval is made.
	if _, err := alpha.launch(project.LaneID, in); codeOf(err) != protocol.CodeLimitReached {
		t.Fatalf("a supervised lead past max_leads_per_stream = %v", err)
	}
	if approvals, err := r.st.ListApprovals(t.Context(), store.ApprovalFilter{ProjectID: p.ID}); err != nil || len(approvals) != 1 {
		t.Fatalf("approvals = %d, %v", len(approvals), err)
	}
}

// Concurrent lead launches at max_leads admit one: the cap is checked in the serialized launch transaction
// (coordinators.md, "Limits").
func TestConcurrentLeadLaunchesAtMaxLeadsAdmitOne(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 10, "launches_per_hour": 0})
	r.leadSettings(p.ID, map[string]any{"max_leads": 1, "max_leads_per_stream": 4})
	streams := []string{"billing", "web", "search", "cart"}
	for _, name := range streams {
		r.stream("shop", map[string]any{"name": name, "slug": name, "paths": []string{"services/" + name + "/"}, "lead": "on_demand"})
	}
	if got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 20}); got.status != http.StatusOK {
		t.Fatal(string(got.body))
	}
	project := r.coordinator(alpha, p.ID)
	start := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			<-start
			_, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: streams[i%len(streams)], Lead: true, Prompt: "Take the batch."})
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	admitted := 0
	for err := range errs {
		switch {
		case err == nil:
			admitted++
		case codeOf(err) != protocol.CodeLimitReached:
			t.Fatalf("unexpected refusal: %v", err)
		}
	}
	live, err := r.st.CountSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Leads: true, Live: true})
	if admitted != 1 || err != nil || live != 1 {
		t.Fatalf("admitted %d, live leads %d: %v", admitted, live, err)
	}
}

// leadSettings sets a project's lead settings, which only an update takes.
func (r *rig) leadSettings(project string, settings map[string]any) {
	r.t.Helper()
	if got := r.do(http.MethodPatch, "/v1/projects/"+project, settings); got.status != http.StatusOK {
		r.t.Fatal(string(got.body))
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A lead is launched now or not at all, so the budget guard never queues one: a lead it holds is refused
// 429 limit_reached with the hold's facts, as a relaunch is, and nothing is queued (coordinators.md, "Budget guard").
func TestTheBudgetGuardRefusesAHeldLead(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles)
	p := roleProject(r, "shop", "autonomous", map[string]any{"max_workers": 5, "launches_per_hour": 0})
	r.leadSettings(p.ID, map[string]any{"max_leads": 2, "economy": map[string]any{"budget_guard": true}})
	r.stream("shop", map[string]any{"name": "Billing", "paths": []string{"services/api/billing/"}, "lead": "on_demand"})
	project := r.coordinator(alpha, p.ID)
	r.reading(alpha.id, "claude", 95, 2*time.Hour)
	reply, err := alpha.launch(project.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Stream: "billing", Lead: true, Prompt: "Take the batch."})
	if codeOf(err) != protocol.CodeLimitReached || reply.Queued || !strings.Contains(errString(err), "this launch is refused, not queued") ||
		strings.Contains(errString(err), "waits") {
		t.Fatalf("held lead = %+v, %v", reply, err)
	}
	if entries, _ := r.st.ListLaunchQueue(t.Context(), p.ID, ""); len(entries) != 0 {
		t.Fatalf("a held lead queued %d entries", len(entries))
	}
}
