package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

const (
	// publishSettle is how long atcd waits after the first new event before it uploads, so a burst of changes
	// is one upload (worker-protocol.md, "Event upload"; RopeShift's publishSettle).
	publishSettle = time.Second
	// rejoinPoll is how often atcd looks for a new credential after the console refused its own.
	rejoinPoll = 10 * time.Second
	// maxBatchBytes bounds the payload of one upload, well under the 1 MiB a request may be.
	maxBatchBytes = protocol.MaxBodyBytes / 2
)

// The reasons an epoch ends. The first two are not failures of atcd: the console decided.
var (
	errStaleEpoch        = errors.New("the console says this epoch is stale")
	errCredentialRefused = errors.New("the console refused the machine's credential")
	// errRejoined says the machine joined again while atcd waited, so atcd stops and the service manager starts it
	// with the new identity.
	errRejoined = errors.New("the machine joined again")
)

// linkLoop is the link of one atcd process to the console: it opens a session, keeps it with heartbeats, reads
// desired state, uploads the journal, and does all of it again after any failure (worker-protocol.md, "Open a
// session and negotiate" to "Retry, backoff and sleep"). atcd keeps running sessions whatever the console does, so
// the loop retries every failure and ends only for what no retry can cure: a protocol the console does not accept
// (status 3), a second process of the machine (status 4), or its own context.
type linkLoop struct {
	log     *slog.Logger
	timing  Timing
	now     func() time.Time
	paths   Paths
	version string

	link       link.Link
	identity   Identity
	credential string

	journal *journal.Journal
	queue   *Queue
	machine *Machine
	source  SessionSource
	handler DesiredHandler
	state   *linkState

	// wake carries a token when the machine woke from sleep.
	wake <-chan struct{}

	projects     atomic.Pointer[[]protocol.ProjectRef]
	worktreeRoot atomic.Pointer[desiredRoot]
	// registry carries a token when a desired state changed the project registry, for the checkouts watcher.
	registry chan struct{}
	// cursor is the console's high-water mark as atcd knows it: every event up to it is confirmed.
	cursor atomic.Int64
	// heldRev is the desired-state revision atcd has applied.
	heldRev atomic.Int64
}

// run keeps the link until the context ends or the console makes atcd stop. It returns nil for a context that
// ended, an *ExitError for a status, and errRejoined when the machine joined again.
func (l *linkLoop) run(ctx context.Context) error {
	var lastStale time.Time
	for {
		session, err := l.open(ctx)
		if ctx.Err() != nil {
			return nil
		}
		switch {
		case err == nil:
		case errors.Is(err, errCredentialRefused):
			if err := l.parkUntilRejoined(ctx); err != nil {
				return err
			}
			continue
		default:
			return err
		}
		cause := l.runEpoch(ctx, session)
		if ctx.Err() != nil {
			return nil
		}
		switch {
		case errors.Is(cause, errStaleEpoch):
			now := l.now()
			if !lastStale.IsZero() && now.Sub(lastStale) < l.timing.D(protocol.StaleEpochWindow) {
				return exitf(ExitDuplicateProcess,
					"the console says this session is stale twice within %s: another atcd of this machine is running", protocol.StaleEpochWindow)
			}
			lastStale = now
			l.log.Warn("the console opened a newer epoch for this machine; opening a new session")
		case errors.Is(cause, errCredentialRefused):
			if err := l.parkUntilRejoined(ctx); err != nil {
				return err
			}
		default:
			var exit *ExitError
			if errors.As(cause, &exit) {
				return exit
			}
			l.log.Error("the link ended", "error", cause)
		}
	}
}

