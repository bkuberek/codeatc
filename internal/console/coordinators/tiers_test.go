package coordinators_test

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// tierPatch sets the project's tier settings through the owner's PATCH.
func tierPatch(t *testing.T, r *rig, slug string, economy map[string]any) {
	t.Helper()
	if got := r.do(http.MethodPatch, "/v1/projects/"+slug, map[string]any{"economy": economy}); got.status != http.StatusOK {
		t.Fatalf("patch economy: %d %s", got.status, got.body)
	}
}

// The tier settings read with their defaults: light, standard and deep empty, the coordinator at a mid tier, the
// coordinator choosing, standard by default, bugs first. A patch is checked whole and refused when it is wrong
// (coordinators.md, "Tier settings").
func TestTheTierSettings(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	p := r.project(map[string]any{"slug": "zeta", "name": "Zeta"})
	e := p.Economy
	if e.TierChoice != store.TierChoiceCoordinator || e.DefaultTier != protocol.TierStandard || !e.BugsFirst ||
		!slices.Equal(e.BugLabels, []string{"bug", "regression"}) || e.RiskLabels["security"] != protocol.TierDeep || e.RiskLabels["ui"] != protocol.TierStandard {
		t.Fatalf("defaults = %+v", e.Tiering)
	}
	if c := e.Entry(protocol.TierCoordinator, protocol.ProviderClaude); c.Model != "sonnet" || c.Effort != "medium" {
		t.Fatalf("coordinator tier, claude = %+v", c)
	}
	if c := e.Entry(protocol.TierCoordinator, protocol.ProviderCodex); c.Model != "" || c.Effort != "low" {
		t.Fatalf("coordinator tier, codex = %+v", c)
	}
	if l := e.Entry(protocol.TierLight, protocol.ProviderClaude); l.Model != "" || l.Effort != "" {
		t.Fatalf("light tier is not the CLI's defaults: %+v", l)
	}
	tierPatch(t, r, "zeta", map[string]any{"tiers": map[string]any{"light": map[string]any{"claude": map[string]any{"model": "haiku", "effort": "low"}}},
		"tier_choice": "fixed", "default_tier": "light", "bugs_first": false, "bug_labels": []string{"defect"}, "risk_labels": map[string]string{"db": "deep"}})
	var one struct {
		Project coordinators.ProjectView `json:"project"`
	}
	r.do(http.MethodGet, "/v1/projects/zeta", nil).json(t, &one)
	e = one.Project.Economy
	if l := e.Entry(protocol.TierLight, protocol.ProviderClaude); l.Model != "haiku" || l.Effort != "low" {
		t.Fatalf("light after the patch = %+v", l)
	}
	if c := e.Entry(protocol.TierCoordinator, protocol.ProviderClaude); c.Model != "sonnet" {
		t.Fatalf("a tier the patch left out lost its default: %+v", c)
	}
	if e.TierChoice != store.TierChoiceFixed || e.DefaultTier != protocol.TierLight || e.BugsFirst || !slices.Equal(e.BugLabels, []string{"defect"}) ||
		len(e.RiskLabels) != 1 || e.RiskLabels["db"] != protocol.TierDeep {
		t.Fatalf("after the patch = %+v", e.Tiering)
	}
	for _, bad := range []map[string]any{
		{"tiers": map[string]any{"huge": map[string]any{}}},
		{"tiers": map[string]any{"light": map[string]any{"gemini": map[string]any{}}}},
		{"tiers": map[string]any{"light": map[string]any{"claude": map[string]any{"effort": "ultra"}}}},
		{"tiers": map[string]any{"light": map[string]any{"claude": map[string]any{"model": "two words"}}}},
		{"tier_choice": "random"}, {"default_tier": "coordinator"}, {"risk_labels": map[string]string{"db": "light"}},
		{"bugs_first": "yes"}, {"bug_labels": []string{""}},
	} {
		if got := r.do(http.MethodPatch, "/v1/projects/zeta", map[string]any{"economy": bad}); got.status != http.StatusBadRequest {
			t.Errorf("patch %v: %d, want 400", bad, got.status)
		}
	}
}

