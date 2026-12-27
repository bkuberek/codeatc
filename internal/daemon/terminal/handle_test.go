package terminal_test

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// These tests are about session handles: a launch names its tmux session after the handle, a tmux_renames item
// renames a running session, and every action on a managed lane (stop, attach, pane relay, upkeep, the launch's own
// duplicate check) finds its session by @lab_lane and not by a name. They run against real tmux on the rig's
// disposable server.

// handleItem is a launch that carries its handle and its tmux session, as a console of release A2 sends one.
func (r *rig) handleItem(rp repo, handle string, mutate ...func(*protocol.LaunchItem)) protocol.LaunchItem {
	return r.launchItem(rp, append([]func(*protocol.LaunchItem){func(l *protocol.LaunchItem) {
		l.Handle, l.TmuxSession = handle, protocol.TmuxSessionName(handle)
	}}, mutate...)...)
}

// launchedAs starts a launch and waits for the pane of its session, named as the test expects.
func (r *rig) launchedAs(item protocol.LaunchItem, name string) protocol.LaunchStarted {
	r.t.Helper()
	before := len(r.events.ofType(protocol.EventSessionLaunchStarted))
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](r.t, r.waitEvent(protocol.EventSessionLaunchStarted, before+1))
	waitFor(r.t, "the pane to show the CLI", func() bool { return r.screenHas(name, "ready") })
	return started
}

// laneSession is the lane's session as tmux holds it now.
func (r *rig) laneSession(laneID string) (tmux.SessionInfo, bool) {
	sessions, err := r.console.ListSessions(context.Background())
	if err != nil {
		return tmux.SessionInfo{}, false
	}
	return tmux.LaneSession(sessions, laneID)
}

// named says whether the lane's session has this name.
func (r *rig) named(laneID, name string) bool {
	s, ok := r.laneSession(laneID)
	return ok && s.Name == name
}

// sessionNames lists the names of the server's sessions.
func (r *rig) sessionNames() []string {
	sessions, err := r.console.ListSessions(context.Background())
	if err != nil {
		return nil
	}
	var names []string
	for _, s := range sessions {
		names = append(names, s.Name)
	}
	return names
}

