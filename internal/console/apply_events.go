package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// applyEvent applies one uploaded event inside the batch's transaction. It returns a rejection for an event the
// console will not take, which is answered and still counts toward the high-water mark; an error is the console's
// own failure and ends the batch. Each event runs in a savepoint, so a refused one leaves no trace and the events
// beside it are applied.
func (a *applier) applyEvent(ctx context.Context, tx *store.Tx, ev protocol.Event) (*protocol.UploadRejection, error) {
	if err := ev.ValidateUpload(); err != nil {
		return &protocol.UploadRejection{Seq: ev.Seq, Status: protocol.UploadInvalid, Detail: err.Error()}, nil
	}
	info, _ := protocol.Lookup(ev.Type)
	payload, err := ev.Payload()
	if err != nil {
		return &protocol.UploadRejection{Seq: ev.Seq, Status: protocol.UploadInvalid, Detail: err.Error()}, nil
	}
	var res rowResult
	err = tx.Try(ctx, func(tx *store.Tx) error {
		var err error
		res, err = a.dispatch(ctx, tx, ev, info, payload)
		return err
	})
	if err != nil {
		detail, ok := refusalDetail(err)
		if !ok {
			return nil, err
		}
		a.c.log.Warn("uploaded event refused", "machine", a.machine.Name, "seq", ev.Seq, "type", ev.Type, "reason", detail)
		return &protocol.UploadRejection{Seq: ev.Seq, Status: protocol.UploadInvalid, Detail: detail}, nil
	}
	a.record(res)
	return nil, nil
}

// dispatch applies a validated event by the way the catalog says it is written: row reports are applied and not
// stored, rollups are added to their minute, and facts are stored and then applied.
func (a *applier) dispatch(ctx context.Context, tx *store.Tx, ev protocol.Event, info protocol.EventInfo, payload any) (rowResult, error) {
	switch p := payload.(type) {
	case *protocol.SessionRow:
		row, err := a.rowOf(ev, *p)
		if err != nil {
			return rowResult{}, err
		}
		return a.applyRow(ctx, tx, row, nil)
	case *protocol.SessionEnded:
		row, err := a.rowOf(ev, p.SessionRow)
		if err != nil {
			return rowResult{}, err
		}
		return a.applyRow(ctx, tx, row, &p.SessionEndInfo)
	case *protocol.UsageMinute:
		return rowResult{}, a.applyRollup(ctx, tx, ev, p)
	}
	if info.Writer != protocol.WriterFact {
		return rowResult{}, refuse("type %s is not one a machine uploads", ev.Type)
	}
	return rowResult{}, a.applyFact(ctx, tx, ev, payload)
}

// rowOf checks that a row report and its envelope agree on the lane, and fills the lane of the row from the
// envelope when the row has none.
func (a *applier) rowOf(ev protocol.Event, row protocol.SessionRow) (protocol.SessionRow, error) {
	switch {
	case ev.LaneID == "":
	case row.LaneID == "":
		row.LaneID = ev.LaneID
	case row.LaneID != ev.LaneID:
		return row, refuse("the row and the event name different lanes")
	}
	return row, nil
}

// keep appends the uploaded event to the log. It reports false when the log already holds it, by ID or by the
// machine's sequence number, and the event then has been applied before.
func (a *applier) keep(ctx context.Context, tx *store.Tx, ev protocol.Event, data any) (bool, error) {
	subject, err := ev.SubjectOf(a.machine.ID)
	if err != nil {
		return false, refuse("%s", err.Error())
	}
	occurred := ev.OccurredAt
	_, inserted, err := tx.AppendUploadedEvent(ctx, store.NewEvent{
		ID: ev.ID, Type: ev.Type, Actor: a.actor(), Subject: store.Subject{Kind: subject.Kind, ID: subject.ID},
		Data: data, OccurredAt: &occurred, SourceMachineID: a.machine.ID, SourceSeq: ev.Seq,
	})
	return inserted, err
}

