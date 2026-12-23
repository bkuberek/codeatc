package discovery_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// workingRig lays out claudeWorking as a session whose turn runs. The capture's Bash command went to the background
// and the turn ended before the registry said shell, which is idle at its prompt (session-discovery.md, "Claude Code
// derivation"), so the registry says busy here.
func workingRig(t testing.TB) *rig {
	t.Helper()
	r := newRig(t, caseNamed(t, claudeWorking))
	path := filepath.Join(r.home, ".claude", "sessions", "207.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	reg["status"] = "busy"
	if raw, err = json.Marshal(reg); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, string(raw))
	return r
}

// caseNamed returns a fixture case by its path under testdata/fixtures.
func caseNamed(t testing.TB, name string) fixtureCase {
	t.Helper()
	for _, c := range listCases(t) {
		if c.name == name {
			return c
		}
	}
	t.Fatalf("no fixture case %s", name)
	return fixtureCase{}
}

const (
	claudeIdle     = "claude/2.1.332/darwin/idle"
	claudeWorking  = "claude/2.1.332/darwin/working-tool"
	claudeUnknown  = "claude/2.1.332/darwin/unknown-status"
	claudeManaged  = "claude/2.1.332/darwin/managed"
	codexIdle      = "codex/0.177.3/darwin/no-daemon-idle"
	codexSubagent  = "codex/0.177.3/darwin/subagent-thread"
	codexDormant   = "codex/0.177.3/darwin/dormant-daemon-thread"
	claudeNoReg    = "claude/2.1.332/darwin/no-registry"
	claudeDriftCas = "claude/2.1.332/darwin/format-drift"
)

// ofType returns the events of one type.
func ofType(events []protocol.Event, eventType string) []protocol.Event {
	var out []protocol.Event
	for _, ev := range events {
		if ev.Type == eventType {
			out = append(out, ev)
		}
	}
	return out
}

func rowOf(t testing.TB, ev protocol.Event) protocol.SessionRow {
	t.Helper()
	var row protocol.SessionRow
	if err := json.Unmarshal(ev.Data, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func decode[T any](t testing.TB, ev protocol.Event) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(ev.Data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// everyEventIsUploadable checks what the console will check: the envelope and the payload of each event,
// once the journal has given it a seq and an ID.
func everyEventIsUploadable(t testing.TB, events []protocol.Event) {
	t.Helper()
	for i, ev := range events {
		ev.Seq, ev.ID = int64(i+1), protocol.NewULID()
		if err := ev.ValidateUpload(); err != nil {
			t.Errorf("event %d (%s) would be rejected: %v", i, ev.Type, err)
		}
	}
}

func TestEveryEventOfEveryCaseIsAccepted(t *testing.T) {
	for _, c := range listCases(t) {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, c)
			var all []protocol.Event
			for _, d := range []time.Duration{0, 31 * time.Second, 40 * time.Second} {
				all = append(all, r.step(d)...)
			}
			everyEventIsUploadable(t, all)
		})
	}
}

func TestFirstCycleReportsRowThenFactsOnceTheLaneIsKnown(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	first := r.step(0)
	if len(first) != 1 || first[0].Type != protocol.EventSessionUpdated || first[0].LaneID != "" || first[0].Generation != 0 {
		t.Fatalf("the first cycle reports one row with no lane: %+v", first)
	}
	if row := rowOf(t, first[0]); row.LaneID != "" || row.Kind != protocol.KindObserved || row.State != protocol.StateIdle || row.Generation != 1 {
		t.Errorf("row = %+v", row)
	}
	// The lane the console assigned is not reported before RowMinGap, and no fact goes before the row that
	// tells the console its lane is known.
	if again := r.step(0); len(again) != 0 {
		t.Errorf("a cycle in the same second emitted %v", types(again))
	}
	second := r.step(2 * time.Second)
	if len(second) != 3 || second[0].Type != protocol.EventSessionUpdated || second[1].Type != protocol.EventSessionProviderSessionBound || second[2].Type != protocol.EventUsageSession {
		t.Fatalf("after the assignment: the row with the lane, then the facts: %+v", types(second))
	}
	lane := laneOf(207)
	for _, ev := range second {
		if string(ev.LaneID) != lane || ev.Generation != 1 {
			t.Errorf("%s: lane %q generation %d, want %s and 1", ev.Type, ev.LaneID, ev.Generation, lane)
		}
	}
	if bound := second[1].OccurredAt; bound >= second[0].OccurredAt {
		t.Errorf("a held fact keeps the time it happened: %d, row at %d", bound, second[0].OccurredAt)
	}
	everyEventIsUploadable(t, append(first, second...))
}