// holdName makes the dead pane of another lane that holds a session name, as an ended lane leaves for 10 minutes.
func (r *rig) holdName(name, laneID string) {
	r.t.Helper()
	_, err := r.console.Open(context.Background(), tmux.PaneSpec{
		Name: name, Window: "claude", Dir: r.home, Command: []string{"/bin/sh", "-c", "exit 3"},
		Options: []tmux.Option{
			{Key: tmux.OptionLane, Value: laneID}, {Key: tmux.OptionLaunch, Value: protocol.NewULID()}, {Key: tmux.OptionGeneration, Value: "1"},
		},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	waitFor(r.t, "the holder's pane to die", func() bool {
		pane, err := r.console.Pane(context.Background(), name)
		return err == nil && pane.Dead
	})
}

func (r *rig) applyRenames(rev int64, items ...protocol.TmuxRenameItem) {
	r.t.Helper()
	r.apply(protocol.DesiredState{Rev: rev, TmuxRenames: items})
}

// renameItem is the rename of a lane's session to a name, as one request of the console's: its requested_at is fixed
// for the name, so the same call twice is the same item again (renameAt makes another request).
func renameItem(item protocol.LaunchItem, name string) protocol.TmuxRenameItem {
	return renameAt(item, name, requestedAtOf(name))
}

// renameAt is the rename of a lane's session to a name, requested at the time given.
func renameAt(item protocol.LaunchItem, name string, requestedAt int64) protocol.TmuxRenameItem {
	return protocol.TmuxRenameItem{LaneID: item.LaneID, Generation: item.Generation, Name: name, RequestedAt: requestedAt}
}

// requestedAtOf is a requested_at that depends on the name alone.
func requestedAtOf(name string) int64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return int64(h.Sum32()) + 1
}

// renameJournalKey is the journal key of renameItem(lane, name).
func renameJournalKey(laneID, name string) string {
	return "rename:" + laneID + ":" + strconv.FormatInt(requestedAtOf(name), 10)
}

// ptyClient is a real tmux client on a PTY, as the browser's attach relay runs one.
type ptyClient struct {
	ptmx   *os.File
	cancel context.CancelFunc
	done   chan error
}

func (r *rig) attachPTY(session string) *ptyClient {
	r.t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		r.t.Fatalf("open a PTY: %v", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 30, Cols: 100}); err != nil {
		r.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(r.ctx)
	c := &ptyClient{ptmx: ptmx, cancel: cancel, done: make(chan error, 1)}
	go func() {
		c.done <- r.console.Attach(ctx, session, false, tmux.Terminal{TTY: tty})
		_ = tty.Close()
	}()
	go func() { _, _ = io.Copy(io.Discard, ptmx) }()
	r.t.Cleanup(func() {
		cancel()
		_ = ptmx.Close()
	})
	return c
}

func (c *ptyClient) send(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(c.ptmx, s); err != nil {
		t.Fatal(err)
	}
}

// ended says whether the client has ended.
func (c *ptyClient) ended() bool {
	select {
	case err := <-c.done:
		c.done <- err
		return true
	default:
		return false
	}
}

// clientNames lists the tmux clients attached to a session, by the session's name.
func (r *rig) clientNames(session string) string {
	r.t.Helper()
	return r.tmuxOut("list-clients", "-t", "="+session+":", "-F", "#{client_name}")
}

// A launch names its tmux session after its handle (atc-<handle>, the item's tmux_session), gives the CLI the
// handle as ATC_HANDLE, and, with no name of its own, the handle as the name Claude Code shows.
func TestALaunchMakesLabHandleAndTellsTheSessionItsHandle(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.handleItem(rp, "demo-worker-3")
	started := r.launchedAs(item, "lab-demo-worker-3")

	if !strings.HasPrefix(started.TmuxTarget, "lab-demo-worker-3:@") {
		t.Errorf("tmux_target = %q, want a pane of lab-demo-worker-3", started.TmuxTarget)
	}
	if got := r.sessionNames(); len(got) != 1 || got[0] != "lab-demo-worker-3" {
		t.Fatalf("sessions = %v", got)
	}
	if got, err := r.console.SessionOption(context.Background(), "lab-demo-worker-3", tmux.OptionLane); err != nil || got != item.LaneID {
		t.Errorf("@lab_lane = %q, %v", got, err)
	}
	rec := r.record()
	if rec.Env["ATC_HANDLE"] != "demo-worker-3" || rec.Env["ATC_LANE_ID"] != item.LaneID {
		t.Errorf("the CLI's ATC_HANDLE = %q, ATC_LANE_ID = %q", rec.Env["ATC_HANDLE"], rec.Env["ATC_LANE_ID"])
	}
	bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
	want := []string{"--session-id", bound.ProviderSessionID, "--name", "demo-worker-3", "--remote-control", "demo-worker-3", "--settings", `{"promptSuggestionEnabled":false}`}
	if strings.Join(rec.Args, " ") != strings.Join(want, " ") {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
	}
	// A launch with a name keeps it, whatever the handle.
	named := r.handleItem(rp, "demo-worker-4", func(l *protocol.LaunchItem) { l.Name = "Fix the bug" })
	r.launchedAs(named, "lab-demo-worker-4")
	waitFor(t, "the second record", func() bool { return strings.Contains(strings.Join(r.record().Args, " "), "--name Fix the bug") })
}

// A launch item stored before handles has no handle and no tmux_session: its session is still atc-<lane>, and the
// CLI is given no ATC_HANDLE.
func TestALaunchItemFromBeforeHandlesStillMakesLabLane(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.legacyItem(rp)
	r.launchedAs(item, "lab-"+strings.ToLower(item.LaneID))
	if got := r.sessionNames(); len(got) != 1 || got[0] != "lab-"+strings.ToLower(item.LaneID) {
		t.Errorf("sessions = %v", got)
	}
	if _, set := r.record().Env["ATC_HANDLE"]; set {
		t.Error("ATC_HANDLE is set for a launch with no handle")
	}
}

// When a session of another lane holds the name (an ended lane's dead pane, kept 10 minutes), the launch takes
// atc-<handle>-<the lane's last 6 characters in lowercase>, and leaves the other lane's session alone.
func TestALaunchTakesTheFallbackNameWhenAnotherLanesDeadPaneHoldsIt(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	otherLane := protocol.NewULID()
	r.holdName("lab-demo-worker-5", otherLane)

	item := r.handleItem(rp, "demo-worker-5")
	fallback := protocol.TmuxFallbackName("demo-worker-5", item.LaneID)
	if want := "lab-demo-worker-5-" + strings.ToLower(item.LaneID[len(item.LaneID)-6:]); fallback != want {
		t.Fatalf("the fallback name is %q, want %q", fallback, want)
	}
	started := r.launchedAs(item, fallback)
	if !strings.HasPrefix(started.TmuxTarget, fallback+":") {
		t.Errorf("tmux_target = %q", started.TmuxTarget)
	}
	holder, ok := r.laneSession(otherLane)
	if !ok || holder.Name != "lab-demo-worker-5" {
		t.Errorf("the other lane's session = %+v, %v", holder, ok)
	}
	if mine, ok := r.laneSession(item.LaneID); !ok || mine.Name != fallback {
		t.Errorf("the lane's session = %+v, %v", mine, ok)
	}
}

// A rename item renames a running session while a tmux client stays attached to it: the session that an atcd from
// before handles launched as atc-<lane> becomes atc-<handle>, and nothing of it restarts.
func TestARenameItemRenamesALabLaneSessionWhileAClientStaysAttached(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.legacyItem(rp) // from before handles: the session is atc-<lane>
	old := "lab-" + strings.ToLower(item.LaneID)
	started := r.launchedAs(item, old)

	client := r.attachPTY(old)
	waitFor(t, "the client", func() bool { return r.clientNames(old) != "" })
	clientName := r.clientNames(old)
	before, _ := r.laneSession(item.LaneID)

	r.applyRenames(5, renameItem(item, "lab-demo-worker-4"))
	waitFor(t, "the session to be renamed", func() bool { return r.named(item.LaneID, "lab-demo-worker-4") })

	if got := r.sessionNames(); len(got) != 1 || got[0] != "lab-demo-worker-4" {
		t.Errorf("sessions = %v", got)
	}
	after, _ := r.laneSession(item.LaneID)
	if after.ID != before.ID || after.Lane != item.LaneID || after.Launch != item.LaunchID {
		t.Errorf("the session changed more than its name: before %+v, after %+v", before, after)
	}
	// The same client is attached to it: tmux moved the client with the session.
	if got := r.clientNames("lab-demo-worker-4"); got != clientName {
		t.Errorf("clients after the rename = %q, want the one that was attached, %q", got, clientName)
	}
	if client.ended() {
		t.Fatal("the attached client ended with the rename")
	}
	client.send(t, "after the rename\r")
	waitFor(t, "the line typed after the rename", func() bool { return r.screenHas("lab-demo-worker-4", "echo: after the rename") })
	pane, err := r.console.Pane(context.Background(), "lab-demo-worker-4")
	if err != nil || pane.Dead || pane.PID != started.PID {
		t.Errorf("the process did not survive the rename: %+v, %v", pane, err)
	}

	// The item is applied once, and journaled under rename:<lane>:<requested_at>.
	waitFor(t, "the journal", func() bool {
		return r.host.outcome(renameJournalKey(item.LaneID, "lab-demo-worker-4")) == "renamed:lab-demo-worker-4"
	})
	// The ledger follows the session, so an end that atcd reports names the session as it is called now.
	raw, err := os.ReadFile(filepath.Join(r.state, "launches.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ledger struct {
		Entries []struct {
			LaneID     string `json:"lane_id"`
			TmuxTarget string `json:"tmux_target"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &ledger); err != nil || len(ledger.Entries) != 1 || !strings.HasPrefix(ledger.Entries[0].TmuxTarget, "lab-demo-worker-4:") {
		t.Errorf("launches.json = %s (%v)", raw, err)
	}
}

// renameJournalHost checks the ledger at the exact point a rename outcome is recorded.
type renameJournalHost struct {
	*fakeHost
	beforeRenameOutcome func()
}

func (h *renameJournalHost) MarkApplied(ctx context.Context, key, outcome string) error {
	if strings.HasPrefix(key, "rename:") {
		h.beforeRenameOutcome()
	}
	return h.fakeHost.MarkApplied(ctx, key, outcome)
}

var _ daemon.HandlerHost = (*renameJournalHost)(nil)

func assertRenameLedger(t *testing.T, path, laneID, target string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ledger struct {
		Entries []struct {
			LaneID     string `json:"lane_id"`
			TmuxTarget string `json:"tmux_target"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		t.Fatal(err)
	}
	for _, e := range ledger.Entries {
		if e.LaneID == laneID && e.TmuxTarget == target {
			return
		}
	}
	t.Errorf("journal completion preceded ledger target %q: %s", target, raw)
}

// Inspect the persisted file at the journal boundary, so scheduling cannot hide the old ordering.
func TestARenamePersistsTheLedgerBeforeJournaling(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.noBind = true })
	journaled := false
	host := &renameJournalHost{fakeHost: r.host, beforeRenameOutcome: func() {}}
	if err := r.handler.Bind(r.ctx, host); err != nil {
		t.Fatal(err)
	}
	item := r.legacyItem(r.newRepo("example"))
	started := r.launchedAs(item, "lab-"+strings.ToLower(item.LaneID))
	_, pane, _ := strings.Cut(started.TmuxTarget, ":")
	host.beforeRenameOutcome = func() {
		journaled = true
		assertRenameLedger(t, filepath.Join(r.state, "launches.json"), item.LaneID, "lab-alpha:"+pane)
	}
	rename := renameItem(item, "lab-alpha")
	r.handler.WantRenames([]protocol.TmuxRenameItem{rename})
	r.handler.Rename(rename)
	if !journaled || r.host.outcome(renameJournalKey(item.LaneID, "lab-alpha")) != "renamed:lab-alpha" {
		t.Fatal("rename completion was not journaled")
	}
}

// A failed ledger write leaves the item retryable even though tmux has already changed its name.
func TestARenameRetriesTheLedgerBeforeJournalingAnAlreadyNamedSession(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback=%t", fallback), func(t *testing.T) {
			r := newRig(t)
			item := r.legacyItem(r.newRepo("example"))
			started := r.launchedAs(item, "lab-"+strings.ToLower(item.LaneID))
			name := "lab-alpha"
			if fallback {
				r.holdName(name, protocol.NewULID())
				name += "-" + protocol.LaneSuffix(item.LaneID)
			}
			path := filepath.Join(r.state, "launches.json")
			// Replacing the destination with a directory makes the atomic ledger rename fail, even as root.
			if err := os.Rename(path, path+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			rename := renameItem(item, "lab-alpha")
			r.handler.WantRenames([]protocol.TmuxRenameItem{rename})
			r.handler.Rename(rename)
			if !r.named(item.LaneID, name) {
				t.Fatal("tmux session was not renamed")
			}
			if got := r.host.outcome(renameJournalKey(item.LaneID, "lab-alpha")); got != "" {
				t.Fatalf("journal outcome after failed ledger write = %q", got)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".saved", path); err != nil {
				t.Fatal(err)
			}
			// Restart with the stale on-disk ledger, not the failed write's in-memory entry.
			r = newRigOn(t, r)
			r.handler.WantRenames([]protocol.TmuxRenameItem{rename})
			r.handler.Rename(rename)
			if got := r.host.outcome(renameJournalKey(item.LaneID, "lab-alpha")); got != "named" {
				t.Fatalf("journal outcome after ledger repair = %q", got)
			}
			_, pane, _ := strings.Cut(started.TmuxTarget, ":")
			assertRenameLedger(t, path, item.LaneID, name+":"+pane)
		})
	}
}

