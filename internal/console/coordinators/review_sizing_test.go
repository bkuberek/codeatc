package coordinators_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// reviewSizingRig is a project with a tier table, review_sizing on, a reviewer role, and a coordinator.
type reviewSizingRig struct {
	*rig
	alpha *machine
	coord store.Session
}

func newReviewSizingRig(t *testing.T, autonomy string, reviewer map[string]any) reviewSizingRig {
	t.Helper()
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureLaunchEffort)
	p := roleProject(r, "example", autonomy, nil)
	tierPatch(t, r, "example", map[string]any{"review_sizing": true, "tiers": map[string]any{
		"light":    map[string]any{"claude": map[string]any{"model": "haiku", "effort": "low"}},
		"standard": map[string]any{"claude": map[string]any{"model": "sonnet", "effort": "high"}},
		"deep":     map[string]any{"claude": map[string]any{"model": "opus", "effort": "high"}},
	}})
	body := map[string]any{"slug": "reviewer", "name": "Reviewer", "home": p.HomeRepository, "lifecycle": "on_demand",
		"provider": "claude", "reviews": true, "max_sessions": 5}
	for k, v := range reviewer {
		body[k] = v
	}
	r.role(p.ID, body)
	return reviewSizingRig{rig: r, alpha: alpha, coord: r.coordinator(alpha, p.ID)}
}

// session reads a launched session and its launch item.
func (r reviewSizingRig) session(t *testing.T, lane string) (store.Session, protocol.LaunchItem) {
	t.Helper()
	s, err := r.st.GetSession(t.Context(), lane)
	if err != nil {
		t.Fatal(err)
	}
	return s, itemOf(t, s)
}

// approve approves an approval and returns the lane it launched.
func (r reviewSizingRig) approve(t *testing.T, id string) string {
	t.Helper()
	got := r.do(http.MethodPost, "/v1/approvals/"+id+"/approve", map[string]any{})
	if got.status != http.StatusOK {
		t.Fatalf("approve: %d %s", got.status, got.body)
	}
	var out struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &out)
	return out.LaneID
}

// A supervised project approves a sized review: the approval holds the work's tier with the sized model and effort,
// and approving it sizes it the same way, for a role bound to a tier and for one the coordinator chooses for
// (coordinators.md, "Review sizing").
func TestASupervisedSizedReviewIsApproved(t *testing.T) {
	for name, reviewer := range map[string]map[string]any{
		"bound to deep":       {"coordinator_chooses": false, "tier": "deep"},
		"coordinator chooses": {"coordinator_chooses": true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReviewSizingRig(t, "supervised", reviewer)
			asked, err := r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderClaude, Prompt: "Fix the typo.", Tier: protocol.TierLight})
			if err != nil || asked.Status != protocol.LabAwaitingApproval {
				t.Fatalf("the light author's approval: %+v, %v", asked, err)
			}
			author, _ := r.session(t, r.approve(t, asked.ApprovalID))
			if author.Tier != protocol.TierLight {
				t.Fatalf("the author's tier = %q", author.Tier)
			}
			asked, err = r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: author.LaneID, Prompt: "Review it."})
			if err != nil || asked.Status != protocol.LabAwaitingApproval {
				t.Fatalf("the review's approval: %+v, %v", asked, err)
			}
			s, item := r.session(t, r.approve(t, asked.ApprovalID))
			if s.Tier != protocol.TierLight || item.Model != "haiku" || item.Effort != "low" || len(r.lastLaunchRequested(s.LaneID).TierOverride) != 0 {
				t.Fatalf("the approved review: tier %q, item %s/%s, override %v", s.Tier, item.Model, item.Effort, r.lastLaunchRequested(s.LaneID).TierOverride)
			}
		})
	}
}