// A worker launch takes its model and effort from the tier it names, field by field; one that names none takes the
// default tier; a model it names wins and is recorded as an override; the tier and its reason are stored with the
// session, shown by atc_project and atc_sessions' directory (coordinators.md, "Tiers").
func TestAWorkerLaunchResolvesItsTier(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureLaunchEffort)
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}},
		"autonomy": "autonomous", "coordinator_provider": "claude", "coordinator_machine_id": alpha.id, "max_workers": 5, "launches_per_hour": 0})
	tierPatch(t, r, "example", map[string]any{"tiers": map[string]any{
		"light":    map[string]any{"claude": map[string]any{"model": "haiku", "effort": "low"}},
		"standard": map[string]any{"claude": map[string]any{"model": "sonnet", "effort": "high"}},
		"deep":     map[string]any{"claude": map[string]any{"model": "opus", "effort": "high"}},
	}})
	coord := r.coordinator(alpha, p.ID)
	launch := func(in protocol.LabLaunch) (store.Session, protocol.LaunchItem) {
		t.Helper()
		in.Machine, in.Provider, in.Prompt = "alpha", protocol.ProviderClaude, "Fix the bug."
		got, err := alpha.launch(coord.LaneID, in)
		if err != nil {
			t.Fatalf("launch %+v: %v", in, err)
		}
		s, err := r.st.GetSession(t.Context(), got.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		return s, itemOf(t, s)
	}
	s, item := launch(protocol.LabLaunch{Tier: protocol.TierLight, TierReason: "a doc fix with its checks"})
	if s.Tier != protocol.TierLight || s.TierReason != "a doc fix with its checks" || item.Model != "haiku" || item.Effort != "low" {
		t.Fatalf("light: tier %q %q, item %s/%s", s.Tier, s.TierReason, item.Model, item.Effort)
	}
	s, item = launch(protocol.LabLaunch{})
	if s.Tier != protocol.TierStandard || item.Model != "sonnet" || item.Effort != "high" {
		t.Fatalf("no tier: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}
	s, item = launch(protocol.LabLaunch{Tier: protocol.TierDeep, Effort: "max"})
	if s.Tier != protocol.TierDeep || item.Model != "opus" || item.Effort != "max" {
		t.Fatalf("deep with an effort: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}
	if ev := r.lastLaunchRequested(s.LaneID); ev.Tier != protocol.TierDeep || !slices.Equal(ev.TierOverride, []string{"effort"}) {
		t.Errorf("session.launch_requested = %+v, want the tier and its override", ev)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "x", Tier: "coordinator"}); codeOf(err) != protocol.CodeInvalid {
		t.Fatalf("a launch at the coordinator tier: %v", err)
	}
	settings, err := alpha.client.LabProject(t.Context(), protocol.LabProjectRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: coord.LaneID}})
	if err != nil || settings.Tiers.DefaultTier != protocol.TierStandard || settings.Tiers.Tiers["deep"]["claude"].Model != "opus" ||
		settings.Coordinator.Model != "sonnet" || settings.Coordinator.Effort != "medium" {
		t.Fatalf("atc_project tiers = %+v, coordinator %+v, %v", settings.Tiers, settings.Coordinator, err)
	}

	// tier_choice fixed: the coordinator may name only the default tier; the owner may name any.
	tierPatch(t, r, "example", map[string]any{"tier_choice": "fixed"})
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Prompt: "x", Tier: protocol.TierDeep}); codeOf(err) != protocol.CodeInvalid ||
		!strings.Contains(err.Error(), "tier_choice is fixed") {
		t.Fatalf("fixed, deep: %v", err)
	}
	if s, _ := launch(protocol.LabLaunch{Tier: protocol.TierStandard}); s.Tier != protocol.TierStandard {
		t.Fatalf("fixed, the default tier: %q", s.Tier)
	}
	got := r.do(http.MethodPost, "/v1/launches", map[string]any{"machine": "alpha", "project": "example", "provider": "claude", "mode": "checkout", "tier": "deep"})
	if got.status != http.StatusCreated {
		t.Fatalf("the owner's deep launch under fixed: %d %s", got.status, got.body)
	}
}