// The owner changes a handle: a session named for its old handle is renamed to the new one, again and again.
func TestARenameItemRenamesAHandleSessionToItsNewHandle(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.handleItem(rp, "demo-worker-1")
	r.launchedAs(item, "lab-demo-worker-1")

	r.applyRenames(5, renameItem(item, "lab-reviewer"))
	waitFor(t, "the first rename", func() bool { return r.named(item.LaneID, "lab-reviewer") })
	r.applyRenames(6, renameItem(item, "lab-auditor"))
	waitFor(t, "the second rename", func() bool { return r.named(item.LaneID, "lab-auditor") })
	if got := r.sessionNames(); len(got) != 1 {
		t.Errorf("sessions = %v", got)
	}
}

// A name that a dead pane of another lane holds makes the rename take the fallback, and the item that follows (the
// console keeps sending the name until discovery reports the new target) leaves the session as it is.
func TestARenameTakesTheFallbackWhenADeadPaneOfAnotherLaneHoldsTheName(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	r.launchedAs(item, old)
	otherLane := protocol.NewULID()
	r.holdName("lab-demo-worker-4", otherLane)

	client := r.attachPTY(old)
	waitFor(t, "the client", func() bool { return r.clientNames(old) != "" })
	fallback := "lab-demo-worker-4-" + strings.ToLower(item.LaneID[len(item.LaneID)-6:])
	r.applyRenames(5, renameItem(item, "lab-demo-worker-4"))
	waitFor(t, "the session to take the fallback", func() bool { return r.named(item.LaneID, fallback) })
	if holder, ok := r.laneSession(otherLane); !ok || holder.Name != "lab-demo-worker-4" {
		t.Errorf("the dead pane that held the name = %+v, %v", holder, ok)
	}
	if r.clientNames(fallback) == "" || client.ended() {
		t.Error("the client did not stay attached")
	}
	waitFor(t, "the journal", func() bool {
		return r.host.outcome(renameJournalKey(item.LaneID, "lab-demo-worker-4")) == "renamed:"+fallback
	})

	// The same item again (a later revision, before discovery has reported the new target) changes nothing.
	r.applyRenames(6, renameItem(item, "lab-demo-worker-4"))
	time.Sleep(300 * time.Millisecond)
	if !r.named(item.LaneID, fallback) {
		t.Errorf("sessions = %v", r.sessionNames())
	}

	// A lane that already carries the fallback is done without a call: a fresh atcd (an empty journal) finds it so.
	again := newRigOn(t, r)
	again.applyRenames(7, renameItem(item, "lab-demo-worker-4"))
	waitFor(t, "the outcome of the fresh atcd", func() bool { return again.host.outcome(renameJournalKey(item.LaneID, "lab-demo-worker-4")) == "named" })
	if !again.named(item.LaneID, fallback) {
		t.Errorf("sessions = %v", again.sessionNames())
	}
}