// owned loads a session and refuses it when it belongs to another machine: a daemon reports about its own
// machine's sessions only.
func (a *applier) owned(ctx context.Context, tx *store.Tx, laneID string) (store.Session, error) {
	s, err := tx.GetSession(ctx, laneID)
	if err != nil {
		return store.Session{}, err
	}
	if s.MachineID != a.machine.ID {
		return store.Session{}, refuse("the session belongs to another machine")
	}
	return s, nil
}

// applyFact stores a fact a daemon reported and applies it. The event is stored first and applied only when it
// was new; both happen in the savepoint of the event, so a fact that cannot be applied is not stored either.
func (a *applier) applyFact(ctx context.Context, tx *store.Tx, ev protocol.Event, payload any) error {
	var data any = ev.Data
	switch p := payload.(type) {
	case *protocol.ProcessExited:
		// The pane's lines are redacted before the event is stored or a notice quotes them.
		p.ScreenTail = redactTail(p.ScreenTail)
		data = *p
	case *protocol.LaunchFailed:
		p.ScreenTail = redactTail(p.ScreenTail)
		p.Detail = redactTail(p.Detail)
		data = *p
	}
	if report, ok := payload.(*protocol.MessageReport); ok {
		// message.changed drops the reply so that message retention decides how long text lives, and so does
		// the stored report: the reply goes to the message row alone.
		trimmed := *report
		trimmed.Reply = ""
		data = trimmed
	}
	inserted, err := a.keep(ctx, tx, ev, data)
	if err != nil || !inserted {
		return err
	}
	switch p := payload.(type) {
	case protocol.FileDeliveryEvent:
		return tx.ApplyFileDeliveryFact(ctx, a.machine.ID, string(ev.LaneID), p)
	case protocol.TerminalEvent:
		if ev.LaneID != "" {
			return refuse("a terminal fact cannot name a lane")
		}
		return tx.ApplyTerminalFact(ctx, a.machine.ID, p)
	case *protocol.LaunchStarted:
		return a.launchStarted(ctx, tx, ev, p)
	case *protocol.LaunchFailed:
		s, err := tx.GetSessionByLaunchID(ctx, p.LaunchID)
		if err != nil {
			return err
		}
		if s.MachineID != a.machine.ID {
			return refuse("the launch belongs to another machine")
		}
		cur, changed, err := tx.FailLaunch(ctx, p.LaunchID, p.Code, ev.OccurredAt)
		if err != nil {
			return err
		}
		if changed {
			return a.tellLaunchFailure(ctx, tx, cur, p)
		}
		if p.Code != protocol.LaunchExitedAtStart || cur.State == store.StateEnded {
			return nil
		}
		// A CLI that exits at start has been reported as started before: atcd reads the pane at 2, 5, 15 and 30
		// seconds after it. Its process is gone, so the launch ends as failed and not as an exit (terminal.md,
		// "Failure cases").
		cur, changed, err = tx.EndSession(ctx, cur.LaneID, store.EndParams{
			Reason: store.EndLaunchFailed, ExitCode: p.ExitCode, At: ev.OccurredAt, Source: store.StateSourceProcess, Actor: a.actor(),
		})
		if err == nil && changed {
			return a.tellLaunchFailure(ctx, tx, cur, p)
		}
		return err
	case *protocol.ProviderSessionBound:
		if _, err := a.owned(ctx, tx, string(ev.LaneID)); err != nil {
			return err
		}
		_, err := tx.BindProviderSession(ctx, string(ev.LaneID), p.Generation, p.ProviderSessionID)
		return err
	case *protocol.SessionUnbound:
		_, err := a.owned(ctx, tx, string(ev.LaneID))
		return err
	case *protocol.SessionStopped:
		if _, err := a.owned(ctx, tx, string(ev.LaneID)); err != nil {
			return err
		}
		_, _, err := tx.EndSession(ctx, string(ev.LaneID), store.EndParams{
			Reason: p.EndReason, ExitCode: p.ExitCode, Signal: p.Signal, At: ev.OccurredAt,
			Source: store.StateSourceProcess, Actor: a.actor(),
		})
		return err
	case *protocol.WorktreeRemoved:
		return a.worktree(ctx, tx, ev, true)
	case *protocol.WorktreeKept:
		return a.worktree(ctx, tx, ev, false)
	case *protocol.ProcessExited:
		return a.processExited(ctx, tx, ev, p)
	case *protocol.DialogWaiting:
		return a.dialogWaiting(ctx, tx, p)
	case *protocol.MessageReport:
		return a.messageReport(ctx, tx, p)
	case *protocol.MessageWaiting:
		return a.messageWaiting(ctx, tx, p)
	case *protocol.CommandFailed:
		target, err := a.owned(ctx, tx, string(ev.LaneID))
		if err != nil {
			return err
		}
		pending, err := tx.GetPendingCommand(ctx, string(ev.LaneID))
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if pending.ID != p.CommandID {
			return nil
		}
		deleted, err := tx.SettleTypedCommand(ctx, string(ev.LaneID), p.CommandID)
		if err != nil || !deleted {
			return err
		}
		a.typed = append(a.typed, [2]string{string(ev.LaneID), p.CommandID})
		requester, err := tx.GetSession(ctx, pending.QueuedByLaneID)
		if errors.Is(err, store.ErrNotFound) {
			requester = store.Session{LaneID: pending.QueuedByLaneID}
		} else if err != nil {
			return err
		}
		toRequester, toOwner := UnconfirmedCommandNotices(p.Command, p.CommandID, requester, target)
		for _, notice := range []store.NewMessage{
			{Address: protocol.AddressLane + pending.QueuedByLaneID, ToLaneID: pending.QueuedByLaneID, Body: toRequester, Class: store.ClassWake},
			{Address: protocol.AddressOwner, Body: toOwner, AboutLaneID: target.LaneID},
		} {
			seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
			if err != nil {
				return err
			}
			notice.FromKind, notice.FromID, notice.SenderSeq, notice.Kind = store.FromSystem, store.SystemActor.ID, seq, store.MsgNotice
			if _, _, err := tx.CreateMessage(ctx, notice); err != nil {
				return err
			}
		}
		return nil
	case *protocol.CommandTyped:
		if _, err := a.owned(ctx, tx, string(ev.LaneID)); err != nil {
			return err
		}
		// The lane's pending command goes, unless a newer one replaced it meanwhile; the event stays either way.
		deleted, err := tx.SettleTypedCommand(ctx, string(ev.LaneID), p.CommandID)
		if deleted && err == nil {
			a.typed = append(a.typed, [2]string{string(ev.LaneID), p.CommandID})
		}
		return err
	case *protocol.CommandWaiting:
		// Kept in memory by the coordinators module, which tells the coordinator past the wait bound; the event stays.
		if _, err := a.owned(ctx, tx, string(ev.LaneID)); err != nil {
			return err
		}
		a.waiting = append(a.waiting, CommandWaitingReport{LaneID: string(ev.LaneID), CommandWaiting: *p})
		return nil
	case *protocol.UsageSubscription:
		return tx.DetectSubscriptionAt(ctx, a.machine.ID, p.Provider, p.SubscriptionKey, p.PlanType, p.Email, ev.OccurredAt)
	case *protocol.UsageSession:
		return a.usageSession(ctx, tx, ev, p)
	case *protocol.UsageWindow:
		return a.usageWindow(ctx, tx, ev, p)
	case *protocol.MachineAvailabilityChanged:
		return a.availability(ctx, tx, p)
	}
	return refuse("type %s has nothing to apply", ev.Type)
}