// features are what this atcd names at session open (worker-protocol.md, "Open a session and negotiate"), which tells
// the console what it may send: `handles` (handle addresses, and the handle on a launch item), `launch_options` (a
// launch item's add_dirs and codex_config), `terminals` (the terminals item and machine terminals) and `tmux_rename`
// (the tmux_renames item), `owner_override` (a launch item with owner_override while it reports no capacity) and `work`
// (work relays, BEADS_ACTOR and atc progress), and `folders` (a launch's folders, the registry's folders and folder
// relays), `files` (files relays), `roles` (a launch item whose role is a project role's slug) and `terminal_files`
// (the file_deliveries item), `launch_effort` (the effort flag), `provider_login` (providers and login relays),
// `checkouts` (the report's checkouts and clone relays), `all_permission_modes` (every provider permission mode) and
// `command_enter` (the pane relay's guarded Enter on a command left unsent), in
// KnownFeatures order.
func features() []string {
	return []string{
		protocol.FeatureHandles,
		protocol.FeatureLaunchOptions,
		protocol.FeatureTerminals,
		protocol.FeatureTmuxRename,
		protocol.FeatureIdleWorkerStops,
		protocol.FeatureOwnerOverride,
		protocol.FeatureWork,
		protocol.FeatureFolders,
		protocol.FeatureFiles,
		protocol.FeatureRoles,
		protocol.FeatureTerminalFiles,
		protocol.FeatureLaunchEffort,
		protocol.FeatureProviderLogin,
		protocol.FeatureCheckouts,
		protocol.FeatureAllPermissionModes,
		protocol.FeatureCommandEnter,
	}
}

// open opens a session, and retries with backoff until it works. It returns errCredentialRefused when the console
// refuses the credential, and an *ExitError when the console accepts none of atcd's protocol versions.
func (l *linkLoop) open(ctx context.Context) (protocol.SessionResponse, error) {
	backoff := link.Backoff{}
	for {
		if ctx.Err() != nil {
			return protocol.SessionResponse{}, ctx.Err()
		}
		request := protocol.SessionRequest{
			Protocol: protocol.Version, LabdVersion: l.version, Manifest: l.machine.Manifest(ctx), Features: features(),
		}
		response, err := l.link.OpenSession(ctx, request)
		if err == nil {
			if err := l.adopt(ctx, response); err != nil {
				l.log.Error("the journal cannot follow the console's session", "error", err)
				return protocol.SessionResponse{}, err
			}
			return response, nil
		}
		decision := link.Classify(err)
		switch decision.Action {
		case link.ActionCanceled:
			return protocol.SessionResponse{}, ctx.Err()
		case link.ActionStopCalls:
			return protocol.SessionResponse{}, errCredentialRefused
		case link.ActionExitProtocol:
			return protocol.SessionResponse{}, exitf(ExitProtocol,
				"the console does not accept this atcd's protocol: atcd speaks %d, the console accepts %d to %d",
				decision.Worker, decision.Oldest, decision.Newest)
		}
		l.noteFailure("open a session", err)
		wake := l.wake
		woken, alive := waitOrWake(ctx, l.timing.D(backoff.Failure(err)), wake)
		if !alive {
			return protocol.SessionResponse{}, ctx.Err()
		}
		if woken {
			backoff.Reset()
		}
	}
}

// adopt makes the journal and the cursor follow a session that just opened: events are numbered above the
// console's high-water mark, and what the console holds is confirmed, so that what it lost is sent again.
func (l *linkLoop) adopt(ctx context.Context, response protocol.SessionResponse) error {
	if err := l.journal.Seed(ctx, response.EventsHighWater); err != nil {
		return err
	}
	if err := l.journal.Confirm(ctx, response.EventsHighWater); err != nil {
		return err
	}
	l.cursor.Store(response.EventsHighWater)
	l.state.confirmed.Store(response.EventsHighWater)
	l.queue.SetEpoch(response.Epoch)
	l.state.opened(response.Epoch, response.Protocol)
	l.log.Info("session opened", "epoch", response.Epoch, "protocol", response.Protocol, "desired_rev", response.DesiredRev,
		"events_high_water", response.EventsHighWater)
	return nil
}

// noteFailure logs a failed call: the first of a run of failures at warn, the rest at debug, so an absent console
// does not fill the log.
func (l *linkLoop) noteFailure(what string, err error) {
	if l.state.failed(err) {
		l.log.Warn("the console is not answering; retrying with backoff", "call", what, "error", err)
		return
	}
	l.log.Debug("call failed", "call", what, "error", err)
}

// parkUntilRejoined stops every call to the console, as the protocol says for a refused credential, and waits
// for the owner to join again. The sessions on the machine run on, and the local socket and the telemetry
// receiver go on. It returns errRejoined once the identity or the credential changed.
func (l *linkLoop) parkUntilRejoined(ctx context.Context) error {
	l.state.refused()
	l.log.Error("machine credential refused: join again with `atcd join <join-string>` after removing the identity and credential files",
		"identity", l.paths.Identity, "credential", l.paths.Credential)
	for {
		if err := link.Sleep(ctx, l.timing.D(rejoinPoll)); err != nil {
			return nil
		}
		identity, credential, err := l.paths.LoadIdentity()
		if err != nil {
			continue
		}
		if identity != l.identity || credential != l.credential {
			l.log.Info("the machine joined again; stopping so that the service manager starts atcd with the new identity")
			return errRejoined
		}
	}
}

