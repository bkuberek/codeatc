package discovery_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestManagedOwnerReplacementAndDaemonRestart(t *testing.T) {
	for _, restartBefore := range []bool{false, true} {
		name := "running"
		if restartBefore {
			name = "restarted"
		}
		t.Run(name, func(t *testing.T) {
			x := newRaceRig(t)
			first := rowsOf(t, x.run(0))
			if len(first) != 1 {
				t.Fatal(first)
			}
			before := first[0]
			old, _ := x.procs.Procs.Get(before.PID)
			// /clear changes the conversation generation while @lab_generation still names the launch.
			registryPath := filepath.Join(x.home, ".claude", "sessions", strconv.Itoa(old.PID)+".json")
			clearRaw, err := os.ReadFile(registryPath)
			if err != nil {
				t.Fatal(err)
			}
			var clearReg map[string]any
			if err = json.Unmarshal(clearRaw, &clearReg); err != nil {
				t.Fatal(err)
			}
			clearReg["sessionId"] = "11111111-2222-4333-8444-555555555554"
			clearRaw, err = json.Marshal(clearReg)
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, registryPath, string(clearRaw))
			before = rowsOf(t, x.run(31*time.Second))[0]
			if before.Generation != 2 {
				t.Fatalf("clear did not raise generation: %+v", before)
			}
			next := old
			next.PID = 208
			next.Start = old.Start.Add(time.Second)
			next.StartKey = proc.FormatLstart(next.Start)
			var table []proc.Proc
			for _, p := range x.procs.Procs.All() {
				if p.PID != old.PID {
					table = append(table, p)
				}
			}
			x.procs.Procs = proc.NewTable(append(table, next))
			oldPath := filepath.Join(x.home, ".claude", "sessions", strconv.Itoa(old.PID)+".json")
			data, err := os.ReadFile(oldPath)
			if err != nil {
				t.Fatal(err)
			}
			var reg map[string]any
			if err = json.Unmarshal(data, &reg); err != nil {
				t.Fatal(err)
			}
			reg["pid"], reg["procStart"] = next.PID, next.StartKey
			data, err = json.Marshal(reg)
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(x.home, ".claude", "sessions", "208.json"), string(data))
			if err = os.Remove(oldPath); err != nil {
				t.Fatal(err)
			}
			if restartBefore {
				x.engine.Flush()
				x.engine = engineOver(t, x.rig, x.procs, x.tmux, x.stateDir())
			}
			events := x.run(31 * time.Second)
			var replacement protocol.SessionRow
			for _, ev := range ofType(events, protocol.EventSessionUpdated) {
				row := rowOf(t, ev)
				if row.PID == next.PID {
					replacement = row
				}
			}
			if replacement.LaneID != before.LaneID || replacement.Generation != before.Generation || replacement.ProviderSessionID != before.ProviderSessionID || replacement.ReplacesProcess == nil || *replacement.ReplacesProcess != before.ProcessKey() {
				t.Fatalf("replacement did not preserve the managed owner: %+v", replacement)
			}
			for _, ev := range ofType(events, protocol.EventSessionEnded) {
				if ev.LaneID == before.LaneID {
					t.Fatal("replacement ended the lane")
				}
			}
			everyEventIsUploadable(t, events)
			// A second restart must keep the attestation, even if the console has not consumed it yet.
			after := x.restart(t)
			if len(after) != 1 || after[0].ProcessKey() != replacement.ProcessKey() || after[0].ReplacesProcess == nil || *after[0].ReplacesProcess != before.ProcessKey() {
				t.Fatalf("restart lost handoff: %+v", after)
			}
		})
	}
}

func TestManagedForkingLauncherHandsOffBeforeFirstDiscovery(t *testing.T) {
	x := newRaceRig(t)
	setWrapperExecutables(x)
	pane := x.panes[0]
	wrapper, _ := x.procs.Procs.Get(pane.PID)
	x.engine.NoteLaunch(discovery.Launch{LaunchID: managedLaunch, LaneID: managedLane, Generation: 1, Provider: protocol.ProviderClaude, PID: wrapper.PID, ProcessStartedAt: wrapper.StartedAt()})
	events := x.run(0)
	rows := rowsOf(t, events)
	if len(rows) != 1 || rows[0].PID != managedPID || rows[0].ReplacesProcess == nil || rows[0].ReplacesProcess.PID != wrapper.PID || rows[0].LaneID != managedLane {
		t.Fatalf("forking wrapper not replaced: %+v", rows)
	}
	everyEventIsUploadable(t, events)
}