// A rename is applied once per lane and name: the journal remembers it, so a session renamed by hand afterwards is
// left alone by a repeat of the item, and a new name is applied.
func TestARenameIsAppliedOncePerRequest(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	r.launchedAs(item, old)

	r.applyRenames(5, renameItem(item, "lab-first"))
	waitFor(t, "the rename", func() bool { return r.named(item.LaneID, "lab-first") })
	waitFor(t, "the journal", func() bool { return r.host.outcome(renameJournalKey(item.LaneID, "lab-first")) != "" })
	// Someone renames it by hand; the repeat of the item must not undo that.
	r.tmuxOut("rename-session", "-t", "=lab-first", "lab-by-hand")
	r.applyRenames(6, renameItem(item, "lab-first"))
	time.Sleep(300 * time.Millisecond)
	if !r.named(item.LaneID, "lab-by-hand") {
		t.Fatalf("a repeated item renamed the session again: %v", r.sessionNames())
	}
	// Another name is another item.
	r.applyRenames(7, renameItem(item, "lab-second"))
	waitFor(t, "the second name", func() bool { return r.named(item.LaneID, "lab-second") })
}

// A handle renamed back and forth is a new request each time: atcd keys its journal on requested_at, so the newest
// request wins even when it names a name an earlier request already applied.
func TestAHandleFlippedBackAndForthEndsWithTheNewestName(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.handleItem(rp, "demo-worker-1")
	r.launchedAs(item, "lab-demo-worker-1")
	for i, name := range []string{"lab-a", "lab-b", "lab-a", "lab-b"} {
		r.applyRenames(int64(10+i), renameAt(item, name, int64(1000+i)))
		waitFor(t, fmt.Sprintf("rename %d to %s", i+1, name), func() bool { return r.named(item.LaneID, name) })
	}
	if got := r.sessionNames(); len(got) != 1 || got[0] != "lab-b" {
		t.Errorf("sessions = %v, want lab-b", got)
	}
	// atcd renames the session before it persists the ledger and journals the outcome (rename.go), so the name is
	// visible before the journal entry: wait for each entry instead of reading it once.
	for i := range 4 {
		key := "rename:" + item.LaneID + ":" + strconv.Itoa(1000+i)
		waitFor(t, fmt.Sprintf("request %d journaled", i+1), func() bool { return r.host.outcome(key) != "" })
	}
}

