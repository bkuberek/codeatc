package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func (m *machine) roleProviderSignIn(provider, signIn string) {
	m.r.t.Helper()
	machine, err := m.r.st.GetMachine(m.r.t.Context(), m.id)
	if err != nil {
		m.r.t.Fatal(err)
	}
	var report protocol.ResourceReport
	if err := json.Unmarshal(machine.LastReport, &report); err != nil {
		m.r.t.Fatal(err)
	}
	report.Providers = []protocol.ProviderInfo{{Provider: provider, Present: true, SignIn: signIn}}
	if _, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Report: &report}); err != nil {
		m.r.t.Fatal(err)
	}
}

func TestRoleChoosesEligibleMachine(t *testing.T) {
	for _, tc := range []string{"headroom", "count roles", "subscription", "expired subscription", "tie", "signed out", "missing home feature", "memory", "allowed", "explicit", "other provider", "no eligible", "coordinator policy", "old subscription ceiling", "old subscription ranking", "manual subscription", "current subscription ceiling", "lost subscription", "unknown current subscription"} {
		t.Run(tc, func(t *testing.T) {
			r := newRig(t)
			alpha, beta := r.machine("alpha", protocol.FeatureRoles), r.machine("beta", protocol.FeatureRoles)
			p := roleProject(r, "example", "manual", map[string]any{"allowed_machines": []string{"alpha", "beta"}})
			// Equal caps make secondary ranking and deterministic ties observable.
			if tc != "headroom" {
				got := r.do(http.MethodPut, "/v1/machines/"+alpha.id+"/worker-cap", map[string]int{"worker_cap": 3})
				if got.status != http.StatusOK {
					t.Fatal(got.status, string(got.body))
				}
			}
			roleBody := map[string]any{"slug": "reviewer", "name": "Reviewer", "lifecycle": "on_demand", "home": "example", "machine_choice": "choose", "max_sessions": 5}
			want := alpha.id
			input := map[string]any{}
			switch tc {
			case "count roles":
				r.role("example", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "example"})
				if _, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID, Provider: "claude", Role: "planner", Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor}); err != nil {
					t.Fatal(err)
				}
				want = beta.id
			case "subscription", "expired subscription":
				reset := r.clock.Now().UnixMilli() + 3600000
				if tc == "expired subscription" {
					reset = r.clock.Now().UnixMilli() - 1
				}
				for id, pct := range map[string]float64{alpha.id: 75, beta.id: 20} {
					if _, err := r.st.RecordProviderWindow(t.Context(), store.ProviderWindow{Provider: "claude", WindowName: "weekly", MachineID: id, UsedPct: pct, ObservedAt: r.clock.Now().UnixMilli(), ResetsAt: &reset, Source: store.SourceStatusline}); err != nil {
						t.Fatal(err)
					}
				}
				if tc == "subscription" {
					want = beta.id
				}
			case "old subscription ceiling", "old subscription ranking", "manual subscription", "current subscription ceiling", "lost subscription", "unknown current subscription":
				old, err := r.st.CreateSubscription(t.Context(), "claude", "Earlier login")
				if err != nil {
					t.Fatal(err)
				}
				if err := r.st.DetectSubscription(t.Context(), alpha.id, "claude", strings.Repeat("ab", 32), "pro", ""); err != nil {
					t.Fatal(err)
				}
				current, err := r.st.ResolveSubscription(t.Context(), alpha.id, "claude", strings.Repeat("ab", 32), "pro")
				if err != nil {
					t.Fatal(err)
				}
				oldPct, currentPct := 99.0, 10.0
				if tc == "old subscription ranking" {
					oldPct = 70
				}
				if tc == "manual subscription" {
					if err := r.st.AssignSubscription(t.Context(), alpha.id, "claude", old.ID); err != nil {
						t.Fatal(err)
					}
					oldPct, currentPct = 10, 99
				}
				if tc == "current subscription ceiling" {
					oldPct, currentPct, want = 10, 99, beta.id
				}
				if tc == "lost subscription" {
					if err := r.st.DetectSubscription(t.Context(), alpha.id, "claude", "", "", ""); err != nil {
						t.Fatal(err)
					}
					want = beta.id
				}
				reset := r.clock.Now().UnixMilli() + 3600000
				readings := []store.ProviderWindow{
					{MachineID: alpha.id, SubscriptionID: &old.ID, UsedPct: oldPct},
					{MachineID: alpha.id, SubscriptionID: current, UsedPct: currentPct},
					{MachineID: beta.id, UsedPct: 20},
				}
				if tc == "unknown current subscription" {
					readings = append(readings[:1], readings[2:]...)
					want = beta.id
				}
				for i, reading := range readings {
					reading.Provider, reading.WindowName, reading.Source = "claude", "weekly", store.SourceStatusline
					reading.ObservedAt, reading.ResetsAt = r.clock.Now().UnixMilli()-60000+int64(i)*1000, &reset
					if stored, err := r.st.RecordProviderWindow(t.Context(), reading); err != nil || !stored {
						t.Fatalf("store reading: %t, %v", stored, err)
					}
				}
			case "signed out":
				alpha.roleProviderSignIn("claude", protocol.SignedOut)
				want = beta.id
			case "missing home feature":
				if _, err := alpha.client.OpenSession(t.Context(), protocol.SessionRequest{Protocol: protocol.Version, LabdVersion: "0.1.0", Manifest: protocol.Manifest{Hostname: "alpha", OS: "linux", Arch: "amd64"}}); err != nil {
					t.Fatal(err)
				}
				want = beta.id
			case "memory":
				alpha.shortOfMemory()
				want = beta.id
			case "allowed":
				got := r.do(http.MethodPatch, "/v1/projects/example", map[string]any{"allowed_machines": []string{"beta"}})
				if got.status != http.StatusOK {
					t.Fatal(got.status, string(got.body))
				}
				want = beta.id
			case "explicit":
				input["machine"] = "beta"
				want = beta.id
			case "other provider":
				roleBody["provider"] = "other"
				served, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID, Provider: "claude", Role: "worker", Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor})
				if err != nil {
					t.Fatal(err)
				}
				input["for_lane"] = served.LaneID
				alpha.roleProviderSignIn("codex", protocol.SignedOut)
				want = beta.id
				beta.roleProviderSignIn("codex", protocol.SignedIn)
			case "no eligible":
				alpha.shortOfMemory()
				beta.shortOfMemory()
			case "coordinator policy":
				got := r.do(http.MethodPost, "/v1/machines/"+alpha.id+"/allow-workers", map[string]bool{"allow_workers": false})
				if got.status != http.StatusOK {
					t.Fatal(got.status)
				}
				got = r.do(http.MethodPatch, "/v1/projects/example", map[string]any{"autonomy": "autonomous"})
				if got.status != http.StatusOK {
					t.Fatal(got.status)
				}
				want = beta.id
			}
			r.role("example", roleBody)
			var lane string
			if tc == "coordinator policy" {
				coordinator := r.coordinator(alpha, p.ID)
				reply, err := alpha.launch(coordinator.LaneID, protocol.LabLaunch{Role: "reviewer", Prompt: "Review."})
				if err != nil {
					t.Fatal(err)
				}
				lane = reply.LaneID
			} else {
				got := r.do(http.MethodPost, "/v1/projects/example/roles/reviewer/start", input)
				if tc == "no eligible" {
					if got.status < 400 || !strings.Contains(string(got.body), "memory") {
						t.Fatalf("refusal = %d %s", got.status, got.body)
					}
					return
				}
				if got.status != http.StatusCreated {
					t.Fatalf("start = %d %s", got.status, got.body)
				}
				var out struct {
					LaneID string `json:"lane_id"`
				}
				got.json(t, &out)
				lane = out.LaneID
			}
			session, err := r.st.GetSession(t.Context(), lane)
			if err != nil || session.MachineID != want {
				t.Fatalf("machine = %s, want %s: %v", session.MachineID, want, err)
			}
		})
	}
}