func types(events []protocol.Event) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = ev.Type
	}
	return out
}

func TestSessionEndsWhenItsProcessKeyDisappears(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	r.step(0)
	r.step(2 * time.Second)
	if snap := r.engine.Snapshot(); len(snap.Rows) != 1 || snap.SessionsRunning != 1 || len(snap.Summary) != 1 || snap.Summary[0].InputTokens != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}

	r.procs.Procs = proc.NewTable(nil)
	if quiet := r.step(500 * time.Millisecond); len(quiet) != 0 {
		t.Fatalf("the process table is read every 3 seconds: %+v", types(quiet))
	}
	ended := r.step(2 * time.Second)
	if len(ended) != 1 || ended[0].Type != protocol.EventSessionEnded {
		t.Fatalf("events = %v", types(ended))
	}
	got := decode[protocol.SessionEnded](t, ended[0])
	if got.State != protocol.StateEnded || got.EndReason != protocol.EndProcessGone || got.StateReason != "process_exited" || got.StateSource != protocol.SourceProcess ||
		string(got.LaneID) != laneOf(207) || got.PID != 207 {
		t.Errorf("ended = %+v", got)
	}
	everyEventIsUploadable(t, ended)
	snap := r.engine.Snapshot()
	if len(snap.Rows) != 0 || len(snap.Ended) != 1 || snap.SessionsRunning != 0 || snap.Ended[0].State != protocol.StateEnded {
		t.Errorf("ended sessions stay in memory for the live summary: %+v", snap)
	}
	// 24 hours later they are forgotten.
	r.step(24*time.Hour + time.Minute)
	if snap := r.engine.Snapshot(); len(snap.Ended) != 0 {
		t.Errorf("ended sessions are kept for 24 hours: %+v", snap.Ended)
	}
}

// failingProcs fails the process table on demand.
type failingProcs struct {
	*proc.Static
	fail bool
}

func (f *failingProcs) Table(ctx context.Context) (*proc.Table, error) {
	if f.fail {
		return nil, errors.New("ps did not answer")
	}
	return f.Static.Table(ctx)
}