// launchStarted moves a pending launch to starting. A launch whose process discovery already recorded as an
// observed session would fail on the unique process key; the duplicate is the same process seen before the
// launch reported it, so it is ended and the launch takes the process.
func (a *applier) launchStarted(ctx context.Context, tx *store.Tx, ev protocol.Event, p *protocol.LaunchStarted) error {
	s, err := tx.GetSessionByLaunchID(ctx, p.LaunchID)
	if err != nil {
		return err
	}
	if s.MachineID != a.machine.ID {
		return refuse("the launch belongs to another machine")
	}
	if ev.LaneID != "" && string(ev.LaneID) != s.LaneID {
		return refuse("the launch belongs to another lane")
	}
	started := store.LaunchStarted{
		LaunchID: p.LaunchID, PID: p.PID, ProcessStartedAt: p.ProcessStartedAt, TmuxSocket: p.TmuxSocket,
		TmuxConsole: p.TmuxConsole, TmuxTarget: p.TmuxTarget, CWD: p.CWD, WorktreePath: p.WorktreePath,
		Branch: p.Branch, CLIVersion: p.CLIVersion, At: ev.OccurredAt,
	}
	apply := func(tx *store.Tx) error {
		_, _, err := tx.ApplyLaunchStarted(ctx, started)
		return err
	}
	var duplicate string
	err = tx.Try(ctx, apply)
	if errors.Is(err, store.ErrConflict) {
		err = tx.Try(ctx, func(tx *store.Tx) error {
			dup, err := tx.FindLiveSessionByProcess(ctx, a.machine.ID, p.PID, p.ProcessStartedAt)
			if err != nil {
				return err
			}
			if dup.Kind != store.KindObserved {
				return refuse("another session owns the process")
			}
			if _, _, err := tx.EndSession(ctx, dup.LaneID, store.EndParams{
				Reason: protocol.EndProcessGone, Source: store.StateSourceConsole, Actor: store.SystemActor,
			}); err != nil {
				return err
			}
			duplicate = dup.LaneID
			return apply(tx)
		})
	}
	if err != nil {
		return err
	}
	var warnings []string
	for _, w := range p.Warnings {
		if protocol.ValidWarning(w) {
			warnings = append(warnings, w)
		}
	}
	if len(warnings) > 0 {
		if _, err = tx.UpdateSession(ctx, s.LaneID, store.SessionUpdate{Warnings: &warnings, Actor: a.actor()}); err != nil {
			return err
		}
	}
	// The duplicate is ended for good, so the assignment that waits for its lane is withdrawn: the daemon must not
	// take a lane the console ended.
	if duplicate != "" {
		a.ended = append(a.ended, duplicate)
	}
	return nil
}