// waitOrWake waits for d, and reports whether the wait ended because of a wake and whether the context is still alive.
func waitOrWake(ctx context.Context, d time.Duration, wake <-chan struct{}) (woken, alive bool) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, false
	case <-wake:
		return true, true
	case <-timer.C:
		return false, true
	}
}

// epochRun is one open session: the goroutines that keep it, and what they share.
type epochRun struct {
	*linkLoop
	session  protocol.SessionResponse
	interval time.Duration
	ctx      context.Context
	cancel   context.CancelCauseFunc

	// Each channel holds one token and is read by one goroutine.
	beatNow, watchNow, uploadNow, syncDesired chan struct{}

	// beatsSinceSnapshot counts answered heartbeats since the last snapshot; it starts due.
	beatsSinceSnapshot int

	// order keeps a snapshot in the journal's order: a heartbeat holds it from the moment it takes a snapshot until
	// the console answers, and an upload holds it while it is sent. So the console has applied a snapshot before
	// any event journaled after the snapshot was taken reaches it. Without it, the session.ended of a session that
	// the snapshot still lists could overtake the heartbeat, and the snapshot would then start a new lane for the
	// process that just ended (worker-protocol.md, "Heartbeat").
	order sync.Mutex
}

// runEpoch keeps a session until the context ends or the session cannot go on, and returns why.
func (l *linkLoop) runEpoch(parent context.Context, session protocol.SessionResponse) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	interval := l.timing.D(time.Duration(session.HeartbeatMs) * time.Millisecond)
	e := &epochRun{
		linkLoop: l, session: session, interval: interval, ctx: ctx, cancel: cancel,
		beatNow: make(chan struct{}, 1), watchNow: make(chan struct{}, 1), uploadNow: make(chan struct{}, 1), syncDesired: make(chan struct{}, 1),
		beatsSinceSnapshot: protocol.SnapshotEveryBeats,
	}
	// The first report goes with the first heartbeat, and the first read of desired state starts at once: atcd
	// holds no revision yet.
	e.measureOnce()
	signal(e.syncDesired)

	var wg sync.WaitGroup
	for _, run := range []func(){e.heartbeats, e.watch, e.desired, e.uploads, e.measure, e.wakes} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run()
		}()
	}
	<-ctx.Done()
	wg.Wait()
	return context.Cause(ctx)
}

// fail handles the error of a call the way the protocol says, and returns the decision. A refusal that ends
// the session cancels the epoch, so every goroutine of it stops.
func (e *epochRun) fail(what string, err error) link.Decision {
	decision := link.Classify(err)
	switch decision.Action {
	case link.ActionCanceled:
		return decision
	case link.ActionReopen:
		e.cancel(errStaleEpoch)
	case link.ActionStopCalls:
		e.cancel(errCredentialRefused)
	case link.ActionExitProtocol:
		e.cancel(exitf(ExitProtocol, "the console does not accept this atcd's protocol: atcd speaks %d, the console accepts %d to %d",
			decision.Worker, decision.Oldest, decision.Newest))
	case link.ActionDrop:
		e.log.Error("the console refused a request as invalid; it is not sent again unchanged", "call", what, "error", err)
	case link.ActionResend, link.ActionHalve:
		// The console answered, and asked for another batch. The link is as good as before.
		e.log.Debug("the console asked for another batch", "call", what, "error", err)
	default:
		e.noteFailure(what, err)
	}
	return decision
}

// heartbeats sends a heartbeat every interval, and after a failure waits as the backoff says.
func (e *epochRun) heartbeats() {
	backoff := link.Backoff{}
	var wait time.Duration
	for {
		woken, alive := waitOrWake(e.ctx, wait, e.beatNow)
		if !alive {
			return
		}
		if woken {
			backoff.Reset()
		}
		wait = e.beat(&backoff)
	}
}

