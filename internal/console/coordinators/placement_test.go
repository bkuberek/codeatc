package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// reportWith sends a healthy report of the machine with the memory free and the providers given.
func (m *machine) reportWith(free int64, providers ...protocol.ProviderInfo) {
	m.r.t.Helper()
	if _, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{
		Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(),
		Report: &protocol.ResourceReport{
			IntervalMs: 10000,
			Machine: protocol.MachineReport{
				Cores:       8,
				MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: free, MemoryPressure: protocol.PressureNormal},
				Volumes:     []protocol.Volume{{Path: "/home/" + m.name, Roles: []string{"home"}, FreeBytes: 1 << 40, TotalBytes: 2 << 40}},
			},
			Providers: providers,
			Capacity:  protocol.Capacity{Available: true, Reasons: []string{}},
		},
	}); err != nil {
		m.r.t.Fatal(err)
	}
}

// workers records n live workers of a project on the machine, as earlier launches left them.
func (m *machine) workers(projectID string, n int) {
	m.r.t.Helper()
	for range n {
		if _, _, err := m.r.st.CreateLaunch(m.r.t.Context(), store.LaunchRequest{
			LaunchID: m.r.st.NewID(), MachineID: m.id, ProjectID: projectID, Provider: "claude", Role: store.RoleWorker,
			Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor,
		}); err != nil {
			m.r.t.Fatal(err)
		}
	}
}

// placedOn is the machine a launch's session runs on, by name.
func (r *rig) placedOn(reply protocol.LabLaunchReply) string {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), reply.LaneID)
	if err != nil {
		r.t.Fatal(err)
	}
	machine, err := r.st.GetMachine(r.t.Context(), s.MachineID)
	if err != nil {
		r.t.Fatal(err)
	}
	return machine.Name
}

// placementEnv is what a placement case sets up: the rig, the project's ID and the machines.
type placementEnv struct {
	r                  *rig
	p                  string
	alpha, beta, gamma *machine
}