// A lane that has no session, or whose session is named so already, is done: the item is journaled and nothing is
// renamed.
func TestARenameOfALaneThatIsGoneOrAlreadyNamedIsDone(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	// No server runs at all.
	gone := protocol.NewULID()
	r.applyRenames(2, protocol.TmuxRenameItem{LaneID: gone, Generation: 1, Name: "lab-nobody", RequestedAt: requestedAtOf("lab-nobody")})
	waitFor(t, "the outcome for a lane with no server", func() bool { return r.host.outcome(renameJournalKey(gone, "lab-nobody")) == "gone" })

	item := r.handleItem(rp, "demo-worker-1")
	r.launchedAs(item, "lab-demo-worker-1")
	// The server runs, and holds no session of this lane.
	r.applyRenames(3, protocol.TmuxRenameItem{LaneID: gone, Generation: 1, Name: "lab-nobody-either", RequestedAt: requestedAtOf("lab-nobody-either")})
	waitFor(t, "the outcome for a lane with no session", func() bool { return r.host.outcome(renameJournalKey(gone, "lab-nobody-either")) == "gone" })
	// Already named so.
	r.applyRenames(4, renameItem(item, "lab-demo-worker-1"))
	waitFor(t, "the outcome of a session named so", func() bool { return r.host.outcome(renameJournalKey(item.LaneID, "lab-demo-worker-1")) == "named" })
	if got := r.sessionNames(); len(got) != 1 || got[0] != "lab-demo-worker-1" {
		t.Errorf("sessions = %v", got)
	}
}

// A rename that a newer snapshot no longer asks for is not carried out, and is not journaled, so it can still be
// applied if it is asked for again.
func TestARenameThatANewerSnapshotSupersededIsNotCarriedOut(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	r.launchedAs(item, old)

	r.handler.WantRenames([]protocol.TmuxRenameItem{renameItem(item, "lab-newer")})
	r.handler.Rename(renameItem(item, "lab-older"))
	if !r.named(item.LaneID, old) || r.host.outcome(renameJournalKey(item.LaneID, "lab-older")) != "" {
		t.Fatalf("a superseded rename ran: sessions %v", r.sessionNames())
	}
	r.handler.Rename(renameItem(item, "lab-newer"))
	if !r.named(item.LaneID, "lab-newer") {
		t.Errorf("sessions = %v", r.sessionNames())
	}
}

// A stop finds the session by @lab_lane: after a rename it closes the renamed session, and it never touches a
// session that happens to hold the old name, which is what computing atc-<lane> would have killed.
func TestAStopAfterARenameClosesTheLanesSessionAndNoOther(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	started := r.launchedAs(item, old)
	r.applyRenames(5, renameItem(item, "lab-demo-worker-4"))
	waitFor(t, "the rename", func() bool { return r.named(item.LaneID, "lab-demo-worker-4") })
	// Another session now holds the name the lane used to have. It is no business of the lane's stop.
	bystander := protocol.NewULID()
	r.holdName(old, bystander)

	// The stop item still names the target from before the rename.
	r.applyStop(stopItem(item, started, protocol.StopGraceful))
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndStopped {
		t.Errorf("session.stopped = %+v", stopped)
	}
	waitFor(t, "the lane's session to be closed", func() bool {
		_, ok := r.laneSession(item.LaneID)
		return !ok
	})
	if holder, ok := r.laneSession(bystander); !ok || holder.Name != old {
		t.Errorf("the other session was closed: %v", r.sessionNames())
	}
	waitFor(t, "the process to be gone", func() bool { return !processAlive(started.PID) })
}