// beat sends one heartbeat and returns how long to wait before the next.
func (e *epochRun) beat(backoff *link.Backoff) time.Duration {
	request := protocol.HeartbeatRequest{
		Epoch: e.session.Epoch, Protocol: e.session.Protocol, Nonce: protocol.NewULID(),
		DesiredRev: e.heldRev.Load(), EventsThrough: e.cursor.Load(),
	}
	report, reportID := e.machine.PendingReport()
	request.Report = report
	due := e.beatsSinceSnapshot >= protocol.SnapshotEveryBeats
	if due {
		e.order.Lock()
		request.Snapshot = e.snapshot()
	}
	response, err := e.link.Heartbeat(e.ctx, request)
	if due {
		e.order.Unlock()
	}
	if err != nil {
		e.fail("heartbeat", err)
		return e.timing.D(backoff.Failure(err))
	}
	backoff.Reset()
	e.state.heartbeatOK()
	if request.Snapshot != nil {
		// The heartbeat that carried it counts, so the next one comes three beats after.
		e.beatsSinceSnapshot = 1
	} else {
		e.beatsSinceSnapshot++
	}
	switch {
	case response.ReportError != "":
		e.log.Warn("the console did not keep the resource report; it is sent again", "reason", response.ReportError)
	case reportID != 0:
		e.machine.ReportDelivered(reportID)
	}
	e.source.AssignLanes(response.ValidLanes())
	if response.DesiredRev > e.heldRev.Load() {
		signal(e.syncDesired)
	}
	signal(e.uploadNow)
	return e.interval
}

// snapshot returns the session snapshot of the heartbeat, or nil when it must not be sent: the source has not
// seen the whole machine yet, or one of its rows is malformed. A partial snapshot is worse than none, because the
// console ends every lane of the machine that the snapshot leaves out.
func (e *epochRun) snapshot() *protocol.SessionSnapshot {
	rows, complete := e.source.Snapshot()
	if !complete {
		return nil
	}
	if rows == nil {
		rows = []protocol.SessionRow{}
	}
	for i, row := range rows {
		if err := row.Validate(); err != nil {
			e.log.Error("session discovery reported a malformed row; no snapshot is sent this time", "row", i, "pid", row.PID, "error", err)
			return nil
		}
	}
	return &protocol.SessionSnapshot{Sessions: rows}
}

// watch keeps the revision stream open. A lost hint costs latency and never correctness, because the heartbeat
// carries the revision as well.
func (e *epochRun) watch() {
	backoff := link.Backoff{}
	for e.ctx.Err() == nil {
		streamCtx, stop := context.WithCancel(e.ctx)
		hints, err := e.link.Watch(streamCtx, e.session.Epoch, e.heldRev.Load())
		if err != nil {
			stop()
			e.fail("watch", err)
			if !e.pause(e.timing.D(backoff.Failure(err)), e.watchNow, &backoff) {
				return
			}
			continue
		}
		started := e.now()
		woke := e.follow(hints, stop)
		stop()
		if woke {
			backoff.Reset()
			continue
		}
		if e.now().Sub(started) > e.timing.D(30*time.Second) {
			backoff.Reset()
		}
		if !e.pause(e.timing.D(backoff.Next()), e.watchNow, &backoff) {
			return
		}
	}
}

// pause waits, and resets the backoff when the machine woke meanwhile. It returns false when the context ended.
func (e *epochRun) pause(d time.Duration, wake <-chan struct{}, backoff *link.Backoff) bool {
	woken, alive := waitOrWake(e.ctx, d, wake)
	if woken {
		backoff.Reset()
	}
	return alive
}

// follow reads hints until the stream ends, and says whether it was cut short by a wake from sleep.
func (e *epochRun) follow(hints <-chan int64, stop context.CancelFunc) (woke bool) {
	for {
		select {
		case rev, ok := <-hints:
			if !ok {
				return false
			}
			if rev > e.heldRev.Load() {
				signal(e.syncDesired)
			}
		case <-e.watchNow:
			stop()
			return true
		case <-e.ctx.Done():
			return false
		}
	}
}

// desired reads desired state when something says there is a new revision.
func (e *epochRun) desired() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.syncDesired:
			e.syncOnce()
		}
	}
}

