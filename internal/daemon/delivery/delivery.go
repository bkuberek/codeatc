// Package delivery puts the console's messages into the sessions of this machine (messaging.md, "Delivery by
// provider"). It is the daemon.Delivery of atcd: it takes the messages item of desired state, reports each step to
// the console as a message.report event, and tries the routes of the recipient's provider in the order the spec
// gives:
//
//   - Claude Code: the cross-session messaging socket named by the session's registry file, then the tmux pane
//     (typed, and only into an idle session). The asyncRewake hook route is not built: see the spec.
//   - Codex: `codex queue --thread <id> --message <text>`.
//
// A message with files has them fetched from the console first, into the attachments directory of the state
// directory, and the wrapped text names them by path (attachments.go).
//
// A message goes through at_worker (atcd has it), handed_off (the provider's mechanism took it) and admitted (the
// session's transcript or rollout shows a turn that holds it), or ends refused. Each step is written to the
// journal's applied items before it is reported, so an atcd that restarts neither delivers a message twice nor
// forgets one it was delivering.
package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// Timing of the delivery, before daemon.Timing scales it.
const (
	// stepEvery is how often the delivery looks at what it holds: pending messages, and the files of the messages
	// it handed off.
	stepEvery = time.Second
	// retryEvery is the least wait before a message that failed is tried again.
	retryEvery = 3 * time.Second
	// giveUp is how long a message that no route can take is tried before it is refused: discovery may not have
	// the session's socket or thread yet, and a route may fail for a moment.
	giveUp = 2 * time.Minute
	// admitGrace is how long after its expiry the delivery goes on watching for the admission of a message:
	// the console lets an expired message be admitted late.
	admitGrace = 10 * time.Minute
	// forgetAfter is how long a finished message stays in memory, and how long the journal keeps its record.
	forgetAfter = 7 * 24 * time.Hour
)

// ledgerPrefix starts the key of a message in the journal's applied items.
const ledgerPrefix = "message:"

// The phases a message's record goes through.
const (
	phaseTaken     = "taken"
	phaseHandedOff = "handed_off"
	phaseDone      = "done"
)