// A launch that names a model and no tier is not sized: the named model wins, and the rest comes from the role, as
// before the setting; from the coordinator and from the owner's atc launch --role (coordinators.md, "Review sizing").
func TestAModelOnlyReviewIsNotSized(t *testing.T) {
	r := newReviewSizingRig(t, "autonomous", map[string]any{"coordinator_chooses": true})
	got, err := r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderClaude, Prompt: "Fix the typo.", Tier: protocol.TierLight})
	if err != nil {
		t.Fatal(err)
	}
	author := got.LaneID
	got, err = r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: author, Model: "opus", Prompt: "Review it."})
	if err != nil {
		t.Fatal(err)
	}
	s, item := r.session(t, got.LaneID)
	if s.Tier != "" || s.TierReason != "" || item.Model != "opus" || item.Effort != "" || len(r.lastLaunchRequested(s.LaneID).TierOverride) != 0 {
		t.Fatalf("the coordinator's model-only review: tier %q %q, item %s/%s, override %v", s.Tier, s.TierReason, item.Model, item.Effort, r.lastLaunchRequested(s.LaneID).TierOverride)
	}
	owner, err := r.alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: r.alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabLaunch: protocol.LabLaunch{Project: "example", Role: "reviewer", ForLane: author, Model: "opus", LaunchID: protocol.NewULID()}})
	if err != nil {
		t.Fatal(err)
	}
	s, item = r.session(t, owner.LaneID)
	if s.Tier != "" || item.Model != "opus" || item.Effort != "" {
		t.Fatalf("the owner's model-only review: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}
	// An effort alone is still sized: the effort wins field by field over the work's tier.
	got, err = r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: author, Effort: "medium", Prompt: "Review it."})
	if err != nil {
		t.Fatal(err)
	}
	s, item = r.session(t, got.LaneID)
	if s.Tier != protocol.TierLight || item.Model != "haiku" || item.Effort != "medium" {
		t.Fatalf("an effort-only review: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}
}

// The owner's start of the reviewer with for_lane is sized like a coordinator's launch, and a tier the owner names
// wins (coordinators.md, "Review sizing"; console-api.md, the start dialog).
func TestTheOwnersReviewStartIsSized(t *testing.T) {
	r := newReviewSizingRig(t, "autonomous", map[string]any{"coordinator_chooses": false, "tier": "deep"})
	got, err := r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderClaude, Prompt: "Fix the typo.", Tier: protocol.TierLight})
	if err != nil {
		t.Fatal(err)
	}
	start := func(body map[string]any) (store.Session, protocol.LaunchItem) {
		t.Helper()
		res := r.do(http.MethodPost, "/v1/projects/example/roles/reviewer/start", body)
		if res.status != http.StatusCreated {
			t.Fatalf("start %v: %d %s", body, res.status, res.body)
		}
		var out struct {
			LaneID string `json:"lane_id"`
		}
		res.json(t, &out)
		return r.session(t, out.LaneID)
	}
	s, item := start(map[string]any{"for_lane": got.LaneID})
	if s.Tier != protocol.TierLight || item.Model != "haiku" || item.Effort != "low" || s.TierReason == "" {
		t.Fatalf("the owner's sized start: tier %q %q, item %s/%s", s.Tier, s.TierReason, item.Model, item.Effort)
	}
	s, item = start(map[string]any{"for_lane": got.LaneID, "tier": "deep"})
	if s.Tier != protocol.TierDeep || item.Model != "opus" || item.Effort != "high" || s.TierReason != "" {
		t.Fatalf("the owner's start at a tier it names: tier %q %q, item %s/%s", s.Tier, s.TierReason, item.Model, item.Effort)
	}
}

// Under tier_choice fixed, a review of work at the default tier runs at it, though the role is bound to another
// tier; and a for_lane session that ran at none of the launch tiers leaves the role's own (coordinators.md, "Review sizing").
func TestReviewSizingUnderAFixedTierAndAnUntieredLane(t *testing.T) {
	r := newReviewSizingRig(t, "autonomous", map[string]any{"coordinator_chooses": false, "tier": "deep"})
	// The coordinator's own session runs at the coordinator tier, none of light, standard or deep.
	got, err := r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: r.coord.LaneID, Prompt: "Review it."})
	if err != nil {
		t.Fatal(err)
	}
	if s, item := r.session(t, got.LaneID); s.Tier != protocol.TierDeep || item.Model != "opus" || s.TierReason != "" {
		t.Fatalf("a review of the coordinator's lane: tier %q %q, item %s", s.Tier, s.TierReason, item.Model)
	}

	tierPatch(t, r.rig, "example", map[string]any{"tier_choice": "fixed", "default_tier": "light"})
	author, err := r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderClaude, Prompt: "Fix the typo.", Tier: protocol.TierLight})
	if err != nil {
		t.Fatal(err)
	}
	got, err = r.alpha.launch(r.coord.LaneID, protocol.LabLaunch{Role: "reviewer", ForLane: author.LaneID, Prompt: "Review it."})
	if err != nil {
		t.Fatalf("a sized review under tier_choice fixed: %v", err)
	}
	if s, item := r.session(t, got.LaneID); s.Tier != protocol.TierLight || item.Model != "haiku" || item.Effort != "low" {
		t.Fatalf("a sized review under tier_choice fixed: tier %q, item %s/%s", s.Tier, item.Model, item.Effort)
	}
}