// A coordinator's launch that names no machine, or auto, goes to the allowed machine with the fewest workers against
// its cap, then the most free memory, then away from the console's own machine (coordinators.md, "Automatic
// placement"). The rig's caps are alpha 6, beta 3 and gamma 2, and alpha is the console's machine.
func TestAutomaticPlacement(t *testing.T) {
	gib := int64(1 << 30)
	claude := protocol.ProviderInfo{Provider: "claude", Present: true, SignIn: protocol.SignedIn}
	for _, tc := range []struct {
		name     string
		setup    func(e placementEnv)
		launch   protocol.LabLaunch
		want     []string
		refusal  string
		inAnswer string
	}{
		{
			name: "spreads in turn", want: []string{"beta", "gamma", "alpha", "alpha", "beta"},
			inAnswer: "placed on beta: 0 of 3 workers, 40 GiB free; then gamma: 0 of 2 workers, 40 GiB free, alpha: 0 of 6 workers, 40 GiB free",
		},
		{
			name: "auto is no machine", launch: protocol.LabLaunch{Machine: "auto"}, want: []string{"beta"},
		},
		{
			name: "mixed caps", want: []string{"gamma"},
			setup: func(e placementEnv) {
				// alpha 3 of 6 and gamma 1 of 2 tie at a half, beta 2 of 3 is fuller: away from the console's machine.
				e.alpha.workers(e.p, 3)
				e.beta.workers(e.p, 2)
				e.gamma.workers(e.p, 1)
			},
			inAnswer: "placed on gamma: 1 of 2 workers",
		},
		{
			name: "free memory breaks a tie", want: []string{"alpha"},
			setup: func(e placementEnv) {
				e.beta.reportWith(10*gib, claude)
				e.gamma.reportWith(12*gib, claude)
			},
		},
		{
			name: "memory pressure is skipped", want: []string{"gamma"},
			setup:    func(e placementEnv) { e.beta.shortOfMemory() },
			inAnswer: "skipped beta: it reports no capacity",
		},
		{
			name: "a full machine is skipped", want: []string{"alpha"},
			setup: func(e placementEnv) {
				e.beta.workers(e.p, 3)
				e.gamma.workers(e.p, 2)
			},
			inAnswer: "skipped beta: it runs 3 workers, its cap",
		},
		{
			name: "signed in on some machines only", launch: protocol.LabLaunch{Provider: "codex"}, want: []string{"gamma"},
			setup: func(e placementEnv) {
				e.alpha.reportWith(40*gib, claude, protocol.ProviderInfo{Provider: "codex", Present: false, SignIn: protocol.SignedOut})
				e.beta.reportWith(40*gib, claude, protocol.ProviderInfo{Provider: "codex", Present: true, SignIn: protocol.SignedOut})
				e.gamma.reportWith(40*gib, claude, protocol.ProviderInfo{Provider: "codex", Present: true, SignIn: protocol.SignedIn})
			},
			inAnswer: "skipped alpha: codex is missing, beta: codex is not signed in",
		},
		{
			name: "only allowed machines", want: []string{"alpha"},
			setup: func(e placementEnv) {
				if got := e.r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"allowed_machines": []string{"alpha"}}); got.status != http.StatusOK {
					e.r.t.Fatal(got.status, string(got.body))
				}
			},
		},
		{
			name: "an unmarked machine is not placed on", want: []string{"gamma"},
			setup: func(e placementEnv) {
				if got := e.r.do(http.MethodPost, "/v1/machines/"+e.beta.id+"/allow-workers", map[string]bool{"allow_workers": false}); got.status != http.StatusOK {
					e.r.t.Fatal(got.status)
				}
			},
		},
		{
			name: "the subscription ceiling", want: []string{"gamma"},
			setup: func(e placementEnv) {
				reset := e.r.clock.Now().UnixMilli() + 3600000
				if _, err := e.r.st.RecordProviderWindow(e.r.t.Context(), store.ProviderWindow{Provider: "claude", WindowName: "weekly", MachineID: e.beta.id, UsedPct: 95, ObservedAt: e.r.clock.Now().UnixMilli(), ResetsAt: &reset, Source: store.SourceStatusline}); err != nil {
					e.r.t.Fatal(err)
				}
			},
		},
		{
			name: "an explicit machine wins", launch: protocol.LabLaunch{Machine: "alpha"}, want: []string{"alpha"},
			setup: func(e placementEnv) { e.alpha.workers(e.p, 4) },
		},
		{
			name: "no machine takes it", refusal: protocol.CodeLimitReached,
			setup: func(e placementEnv) {
				e.alpha.shortOfMemory()
				e.beta.shortOfMemory()
				e.gamma.shortOfMemory()
			},
			inAnswer: "no machine can take the worker now: alpha: it reports no capacity",
		},
		{
			// The folder is unknown on every machine: the launch itself is refused, as on a named machine, not 429.
			name: "a refusal of the launch itself stands", launch: protocol.LabLaunch{Folder: "typo"}, refusal: protocol.CodeNotFound,
			setup: func(e placementEnv) {
				if got := e.r.do(http.MethodPatch, "/v1/projects/lyra", map[string]any{"allowed_machines": []string{"alpha", "beta"}}); got.status != http.StatusOK {
					e.r.t.Fatal(got.status, string(got.body))
				}
			},
			inAnswer: "typo",
		},
		{
			name: "the setting off refuses", refusal: protocol.CodeInvalid,
			setup: func(e placementEnv) {
				if got := e.r.do(http.MethodPatch, "/v1/settings", map[string]bool{"auto_placement": false}); got.status != http.StatusOK {
					e.r.t.Fatal(got.status, string(got.body))
				}
			},
			inAnswer: "automatic placement is off",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			alpha, beta, gamma := r.machine("alpha"), r.machine("beta"), r.machine("gamma")
			p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous", "max_workers": 20, "launches_per_hour": 0})
			coord := r.coordinator(alpha, p.ID)
			if tc.setup != nil {
				tc.setup(placementEnv{r: r, p: p.ID, alpha: alpha, beta: beta, gamma: gamma})
			}
			launch := tc.launch
			launch.Provider = cmpOr(launch.Provider, "claude")
			launch.Prompt = "Fix it."
			if tc.refusal != "" {
				_, err := alpha.launch(coord.LaneID, launch)
				if codeOf(err) != tc.refusal || !strings.Contains(err.Error(), tc.inAnswer) {
					t.Fatalf("launch = %v, want %s with %q", err, tc.refusal, tc.inAnswer)
				}
				return
			}
			for i, want := range tc.want {
				reply, err := alpha.launch(coord.LaneID, launch)
				if err != nil {
					t.Fatalf("launch %d: %v", i+1, err)
				}
				if got := r.placedOn(reply); got != want || reply.Machine != want {
					t.Fatalf("launch %d went to %s (answer %s), want %s: %s", i+1, got, reply.Machine, want, reply.Placement)
				}
				explicit := !protocol.AutoMachine(launch.Machine)
				if explicit != (reply.Placement == "") || !explicit && !strings.HasPrefix(reply.Placement, "placed on "+want+": ") {
					t.Fatalf("placement = %q", reply.Placement)
				}
				if i == 0 && tc.inAnswer != "" && !strings.Contains(reply.Placement, tc.inAnswer) {
					t.Fatalf("placement = %q, want %q in it", reply.Placement, tc.inAnswer)
				}
			}
		})
	}
}

// The owner's atc launch without a machine is placed too, queued or not, and a supervised coordinator's approval
// carries the machine placed.
func TestAutomaticPlacementOfTheOwnerQueueAndApprovals(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	r.machine("beta")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "supervised", "max_workers": 20})
	owner := protocol.SendFrom{Kind: protocol.FromOwner}
	reply, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: owner, LabLaunch: protocol.LabLaunch{
		Project: "lyra", Provider: "claude", Prompt: "Fix it.", LaunchID: protocol.NewULID(),
	}})
	if err != nil || r.placedOn(reply) != "beta" || !strings.HasPrefix(reply.Placement, "placed on beta: 0 of 3 workers") {
		t.Fatalf("owner launch = %+v, %v", reply, err)
	}
	// A retry of the same launch answers the session it made, without placing it again.
	again, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: owner, LabLaunch: protocol.LabLaunch{
		Project: "lyra", Provider: "claude", Prompt: "Fix it.", LaunchID: reply.LaunchID,
	}})
	if err != nil || again.LaneID != reply.LaneID || again.Created {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	queued, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: owner, LabLaunch: protocol.LabLaunch{
		Project: "lyra", Provider: "claude", Prompt: "Queue it.", Queue: true, Machine: "auto", LaunchID: protocol.NewULID(),
	}})
	// beta runs 1 of 3, alpha 0 of 6: the queued launch is placed on alpha.
	if err != nil || !strings.HasPrefix(queued.Placement, "placed on alpha: 0 of 6 workers") {
		t.Fatalf("queued launch = %+v, %v", queued, err)
	}
	if queued.LaneID != "" && r.placedOn(queued) != "alpha" {
		t.Fatalf("queued launch ran on %s", r.placedOn(queued))
	}
	coord := r.coordinator(alpha, p.ID)
	approval, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Provider: "claude", Prompt: "Approve it."})
	if err != nil || approval.Status != protocol.LabAwaitingApproval || approval.Machine != "alpha" || !strings.HasPrefix(approval.Placement, "placed on alpha") {
		t.Fatalf("supervised launch = %+v, %v", approval, err)
	}
	stored, err := r.st.GetApprovalByLaunchID(t.Context(), approval.LaunchID)
	if err != nil || !strings.Contains(string(stored.Request), alpha.id) {
		t.Fatalf("approval = %s, %v", stored.Request, err)
	}
}

// atc_hosts gives each machine its fair share of the cap-counted sessions, and marks one at least a session over it.
func TestHostsShowFairShares(t *testing.T) {
	r := newRig(t)
	alpha, beta, gamma := r.machine("alpha"), r.machine("beta"), r.machine("gamma")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}})
	// Caps 6, 3 and 2 share 11 sessions as 6, 3 and 2; alpha runs 1, beta 2 and gamma 8, past its cap.
	alpha.workers(p.ID, 1)
	beta.workers(p.ID, 2)
	gamma.workers(p.ID, 8)
	r.machine("delta")
	if got := r.do(http.MethodPost, "/v1/machines/"+mustMachineID(r, "delta")+"/allow-workers", map[string]bool{"allow_workers": false}); got.status != http.StatusOK {
		t.Fatal(got.status)
	}
	hosts, err := alpha.client.Hosts(t.Context(), alpha.epoch)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		count int
		fair  float64
		over  bool
	}{"alpha": {1, 6, false}, "beta": {2, 3, false}, "gamma": {8, 2, true}, "delta": {0, 0, false}}
	for _, h := range hosts.Hosts {
		w, ok := want[h.Name]
		if !ok {
			continue
		}
		if h.CapCounted != w.count || h.FairShare != w.fair || h.OverFairShare != w.over {
			t.Errorf("%s = %d sessions, share %v, over %t; want %+v", h.Name, h.CapCounted, h.FairShare, h.OverFairShare, w)
		}
	}
}

func mustMachineID(r *rig, name string) string {
	r.t.Helper()
	machines, err := r.st.ListMachines(r.t.Context(), false)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, m := range machines {
		if m.Name == name {
			return m.ID
		}
	}
	r.t.Fatalf("no machine %s", name)
	return ""
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Two launches at once can both place on the same machine; the one refused its last place at create time is placed
// once more without that machine (coordinators.md, "Automatic placement"). The hook fills the machine first placed
// between placement and the launch, as a launch that won the race would. The owner's launch is not held to the limits
// when it is made, so only a coordinator's launch can lose the race.
func TestAutomaticPlacementRetriesARaceLost(t *testing.T) {
	var r *rig
	var mu sync.Mutex
	var projectID string
	var filled []string
	r = newRig(t, coordinators.WithPlaced(func(machine store.Machine) {
		mu.Lock()
		defer mu.Unlock()
		if len(filled) > 0 {
			return
		}
		filled = append(filled, machine.Name)
		settings, err := r.st.GetSettings(t.Context())
		if err != nil {
			t.Error(err)
			return
		}
		for range store.EffectiveWorkerCap(machine, settings) {
			if _, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
				LaunchID: r.st.NewID(), MachineID: machine.ID, ProjectID: projectID, Provider: "claude", Role: store.RoleWorker,
				Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor,
			}); err != nil {
				t.Error(err)
			}
		}
	}))
	alpha := r.machine("alpha")
	r.machine("beta")
	p := r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}}, "autonomy": "autonomous", "max_workers": 20, "launches_per_hour": 0})
	mu.Lock()
	projectID = p.ID
	mu.Unlock()
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Provider: "claude", Prompt: "Fix it."})
	mu.Lock()
	defer mu.Unlock()
	// beta ranks first (alpha is the console's machine), is filled to its cap, and the launch goes to alpha.
	if err != nil || len(filled) != 1 || filled[0] != "beta" {
		t.Fatalf("launch = %+v, %v (filled %v)", reply, err, filled)
	}
	if got := r.placedOn(reply); got != "alpha" || !strings.HasPrefix(reply.Placement, "placed on alpha: ") {
		t.Fatalf("launch went to %s: %q", got, reply.Placement)
	}
}