// record is what the journal keeps of a message: the newest step, and what the delivery needs to go on from it.
type record struct {
	Phase string `json:"phase"`
	// Outcome is how a done message ended: admitted, refused or dropped.
	Outcome string `json:"outcome,omitempty"`
	Via     string `json:"via,omitempty"`
	// Reported says the console was told of the handoff.
	Reported bool `json:"reported,omitempty"`

	// What the watch for an admission needs.
	Lane       string `json:"lane,omitempty"`
	Generation int    `json:"generation,omitempty"`
	Provider   string `json:"provider,omitempty"`
	SessionID  string `json:"session,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	Path       string `json:"path,omitempty"`
	Offset     int64  `json:"offset,omitempty"`
	// ExpiresAt is when the console expires the message, in epoch milliseconds.
	ExpiresAt int64 `json:"expires_at,omitempty"`
}

// Config is what a Delivery needs, with the zero value being the production one.
type Config struct {
	// Home is the home directory that holds ~/.claude and ~/.codex: where the admissions are read.
	Home string
	// Lookup finds a tool (tmux, codex) by name. The default is the daemon's, which searches the directories of a
	// launched session's PATH and then atcd's own.
	Lookup func(name string) (path string, ok bool)
	// Dial connects to a Claude Code messaging socket. The default dials the Unix socket.
	Dial Dialer
	// Tmux builds the adapter that types into the tmux server at a socket path. The default is the Observer of
	// internal/tmux with the tmux that Lookup finds.
	Tmux TyperFor
	// Queue runs `codex queue`. The default runs the codex that Lookup finds.
	Queue QueueFunc
	// Timing scales every wait, so tests run in milliseconds.
	Timing daemon.Timing
	// Now is the clock. The default is time.Now.
	Now func() time.Time
	// Logger is where the delivery logs. It never logs a body.
	Logger *slog.Logger
}

// Delivery is the daemon.Delivery of atcd.
type Delivery struct {
	cfg Config
	log *slog.Logger

	mu       sync.Mutex
	pending  map[string]*pending
	watching map[string]*watch
	// finished remembers the messages that are done, so that a snapshot that still lists one does not read the
	// journal again.
	finished map[string]time.Time
	// commands are the coordinators' commands that wait for their workers' prompts, and settledCommands those
	// typed or let go, so that a snapshot that still lists one does not bring it back.
	commands        map[string]*waitingCommand
	settledCommands map[string]time.Time
	wake            chan struct{}

	host     daemon.DeliveryHost
	sessions daemon.SessionSource
	warned   map[string]bool
	lastGC   time.Time
}

var _ daemon.Delivery = (*Delivery)(nil)

// pending is a message that is not handed off yet.
type pending struct {
	item      protocol.MessageItem
	expires   time.Time
	consulted bool
	taken     bool
	// firstFailure is when the routes first failed, and nextTry when the message may be tried again.
	firstFailure time.Time
	nextTry      time.Time
	lastFailure  string
	// files are the message's files on this machine once they are fetched, and fetchFailures how often fetching
	// them failed.
	files         []LocalFile
	fetched       bool
	fetchFailures int
	// noticed says a notice named the message to its session (waiting.go).
	noticed bool
	// waitingReported says message.waiting told the console why the message waits.
	waitingReported bool
}

// watch is a message that was handed off and waits for its admission.
type watch struct {
	id  string
	rec record
	tail
	expires time.Time
	// since is when the watch began, and lost says it was logged that the file to read was not found.
	since time.Time
	lost  bool
	// body is readable through the inbox; from and kind name the message in a notice, and noticed says a notice did. They live in memory
	// only: after a restart a notice names the message by its ID alone, once more.
	body    string
	from    string
	kind    string
	noticed bool
}

// New returns a Delivery.
func New(cfg Config) *Delivery {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Lookup == nil {
		prober := daemon.NewProber(cfg.Home)
		cfg.Lookup = prober.Lookup
	}
	if cfg.Dial == nil {
		cfg.Dial = dialUnix
	}
	if cfg.Tmux == nil {
		cfg.Tmux = func(socketPath string) (Typer, error) {
			binary, _ := cfg.Lookup("tmux")
			return observerFor(binary)(socketPath)
		}
	}
	if cfg.Queue == nil {
		cfg.Queue = func(ctx context.Context, thread, text string) error {
			path, ok := cfg.Lookup("codex")
			if !ok {
				return fmt.Errorf("%w: codex is not installed where atcd looks", errNoRoute)
			}
			return queueCodex(ctx, path, thread, text)
		}
	}
	return &Delivery{
		cfg: cfg, log: cfg.Logger, pending: map[string]*pending{}, watching: map[string]*watch{},
		finished: map[string]time.Time{}, wake: make(chan struct{}, 1), warned: map[string]bool{},
		commands: map[string]*waitingCommand{}, settledCommands: map[string]time.Time{},
	}
}

// Apply takes the messages of a desired-state snapshot. It never waits on a session: the work is Run's. A message
// the delivery already holds, or finished, is left alone, and a message it holds that the snapshot no longer
// lists has left the console's queue (expired, refused, or reported), so it is let go.
func (d *Delivery) Apply(_ context.Context, desired protocol.DesiredState) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.cfg.Now()
	listed := make(map[string]bool, len(desired.Messages))
	for _, item := range desired.Messages {
		listed[item.ID] = true
		if _, ok := d.pending[item.ID]; ok || d.watching[item.ID] != nil {
			continue
		}
		if _, ok := d.finished[item.ID]; ok {
			continue
		}
		age := time.Duration(item.AgeMs) * time.Millisecond
		d.pending[item.ID] = &pending{
			item: item, expires: now.Add(time.Duration(item.ExpireAfterMs)*time.Millisecond - age),
		}
	}
	for id := range d.pending {
		if !listed[id] {
			delete(d.pending, id)
		}
	}
	d.applyCommands(desired.Commands)
	select {
	case d.wake <- struct{}{}:
	default:
	}
	return nil
}

// Run delivers until the context ends.
func (d *Delivery) Run(ctx context.Context, host daemon.DeliveryHost, sessions daemon.SessionSource) error {
	d.mu.Lock()
	d.host, d.sessions = host, sessions
	d.mu.Unlock()
	if err := d.resume(ctx); err != nil {
		return fmt.Errorf("resume the messages handed off before this start: %w", err)
	}
	tick := time.NewTicker(d.cfg.Timing.D(stepEvery))
	defer tick.Stop()
	for {
		d.step(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-d.wake:
		case <-tick.C:
		}
	}
}

// resume loads the messages whose records say they were handed off and not admitted, and watches for them again.
func (d *Delivery) resume(ctx context.Context) error {
	items, err := d.host.AppliedWithPrefix(ctx, ledgerPrefix)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.resumeCommands(ctx); err != nil {
		return err
	}
	for _, item := range items {
		var rec record
		if json.Unmarshal([]byte(item.Outcome), &rec) != nil {
			continue
		}
		id := item.Key[len(ledgerPrefix):]
		switch rec.Phase {
		case phaseHandedOff:
			if d.watching[id] == nil {
				d.watching[id] = d.watchOf(id, rec)
			}
		case phaseDone:
			d.finished[id] = time.UnixMilli(item.At)
		}
	}
	return nil
}

func (d *Delivery) watchOf(id string, rec record) *watch {
	return &watch{
		id: id, rec: rec, tail: tail{path: rec.Path, offset: rec.Offset},
		expires: time.UnixMilli(rec.ExpiresAt).Add(admitGrace), since: d.cfg.Now(),
	}
}

// step does one pass over what the delivery holds.
func (d *Delivery) step(ctx context.Context) {
	rows := d.snapshot()
	now := d.cfg.Now()
	// A coordinator's command goes before any message to its lane: while it waits, the lane's messages wait too.
	held, typed := d.typeCommands(ctx, rows, now)
	if typed {
		// Typing a command takes seconds (the Enter, then the watch of the screen), and the command may have started
		// a turn or, as /clear does, the session's next generation. The messages are delivered from discovery's
		// snapshot after it, not the one read before it.
		rows, now = d.snapshot(), d.cfg.Now()
	}
	d.mu.Lock()
	var due []*pending
	for _, p := range d.pending {
		if !held[p.item.LaneID] {
			due = append(due, p)
		}
	}
	var watched []*watch
	for _, w := range d.watching {
		watched = append(watched, w)
	}
	d.mu.Unlock()
	for _, p := range due {
		if ctx.Err() != nil {
			return
		}
		d.deliver(ctx, p, rows, now)
	}
	for _, w := range watched {
		if ctx.Err() != nil {
			return
		}
		d.admit(ctx, w, rows, now)
	}
	d.collect(ctx, now)
}

// snapshot reads discovery's sessions, by lane.
func (d *Delivery) snapshot() map[string]protocol.SessionRow {
	rows := map[string]protocol.SessionRow{}
	if d.sessions == nil {
		return rows
	}
	list, _ := d.sessions.Snapshot()
	for _, row := range list {
		if row.LaneID != "" {
			rows[string(row.LaneID)] = row
		}
	}
	return rows
}

// collect forgets what finished long ago, in memory and in the journal, once an hour.
func (d *Delivery) collect(ctx context.Context, now time.Time) {
	d.mu.Lock()
	if now.Sub(d.lastGC) < d.cfg.Timing.D(time.Hour) {
		d.mu.Unlock()
		return
	}
	d.lastGC = now
	for id, at := range d.finished {
		if now.Sub(at) >= d.cfg.Timing.D(time.Hour) {
			delete(d.finished, id)
		}
	}
	for id, at := range d.settledCommands {
		// A command lives at most a day, so the console lists none settled longer ago.
		if now.Sub(at) >= d.cfg.Timing.D(25*time.Hour) {
			delete(d.settledCommands, id)
		}
	}
	host := d.host
	d.mu.Unlock()
	if _, err := host.PruneApplied(ctx, ledgerPrefix, now.Add(-forgetAfter)); err != nil && ctx.Err() == nil {
		d.log.Warn("old message records could not be pruned", "error", err)
	}
	if _, err := host.PruneApplied(ctx, commandPrefix, now.Add(-forgetAfter)); err != nil && ctx.Err() == nil {
		d.log.Warn("old command records could not be pruned", "error", err)
	}
	d.pruneFiles(now)
}

// report journals a message.report event for a message.
func (d *Delivery) report(ctx context.Context, item protocol.MessageItem, r protocol.MessageReport) error {
	r.MessageID = item.ID
	_, err := d.host.Emit(ctx, daemon.EventSpec{
		Type: "message.report", LaneID: item.LaneID, Generation: item.Generation, Data: r,
	})
	return err
}

// reportWaiting tells the console, once per message, why a message the session could take waits, so its sender and
// the owner can see it (message.waiting). newDraft marks the first message to wait for the session's unsent input,
// which is the one the owner is told about. It says whether the event was journaled.
func (d *Delivery) reportWaiting(ctx context.Context, item protocol.MessageItem, reason string, newDraft bool) bool {
	_, err := d.host.Emit(ctx, daemon.EventSpec{
		Type: protocol.EventMessageWaiting, LaneID: item.LaneID, Generation: item.Generation,
		Data: protocol.MessageWaiting{MessageID: item.ID, Reason: reason, NewDraft: newDraft},
	})
	if err != nil {
		d.log.Warn("message.waiting could not be journaled", "message", item.ID, "error", err)
		return false
	}
	return true
}

// waitsForInput says another message to the lane already waits for its unsent input: the same draft, which the
// owner was already told about. A draft's wait ends when its messages are delivered or expire.
func (d *Delivery) waitsForInput(lane string, except *pending) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.pending {
		if p != except && p.item.LaneID == lane && p.waitingReported {
			return true
		}
	}
	return false
}

func (d *Delivery) save(ctx context.Context, id string, rec record) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return d.host.SetApplied(ctx, ledgerPrefix+id, string(raw))
}

func (d *Delivery) load(ctx context.Context, id string) (record, bool, error) {
	outcome, ok, err := d.host.Applied(ctx, ledgerPrefix+id)
	if err != nil || !ok {
		return record{}, false, err
	}
	var rec record
	if err := json.Unmarshal([]byte(outcome), &rec); err != nil {
		return record{}, false, nil
	}
	return rec, true, nil
}

// finish ends a message: it leaves memory, and its record says how it ended.
func (d *Delivery) finish(ctx context.Context, id, outcome string) {
	rec := record{Phase: phaseDone, Outcome: outcome}
	if err := d.save(ctx, id, rec); err != nil && ctx.Err() == nil {
		d.log.Error("a message's record could not be written", "message", id, "error", err)
	}
	d.mu.Lock()
	delete(d.pending, id)
	delete(d.watching, id)
	d.finished[id] = d.cfg.Now()
	d.mu.Unlock()
}

// deliver takes one pending message one step on: reports that atcd has it, finds the session, and tries the
// routes.
func (d *Delivery) deliver(ctx context.Context, p *pending, rows map[string]protocol.SessionRow, now time.Time) {
	item := p.item
	if !p.consulted {
		if !d.consult(ctx, p) {
			return
		}
	}
	if now.After(p.expires) {
		// The console expires the message at the same moment, and says so.
		d.log.Info("a message expired before it was delivered", "message", item.ID, "lane", item.LaneID)
		d.finish(ctx, item.ID, "dropped")
		return
	}
	row, ok := rows[item.LaneID]
	if !ok || now.Before(p.nextTry) {
		// The session is not in discovery's snapshot yet, or a try failed a moment ago. A session that is gone is
		// settled by the console when it ends the lane.
		return
	}
	if row.State == protocol.StateEnded || row.Generation > item.Generation {
		d.refuse(ctx, p, protocol.ReasonGenerationEnded, "the session ended or started a new generation")
		return
	}
	if !p.fetched {
		files, err := d.fetch(ctx, item)
		if err != nil {
			d.fetchFailed(ctx, p, err, now)
			return
		}
		p.files, p.fetched = files, true
	}
	via, watchInfo, err := d.route(ctx, item, row, p.files)
	switch {
	case err == nil:
		d.handedOff(ctx, p, via, watchInfo, row)
	case errors.Is(err, errBusy):
		// Waiting for the session is not failing: only an unbroken run of failures counts toward giveUp.
		p.firstFailure = time.Time{}
		p.nextTry = now.Add(d.cfg.Timing.D(retryEvery))
		if errors.Is(err, errInputNotEmpty) && !p.waitingReported {
			p.waitingReported = d.reportWaiting(ctx, item, protocol.WaitingInputNotEmpty, !d.waitsForInput(item.LaneID, p))
		}
	default:
		d.failed(ctx, p, row, err, now)
	}
}

// consult reads the message's record the first time the delivery meets it, and reports at_worker when it is new.
// It returns false while the journal or the event queue cannot take it, so that the message is tried again.
func (d *Delivery) consult(ctx context.Context, p *pending) bool {
	id := p.item.ID
	rec, ok, err := d.load(ctx, id)
	if err != nil {
		d.log.Warn("a message's record cannot be read", "message", id, "error", err)
		return false
	}
	switch {
	case ok && rec.Phase == phaseDone:
		d.mu.Lock()
		delete(d.pending, id)
		d.finished[id] = d.cfg.Now()
		d.mu.Unlock()
		return false
	case ok && rec.Phase == phaseHandedOff:
		// Handed off before a restart: the watch for its admission takes over.
		d.mu.Lock()
		delete(d.pending, id)
		if d.watching[id] == nil {
			d.watching[id] = d.watchOf(id, rec)
		}
		d.mu.Unlock()
		return false
	case ok:
		p.taken = true
	default:
		if err := d.report(ctx, p.item, protocol.MessageReport{State: protocol.MessageAtWorker}); err != nil {
			d.log.Warn("at_worker could not be journaled", "message", id, "error", err)
			return false
		}
		if err := d.save(ctx, id, record{Phase: phaseTaken}); err != nil {
			d.log.Warn("a message's record cannot be written", "message", id, "error", err)
			return false
		}
		p.taken = true
	}
	p.consulted = true
	return true
}

// refuse ends a message that cannot be delivered, and tells the console.
func (d *Delivery) refuse(ctx context.Context, p *pending, reason, why string) {
	d.log.Warn("a message is refused", "message", p.item.ID, "lane", p.item.LaneID, "reason", reason, "why", why)
	if err := d.report(ctx, p.item, protocol.MessageReport{State: protocol.MessageRefused, Reason: reason}); err != nil {
		d.log.Warn("the refusal could not be journaled", "message", p.item.ID, "error", err)
		return
	}
	d.finish(ctx, p.item.ID, "refused")
}

// fetchFailed notes that the files of a message could not be fetched. After fetchTries the message is refused
// with attachment_unavailable: a recipient never gets a message without the files it names.
func (d *Delivery) fetchFailed(ctx context.Context, p *pending, err error, now time.Time) {
	p.fetchFailures++
	d.log.Warn("the files of a message could not be fetched", "message", p.item.ID, "lane", p.item.LaneID, "try", p.fetchFailures, "error", err)
	if p.fetchFailures >= fetchTries {
		d.refuse(ctx, p, protocol.ReasonAttachmentUnavailable, err.Error())
		return
	}
	p.nextTry = now.Add(d.cfg.Timing.D(retryEvery) << (p.fetchFailures - 1))
}

// failed notes a route that failed. A message that no route has taken for giveUp is refused.
func (d *Delivery) failed(ctx context.Context, p *pending, row protocol.SessionRow, err error, now time.Time) {
	if p.firstFailure.IsZero() {
		p.firstFailure = now
	}
	p.nextTry = now.Add(d.cfg.Timing.D(retryEvery))
	if text := err.Error(); text != p.lastFailure {
		p.lastFailure = text
		d.log.Warn("a message could not be delivered yet", "message", p.item.ID, "lane", p.item.LaneID, "provider", row.Provider, "error", err)
	}
	if now.Sub(p.firstFailure) < d.cfg.Timing.D(giveUp) {
		return
	}
	reason := protocol.ReasonUndeliverable
	if errors.Is(err, errNoRoute) {
		reason = protocol.ReasonChannelUnavailable
	}
	d.refuse(ctx, p, reason, err.Error())
}