func TestChosenStandingRoleKeepsMachineThenFailsOver(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureLaunchEffort), r.machine("beta", protocol.FeatureRoles, protocol.FeatureLaunchEffort)
	p := roleProject(r, "example", "manual", map[string]any{"allowed_machines": []string{"alpha", "beta"}})
	r.role("example", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "example", "machine_choice": "choose", "model": "plan-model", "effort": "high"})
	start := func() store.Session {
		t.Helper()
		got := r.do(http.MethodPost, "/v1/projects/example/roles/planner/start", map[string]any{})
		if got.status != http.StatusCreated {
			t.Fatalf("start = %d %s", got.status, got.body)
		}
		var out struct {
			LaneID string `json:"lane_id"`
		}
		got.json(t, &out)
		s, err := r.st.GetSession(t.Context(), out.LaneID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := start()
	if first.MachineID != alpha.id {
		t.Fatal("initial headroom selection")
	}
	// Beta now has more room, but a restart must retain alpha while eligible.
	if got := r.do(http.MethodPut, "/v1/machines/"+beta.id+"/worker-cap", map[string]int{"worker_cap": 8}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	r.end(first.LaneID)
	second := start()
	if second.LaneID != first.LaneID || second.Generation != 2 || second.MachineID != alpha.id {
		t.Fatalf("retained = %+v", second)
	}
	alpha.shortOfMemory()
	r.end(second.LaneID)
	third := start()
	if third.LaneID == first.LaneID || third.MachineID != beta.id {
		t.Fatalf("failover = %+v", third)
	}
	oldItem, newItem := r.item(second.LaneID), r.item(third.LaneID)
	if oldItem.Prompt != newItem.Prompt || oldItem.Model != newItem.Model || oldItem.Effort != newItem.Effort {
		t.Fatal("failover lost prompt/model/effort")
	}
	role, err := r.st.FindRole(t.Context(), p.ID, "planner")
	if err != nil || deref(role.LaneID) != third.LaneID {
		t.Fatalf("role = %+v, %v", role, err)
	}
}

func TestChosenStandingRoleSupervisorFailsOver(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		name := "ended"
		if permanent {
			name = "permanent launch failure"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			alpha, beta := r.machine("alpha", protocol.FeatureRoles), r.machine("beta", protocol.FeatureRoles)
			p := roleProject(r, "example", "autonomous", map[string]any{"allowed_machines": []string{"alpha", "beta"}})
			r.role("example", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "example", "machine_choice": "choose"})
			got := r.do(http.MethodPost, "/v1/projects/example/roles/planner/start", map[string]any{})
			if got.status != http.StatusCreated {
				t.Fatalf("start = %d %s", got.status, got.body)
			}
			var first struct {
				LaneID string `json:"lane_id"`
			}
			got.json(t, &first)
			if permanent {
				r.failLaunch(alpha, first.LaneID, protocol.LaunchNotLoggedIn, "provider is signed out")
			} else {
				alpha.shortOfMemory()
				r.end(first.LaneID)
			}
			eventually(t, "standing role failover", func() bool {
				role, err := r.st.FindRole(t.Context(), p.ID, "planner")
				if err != nil || role.LaneID == nil || *role.LaneID == first.LaneID {
					return false
				}
				s, err := r.st.GetSession(t.Context(), *role.LaneID)
				return err == nil && s.MachineID == beta.id && s.State == store.StatePending
			})
			if permanent {
				for restart := 1; restart <= 3; restart++ {
					role, err := r.st.FindRole(t.Context(), p.ID, "planner")
					if err != nil {
						t.Fatal(err)
					}
					lane := deref(role.LaneID)
					current, err := r.st.GetSession(t.Context(), lane)
					if err != nil {
						t.Fatal(err)
					}
					machine := alpha
					if current.MachineID == beta.id {
						machine = beta
					}
					r.failLaunch(machine, lane, protocol.LaunchNotLoggedIn, "provider is signed out")
					if restart == 3 {
						eventually(t, "restart limit notice", func() bool { return r.noticesWith("ended again after 3 restarts") > 0 })
						latest, err := r.st.FindRole(t.Context(), p.ID, "planner")
						if err != nil || deref(latest.LaneID) != lane {
							t.Fatal("machine failover reset restart limit", err)
						}
					} else {
						eventually(t, "next failover", func() bool {
							next, err := r.st.FindRole(t.Context(), p.ID, "planner")
							return err == nil && deref(next.LaneID) != lane
						})
					}
				}
			}
		})
	}
}