// A tier's effort is a default: an atcd that cannot apply a launch's effort runs the CLI's instead of refusing the
// launch, and a new coordinator starts at the coordinator tier (coordinators.md, "The coordinator's tier").
func TestTierEffortOnAnOlderAtcdAndTheCoordinatorTier(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha")
	beta := r.machine("beta", protocol.FeatureLaunchEffort)
	r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}},
		"autonomy": "autonomous", "coordinator_provider": "claude", "coordinator_machine_id": alpha.id})
	start := func(slug string) store.Session {
		t.Helper()
		got := r.do(http.MethodPost, "/v1/projects/"+slug+"/coordinator", map[string]any{})
		if got.status != http.StatusCreated && got.status != http.StatusOK {
			t.Fatalf("start: %d %s", got.status, got.body)
		}
		var reply protocol.LabLaunchReply
		got.json(t, &reply)
		s, err := r.st.GetSession(t.Context(), reply.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := start("example")
	if item := itemOf(t, s); s.Tier != protocol.TierCoordinator || item.Model != "sonnet" || item.Effort != "" {
		t.Fatalf("coordinator on an atcd without effort: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}
	got := r.do(http.MethodPost, "/v1/launches", map[string]any{"machine": "alpha", "project": "example", "provider": "claude", "mode": "checkout"})
	if got.status != http.StatusCreated {
		t.Fatalf("worker at the default tier on an older atcd: %d %s", got.status, got.body)
	}
	r.project(map[string]any{"slug": "other", "name": "Other", "repositories": []map[string]any{{"repo_url": "https://github.com/example/other"}},
		"autonomy": "autonomous", "coordinator_provider": "claude", "coordinator_machine_id": beta.id, "coordinator_model": "opus"})
	s = start("other")
	if item := itemOf(t, s); item.Model != "opus" || item.Effort != "medium" {
		t.Fatalf("coordinator with a model override on an atcd with effort: item %s/%s", item.Model, item.Effort)
	}
}

// A bound role keeps its binding: a tier whose entry differs is refused, one that matches is taken; a role bound to a
// tier takes its model and effort from it; a role the coordinator chooses for resolves the tier it names (roles.md,
// "Tiers").
func TestRoleTiers(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureLaunchEffort)
	p := roleProject(r, "example", "autonomous", nil)
	tierPatch(t, r, "example", map[string]any{"tiers": map[string]any{
		"light":    map[string]any{"claude": map[string]any{"model": "haiku", "effort": "low"}},
		"standard": map[string]any{"claude": map[string]any{"model": "sonnet", "effort": "high"}},
		"deep":     map[string]any{"claude": map[string]any{"model": "opus", "effort": "high"}},
	}})
	bound := r.role(p.ID, map[string]any{"slug": "planner", "name": "Planner", "home": p.HomeRepository, "lifecycle": "on_demand", "provider": "claude", "tier": "deep"})
	if bound.Tier != protocol.TierDeep {
		t.Fatalf("role tier = %q", bound.Tier)
	}
	r.role(p.ID, map[string]any{"slug": "helper", "name": "Helper", "home": p.HomeRepository, "lifecycle": "on_demand", "provider": "claude", "model": "sonnet", "effort": "high"})
	r.role(p.ID, map[string]any{"slug": "reviewer", "name": "Reviewer", "home": p.HomeRepository, "lifecycle": "on_demand", "provider": "other", "coordinator_chooses": true})
	if got := r.do(http.MethodPatch, "/v1/projects/example/roles/helper", map[string]any{"tier": "huge"}); got.status != http.StatusBadRequest {
		t.Fatalf("an unknown role tier: %d %s", got.status, got.body)
	}
	coord := r.coordinator(alpha, p.ID)
	launch := func(in protocol.LabLaunch) (store.Session, protocol.LaunchItem, error) {
		t.Helper()
		got, err := alpha.launch(coord.LaneID, in)
		if err != nil {
			return store.Session{}, protocol.LaunchItem{}, err
		}
		s, err := r.st.GetSession(t.Context(), got.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		return s, itemOf(t, s), nil
	}
	s, item, err := launch(protocol.LabLaunch{Role: "planner", Prompt: "Plan it."})
	if err != nil || s.Tier != protocol.TierDeep || item.Model != "opus" || item.Effort != "high" {
		t.Fatalf("role bound to deep: %v, tier %q, item %s/%s", err, s.Tier, item.Model, item.Effort)
	}
	if _, _, err := launch(protocol.LabLaunch{Role: "helper", Tier: protocol.TierLight}); codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "binds") {
		t.Fatalf("a bound role at a tier that differs: %v", err)
	}
	s, item, err = launch(protocol.LabLaunch{Role: "helper", Tier: protocol.TierStandard, TierReason: "ordinary"})
	if err != nil || s.Tier != protocol.TierStandard || item.Model != "sonnet" || item.Effort != "high" {
		t.Fatalf("a bound role at a tier that matches: %v, tier %q, item %s/%s", err, s.Tier, item.Model, item.Effort)
	}
	s, item, err = launch(protocol.LabLaunch{Role: "reviewer", ForLane: coord.LaneID, Provider: "claude", Tier: protocol.TierLight})
	if err != nil || s.Tier != protocol.TierLight || item.Model != "haiku" || item.Effort != "low" {
		t.Fatalf("a role the coordinator chooses for, at light: %v, tier %q, item %s/%s", err, s.Tier, item.Model, item.Effort)
	}
}

// A launch that escalates a failed attempt must name a tier above the one that attempt ran at: then it is linked to
// that lane, takes its issue, and carries the findings at the end of its prompt; the same or a lower tier is 400, an
// unknown lane 404, and another project's lane 400 (coordinators.md, "Escalation").
func TestAnEscalationRaisesTheTier(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureLaunchEffort)
	repos := []map[string]any{{"repo_url": "https://github.com/example/repo"}}
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": repos,
		"autonomy": "autonomous", "coordinator_provider": "claude", "coordinator_machine_id": alpha.id, "max_workers": 9, "launches_per_hour": 0})
	coord := r.coordinator(alpha, p.ID)
	launch := func(in protocol.LabLaunch) (store.Session, error) {
		t.Helper()
		in.Machine, in.Provider = "alpha", protocol.ProviderClaude
		in.Prompt = cmp.Or(in.Prompt, "Fix the bug.")
		got, err := alpha.launch(coord.LaneID, in)
		if err != nil {
			return store.Session{}, err
		}
		return r.st.GetSession(t.Context(), got.LaneID)
	}
	failed, err := launch(protocol.LabLaunch{Tier: protocol.TierStandard, IssueRef: "example-1"})
	if err != nil {
		t.Fatal(err)
	}
	// The failed attempt must have ended: a live lane is no failed attempt.
	if _, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, Escalates: failed.Handle}); codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "still live") {
		t.Errorf("a live lane: %v", err)
	}
	r.end(failed.LaneID)
	for _, tier := range []string{protocol.TierStandard, protocol.TierLight, ""} {
		_, err := launch(protocol.LabLaunch{Tier: tier, Escalates: failed.Handle, Findings: "x"})
		if codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "an escalation raises the tier; "+failed.Handle+" ran at standard") {
			t.Errorf("escalation at %q: %v", tier, err)
		}
	}
	if _, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, Escalates: "01JF3ZZZZZZZZZZZZZZZZZZZZZ"}); codeOf(err) != protocol.CodeNotFound {
		t.Errorf("an unknown lane: %v", err)
	}
	if _, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, Findings: "x"}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("findings without escalates: %v", err)
	}
	if _, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, Escalates: failed.Handle, Findings: strings.Repeat("x", protocol.MaxFindings+1)}); codeOf(err) != protocol.CodeInvalid {
		t.Errorf("findings over 3 KB: %v", err)
	}

	// A launch for another item is no escalation of it.
	if _, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, Escalates: failed.Handle, IssueRef: "example-2"}); codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "example-1") {
		t.Errorf("a lane of another item: %v", err)
	}

	up, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, Escalates: failed.LaneID, Findings: "Tried the cache; the race stays.", Prompt: "Task: fix the race."})
	if err != nil {
		t.Fatal(err)
	}
	if up.EscalatedFromLaneID == nil || *up.EscalatedFromLaneID != failed.LaneID || deref(up.IssueRef) != "example-1" {
		t.Fatalf("escalation: from %v, issue %v", up.EscalatedFromLaneID, up.IssueRef)
	}
	if prompt := itemOf(t, up).Prompt; !strings.HasSuffix(prompt, "Task: fix the race.\n\nFindings: this task escalates the failed attempt "+failed.Handle+", at standard.\n\nTried the cache; the race stays.") {
		t.Errorf("prompt = %q", prompt)
	}
	if ev := r.lastLaunchRequested(up.LaneID); ev.Escalates != failed.LaneID {
		t.Errorf("session.launch_requested escalates = %q", ev.Escalates)
	}
	type sessionRow struct {
		LaneID        string `json:"lane_id"`
		EscalatedFrom string `json:"escalated_from"`
		EscalatedLane string `json:"escalated_from_lane_id"`
	}
	var one struct {
		Sessions []sessionRow `json:"sessions"`
	}
	r.do(http.MethodGet, "/v1/sessions", nil).json(t, &one)
	if i := slices.IndexFunc(one.Sessions, func(s sessionRow) bool { return s.LaneID == up.LaneID }); i < 0 || one.Sessions[i].EscalatedFrom != failed.Handle || one.Sessions[i].EscalatedLane != failed.LaneID {
		t.Errorf("the session view of the escalation = %+v", one.Sessions)
	}
	// tier_choice fixed leaves an escalation free to raise the tier.
	tierPatch(t, r, "example", map[string]any{"tier_choice": "fixed"})
	if _, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, Escalates: failed.Handle}); err != nil {
		t.Errorf("an escalation under tier_choice fixed: %v", err)
	}

	// The owner's launch of another project cannot escalate this one's lane.
	r.project(map[string]any{"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/other"}}})
	_, err = alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabLaunch: protocol.LabLaunch{Project: "zeta", Machine: "alpha", Provider: "claude", Mode: protocol.ModeCheckout, Tier: protocol.TierDeep, Escalates: failed.LaneID}})
	if codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "another project") {
		t.Errorf("another project's lane: %v", err)
	}
}