func TestManagedOwnerKeepsProcessKeyAcrossExecAndRediscovery(t *testing.T) {
	x := newRaceRig(t)
	before := rowsOf(t, x.run(0))[0]
	// exec changes the program image, not the PID or kernel process start time.
	var table []proc.Proc
	for _, p := range x.procs.Procs.All() {
		if p.PID == before.PID {
			p.Exe = "/home/user/bin/claude"
		}
		table = append(table, p)
	}
	x.procs.Procs = proc.NewTable(table)
	after := x.restart(t)
	if len(after) != 1 || after[0].LaneID != before.LaneID || after[0].ProcessKey() != before.ProcessKey() || after[0].ReplacesProcess != nil {
		t.Fatalf("exec/restart changed owner: %+v", after)
	}
}

func TestManagedCodexForkingWrapperIsNotAnotherSession(t *testing.T) {
	for _, macOS := range []bool{false, true} {
		name := "native"
		if macOS {
			name = "macos-shaped"
		}
		t.Run(name, func(t *testing.T) { managedCodexForkingWrapper(t, macOS) })
	}
}

func managedCodexForkingWrapper(t *testing.T, macOS bool) {
	r := newRig(t, caseNamed(t, "codex/0.172.0/linux/managed-starting-race"))
	wrapper, _ := r.procs.Procs.Get(100)
	wrapper.Exe = "/opt/launcher/node"
	child := wrapper
	child.Exe = "/opt/native/codex"
	child.PID = 200
	child.PPID = wrapper.PID
	child.Start = wrapper.Start.Add(time.Second)
	child.StartKey = proc.FormatLstart(child.Start)
	if macOS {
		// ps comm= is a relative argv[0], while lsof supplies both executable paths.
		r.procs.ExeOf = map[int]string{wrapper.PID: wrapper.Exe, child.PID: child.Exe}
		wrapper.Exe, child.Exe = "", ""
	}
	r.procs.Procs = proc.NewTable([]proc.Proc{wrapper, child})
	r.procs.FlagsOf[200] = []string{"--no-daemon"}
	r.procs.Held[200] = r.procs.Held[100]
	delete(r.procs.Held, 100)
	for socket, panes := range r.tmux {
		panes[0].Launch = managedLaunch
		panes[0].Generation = "1"
		r.tmux[socket] = panes
	}
	r.engine.NoteLaunch(discovery.Launch{LaunchID: managedLaunch, LaneID: managedLane, Generation: 1, Provider: protocol.ProviderCodex, PID: 100, ProcessStartedAt: wrapper.StartedAt()})
	events := r.engine.Step(t.Context())
	rows := rowsOf(t, events)
	if len(rows) != 1 || rows[0].PID != 200 || rows[0].LaneID != managedLane || rows[0].ReplacesProcess == nil || rows[0].ReplacesProcess.PID != 100 {
		t.Fatalf("Codex wrapper split the launch: %+v", rows)
	}
	everyEventIsUploadable(t, events)
}

func TestManagedCodexLockLossDoesNotMakeItsOwnerAWrapper(t *testing.T) {
	r := newRig(t, caseNamed(t, "codex/0.172.0/linux/managed-starting-race"))
	for socket, panes := range r.tmux {
		panes[0].Launch = managedLaunch
		panes[0].Generation = "1"
		r.tmux[socket] = panes
	}
	before := rowsOf(t, r.engine.Step(t.Context()))[0]
	parent, _ := r.procs.Procs.Get(100)
	child := parent
	child.PID = 200
	child.PPID = 100
	child.Start = child.Start.Add(time.Second)
	child.StartKey = proc.FormatLstart(child.Start)
	r.procs.Procs = proc.NewTable([]proc.Proc{parent, child})
	r.procs.FlagsOf[200] = []string{"--no-daemon"}
	var oldPath string
	for _, p := range r.procs.Held[100] {
		oldPath = p
	}
	// The new child owns its own rollout; the parent's lock read disappears for a cycle.
	const id = "11111111-2222-4333-8444-555555555555"
	text := caseNamed(t, "codex/0.172.0/linux/managed-starting-race").read(t, "rollout.jsonl")
	_, started := rolloutMeta(t, text)
	text = strings.ReplaceAll(text, before.ProviderSessionID, id)
	mustWrite(t, filepath.Join(r.home, ".codex", "sessions", started.Format("2006/01/02"), "rollout-"+started.Format("2006-01-02T15-04-05")+"-"+id+".jsonl"), text)
	delete(r.procs.Held, 100)
	r.procs.Held[200] = []string{filepath.Join(filepath.Dir(oldPath), id+".lock")}
	events := r.step(31 * time.Second)
	for _, ev := range ofType(events, protocol.EventSessionEnded) {
		if ev.LaneID == before.LaneID {
			t.Fatal("a lost lock made a live owner into a wrapper")
		}
	}
	for _, row := range r.engine.Snapshot().Rows {
		if row.PID == 100 && (row.LaneID != before.LaneID || row.State != protocol.StateWorking) {
			t.Fatalf("parent lost its lane: %+v", row)
		}
		if row.PID == 200 && (row.Kind != protocol.KindObserved || row.LaneID != "" || row.TmuxTarget != "") {
			t.Fatalf("child inherited the managed pane: %+v", row)
		}
	}
}