func TestMachineFailoverKeepsEmptyModelAndEffort(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureLaunchEffort), r.machine("beta", protocol.FeatureRoles, protocol.FeatureLaunchEffort)
	p := roleProject(r, "example", "manual", nil)
	role := r.role("example", map[string]any{"slug": "planner", "name": "Planner", "lifecycle": "standing", "home": "example", "machine_choice": "choose"})
	start := func() string {
		t.Helper()
		got := r.do(http.MethodPost, "/v1/projects/example/roles/planner/start", map[string]any{})
		if got.status != http.StatusCreated {
			t.Fatalf("start = %d %s", got.status, got.body)
		}
		var out struct {
			LaneID string `json:"lane_id"`
		}
		got.json(t, &out)
		return out.LaneID
	}
	first := start()
	model, effort := "new-model", "high"
	if _, err := r.st.UpdateRole(t.Context(), role.ID, store.RoleUpdate{Model: &model, Effort: &effort}, ownerLogin); err != nil {
		t.Fatal(err)
	}
	alpha.shortOfMemory()
	r.end(first)
	next := start()
	item := r.item(next)
	session, err := r.st.GetSession(t.Context(), next)
	if err != nil || session.MachineID != beta.id || item.Model != "" || item.Effort != "" {
		t.Fatalf("failover changed empty launch choices: %+v, %+v, %v", session, item, err)
	}
	if n, err := r.st.RoleRestartsSince(t.Context(), p.ID, "planner", 0); err != nil || n != 1 {
		t.Fatalf("restart count = %d, %v", n, err)
	}
}