// With escalation off a launch that names escalates is refused, even under tier_choice fixed: the setting restores the
// behaviour from before slice E3, and a field the brief never mentions must not lift the owner's fixed tier
// (coordinators.md, "Escalation").
func TestEscalatesIsRefusedWhenEscalationIsOff(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureLaunchEffort)
	repos := []map[string]any{{"repo_url": "https://github.com/example/repo"}}
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": repos,
		"autonomy": "autonomous", "coordinator_provider": "claude", "coordinator_machine_id": alpha.id, "max_workers": 9, "launches_per_hour": 0})
	coord := r.coordinator(alpha, p.ID)
	tierPatch(t, r, "example", map[string]any{"tier_choice": "fixed", "default_tier": "light", "escalation": "off"})
	launch := func(in protocol.LabLaunch) (protocol.LabLaunchReply, error) {
		in.Machine, in.Provider, in.Prompt = "alpha", protocol.ProviderClaude, "Fix the bug."
		return alpha.launch(coord.LaneID, in)
	}
	light, err := launch(protocol.LabLaunch{IssueRef: "example-1"})
	if err != nil {
		t.Fatal(err)
	}
	r.end(light.LaneID)
	for _, tier := range []string{protocol.TierDeep, protocol.TierStandard} {
		_, err := launch(protocol.LabLaunch{Tier: tier, IssueRef: "example-1", Escalates: light.LaneID})
		if codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "escalation is off") {
			t.Errorf("escalates at %s with escalation off: %v", tier, err)
		}
	}
	if _, err := launch(protocol.LabLaunch{Tier: protocol.TierDeep, IssueRef: "example-1"}); codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "tier_choice is fixed") {
		t.Errorf("a deep launch under fixed: %v", err)
	}
	// The owner's launch is refused too: the rule is off for the project.
	_, err = alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabLaunch: protocol.LabLaunch{Project: "example", Machine: "alpha", Provider: "claude", Mode: protocol.ModeCheckout, Tier: protocol.TierDeep, Escalates: light.LaneID}})
	if codeOf(err) != protocol.CodeInvalid || !strings.Contains(err.Error(), "escalation is off") {
		t.Errorf("the owner's escalates with escalation off: %v", err)
	}
}