// syncOnce reads desired state once and applies it. A failure leaves the held revision where it was, so the next
// heartbeat, which carries the console's revision, asks again.
func (e *epochRun) syncOnce() {
	desired, err := e.link.Desired(e.ctx, e.session.Epoch, e.heldRev.Load())
	if err != nil {
		e.fail("read desired state", err)
		return
	}
	clean, dropped := desired.Sanitize()
	for _, reason := range dropped {
		e.log.Warn("dropped an item of desired state that failed validation", "rev", clean.Rev, "reason", reason)
	}
	if !clean.Unchanged {
		root := desiredRoot{}
		if clean.WorktreeRoot != nil {
			root = desiredRoot{root: *clean.WorktreeRoot, named: true}
			if root.root != "" && (protocol.ValidateWorktreeRoot(root.root) != nil || root.root[0] != '/') {
				e.log.Error("invalid worktree root in desired state")
				return
			}
		}
		e.worktreeRoot.Store(&root)
		projects := clean.Projects
		e.projects.Store(&projects)
		select {
		case e.registry <- struct{}{}:
		default:
		}
		if err := e.handler.Apply(e.ctx, clean); err != nil {
			if e.ctx.Err() == nil {
				e.log.Error("desired state was not applied; it is read again at the next heartbeat", "rev", clean.Rev, "error", err)
			}
			return
		}
	}
	e.heldRev.Store(clean.Rev)
	e.state.desiredRev.Store(clean.Rev)
}

// measure measures the machine every interval, so that each heartbeat carries a fresh report.
func (e *epochRun) measure() {
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			e.measureOnce()
		}
	}
}

// measureOnce measures the machine and journals a change of its availability.
func (e *epochRun) measureOnce() {
	running := 0
	rows, _ := e.source.Snapshot()
	for _, row := range rows {
		if row.State != protocol.StateEnded {
			running++
		}
	}
	availability := e.machine.Measure(e.ctx, time.Duration(e.session.HeartbeatMs)*time.Millisecond, running)
	if !availability.Changed {
		return
	}
	_, err := e.queue.Emit(e.ctx, EventSpec{
		Type: protocol.EventMachineAvailabilityChanged,
		Data: protocol.MachineAvailabilityChanged{Available: availability.Capacity.Available, Reasons: availability.Capacity.Reasons},
	})
	if err != nil && e.ctx.Err() == nil {
		e.log.Error("a change of the machine's availability could not be journaled", "error", err)
	}
}

// wakes turns a wake from sleep into what the spec asks for: drop the watch stream and reconnect it, heartbeat
// at once, and upload. The epoch is not reopened unless the console answers stale_epoch.
func (e *epochRun) wakes() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.wake:
			e.log.Info("the machine woke from sleep; reconnecting")
			signal(e.beatNow)
			signal(e.watchNow)
			signal(e.uploadNow)
		}
	}
}

// errNoProgress says the console answered an upload without moving its high-water mark.
var errNoProgress = errors.New("the console answered an upload without moving its high-water mark")

// uploads sends the journal to the console: after each heartbeat, and a second after the first new event so a
// burst of changes is one upload.
func (e *epochRun) uploads() {
	backoff := link.Backoff{}
	size := protocol.MaxBatchEvents
	var retryAt time.Time
	for {
		immediate := false
		select {
		case <-e.ctx.Done():
			return
		case <-e.queue.Wake():
			settled, stop := e.timing.newSettleTimer()
			select {
			case <-e.ctx.Done():
				stop()
				return
			case <-e.uploadNow:
				immediate = true
			case <-settled:
			}
			stop()
		case <-e.uploadNow:
			immediate = true
		}
		if wait := retryAt.Sub(e.now()); !immediate && wait > 0 {
			woken, alive := waitOrWake(e.ctx, wait, e.uploadNow)
			if !alive {
				return
			}
			if woken {
				backoff.Reset()
			}
		}
		if err := e.drain(&size); err != nil {
			if e.ctx.Err() != nil {
				return
			}
			retryAt = e.now().Add(e.timing.D(backoff.Failure(err)))
			continue
		}
		backoff.Reset()
		retryAt = time.Time{}
	}
}