func TestStartupLaunchNoteRepairsAnOlderWrapperCache(t *testing.T) {
	x := newRaceRig(t)
	setWrapperExecutables(x)
	before := rowsOf(t, x.run(0))[0]
	x.engine.Flush()
	path := filepath.Join(x.stateDir(), "lanes.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cache struct {
		Version int              `json:"version"`
		Lanes   []map[string]any `json:"lanes"`
	}
	if err = json.Unmarshal(data, &cache); err != nil {
		t.Fatal(err)
	}
	// Older caches know the native conversation but have no pane metadata or persisted managed lane.
	for _, entry := range cache.Lanes {
		delete(entry, "launch_id")
		delete(entry, "pane_socket")
		delete(entry, "pane_target")
		delete(entry, "pane_generation")
		delete(entry, "lane_id")
		delete(entry, "bound_owner")
		entry["generation"] = 2
	}
	data, err = json.Marshal(cache)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, string(data))
	wrapper, _ := x.procs.Procs.Get(x.panes[0].PID)
	x.engine = engineOver(t, x.rig, x.procs, x.tmux, x.stateDir())
	x.engine.NoteLaunch(discovery.Launch{LaunchID: managedLaunch, LaneID: managedLane, Generation: 1, Provider: protocol.ProviderClaude, PID: wrapper.PID, ProcessStartedAt: wrapper.StartedAt()})
	rows := rowsOf(t, x.run(31*time.Second))
	if len(rows) != 1 || rows[0].ReplacesProcess == nil || rows[0].ReplacesProcess.PID != wrapper.PID || rows[0].Generation != 2 || rows[0].ProviderSessionID != before.ProviderSessionID {
		t.Fatalf("old cache repair lost native identity: %+v", rows)
	}
}

// Regression probe: a tool shell separates an unbound worker from its nested
// Codex. A child lock must never turn the managed worker into a launch wrapper.
func TestCodexLaneSplitProbeUnboundWorkerWithNestedBoundChild(t *testing.T) {
	r := newRig(t, caseNamed(t, "codex/0.172.0/linux/managed-starting-race"))
	parent, _ := r.procs.Procs.Get(100)
	shell := parent
	shell.PID, shell.PPID, shell.Comm, shell.Exe = 150, 100, "bash", "/bin/bash"
	child := parent
	child.PID, child.PPID = 200, 150
	child.Start = parent.Start.Add(time.Second)
	child.StartKey = proc.FormatLstart(child.Start)
	r.procs.Procs = proc.NewTable([]proc.Proc{parent, shell, child})
	r.procs.FlagsOf[200] = []string{"--no-daemon"}
	r.procs.Held[200] = r.procs.Held[100]
	delete(r.procs.Held, 100)
	for socket, panes := range r.tmux {
		panes[0].Launch, panes[0].Generation = managedLaunch, "1"
		r.tmux[socket] = panes
	}
	r.engine.NoteLaunch(discovery.Launch{LaunchID: managedLaunch, LaneID: managedLane, Generation: 1, Provider: protocol.ProviderCodex, PID: 100, ProcessStartedAt: parent.StartedAt()})
	rows := rowsOf(t, r.engine.Step(t.Context()))
	var sawParent, sawChild bool
	for _, row := range rows {
		if row.PID == 100 {
			sawParent = true
			if row.LaneID != managedLane || row.ReplacesProcess != nil {
				t.Fatalf("parent lost lane: %+v", row)
			}
		}
		if row.PID == 200 {
			sawChild = true
			if row.Kind != protocol.KindObserved || row.LaneID == managedLane || row.ReplacesProcess != nil || row.TmuxTarget != "" {
				t.Fatalf("nested child stole lane: %+v", row)
			}
		}
	}
	if !sawParent || !sawChild {
		t.Fatalf("missing worker or child: %+v", rows)
	}
}