// With review_sizing on, a review launched for_lane of a light lane runs at light when the coordinator chooses the
// reviewer's model, keeps its binding when the role binds its own, and takes the lane's tier in place of its own when
// the role is bound to a tier; with it off nothing changes (coordinators.md, "Review sizing").
func TestReviewSizingFollowsTheReviewedLanesTier(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureLaunchEffort)
	p := roleProject(r, "example", "autonomous", nil)
	tierPatch(t, r, "example", map[string]any{"tiers": map[string]any{
		"light":    map[string]any{"claude": map[string]any{"model": "haiku", "effort": "low"}},
		"standard": map[string]any{"claude": map[string]any{"model": "sonnet", "effort": "high"}},
		"deep":     map[string]any{"claude": map[string]any{"model": "opus", "effort": "high"}},
	}})
	r.role(p.ID, map[string]any{"slug": "reviewer", "name": "Reviewer", "home": p.HomeRepository, "lifecycle": "on_demand",
		"provider": "claude", "coordinator_chooses": true, "reviews": true, "max_sessions": 5})
	coord := r.coordinator(alpha, p.ID)
	launch := func(in protocol.LabLaunch) (store.Session, protocol.LaunchItem, error) {
		t.Helper()
		got, err := alpha.launch(coord.LaneID, in)
		if err != nil {
			return store.Session{}, protocol.LaunchItem{}, err
		}
		s, err := r.st.GetSession(t.Context(), got.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		return s, itemOf(t, s), nil
	}
	author, _, err := launch(protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderClaude, Prompt: "Fix the typo.", Tier: protocol.TierLight})
	if err != nil || author.Tier != protocol.TierLight {
		t.Fatalf("the light author: %v, tier %q", err, author.Tier)
	}
	review := func() (store.Session, protocol.LaunchItem) {
		t.Helper()
		s, item, err := launch(protocol.LabLaunch{Role: "reviewer", ForLane: author.LaneID, Prompt: "Review it."})
		if err != nil {
			t.Fatal(err)
		}
		return s, item
	}
	patchRole := func(body map[string]any) {
		t.Helper()
		if got := r.do(http.MethodPatch, "/v1/projects/example/roles/reviewer", body); got.status != http.StatusOK {
			t.Fatalf("patch the reviewer: %d %s", got.status, got.body)
		}
	}

	// Off, the default: the reviewer runs at its own binding, as before the setting.
	s, item := review()
	if s.Tier != "" || s.TierReason != "" || item.Model != "" || item.Effort != "" {
		t.Fatalf("off: tier %q %q, item %s/%s", s.Tier, s.TierReason, item.Model, item.Effort)
	}

	tierPatch(t, r, "example", map[string]any{"review_sizing": true})
	s, item = review()
	if s.Tier != protocol.TierLight || item.Model != "haiku" || item.Effort != "low" || !strings.Contains(s.TierReason, "review sizing") {
		t.Fatalf("unbound role: tier %q %q, item %s/%s", s.Tier, s.TierReason, item.Model, item.Effort)
	}

	// A role bound to its own model keeps it, and a tier that differs from it is still refused as before.
	patchRole(map[string]any{"coordinator_chooses": false, "model": "sonnet", "effort": "medium"})
	s, item = review()
	if s.Tier != "" || item.Model != "sonnet" || item.Effort != "medium" {
		t.Fatalf("bound role: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}
	if _, _, err := launch(protocol.LabLaunch{Role: "reviewer", ForLane: author.LaneID, Tier: protocol.TierLight, Prompt: "Review it."}); codeOf(err) != protocol.CodeInvalid ||
		!strings.Contains(err.Error(), "role reviewer binds claude to model sonnet and effort medium; tier light is model haiku and effort low; coordinator_chooses is false") {
		t.Fatalf("a bound role at a tier that differs: %v", err)
	}

	// A role bound to a tier takes the work's tier in place of its own.
	patchRole(map[string]any{"model": "", "effort": "", "tier": "deep"})
	s, item = review()
	if s.Tier != protocol.TierLight || item.Model != "haiku" || item.Effort != "low" {
		t.Fatalf("role bound to a tier: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}

	// Off again: the role bound to deep runs at deep.
	tierPatch(t, r, "example", map[string]any{"review_sizing": false})
	s, item = review()
	if s.Tier != protocol.TierDeep || s.TierReason != "" || item.Model != "opus" || item.Effort != "high" {
		t.Fatalf("off, bound to deep: tier %q %q, item %s/%s", s.Tier, s.TierReason, item.Model, item.Effort)
	}
}