func (a *applier) worktree(ctx context.Context, tx *store.Tx, ev protocol.Event, removed bool) error {
	if _, err := a.owned(ctx, tx, string(ev.LaneID)); err != nil {
		return err
	}
	return tx.WorktreeOutcome(ctx, string(ev.LaneID), removed)
}

// messageReport moves a message along the moves table as its daemon reports. A message of another machine's
// session is refused. The reply, when there is one, goes to the message row. A report of a step the message has
// passed already changes nothing and is no refusal: a recipient that answers at once can have its reply stored
// before its machine reports the message admitted.
func (a *applier) messageReport(ctx context.Context, tx *store.Tx, p *protocol.MessageReport) error {
	m, err := tx.GetMessage(ctx, p.MessageID)
	if err != nil {
		return err
	}
	if m.ToLaneID == nil {
		return refuse("the message is not addressed to a session")
	}
	if _, err := a.owned(ctx, tx, *m.ToLaneID); err != nil {
		return err
	}
	if store.MessagePassed(m.State, p.State) {
		return nil
	}
	_, _, err = tx.TransitionMessage(ctx, p.MessageID, p.State, store.Transition{
		Reason: p.Reason, Reply: redactReply(p.Reply), DeliveredVia: p.DeliveredVia, Actor: a.actor(),
	})
	return err
}