// A stop on a machine with no tmux reports the lane's end and has nothing to close.
func TestAManagedStopWithNoTmuxReportsTheEnd(t *testing.T) {
	r := newRig(t, func(o *rigOptions) { o.noTmux = true })
	laneID := protocol.NewULID()
	r.applyStop(protocol.StopItem{
		LaneID: laneID, Generation: 1, Kind: protocol.KindManaged, TmuxTarget: "lab-x:@0.%0", PID: 4242,
		ProcessStartedAt: time.Now().UnixMilli(), Mode: protocol.StopGraceful, RequestedAt: time.Now().UnixMilli(),
	})
	stopped := decode[protocol.SessionStopped](t, r.waitEvent(protocol.EventSessionStopped, 1))
	if stopped.EndReason != protocol.EndExited {
		t.Errorf("session.stopped = %+v", stopped)
	}
}

// An attach relay finds the session by its lane and not by the target the console holds, which predates a rename;
// a rename while the browser is attached changes nothing, and the detach is still a detach.
func TestAnAttachRelayFindsTheSessionAfterARenameAndSurvivesOne(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	started := r.launchedAs(item, old)
	r.applyRenames(5, renameItem(item, "lab-demo-worker-4"))
	waitFor(t, "the rename", func() bool { return r.named(item.LaneID, "lab-demo-worker-4") })

	relay := r.relayItem(protocol.RelayAttach, item, started) // its tmux_target still names atc-<lane>
	if !strings.HasPrefix(relay.TmuxTarget, old+":") {
		t.Fatalf("the relay's target is %q", relay.TmuxTarget)
	}
	r.applyRelay(relay)
	tm := &terminalOf{t: t, conn: stub.accepted(t, relay.RelayID)}
	if !tm.until("fake claude ready", 10*time.Second) {
		t.Fatalf("the attach did not find the renamed session: %q", tm.seen.String())
	}
	tm.send("one\r")
	if !tm.until("echo: one", 10*time.Second) {
		t.Fatalf("the typed line did not reach the pane: %q", tm.seen.String())
	}

	// The session is renamed again while the browser is attached (the owner changed the handle once more).
	r.tmuxOut("rename-session", "-t", "=lab-demo-worker-4", "lab-by-hand")
	tm.send("two\r")
	if !tm.until("echo: two", 10*time.Second) {
		t.Fatalf("the client did not stay attached across the rename: %q", tm.seen.String())
	}
	// Detaching is a detach, not the end of a session: the relay finds the session by its ID, which a rename keeps.
	tm.send("\x02d")
	exit, ok := tm.exit(10 * time.Second)
	if !ok || exit.Reason != protocol.ExitDetached {
		t.Fatalf("exit = %+v, %v", exit, ok)
	}
	if !r.screenHas("lab-by-hand", "echo: two") {
		t.Error("the detach ended the session")
	}

	// A read-only attach to the renamed session sees it and is told the window's size.
	ro := r.relayItem(protocol.RelayAttach, item, started)
	ro.ReadOnly = true
	r.applyRelay(ro)
	rom := &terminalOf{t: t, conn: stub.accepted(t, ro.RelayID)}
	if !rom.until("fake claude ready", 10*time.Second) {
		t.Fatalf("a read-only attach sees no screen: %q", rom.seen.String())
	}
	sized := false
	for _, f := range rom.frames {
		if _, ok := f.(protocol.Size); ok {
			sized = true
		}
	}
	if !sized {
		t.Error("the read-only viewer was not told the window's size")
	}
}