func TestFailedProcessScanEndsNothing(t *testing.T) {
	c := caseNamed(t, claudeIdle)
	r := newRig(t, c)
	failing := &failingProcs{Static: r.procs}
	engine, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: filepath.Join(r.home, "state2"), UID: 1000, SelfPID: 999999, Procs: failing, Tmux: r.tmux, FS: r.fs,
		Clock: func() time.Time { return r.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	step := func(d time.Duration) []protocol.Event {
		r.now = r.now.Add(d)
		return engine.Step(context.Background())
	}
	if first := step(0); len(first) == 0 {
		t.Fatal("no session found")
	}
	failing.fail = true
	if events := step(4 * time.Second); len(ended(events)) != 0 {
		t.Errorf("a ps that failed must not end a session: %v", types(events))
	}
	failing.fail = false
	r.procs.Procs = proc.NewTable(nil)
	if events := step(4 * time.Second); len(ended(events)) != 1 {
		t.Errorf("a ps that answered an empty table must: %v", types(events))
	}
}

func ended(events []protocol.Event) []protocol.Event {
	return ofType(events, protocol.EventSessionEnded)
}

func TestClearStartsTheNextGeneration(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	r.step(0)
	r.step(2 * time.Second)

	// More output is written to the old transcript, then /clear keeps the process and the registry file and
	// writes a new sessionId into it.
	regPath := filepath.Join(r.home, ".claude", "sessions", "207.json")
	data, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatal(err)
	}
	oldID := reg["sessionId"].(string)
	cwd := reg["cwd"].(string)
	project := filepath.Join(r.home, ".claude", "projects", claude.EncodeProjectDir(cwd))
	assistant := func(id string, in, out int, at time.Time) string {
		return `{"type":"assistant","timestamp":"` + at.Format(time.RFC3339Nano) + `","message":{"id":"` + id + `","model":"claude-opus-5-5","stop_reason":"end_turn","usage":{"input_tokens":` +
			strconv.Itoa(in) + `,"output_tokens":` + strconv.Itoa(out) + `}}}` + "\n"
	}
	old, err := os.OpenFile(filepath.Join(project, oldID+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.WriteString(assistant("msg_late", 1, 10, r.now)); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	newID := "11111111-2222-4333-8444-555555555555"
	reg["sessionId"] = newID
	reg["status"] = "busy"
	reg["updatedAt"] = r.now.UnixMilli()
	reg["statusUpdatedAt"] = r.now.UnixMilli()
	out, _ := json.Marshal(reg)
	if err := os.WriteFile(regPath, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, newID+".jsonl"), []byte(assistant("msg_new", 3, 5, r.now.Add(time.Second))), 0o600); err != nil {
		t.Fatal(err)
	}

	events := r.step(6 * time.Second)
	rows := ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 {
		t.Fatalf("events = %v", types(events))
	}
	if row := rowOf(t, rows[0]); row.Generation != 2 || row.ProviderSessionID != newID || row.State != protocol.StateWorking || string(row.LaneID) != laneOf(207) {
		t.Errorf("row = %+v", row)
	}
	usage := ofType(events, protocol.EventUsageSession)
	if len(usage) != 2 || usage[0].Generation != 1 || decode[protocol.UsageSession](t, usage[0]).OutputTokens != 150 || usage[1].Generation != 2 {
		t.Fatalf("the generation that ended reports its final usage, counted to the end, and the next one its first: %+v", types(events))
	}
	bound := ofType(events, protocol.EventSessionProviderSessionBound)
	if len(bound) != 1 || bound[0].Generation != 2 {
		t.Fatalf("bound = %+v", bound)
	}
	if b := decode[protocol.ProviderSessionBound](t, bound[0]); b.ProviderSessionID != newID || b.Method != protocol.BindRegistry || b.Generation != 2 {
		t.Errorf("bound = %+v", b)
	}
	if usage[0].OccurredAt > bound[0].OccurredAt || events[0].Type != protocol.EventSessionUpdated {
		t.Errorf("order = %v", types(events))
	}
	everyEventIsUploadable(t, events)

	// The new generation counts on its own counters.
	if u := decode[protocol.UsageSession](t, usage[1]); u.OutputTokens != 5 || u.InputTokens != 3 {
		t.Errorf("usage of generation 2: %+v", u)
	}
}

func TestLanesSurviveARestart(t *testing.T) {
	c := caseNamed(t, claudeIdle)
	r := newRig(t, c)
	r.step(0)
	r.step(2 * time.Second)
	r.engine.Flush()
	if _, err := os.Stat(filepath.Join(r.home, ".local", "state", "atcd", "lanes.json")); err != nil {
		t.Fatalf("lanes.json: %v", err)
	}
	info, err := os.Stat(filepath.Join(r.home, ".local", "state", "atcd", "lanes.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("lanes.json mode = %v, %v", info.Mode(), err)
	}

	again, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: filepath.Join(r.home, ".local", "state", "atcd"), UID: 1000, SelfPID: 999999,
		Procs: r.procs, Tmux: r.tmux, FS: r.fs, Clock: func() time.Time { return r.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(10 * time.Second)
	events := again.Step(context.Background())
	if rows := ofType(events, protocol.EventSessionUpdated); len(rows) != 1 || string(rows[0].LaneID) != laneOf(207) || rowOf(t, rows[0]).Generation != 1 {
		t.Fatalf("a restarted atcd reuses the lane at once: %+v", events)
	}
	if bound := ofType(events, protocol.EventSessionProviderSessionBound); len(bound) != 0 {
		t.Errorf("a binding already reported is not reported again: %+v", bound)
	}
}

func TestClearWhileLabdWasDownStartsAGeneration(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	r.step(0)
	r.step(2 * time.Second)
	r.engine.Flush()

	regPath := filepath.Join(r.home, ".claude", "sessions", "207.json")
	data, _ := os.ReadFile(regPath)
	changed := strings.Replace(string(data), "827c4ad6-ce54-4ea7-8d91-7715231a0439", "99999999-2222-4333-8444-555555555555", 1)
	if changed == string(data) {
		t.Fatal("the registry holds no session ID to change")
	}
	if err := os.WriteFile(regPath, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: filepath.Join(r.home, ".local", "state", "atcd"), UID: 1000, SelfPID: 999999,
		Procs: r.procs, Tmux: r.tmux, FS: r.fs, Clock: func() time.Time { return r.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(10 * time.Second)
	events := again.Step(context.Background())
	rows := ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 || rowOf(t, rows[0]).Generation != 2 {
		t.Fatalf("the session ID differs from the one lanes.json remembers: generation 2, got %+v", events)
	}
	if bound := ofType(events, protocol.EventSessionProviderSessionBound); len(bound) != 1 || bound[0].Generation != 2 {
		t.Errorf("bound = %+v", bound)
	}
}

func TestKeyFilesAreNeverOpenedNorStatted(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	keyFile := filepath.Join(r.home, ".claude", "sessions", "207.deadbeef.key")
	if err := os.WriteFile(keyFile, []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	opened := map[string]bool{}
	r.fs.onAccess = func(path string) { opened[path] = true }
	for range 3 {
		r.step(4 * time.Second)
	}
	for path := range opened {
		if strings.HasSuffix(path, ".key") {
			t.Errorf("discovery touched %s", path)
		}
	}
	if len(opened) == 0 {
		t.Error("the access hook saw nothing")
	}
}

func TestRegistryWithUnreadableFieldsIsCountedAsReject(t *testing.T) {
	r := newRig(t, caseNamed(t, "claude/2.1.332/darwin/registry-invalid"))
	r.step(0)
	if got := r.engine.ParseRejects()["registry"]["bad_type"]; got != 1 {
		t.Errorf("rejects = %v", r.engine.ParseRejects())
	}
	if n := r.engine.Snapshot().ParseRejects1h; n != 1 {
		t.Errorf("parse_rejects_1h = %d", n)
	}
	// The same file read again is not counted again.
	r.step(5 * time.Second)
	if got := r.engine.ParseRejects()["registry"]["bad_type"]; got != 1 {
		t.Errorf("a file that did not change is not read again: %v", r.engine.ParseRejects())
	}
}

func TestFormatDriftIsVisibleAsCountersAndWarning(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeDriftCas))
	events := r.step(0)
	row := rowOf(t, events[0])
	if len(row.Warnings) != 1 || row.Warnings[0] != "format_drift" || row.State != protocol.StateIdle {
		t.Errorf("a drifting transcript keeps the registry's state and warns: %+v", row)
	}
	if r.engine.ParseRejects()["transcript"]["bad_type"] < 4 {
		t.Errorf("rejects = %v", r.engine.ParseRejects())
	}
}

func TestTranscriptTailDecidesWhenTheStatusIsUnknown(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeUnknown))
	first := rowOf(t, r.step(0)[0])
	if first.State != protocol.StateIdle || first.StateSource != protocol.SourceTranscript || len(first.Warnings) != 1 || first.Warnings[0] != "unknown_status" {
		t.Fatalf("row = %+v", first)
	}
	// A user line newer than the last assistant line means a turn started.
	project := filepath.Join(r.home, ".claude", "projects", "-home-user-p4a1f2b-p33c9ef")
	files, _ := filepath.Glob(filepath.Join(project, "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("transcripts = %v", files)
	}
	f, err := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	user := `{"type":"user","timestamp":"` + r.now.Add(8*time.Second).Format(time.RFC3339Nano) + `","message":{"content":"x"}}` + "\n"
	if _, err := f.WriteString(user); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	events := r.step(10 * time.Second)
	rows := ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 {
		t.Fatalf("events = %v", types(events))
	}
	row := rowOf(t, rows[0])
	if row.State != protocol.StateWorking || row.StateReason != "turn_started" || row.LastActivityAt <= first.LastActivityAt {
		t.Errorf("row = %+v", row)
	}
}

func TestRowReportsAreRateLimited(t *testing.T) {
	r := workingRig(t)
	r.step(0)
	pid := 207
	// The session is working; its process and children burn CPU, which is activity with no file change.
	var cpu time.Duration
	activity := func() int64 { return r.engine.Snapshot().Rows[0].LastActivityAt }
	base := activity()
	var rows int
	for i := range 20 {
		cpu += 3 * time.Second
		r.procs.CPUOf = map[int]time.Duration{pid: cpu}
		events := r.step(3 * time.Second) // each step reads the process table and the CPU time
		rows += len(ofType(events, protocol.EventSessionUpdated))
		if i == 0 && activity() != base {
			t.Fatal("the first reading only sets the baseline")
		}
	}
	if activity() <= base {
		t.Error("CPU use must advance last_activity_at")
	}
	// 20 steps of 3 seconds: a change of last_activity_at alone is reported at most every 30 seconds.
	if rows > 3 {
		t.Errorf("%d rows in 60 seconds for an activity change alone, want at most 3", rows)
	}
	if rows == 0 {
		t.Error("the activity was never reported")
	}
}

func TestIdleCPUDoesNotAdvanceActivity(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeWorking))
	r.procs.CPUOf = map[int]time.Duration{207: time.Second}
	r.step(0)
	base := r.engine.Snapshot().Rows[0].LastActivityAt
	for i := range 5 {
		r.procs.CPUOf = map[int]time.Duration{207: time.Second + time.Duration(i)*100*time.Millisecond}
		r.step(3 * time.Second)
	}
	if got := r.engine.Snapshot().Rows[0].LastActivityAt; got != base {
		t.Errorf("under 2 seconds of CPU is not activity: %d -> %d", base, got)
	}
}

func TestManagedLaunchBindsByFlagBeforeTheRegistryExists(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeNoReg))
	r.engine.NoteLaunch(discovery.Launch{Provider: protocol.ProviderClaude, PID: 207, ProcessStartedAt: time.Date(2025, 11, 8, 16, 45, 33, 0, time.UTC).UnixMilli(),
		ProviderSessionID: "cafebabe-2222-4333-8444-555555555555"})
	r.step(0)
	r.step(2 * time.Second)
	events := r.step(2 * time.Second)
	_ = events
	snap := r.engine.Snapshot()
	if len(snap.Rows) != 1 || snap.Rows[0].ProviderSessionID != "cafebabe-2222-4333-8444-555555555555" || snap.Rows[0].State != protocol.StateStarting {
		t.Fatalf("rows = %+v", snap.Rows)
	}
	again := newRig(t, caseNamed(t, claudeNoReg))
	again.engine.NoteLaunch(discovery.Launch{Provider: protocol.ProviderClaude, PID: 207, ProcessStartedAt: time.Date(2025, 11, 8, 16, 45, 33, 0, time.UTC).UnixMilli(),
		ProviderSessionID: "cafebabe-2222-4333-8444-555555555555"})
	again.step(0)
	bound := ofType(again.step(2*time.Second), protocol.EventSessionProviderSessionBound)
	if len(bound) != 1 || decode[protocol.ProviderSessionBound](t, bound[0]).Method != protocol.BindFlag {
		t.Errorf("bound = %+v", bound)
	}
}

func TestManagedSessionKeepsItsLaneAndCanBeOrphaned(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeManaged))
	events := r.step(0)
	rows := ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 || string(rows[0].LaneID) != "01JF2AAAAAAAAAAAAAAAAAAAAA" {
		t.Fatalf("events = %v", types(events))
	}
	row := rowOf(t, rows[0])
	if row.Kind != protocol.KindManaged || !row.TmuxConsole || row.LaunchID != "01JF2BBBBBBBBBBBBBBBBBBBBB" || row.TmuxTarget != "lab-01jf2aaaaaaaaaaaaaaaaaaaaa:@8.%8" {
		t.Errorf("row = %+v", row)
	}
	r.engine.SetOrphans([]string{"01JF2AAAAAAAAAAAAAAAAAAAAA"})
	rows = ofType(r.step(2*time.Second), protocol.EventSessionUpdated)
	if len(rows) != 1 || len(rowOf(t, rows[0]).Warnings) != 1 || rowOf(t, rows[0]).Warnings[0] != "orphan_lane" {
		t.Errorf("a lane the console does not know carries orphan_lane: %+v", rows)
	}
}

func TestProjectResolverFillsTheRow(t *testing.T) {
	c := caseNamed(t, claudeIdle)
	r := newRig(t, c)
	project := protocol.NewULID()
	engine, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: filepath.Join(r.home, "s"), UID: 1000, SelfPID: 999999, Procs: r.procs, Tmux: r.tmux, FS: r.fs,
		Clock: func() time.Time { return r.now },
		Project: func(cwd string) string {
			if cwd == "/home/user/p4a1f2b/p33c9ef" {
				return project
			}
			return "not-a-ulid"
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	events := engine.Step(context.Background())
	if row := rowOf(t, events[0]); row.ProjectID != project {
		t.Errorf("project = %q, want %q", row.ProjectID, project)
	}
}

func TestARowIsReportedAgainWhenItsProjectChanges(t *testing.T) {
	// atcd starts discovery before the first desired state brings the registry, and the registry changes later:
	// the project of a working directory is resolved on every cycle, and a change of it is a change of the row.
	r := newRig(t, caseNamed(t, claudeIdle))
	var project string
	engine, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: filepath.Join(r.home, "s"), UID: 1000, SelfPID: 999999, Procs: r.procs, Tmux: r.tmux, FS: r.fs,
		Clock:   func() time.Time { return r.now },
		Project: func(string) string { return project },
	})
	if err != nil {
		t.Fatal(err)
	}
	step := func() []protocol.Event {
		r.now = r.now.Add(10 * time.Second)
		return ofType(engine.Step(context.Background()), protocol.EventSessionUpdated)
	}
	if rows := ofType(engine.Step(context.Background()), protocol.EventSessionUpdated); len(rows) != 1 || rowOf(t, rows[0]).ProjectID != "" {
		t.Fatalf("the first row = %+v, want one with no project", rows)
	}
	if rows := step(); len(rows) != 0 {
		t.Fatalf("a cycle that changes nothing reported %d rows", len(rows))
	}
	first, second := protocol.NewULID(), protocol.NewULID()
	for _, want := range []string{first, second, ""} {
		project = want
		rows := step()
		if len(rows) != 1 || rowOf(t, rows[0]).ProjectID != want {
			t.Fatalf("after the project became %q the rows are %+v", want, rows)
		}
		if got := engine.Snapshot().Rows[0].ProjectID; got != want {
			t.Errorf("the snapshot names the project %q, want %q", got, want)
		}
	}
}