// messageWaiting tells the owner, once per unsent input, and the session that sent the message, why a message its
// machine could deliver waits (messaging.md, "Delivery by provider"). A message that moved on meanwhile needs no
// notice. A console notice that waits has no session sender to tell.
func (a *applier) messageWaiting(ctx context.Context, tx *store.Tx, p *protocol.MessageWaiting) error {
	if p.Reason != protocol.WaitingInputNotEmpty {
		return refuse("unknown waiting reason")
	}
	m, err := tx.GetMessage(ctx, p.MessageID)
	if err != nil {
		return err
	}
	if m.ToLaneID == nil {
		return refuse("the message is not addressed to a session")
	}
	target, err := a.owned(ctx, tx, *m.ToLaneID)
	if err != nil {
		return err
	}
	if m.State != store.MsgQueued && m.State != store.MsgAtWorker {
		return nil
	}
	ref := SessionRef(target)
	var notices []store.NewMessage
	if p.NewDraft {
		// Once per unsent input, not per message: an owner typing in that terminal hears of it once.
		notices = append(notices, store.NewMessage{Address: protocol.AddressOwner, AboutLaneID: target.LaneID, NoticeKind: store.NoticeInputWaiting, Body: fmt.Sprintf("A message (%s) "+
			"to %s waits: the session's input holds unsent text, and a message typed after it would be submitted "+
			"with it. Open its terminal and submit or clear that text (Clear input); its messages are delivered once "+
			"the input is empty, or expire.", m.ID, ref)})
	}
	if m.FromKind == store.FromSession && m.FromID != target.LaneID {
		notices = append(notices, store.NewMessage{Address: protocol.AddressLane + m.FromID, ToLaneID: m.FromID,
			Body: fmt.Sprintf("Your message %s to %s waits: its input holds unsent text, which atcd does not type "+
				"after. It is delivered once the input is empty, or expires; the owner is told.", m.ID, ref)})
	}
	for _, notice := range notices {
		seq, err := tx.NextSenderSeq(ctx, store.FromSystem, store.SystemActor.ID)
		if err != nil {
			return err
		}
		notice.FromKind, notice.FromID, notice.SenderSeq, notice.Kind = store.FromSystem, store.SystemActor.ID, seq, store.MsgNotice
		if _, _, err := tx.CreateMessage(ctx, notice); err != nil {
			return err
		}
	}
	return nil
}

func (a *applier) usageSession(ctx context.Context, tx *store.Tx, ev protocol.Event, p *protocol.UsageSession) error {
	s, err := a.owned(ctx, tx, string(ev.LaneID))
	if err != nil {
		return err
	}
	// The row is the session's provider's. A key that atcd tagged for another provider is not this login's: the row
	// is unattributed rather than counted toward the other provider's subscription.
	key, plan := p.SubscriptionKey, p.PlanType
	if p.Provider != "" && p.Provider != s.Provider {
		key, plan = "", ""
	}
	subscription, err := tx.ResolveSubscriptionAt(ctx, a.machine.ID, s.Provider, key, plan, ev.OccurredAt)
	if err != nil {
		return err
	}
	_, err = tx.RecordSessionUsage(ctx, store.SessionUsage{
		SubscriptionID: subscription,
		LaneID:         s.LaneID, Generation: p.Generation, TakenAt: ev.OccurredAt, Provider: s.Provider,
		MachineID: a.machine.ID, ProjectID: s.ProjectID, Model: nonEmpty(p.Model),
		InputTokens: p.InputTokens, OutputTokens: p.OutputTokens, CacheReadTokens: p.CacheReadTokens,
		CacheCreationTokens: p.CacheCreationTokens, ReasoningTokens: p.ReasoningTokens,
		ContextTokens: p.ContextTokens, CostUSD: p.CostUSD, Source: p.Source,
		ContextUsedTokens: p.ContextUsedTokens, ContextWindowTokens: p.ContextWindowTokens, ContextPct: p.ContextPct,
	})
	return err
}