// A pane relay finds the session by its lane too, reads its screen every tick and types the owner's input across a
// rename, and the owner's input reaches the same pane.
func TestAPaneRelayFindsTheSessionAfterARenameAndSurvivesOne(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	started := r.launchedAs(item, old)
	r.applyRenames(5, renameItem(item, "lab-demo-worker-4"))
	waitFor(t, "the rename", func() bool { return r.named(item.LaneID, "lab-demo-worker-4") })

	relay := r.relayItem(protocol.RelayPane, item, started)
	r.applyRelay(relay)
	conn := stub.accepted(t, relay.RelayID)
	tm := &terminalOf{t: t, conn: conn}
	frames := readFrames(t, conn)
	if _, ok := await(frames, 10*time.Second, func(s protocol.Screen) bool { return strings.Contains(s.Screen, "fake claude ready") }); !ok {
		t.Fatal("the pane relay did not find the renamed session")
	}
	tm.sendFrame(protocol.NewInput("req-1", "before", "Enter"))
	if _, ok := await(frames, 10*time.Second, func(a protocol.Ack) bool { return a.ReqID == "req-1" }); !ok {
		t.Fatal("no ack for the first input")
	}
	waitFor(t, "the first line", func() bool { return r.screenHas("lab-demo-worker-4", "echo: before") })

	// Another rename while the relay is open: the screen keeps coming and the input still reaches the pane.
	r.tmuxOut("rename-session", "-t", "=lab-demo-worker-4", "lab-by-hand")
	tm.sendFrame(protocol.NewInput("req-2", "after", "Enter"))
	// The ack and the screen the input changes come in either order.
	if missing := awaitEach(frames, 10*time.Second, map[string]func(protocol.Frame) bool{
		"the ack of the input":  frameOf(func(a protocol.Ack) bool { return a.ReqID == "req-2" }),
		"the screen it changed": frameOf(func(s protocol.Screen) bool { return strings.Contains(s.Screen, "echo: after") }),
	}); len(missing) > 0 {
		t.Fatalf("after the rename, no frame came for %s", strings.Join(missing, " and "))
	}
	tm.sendFrame(protocol.NewScrollback("req-s", 10))
	if _, ok := await(frames, 10*time.Second, func(s protocol.ScrollbackResult) bool { return s.ReqID == "req-s" }); !ok {
		t.Error("the scrollback after the rename is not answered")
	}
}

// A relay whose lane has no session is not_found even when another lane's session holds the name its stale
// tmux_target names: a name is never trusted over the @lab_lane option.
func TestAStaleTargetNeverReachesAnotherLanesSession(t *testing.T) {
	r, stub, rp := relayRig(t)
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	started := r.launchedAs(item, old)
	r.tmuxOut("rename-session", "-t", "="+old, "lab-moved")
	if err := r.console.Close(context.Background(), "lab-moved"); err != nil {
		t.Fatal(err)
	}
	// The lane's session is gone, and another lane's session has its old name.
	bystander := protocol.NewULID()
	if _, err := r.console.Open(context.Background(), tmux.PaneSpec{
		Name: old, Dir: r.home, Command: []string{"/bin/sh", "-c", "echo bystander; exec sleep 60"},
		Options: []tmux.Option{{Key: tmux.OptionLane, Value: bystander}, {Key: tmux.OptionLaunch, Value: protocol.NewULID()}},
	}); err != nil {
		t.Fatal(err)
	}

	attach := r.relayItem(protocol.RelayAttach, item, started)
	pane := r.relayItem(protocol.RelayPane, item, started)
	r.applyRelay(attach, pane)
	tm := &terminalOf{t: t, conn: stub.accepted(t, attach.RelayID)}
	if exit, ok := tm.exit(10 * time.Second); !ok || exit.Reason != protocol.ExitNotFound {
		t.Fatalf("attach exit = %+v, %v", exit, ok)
	}
	frames := readFrames(t, stub.accepted(t, pane.RelayID))
	if lane, ok := await(frames, 10*time.Second, func(protocol.Lane) bool { return true }); !ok || lane.State != protocol.StateEnded {
		t.Fatalf("pane lane frame = %+v, %v", lane, ok)
	}
	if exit, ok := await(frames, 10*time.Second, func(protocol.Exit) bool { return true }); !ok || exit.Reason != protocol.ExitNotFound {
		t.Errorf("pane exit = %+v, %v", exit, ok)
	}
	if got := r.clientNames(old); got != "" {
		t.Errorf("a client attached to the other lane's session: %q", got)
	}
}

// An observed session on the console's socket has no @lab_lane, so a relay names it by the session part of its
// tmux_target, as before.
func TestAnObservedSessionOnTheConsolesSocketIsFoundByItsTarget(t *testing.T) {
	r, stub, _ := relayRig(t)
	r.tmuxOut("new-session", "-d", "-s", "byhand", "-x", "100", "-y", "30", "/bin/sh", "-c", "echo observed-line; cat")
	laneID := protocol.NewULID()
	attach := protocol.RelayItem{
		RelayID: protocol.NewULID(), Kind: protocol.RelayAttach, LaneID: laneID, Generation: 1, TmuxSocket: "/unused",
		TmuxConsole: true, TmuxTarget: "byhand:@0.%0", ReadOnly: true, Cols: 100, Rows: 30, ExpiresAt: time.Now().Add(time.Minute).UnixMilli(),
	}
	pane := attach
	pane.RelayID, pane.Kind, pane.ReadOnly = protocol.NewULID(), protocol.RelayPane, false
	r.applyRelay(attach, pane)
	tm := &terminalOf{t: t, conn: stub.accepted(t, attach.RelayID)}
	if !tm.until("observed-line", 10*time.Second) {
		t.Fatalf("the observed session is not attached: %q", tm.seen.String())
	}
	conn := stub.accepted(t, pane.RelayID)
	frames := readFrames(t, conn)
	if _, ok := await(frames, 10*time.Second, func(s protocol.Screen) bool { return strings.Contains(s.Screen, "observed-line") }); !ok {
		t.Fatal("the observed pane is not shown")
	}
}