// drain uploads everything the console has not confirmed, in batches, and returns the first error that makes it
// stop. size is the batch size: it halves when the console says a batch is too large and doubles back after
// every upload that works.
//
// It uploads up to the journal's head as it was when the drain began. Events journaled during the drain wake the
// uploader again, which waits out the settle window, so a burst that trickles in while an upload is on the wire is
// still one upload and not one per round trip.
func (e *epochRun) drain(size *int) error {
	head, err := e.journal.Head(e.ctx)
	if err != nil {
		if e.ctx.Err() == nil {
			e.log.Error("the journal cannot be read", "error", err)
		}
		return err
	}
	for {
		cursor := e.cursor.Load()
		if cursor >= head {
			return nil
		}
		events, err := e.journal.Pending(e.ctx, cursor, *size, maxBatchBytes)
		if err != nil {
			if e.ctx.Err() == nil {
				e.log.Error("the journal cannot be read", "error", err)
			}
			return err
		}
		if len(events) == 0 {
			return nil
		}
		if first := events[0].Seq; first > cursor+1 {
			// The journal no longer holds what the console lacks, which is what a console restored from a backup
			// older than the journal's retention does. Markers keep the sequence gapless.
			e.log.Warn("the journal lacks events the console has not stored; filling the gap with markers", "from", cursor+1, "to", first-1)
			if err := e.journal.FillGap(e.ctx, cursor+1, first-1); err != nil {
				return err
			}
			continue
		}
		e.order.Lock()
		reply, err := e.link.Upload(e.ctx, protocol.UploadRequest{Epoch: e.session.Epoch, Events: events})
		e.order.Unlock()
		if err != nil {
			if retry, err := e.uploadFailed(events, cursor, err, size); !retry {
				return err
			}
			continue
		}
		if reply.HighWater <= cursor {
			return errNoProgress
		}
		if err := e.confirm(reply.HighWater); err != nil {
			return err
		}
		if len(reply.Rejected) > 0 {
			e.log.Warn("the console rejected events; they count as answered", "count", len(reply.Rejected),
				"first_seq", reply.Rejected[0].Seq, "detail", reply.Rejected[0].Detail)
		}
		e.source.AssignLanes(reply.ValidLanes())
		*size = min(protocol.MaxBatchEvents, *size*2)
	}
}

// confirm records the console's high-water mark in the journal and the cursor.
func (e *epochRun) confirm(highWater int64) error {
	if err := e.journal.Confirm(e.ctx, highWater); err != nil {
		return err
	}
	e.cursor.Store(highWater)
	e.state.confirmed.Store(highWater)
	return nil
}

// uploadFailed applies the protocol's answer to a refused upload. It returns true when the batch should be built
// again, and false with the error that ends this attempt.
func (e *epochRun) uploadFailed(events []protocol.Event, cursor int64, err error, size *int) (retry bool, _ error) {
	decision := e.fail("upload events", err)
	switch decision.Action {
	case link.ActionResend:
		// The console stores events only from its high-water mark on, and says where that is: send from there.
		if decision.HighWater == cursor {
			return false, fmt.Errorf("the console reports high-water mark %d and refuses events from %d: %w", cursor, cursor+1, err)
		}
		if confirmErr := e.confirm(decision.HighWater); confirmErr != nil {
			return false, confirmErr
		}
		return true, nil
	case link.ActionHalve:
		if len(events) > 1 {
			*size = max(1, len(events)/2)
			return true, nil
		}
		// One event the console will not take at any size can never be sent. Its content is lost and its place
		// is kept, so that the events behind it are not held back for good. A marker is as small as an event gets,
		// so a console that refuses one has a limit that no event can meet, and replacing it again would only spin.
		if isMarker(events[0]) {
			return false, fmt.Errorf("the console refuses even a marker of %d bytes: %w", len(events[0].Data), err)
		}
		e.log.Error("an event is too large to send; it is replaced by a marker", "seq", events[0].Seq, "type", events[0].Type)
		if neutralizeErr := e.journal.Neutralize(e.ctx, events[0].Seq); neutralizeErr != nil {
			return false, neutralizeErr
		}
		return true, nil
	}
	return false, err
}

// isMarker says whether an event is a dropped marker.
func isMarker(event protocol.Event) bool {
	if event.Type != protocol.EventUsageMinute {
		return false
	}
	var minute protocol.UsageMinute
	return json.Unmarshal(event.Data, &minute) == nil && minute.Dropped
}

// desiredRoot is the worktree root of the last desired state: named is false when the console sent none, as one that
// predates configured roots does, and root is "" when the machine has none.
type desiredRoot struct {
	root  string
	named bool
}