func TestCodexTurnsAndUsageFollowTheRollout(t *testing.T) {
	r := newRig(t, caseNamed(t, codexIdle))
	r.step(0)
	r.step(2 * time.Second)
	rollouts, _ := filepath.Glob(filepath.Join(r.home, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if len(rollouts) != 1 {
		t.Fatalf("rollouts = %v", rollouts)
	}
	appendLines := func(lines ...string) {
		f, err := os.OpenFile(rollouts[0], os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		for _, l := range lines {
			if _, err := f.WriteString(l + "\n"); err != nil {
				t.Fatal(err)
			}
		}
	}
	stamp := func(d time.Duration) string { return r.now.Add(d).Format(time.RFC3339Nano) }
	appendLines(`{"timestamp":"` + stamp(0) + `","ordinal":90,"type":"event_msg","payload":{"type":"task_started"}}`)
	events := r.step(5 * time.Second)
	rows := ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 || rowOf(t, rows[0]).State != protocol.StateWorking {
		t.Fatalf("events = %v", types(events))
	}

	appendLines(`{"timestamp":"`+stamp(time.Second)+`","ordinal":91,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100000,"cached_input_tokens":60000,"output_tokens":900,"reasoning_output_tokens":10,"total_tokens":100900},"last_token_usage":{"input_tokens":40000},"model_context_window":258400},"rate_limits":null}}`,
		`{"timestamp":"`+stamp(time.Second)+`","ordinal":92,"type":"event_msg","payload":{"type":"task_complete"}}`)
	// The usage report waits for its minute: the first one was sent at the start of the test.
	events = r.step(6 * time.Second)
	rows = ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 || rowOf(t, rows[0]).State != protocol.StateIdle || rowOf(t, rows[0]).StateReason != "turn_finished" {
		t.Fatalf("events = %v", types(events))
	}
	if u := ofType(events, protocol.EventUsageSession); len(u) != 0 {
		t.Errorf("usage.session is sent at most once per minute while the counters change: %+v", u)
	}
	events = r.step(60 * time.Second)
	u := ofType(events, protocol.EventUsageSession)
	if len(u) != 1 {
		t.Fatalf("events = %v", types(events))
	}
	got := decode[protocol.UsageSession](t, u[0])
	if got.InputTokens != 40000 || got.CacheReadTokens != 60000 || got.OutputTokens != 900 || got.ReasoningTokens != 10 || got.ContextTokens == nil || *got.ContextTokens != 40000 {
		t.Errorf("usage = %+v", got)
	}
}

func TestCodexSubagentTokensCountInTheParent(t *testing.T) {
	r := newRig(t, caseNamed(t, codexSubagent))
	r.step(0)
	events := r.step(2 * time.Second)
	u := ofType(events, protocol.EventUsageSession)
	if len(u) != 1 || decode[protocol.UsageSession](t, u[0]).OutputTokens != 358 {
		t.Fatalf("a subagent's tokens add to the parent's: %+v", u)
	}
	if rows := r.engine.Snapshot().Rows; len(rows) != 1 || rows[0].Subagents != 1 {
		t.Errorf("rows = %+v", rows)
	}
}

func TestDormantDaemonThreadEndsAsDormant(t *testing.T) {
	r := newRig(t, caseNamed(t, codexDormant))
	r.step(0)
	r.step(2 * time.Second)
	if rows := r.engine.Snapshot().Rows; len(rows) != 1 || rows[0].State != protocol.StateWorking {
		t.Fatalf("rows = %+v", rows)
	}
	events := r.step(31 * time.Minute)
	e := ended(events)
	if len(e) != 1 || decode[protocol.SessionEnded](t, e[0]).EndReason != protocol.EndDormant {
		t.Fatalf("events = %v", types(events))
	}
	// The daemon still runs: the thread is not a session again until a turn runs.
	if again := r.step(10 * time.Second); len(ofType(again, protocol.EventSessionUpdated)) != 0 {
		t.Errorf("events = %v", types(again))
	}
}

func TestCodexWriterThatSwitchesThreadStartsAGeneration(t *testing.T) {
	c := caseNamed(t, codexIdle)
	r := newRig(t, c)
	r.step(0)
	r.step(2 * time.Second)

	// /new: the TUI releases its thread and takes a new one, whose rollout is a copy under a new ID.
	oldLock := ""
	for _, locks := range r.procs.Held {
		oldLock = locks[0]
	}
	rollouts, _ := filepath.Glob(filepath.Join(r.home, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"))
	text, err := os.ReadFile(rollouts[0])
	if err != nil {
		t.Fatal(err)
	}
	oldID := strings.TrimSuffix(filepath.Base(oldLock), ".lock")
	newID := "c0de0001" + oldID[8:]
	newRollout := filepath.Join(filepath.Dir(rollouts[0]), "rollout-2025-11-08T11-50-00-"+newID+".jsonl")
	if err := os.WriteFile(newRollout, []byte(strings.ReplaceAll(string(text), oldID, newID)), 0o600); err != nil {
		t.Fatal(err)
	}
	newLock := filepath.Join(filepath.Dir(oldLock), newID+".lock")
	if err := os.WriteFile(newLock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for pid := range r.procs.Held {
		r.procs.Held[pid] = []string{newLock}
	}
	events := r.step(31 * time.Second) // a full reconcile reads the lock holders again
	rows := ofType(events, protocol.EventSessionUpdated)
	if len(rows) != 1 || rowOf(t, rows[0]).Generation != 2 || rowOf(t, rows[0]).ProviderSessionID != newID {
		t.Fatalf("events = %v", types(events))
	}
	if bound := ofType(events, protocol.EventSessionProviderSessionBound); len(bound) != 1 || bound[0].Generation != 2 {
		t.Errorf("events = %v", types(events))
	}
}

func TestOffsetCacheResumesAndRescansAReplacedFile(t *testing.T) {
	c := caseNamed(t, claudeIdle)
	r := newRig(t, c)
	transcript := filepath.Join(r.home, ".claude", "projects", "-home-user-p4a1f2b-p33c9ef", "827c4ad6-ce54-4ea7-8d91-7715231a0439.jsonl")
	info, err := os.Stat(transcript)
	if err != nil {
		t.Fatal(err)
	}
	var inode uint64
	if st, err := (discovery.OS{}).Stat(transcript); err == nil {
		inode = st.Inode
	}
	writeCache := func(offset int64, input int64) {
		entry := map[string]any{"version": 1, "entries": []map[string]any{{
			"path": transcript, "inode": inode, "size": info.Size(), "mod_time": r.now.Unix(), "offset": offset, "complete": true,
			"totals": map[string]any{"input": input, "output": 4242, "cache_read": 0, "cache_creation": 0},
		}}}
		data, _ := json.Marshal(entry)
		dir := filepath.Join(r.home, ".local", "state", "atcd")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "offsets.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	newEngine := func() *discovery.Engine {
		e, err := discovery.New(discovery.Config{
			Home: r.home, StateDir: filepath.Join(r.home, ".local", "state", "atcd"), UID: 1000, SelfPID: 999999,
			Procs: r.procs, Tmux: r.tmux, FS: r.fs, Clock: func() time.Time { return r.now },
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	usageOf := func(e *discovery.Engine) protocol.UsageSession {
		events := e.Step(context.Background())
		assignLanes(e, events)
		r.now = r.now.Add(2 * time.Second)
		events = e.Step(context.Background())
		u := ofType(events, protocol.EventUsageSession)
		if len(u) != 1 {
			t.Fatalf("events = %v", types(events))
		}
		return decode[protocol.UsageSession](t, u[0])
	}

	// A cache that says the file was read to its end: the totals are the cache's, and the file is not read again.
	writeCache(info.Size(), 7)
	if got := usageOf(newEngine()); got.InputTokens != 7 || got.OutputTokens != 4242 {
		t.Errorf("a valid cache is trusted: %+v", got)
	}
	// A cache whose offset lies past the end belongs to a file that was replaced: rescan.
	writeCache(info.Size()+1000, 7)
	if got := usageOf(newEngine()); got.InputTokens != 2 || got.OutputTokens != 140 {
		t.Errorf("a replaced file is scanned again: %+v", got)
	}
	// A cache of another inode is no cache either.
	inode++
	writeCache(info.Size(), 7)
	if got := usageOf(newEngine()); got.InputTokens != 2 {
		t.Errorf("another inode: %+v", got)
	}
}

func TestOffsetCacheIsSavedWithMode0600AndNoContent(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	r.step(0)
	r.engine.Flush()
	path := filepath.Join(r.home, ".local", "state", "atcd", "offsets.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("offsets.json: %v, %v", info, err)
	}
	data, _ := os.ReadFile(path)
	var file struct {
		Entries []struct {
			Path   string       `json:"path"`
			Offset int64        `json:"offset"`
			Totals claude.Usage `json:"totals"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &file); err != nil || len(file.Entries) != 1 || file.Entries[0].Offset == 0 || file.Entries[0].Totals.Output != 140 {
		t.Fatalf("offsets.json = %s (%v)", data, err)
	}
	if strings.Contains(string(data), "redacted") || strings.Contains(string(data), "\"text\"") {
		t.Error("the offset cache holds no content")
	}
}

func TestLargeTranscriptIsReadFromItsEndFirstAndScannedWithinTheRate(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	transcript := filepath.Join(r.home, ".claude", "projects", "-home-user-p4a1f2b-p33c9ef", "827c4ad6-ce54-4ea7-8d91-7715231a0439.jsonl")
	body, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	// 40 MiB of other records in front of the real ones.
	line := `{"type":"attachment","timestamp":"2025-11-08T16:00:00Z","padding":"` + strings.Repeat("x", 900) + `"}` + "\n"
	f, err := os.Create(transcript)
	if err != nil {
		t.Fatal(err)
	}
	for range 40 << 10 {
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Write(body); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	events := r.step(0)
	row := rowOf(t, ofType(events, protocol.EventSessionUpdated)[0])
	if row.Model != "claude-haiku-5-5" || row.State != protocol.StateIdle {
		t.Errorf("the state and model come from the last 1 MiB: %+v", row)
	}
	const mib = 1 << 20
	if r.fs.bytes > 1*mib+16*mib+mib {
		t.Errorf("the first cycle read %d bytes: the last 1 MiB, and at most one cycle of the 32 MiB/s scan", r.fs.bytes)
	}
	if u := ofType(events, protocol.EventUsageSession); len(u) != 0 {
		t.Error("totals that are still being scanned are not reported")
	}
	// The totals come from the background scan, 16 MiB per half second.
	var totals int64
	for range 6 {
		for _, u := range ofType(r.step(500*time.Millisecond), protocol.EventUsageSession) {
			totals = decode[protocol.UsageSession](t, u).OutputTokens
		}
		assignLanes(r.engine, nil)
	}
	if totals != 140 {
		t.Errorf("totals after the scan = %d", totals)
	}
}

func TestSnapshotListsMachineWarnings(t *testing.T) {
	r := newRig(t, caseNamed(t, "claude/2.1.332/darwin/untested-version"))
	r.step(0)
	snap := r.engine.Snapshot()
	if len(snap.Warnings) != 1 || snap.Warnings[0] != protocol.WarnUntestedVersion {
		t.Errorf("warnings = %v", snap.Warnings)
	}
	if len(snap.Rows) != 1 || snap.Rows[0].LaneID != "" || len(snap.Summary) != 0 {
		t.Errorf("a row without a lane is in the snapshot and not in the summary: %+v", snap)
	}
	r.step(2 * time.Second)
	if snap := r.engine.Snapshot(); len(snap.Summary) != 1 || snap.Summary[0].LaneID != laneOf(207) || snap.Summary[0].State != protocol.StateIdle {
		t.Errorf("summary = %+v", snap.Summary)
	}
}

func TestRunEmitsEventsAndSavesStateOnExit(t *testing.T) {
	c := caseNamed(t, claudeIdle)
	r := newRig(t, c)
	engine, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: filepath.Join(r.home, ".local", "state", "atcd"), UID: 1000, SelfPID: 999999,
		Procs: r.procs, Tmux: r.tmux, FS: r.fs, Clock: func() time.Time { return r.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan protocol.Event, 16)
	done := make(chan error, 1)
	go func() {
		done <- engine.Run(ctx, func(ev protocol.Event) { got <- ev })
	}()
	select {
	case ev := <-got:
		if ev.Type != protocol.EventSessionUpdated || ev.Seq != 0 || ev.ID != "" {
			t.Errorf("event = %+v: Run emits events with no seq and no ID, which the journal assigns", ev)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run emitted nothing")
	}
	engine.AssignLanes([]protocol.LaneAssignment{{PID: 207, ProcessStartedAt: time.Date(2025, 11, 8, 16, 45, 33, 0, time.UTC).UnixMilli(), LaneID: laneOf(207), Generation: 1}})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if _, err := os.Stat(filepath.Join(r.home, ".local", "state", "atcd", "lanes.json")); err != nil {
		t.Errorf("lanes.json was not saved: %v", err)
	}
}

func TestStepsOfOneSecondRepeatNothing(t *testing.T) {
	r := newRig(t, caseNamed(t, codexIdle))
	r.step(0)
	r.step(2 * time.Second)
	for i := range 20 {
		if events := r.step(500 * time.Millisecond); len(events) != 0 {
			t.Fatalf("step %d of an unchanged machine emitted %v", i, types(events))
		}
	}
}