// A tool shell can exec away and leave this exact direct-child topology.
func TestCodexLaneSplitProbeDirectChildWithSameExecutable(t *testing.T) {
	for _, mode := range []string{"same-executable", "versioned", "macos-versioned"} {
		t.Run(mode, func(t *testing.T) { codexDirectChildKeepsItsOwnLane(t, mode) })
	}
}

func codexDirectChildKeepsItsOwnLane(t *testing.T, mode string) {
	r := newRig(t, caseNamed(t, "codex/0.172.0/linux/managed-starting-race"))
	parent, _ := r.procs.Procs.Get(100)
	parent.Exe = "/opt/codex/bin/codex"
	child := parent
	child.PID, child.PPID = 200, 100
	child.Start = parent.Start.Add(time.Second)
	child.StartKey = proc.FormatLstart(child.Start)
	if mode != "same-executable" {
		parent.Exe, child.Exe = "/opt/codex/0.179/bin/codex", "/opt/codex/0.180/bin/codex"
	}
	if mode == "macos-versioned" {
		r.procs.ExeOf = map[int]string{parent.PID: parent.Exe, child.PID: child.Exe}
		parent.Exe, child.Exe = "", ""
	}
	r.procs.Procs = proc.NewTable([]proc.Proc{parent, child})
	r.procs.FlagsOf[200] = []string{"--no-daemon"}
	r.procs.Held[200] = r.procs.Held[100]
	delete(r.procs.Held, 100)
	for socket, panes := range r.tmux {
		panes[0].Launch, panes[0].Generation = managedLaunch, "1"
		r.tmux[socket] = panes
	}
	r.engine.NoteLaunch(discovery.Launch{LaunchID: managedLaunch, LaneID: managedLane, Generation: 1, Provider: protocol.ProviderCodex, PID: 100, ProcessStartedAt: parent.StartedAt()})
	rows := rowsOf(t, r.engine.Step(t.Context()))
	var sawParent, sawChild bool
	for _, row := range rows {
		if row.PID == 100 {
			sawParent = true
			if row.LaneID != managedLane || row.ReplacesProcess != nil {
				t.Fatalf("parent lost lane: %+v", row)
			}
		}
		if row.PID == 200 {
			sawChild = true
			if row.Kind != protocol.KindObserved || row.LaneID == managedLane || row.ReplacesProcess != nil || row.TmuxTarget != "" {
				t.Fatalf("nested child stole lane: %+v", row)
			}
		}
	}
	if !sawParent || !sawChild {
		t.Fatalf("missing worker or child: %+v", rows)
	}
}

func TestNonCodexLauncherHandsOffBeforeChildBinds(t *testing.T) {
	r := newRig(t, caseNamed(t, "codex/0.172.0/linux/managed-starting-race"))
	wrapper, _ := r.procs.Procs.Get(100)
	child := wrapper
	child.Exe = "/opt/native/codex"
	child.PID, child.PPID = 200, 100
	child.Start = wrapper.Start.Add(time.Second)
	child.StartKey = proc.FormatLstart(child.Start)
	wrapper.Comm, wrapper.Exe = "node", ""
	r.procs.ExeOf = map[int]string{wrapper.PID: "/usr/bin/node", child.PID: child.Exe}
	child.Exe = ""
	r.procs.Procs = proc.NewTable([]proc.Proc{wrapper, child})
	delete(r.procs.Held, 100)
	r.procs.FlagsOf[200] = []string{"--no-daemon"}
	for socket, panes := range r.tmux {
		panes[0].Launch, panes[0].Generation = managedLaunch, "1"
		r.tmux[socket] = panes
	}
	r.engine.NoteLaunch(discovery.Launch{LaunchID: managedLaunch, LaneID: managedLane, Generation: 1, Provider: protocol.ProviderCodex, PID: 100, ProcessStartedAt: wrapper.StartedAt()})
	rows := rowsOf(t, r.engine.Step(t.Context()))
	if len(rows) != 1 || rows[0].PID != 200 || rows[0].ProviderSessionID != "" || rows[0].ReplacesProcess == nil || rows[0].ReplacesProcess.PID != 100 {
		t.Fatalf("unbound direct child: %+v", rows)
	}
}

func setWrapperExecutables(x *raceRig) {
	all := x.procs.Procs.All()
	for i := range all {
		if all[i].PID == managedPID {
			all[i].Exe = "/opt/native/claude"
		} else {
			all[i].Exe = "/bin/bash"
		}
	}
	x.procs.Procs = proc.NewTable(all)
}