// The upkeep finds the dead pane by its lane and launch, and closes the session that the pane belongs to, whatever
// it is called by then.
func TestTheUpkeepClosesADeadPaneAfterARename(t *testing.T) {
	r := newRig(t, func(o *rigOptions) {
		o.timing.ReapEvery, o.timing.DeadPaneKept = 100*time.Millisecond, 600*time.Millisecond
	})
	rp := r.newRepo("demo")
	item := r.legacyItem(rp)
	old := "lab-" + strings.ToLower(item.LaneID)
	r.launchedAs(item, old)
	r.applyRenames(5, renameItem(item, "lab-demo-worker-4"))
	waitFor(t, "the rename", func() bool { return r.named(item.LaneID, "lab-demo-worker-4") })

	if err := r.console.Type(context.Background(), "lab-demo-worker-4", "quit"); err != nil {
		t.Fatal(err)
	}
	if err := r.console.Keys(context.Background(), "lab-demo-worker-4", "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pane to die", func() bool {
		pane, err := r.console.Pane(context.Background(), "lab-demo-worker-4")
		return err == nil && pane.Dead
	})
	waitFor(t, "the dead pane to be closed", func() bool { return len(r.sessionNames()) == 0 })
}

// The launch's duplicate check finds the lane's session by @lab_lane: a live session of the lane that was renamed
// is still lane_busy, a dead pane of a previous generation that was renamed is closed, and a session that this
// launch made before atcd restarted is picked up whatever it is called by then.
func TestALaunchFindsTheLanesSessionByItsOptionAfterARename(t *testing.T) {
	t.Run("a live session of another launch is lane_busy", func(t *testing.T) {
		r := newRig(t)
		rp := r.newRepo("demo")
		item := r.handleItem(rp, "demo-worker-1")
		started := r.launchedAs(item, "lab-demo-worker-1")
		r.tmuxOut("rename-session", "-t", "=lab-demo-worker-1", "lab-by-hand")

		again := item
		again.LaunchID, again.Generation = protocol.NewULID(), 2
		r.applyLaunch(again)
		failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
		if failed.Code != protocol.LaunchLaneBusy {
			t.Errorf("session.launch_failed = %+v", failed)
		}
		if pane, err := r.console.Pane(context.Background(), "lab-by-hand"); err != nil || pane.Dead || pane.PID != started.PID {
			t.Errorf("the running session was touched: %+v, %v", pane, err)
		}
		if got := r.sessionNames(); len(got) != 1 {
			t.Errorf("sessions = %v", got)
		}
	})

	t.Run("a renamed dead pane of a previous generation is closed", func(t *testing.T) {
		r := newRig(t, fastStart())
		rp := r.newRepo("demo")
		r.writeEnv(map[string]string{fakeModeEnv: "exit"})
		item := r.handleItem(rp, "demo-worker-1")
		r.applyLaunch(item)
		r.waitEvent(protocol.EventSessionLaunchFailed, 1) // exited_at_start: the dead pane stays
		waitFor(t, "the dead pane", func() bool {
			pane, err := r.console.Pane(context.Background(), "lab-demo-worker-1")
			return err == nil && pane.Dead
		})
		r.tmuxOut("rename-session", "-t", "=lab-demo-worker-1", "lab-by-hand")

		r.writeEnv(nil)
		next := item
		next.LaunchID, next.Generation = protocol.NewULID(), 2
		r.applyLaunch(next)
		started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
		waitFor(t, "the new session", func() bool { return r.named(item.LaneID, "lab-demo-worker-1") })
		if got := r.sessionNames(); len(got) != 1 || got[0] != "lab-demo-worker-1" {
			t.Errorf("sessions = %v: the old pane was not closed, or the name was not taken again", got)
		}
		if !strings.HasPrefix(started.TmuxTarget, "lab-demo-worker-1:") {
			t.Errorf("tmux_target = %q", started.TmuxTarget)
		}
	})

	t.Run("a session of this launch is picked up after atcd restarted", func(t *testing.T) {
		r := newRig(t)
		rp := r.newRepo("demo")
		item := r.handleItem(rp, "demo-worker-1")
		started := r.launchedAs(item, "lab-demo-worker-1")
		r.tmuxOut("rename-session", "-t", "=lab-demo-worker-1", "lab-by-hand")

		again := newRigOn(t, r)
		again.applyLaunch(item)
		restarted := decode[protocol.LaunchStarted](t, again.waitEvent(protocol.EventSessionLaunchStarted, 1))
		if restarted.PID != started.PID || !strings.HasPrefix(restarted.TmuxTarget, "lab-by-hand:") {
			t.Errorf("the repeat = %+v, want process %d in lab-by-hand", restarted, started.PID)
		}
		if got := again.sessionNames(); len(got) != 1 {
			t.Errorf("sessions = %v", got)
		}
	})
}

// processAlive says whether a process with this ID exists.
func processAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }
