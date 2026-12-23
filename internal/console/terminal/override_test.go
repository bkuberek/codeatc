package terminal_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// blocked reads a launch_blocked or machine_unreachable refusal: its block codes and whether it can be overridden.
func blocked(t *testing.T, r reply) (codes []string, overridable bool, message string) {
	t.Helper()
	var body protocol.ErrorBody
	r.json(t, &body)
	for _, b := range body.Error.Blocks {
		if b.Message == "" {
			t.Errorf("block %s has no message", b.Code)
		}
		codes = append(codes, b.Code)
	}
	return codes, body.Error.Overridable, body.Error.Message
}

// shortOfMemory is the report of a machine with 2 GiB free, which atcd reports as no capacity.
func shortOfMemory(r *protocol.ResourceReport) {
	r.Machine.MemoryAvailableBytes = 2 << 30
	r.Capacity = protocol.Capacity{Available: false, Reasons: []string{protocol.ReasonMemoryLow}}
}

// launchRequested reads the session.launch_requested events of a lane, oldest first.
func launchRequested(t *testing.T, e *env, laneID string) []protocol.SessionLaunchRequested {
	t.Helper()
	events, err := e.st.EventsOfType(e.ctx(), protocol.EventSessionLaunchRequested, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []protocol.SessionLaunchRequested
	for _, ev := range events {
		if ev.SubjectID != laneID {
			continue
		}
		var data protocol.SessionLaunchRequested
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

// The owner's launch on a machine with no capacity is refused before anything is stored, with each reason; the same
// launch with override is stored with owner_override, which atcd takes, and its event says what it went over.
func TestTheOwnerLaunchesOverAMachineThatReportsNoCapacity(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	m.heartbeatWith(shortOfMemory)

	body := map[string]any{"launch_id": protocol.NewULID(), "machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"}
	refused := owner.post(terminal.PathLaunches, body)
	if refused.StatusCode != http.StatusConflict || refused.code() != protocol.CodeLaunchBlocked {
		t.Fatalf("launch on a machine short of memory = %d %s", refused.StatusCode, refused.Body)
	}
	codes, overridable, message := blocked(t, refused)
	if !slices.Equal(codes, []string{protocol.BlockMemoryLow}) || !overridable || !strings.Contains(message, "2.0 GiB") {
		t.Errorf("refusal = %v overridable %v %q", codes, overridable, message)
	}
	if sessions, _ := e.st.ListSessions(e.ctx(), store.SessionFilter{Limit: 10}); len(sessions) != 0 {
		t.Fatalf("a refused launch stored a session: %+v", sessions)
	}

	body["override"] = true
	lane, made := e.launch(owner, body)
	if made.StatusCode != http.StatusCreated {
		t.Fatalf("launch with override = %d %s", made.StatusCode, made.Body)
	}
	desired := m.desired()
	if desired.AcceptLaunches || len(desired.Launches) != 1 || !desired.Launches[0].OwnerOverride {
		t.Errorf("desired = accept %v launches %+v", desired.AcceptLaunches, desired.Launches)
	}
	requested := launchRequested(t, e, lane)
	if len(requested) != 1 || !requested[0].Override || len(requested[0].Overridden) != 1 || requested[0].Overridden[0].Code != protocol.BlockMemoryLow {
		t.Errorf("launch_requested = %+v", requested)
	}
	// A repeat of the accepted request is the same launch, whatever the machine says now.
	m.heartbeat()
	if again := owner.post(terminal.PathLaunches, body); again.StatusCode != http.StatusOK {
		t.Errorf("repeat = %d %s", again.StatusCode, again.Body)
	}

	// Override on a machine that blocks nothing is an ordinary launch.
	plain, r := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout", "override": true})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("override with nothing to override = %d %s", r.StatusCode, r.Body)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(e.session(plain).LaunchSpec, &item); err != nil || item.OwnerOverride {
		t.Errorf("a launch that went over nothing carries owner_override: %+v, %v", item, err)
	}
	if got := launchRequested(t, e, plain); len(got) != 1 || got[0].Override || got[0].Overridden != nil {
		t.Errorf("launch_requested of a plain launch = %+v", got)
	}
}

// A machine the project may not use, and one at its cap of workers, are safeties the owner launches over too.
func TestTheOwnerLaunchesOverTheProjectsMachinesAndTheWorkerCap(t *testing.T) {
	e := newEnv(t)
	beta := e.join("beta", newHome(t))
	beta.project("demo")
	gamma := e.join("gamma", newHome(t))
	owner := e.owner()
	// gamma's own cap is one worker (data-model.md, "Settings").
	if r := owner.do(http.MethodPut, "/v1/machines/"+gamma.id+"/worker-cap", map[string]any{"worker_cap": 1}); r.StatusCode != http.StatusOK {
		t.Fatalf("worker cap = %d %s", r.StatusCode, r.Body)
	}

	body := func(override bool) map[string]any {
		return map[string]any{"machine": "gamma", "project": "demo", "provider": "claude", "mode": "directory", "directory": gamma.home, "override": override}
	}
	r := owner.post(terminal.PathLaunches, body(false))
	if codes, overridable, _ := blocked(t, r); r.code() != protocol.CodeLaunchBlocked || !slices.Equal(codes, []string{protocol.BlockNotAllowed}) || !overridable {
		t.Fatalf("launch on a machine the project does not use = %d %s", r.StatusCode, r.Body)
	}
	if _, r := e.launch(owner, body(true)); r.StatusCode != http.StatusCreated {
		t.Fatalf("override = %d %s", r.StatusCode, r.Body)
	}
	r = owner.post(terminal.PathLaunches, body(false))
	codes, _, message := blocked(t, r)
	if !slices.Equal(codes, []string{protocol.BlockNotAllowed, protocol.BlockWorkerCap}) || !strings.Contains(message, "its cap is 1") {
		t.Errorf("launch on gamma at its cap = %v %q", codes, message)
	}
	// A coordinator adds no worker: the cap does not block it, and the project's machines still do.
	coordinator := body(false)
	coordinator["role"] = protocol.RoleCoordinator
	r = owner.post(terminal.PathLaunches, coordinator)
	if codes, overridable, _ := blocked(t, r); !slices.Equal(codes, []string{protocol.BlockNotAllowed}) || !overridable {
		t.Errorf("a coordinator on gamma at its cap = %d %s", r.StatusCode, r.Body)
	}
}

// An unreachable machine is a hard stop: nothing can launch there, so override does not pass it.
func TestAnUnreachableMachineRefusesEvenTheOwnersOverride(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	time.Sleep(10 * time.Millisecond)
	if _, err := e.st.MarkUnreachable(e.ctx(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	for _, override := range []bool{false, true} {
		r := owner.post(terminal.PathLaunches, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "override": override})
		codes, overridable, _ := blocked(t, r)
		if r.StatusCode != http.StatusConflict || r.code() != protocol.CodeMachineUnreachable || overridable ||
			!slices.Equal(codes, []string{protocol.BlockUnreachable}) {
			t.Errorf("override %v: %d %s", override, r.StatusCode, r.Body)
		}
	}
	if sessions, _ := e.st.ListSessions(e.ctx(), store.SessionFilter{Limit: 10}); len(sessions) != 0 {
		t.Errorf("a launch to an unreachable machine was stored: %+v", sessions)
	}
}

// An atcd that does not name owner_override would leave the launch pending until it expired, so the console asks
// for an upgrade instead.
func TestAnOlderLabdCannotTakeAnOverride(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	m.openSession(nil)
	m.heartbeatWith(shortOfMemory)
	for _, override := range []bool{false, true} {
		r := owner.post(terminal.PathLaunches, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout", "override": override})
		codes, overridable, message := blocked(t, r)
		if r.code() != protocol.CodeLaunchBlocked || overridable || !slices.Contains(codes, protocol.BlockLabdOutdated) ||
			!strings.Contains(message, "upgrade atcd on beta") {
			t.Errorf("override %v: %d %s", override, r.StatusCode, r.Body)
		}
	}
	if sessions, _ := e.st.ListSessions(e.ctx(), store.SessionFilter{Limit: 10}); len(sessions) != 0 {
		t.Errorf("a launch the machine cannot take was stored: %+v", sessions)
	}
}

// Resume here is the owner's launch from the browser too: the machine's safeties are checked first, and override
// goes over them.
func TestResumeHereGoesOverTheMachinesSafetiesWithOverride(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.reopen(protocol.FeatureHandles, protocol.FeatureLaunchOptions, protocol.FeatureOwnerOverride)
	m.project("demo")
	owner := e.owner()
	row := observedRow(5101, "/tmp/tmux-1000/default", "main:@1.%1")
	row.CWD = m.home + "/development/by-hand"
	observed := m.observe(row)
	if _, _, err := e.st.EndSession(e.ctx(), observed, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	m.heartbeatWith(shortOfMemory)
	path := strings.Replace(terminal.PathResumeHere, "{lane_id}", observed, 1)

	r := owner.post(path, map[string]any{"project": "demo"})
	if codes, overridable, _ := blocked(t, r); r.code() != protocol.CodeLaunchBlocked || !overridable || !slices.Equal(codes, []string{protocol.BlockMemoryLow}) {
		t.Fatalf("resume here on a machine short of memory = %d %s", r.StatusCode, r.Body)
	}
	r = owner.post(path, map[string]any{"project": "demo", "override": true})
	var made struct {
		LaneID string `json:"lane_id"`
	}
	r.json(t, &made)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("resume here with override = %d %s", r.StatusCode, r.Body)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(e.session(made.LaneID).LaunchSpec, &item); err != nil || !item.OwnerOverride {
		t.Errorf("the resume's launch item = %+v, %v", item, err)
	}
	if got := launchRequested(t, e, made.LaneID); len(got) != 1 || !got[0].Override {
		t.Errorf("launch_requested = %+v", got)
	}
}