// usageWindow records a subscription window reading. Within a minute of a stored reading of the same window, the
// store replaces it with a newer reading and drops an older one; a drop is not a refusal.
func (a *applier) usageWindow(ctx context.Context, tx *store.Tx, ev protocol.Event, p *protocol.UsageWindow) error {
	subscription, err := tx.ResolveSubscriptionAt(ctx, a.machine.ID, p.Provider, p.SubscriptionKey, p.PlanType, ev.OccurredAt)
	if err != nil {
		return err
	}
	w := store.ProviderWindow{
		SubscriptionID: subscription,
		Provider:       p.Provider, WindowName: p.WindowName, ObservedAt: ev.OccurredAt, MachineID: a.machine.ID,
		UsedPct: p.UsedPct, PlanType: nonEmpty(p.PlanType), Source: p.Source,
	}
	if p.ResetsAt > 0 {
		w.ResetsAt = &p.ResetsAt
	}
	if p.WindowMinutes > 0 {
		w.WindowMinutes = &p.WindowMinutes
	}
	_, err = tx.RecordProviderWindow(ctx, w)
	return err
}

// availability applies machine.availability_changed. A change of the capacity changes accept_launches in
// desired state, so the machine's revision moves with it.
func (a *applier) availability(ctx context.Context, tx *store.Tx, p *protocol.MachineAvailabilityChanged) error {
	if err := tx.SetCapacityAvailable(ctx, a.machine.ID, p.Available); err != nil {
		return err
	}
	if p.Available == a.capacity {
		return nil
	}
	a.capacity = p.Available
	_, err := tx.BumpDesiredRev(ctx, a.machine.ID)
	return err
}

// applyRollup adds a usage.minute rollup to its minute row. A dropped marker changes no row; it is stored, with
// the machine as its subject, so a chart can draw the gap. The rollup's lane labels it when the lane is one of
// this machine's, and a rollup of a lane the console does not know counts as unattributed rather than failing.
func (a *applier) applyRollup(ctx context.Context, tx *store.Tx, ev protocol.Event, p *protocol.UsageMinute) error {
	if p.Dropped {
		_, err := a.keep(ctx, tx, ev, ev.Data)
		return err
	}
	subscription, err := tx.ResolveSubscriptionAt(ctx, a.machine.ID, p.Provider, p.SubscriptionKey, p.PlanType, ev.OccurredAt)
	if err != nil {
		return err
	}
	minute := store.UsageMinute{
		SubscriptionID: subscription,
		MachineID:      a.machine.ID, Provider: p.Provider, ProviderSessionID: p.ProviderSessionID, Model: p.Model,
		MinuteAt: p.MinuteAt, ProjectID: nonEmpty(p.ProjectID), InputTokens: p.InputTokens,
		OutputTokens: p.OutputTokens, CacheReadTokens: p.CacheReadTokens, CacheCreationTokens: p.CacheCreationTokens,
		ReasoningTokens: p.ReasoningTokens, CostUSD: p.CostUSD, ActiveMs: p.ActiveMs, RequestCount: p.RequestCount,
		ErrorCount: p.ErrorCount,
	}
	if len(p.Detail) > 0 {
		raw, err := json.Marshal(p.Detail)
		if err != nil {
			return refuse("detail is not JSON")
		}
		minute.Detail = raw
	}
	if ev.LaneID != "" {
		s, err := tx.GetSession(ctx, string(ev.LaneID))
		switch {
		case err == nil && s.MachineID == a.machine.ID:
			lane, generation := s.LaneID, ev.Generation
			minute.LaneID, minute.Generation = &lane, &generation
			// usage_minute.project_id holds the project's label, its slug, as atcd sends it (metrics.md,
			// "Project resolution"); a rollup that names none takes the slug of its session's project.
			if minute.ProjectID == nil && s.ProjectID != nil {
				switch project, err := tx.GetProject(ctx, *s.ProjectID); {
				case err == nil:
					slug := project.Slug
					minute.ProjectID = &slug
				case !errors.Is(err, store.ErrNotFound):
					return err
				}
			}
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	return tx.AddUsageMinute(ctx, minute)
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
