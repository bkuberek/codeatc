package coordinators_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// compactionRig is a project whose coordinator is live and idle in a pane of alpha, with a worker it launched.
type compactionRig struct {
	*rig
	alpha  *machine
	pane   *panes
	p      coordinators.ProjectView
	lead   store.Session
	worker store.Session
}

func newCompactionRig(t *testing.T, provider string, economy string) *compactionRig {
	t.Helper()
	r := newRig(t, coordinators.WithTick(time.Hour))
	eventually(t, "the initial module tick", func() bool { return coordinators.CommandReads(r.coord) > 0 })
	coordinators.StopSupervisor(r.coord)
	alpha := r.machine("alpha")
	pane := alpha.servePanes()
	p := r.project(map[string]any{"slug": "example", "name": "Example", "repositories": []map[string]any{{"repo_url": "https://github.com/example/repo"}}, "autonomy": "autonomous"})
	raw := json.RawMessage(economy)
	if _, err := r.st.UpdateProject(t.Context(), p.ID, store.ProjectUpdate{Economy: &raw}, "owner"); err != nil {
		t.Fatal(err)
	}
	coord, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID, Provider: provider, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{}`), RequestedBy: store.SystemActor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.SetCoordinatorLane(t.Context(), p.ID, coord.LaneID); err != nil {
		t.Fatal(err)
	}
	coord = r.started(protocol.LabLaunchReply{LaunchID: deref(coord.LaunchID), LaneID: coord.LaneID}, store.StateIdle, "")
	worker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: alpha.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker,
		CoordinatorLaneID: coord.LaneID, Spec: json.RawMessage(`{"prompt":"work"}`), RequestedBy: store.SessionActor(coord.LaneID),
	})
	if err != nil {
		t.Fatal(err)
	}
	worker = r.started(protocol.LabLaunchReply{LaunchID: deref(worker.LaunchID), LaneID: worker.LaneID}, store.StateWorking, "")
	return &compactionRig{rig: r, alpha: alpha, pane: pane, p: p, lead: coord, worker: worker}
}

// context records a usage snapshot of the coordinator with this much context.
func (c *compactionRig) context(t *testing.T, used int64) {
	t.Helper()
	c.clock.Advance(time.Second)
	window, pct := int64(1000000), float64(used)/10000
	if _, err := c.st.RecordSessionUsage(t.Context(), store.SessionUsage{
		LaneID: c.lead.LaneID, Generation: c.lead.Generation, TakenAt: c.clock.Now().UnixMilli(), Provider: c.lead.Provider,
		MachineID: c.alpha.id, Source: protocol.UsageSourceTranscript, ContextUsedTokens: &used, ContextWindowTokens: &window, ContextPct: &pct,
	}); err != nil {
		t.Fatal(err)
	}
}

// done has the worker report its task done.
func (c *compactionRig) done(t *testing.T) {
	t.Helper()
	c.clock.Advance(time.Second)
	if _, _, err := c.st.ReportProgress(t.Context(), c.worker.LaneID, store.Progress{Item: "E5", State: "done"}); err != nil {
		t.Fatal(err)
	}
}

// tick queues what is due and types what is queued.
func (c *compactionRig) tick(t *testing.T) {
	t.Helper()
	coordinators.QueueCompactions(t.Context(), c.coord)
	coordinators.TypeSelfCommands(t.Context(), c.coord)
}

// typed lists the commands typed at the coordinator's pane.
func (c *compactionRig) typed() []string {
	var out []string
	for _, in := range c.pane.typed() {
		if in.Command {
			out = append(out, in.Text)
		}
	}
	return out
}

func (c *compactionRig) queuedEvents(t *testing.T) []store.Event {
	t.Helper()
	evs, err := c.st.EventsOfType(t.Context(), store.EventCompactionQueued, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// An idle Claude Code coordinator at or above coordinator_compact_above_tokens is compacted, with the keep
// instructions, once a worker it launched reports done; not before, not below the threshold, and once per task
// boundary. The console records session.compaction_queued and session.command_sent as the system, and sends the
// coordinator no notice (coordinators.md, "Compaction").
func TestCoordinatorCompactsBetweenTasks(t *testing.T) {
	c := newCompactionRig(t, store.ProviderClaude, `{"coordinator_compact_above_tokens":150000}`)
	before := len(c.alpha.desiredMessages())
	c.context(t, 200000)
	c.tick(t)
	if got := c.typed(); len(got) != 0 {
		t.Fatalf("compacted with no task boundary: %q", got)
	}
	c.done(t)
	c.context(t, 149999)
	c.tick(t)
	if got := c.typed(); len(got) != 0 {
		t.Fatalf("compacted below the threshold: %q", got)
	}
	c.context(t, 150000)
	c.tick(t)
	want := "/compact " + coordinators.CompactInstructions
	if got := c.typed(); len(got) != 1 || got[0] != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
	evs := c.queuedEvents(t)
	var data map[string]any
	if len(evs) == 1 {
		_ = json.Unmarshal(evs[0].Data, &data)
	}
	if len(evs) != 1 || evs[0].SubjectID != c.lead.LaneID || evs[0].ActorKind != store.ActorSystem || data["trigger_lane_id"] != c.worker.LaneID ||
		data["trigger_reason"] != "done" || data["context_used_tokens"] != float64(150000) || data["threshold_tokens"] != float64(150000) {
		t.Fatalf("compaction events = %+v", evs)
	}
	sent, err := c.st.EventsOfType(t.Context(), protocol.EventSessionCommandSent, 0, 10)
	if err != nil || len(sent) != 1 || sent[0].ActorKind != store.ActorSystem || sent[0].SubjectID != c.lead.LaneID {
		t.Fatalf("command_sent = %+v, %v", sent, err)
	}
	// The same boundary does not compact it again, however large its context.
	c.context(t, 400000)
	c.tick(t)
	if got := c.typed(); len(got) != 1 {
		t.Fatalf("compacted twice for one task: %q", got)
	}
	// The worker's end is the next boundary.
	c.clock.Advance(time.Second)
	if _, _, err := c.st.EndSession(t.Context(), c.worker.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	c.tick(t)
	if got := c.typed(); len(got) != 2 || len(c.queuedEvents(t)) != 2 {
		t.Fatalf("not compacted after the worker ended: %q", got)
	}
	for _, m := range c.alpha.desiredMessages()[before:] {
		if m.LaneID == c.lead.LaneID {
			t.Fatalf("the coordinator was sent a notice: %q", m.Body)
		}
	}
}

// A Codex coordinator gets a plain /compact; with the threshold at 0, the default, no coordinator is compacted.
func TestCoordinatorCompactionByProviderAndSetting(t *testing.T) {
	codex := newCompactionRig(t, store.ProviderCodex, `{"coordinator_compact_above_tokens":150000}`)
	codex.context(t, 300000)
	codex.done(t)
	codex.tick(t)
	if got := codex.typed(); len(got) != 1 || got[0] != "/compact" {
		t.Fatalf("Codex typed %q, want a plain /compact", got)
	}

	off := newCompactionRig(t, store.ProviderClaude, `{}`)
	off.context(t, 900000)
	off.done(t)
	off.tick(t)
	if got := off.typed(); len(got) != 0 || len(off.queuedEvents(t)) != 0 {
		t.Fatalf("compacted with the setting off: %q", got)
	}
}

// The project's brief carries its reuse and compaction thresholds from projects.economy, and leaves both rules out
// while they are 0.
func TestProjectBriefReadsEconomyThresholds(t *testing.T) {
	c := newCompactionRig(t, store.ProviderClaude, `{"coordinator_compact_above_tokens":150000,"reuse_below_tokens":100000}`)
	var brief struct {
		Brief string `json:"brief"`
	}
	c.do(http.MethodGet, "/v1/projects/example/brief", nil).json(t, &brief)
	if !strings.Contains(brief.Brief, "its context is under 100000 tokens") || !strings.Contains(brief.Brief, "your context is at least 150000 tokens") {
		t.Fatalf("the brief lacks the thresholds:\n%s", brief.Brief)
	}
	raw := json.RawMessage(`{"coordinator_compact_above_tokens":null,"reuse_below_tokens":0}`)
	if _, err := c.st.UpdateProject(t.Context(), c.p.ID, store.ProjectUpdate{Economy: &raw}, "owner"); err != nil {
		t.Fatal(err)
	}
	c.do(http.MethodGet, "/v1/projects/example/brief", nil).json(t, &brief)
	if strings.Contains(brief.Brief, "under 100000 tokens") || strings.Contains(brief.Brief, "Between tasks the console compacts you") {
		t.Fatalf("the brief keeps a threshold that is off:\n%s", brief.Brief)
	}
}
