package protocol

// The event types of the catalog in data-model.md. A test compares this list with the spec's table,
// so the two cannot drift.
const (
	EventJoinGrantCreated = "join_grant.created"
	EventJoinGrantRevoked = "join_grant.revoked"

	EventMachineRegistered            = "machine.registered"
	EventMachineSessionOpened         = "machine.session_opened"
	EventMachineReachable             = "machine.reachable"
	EventMachineUnreachable           = "machine.unreachable"
	EventMachineAvailabilityChanged   = "machine.availability_changed"
	EventMachineRevoked               = "machine.revoked"
	EventMachineWorkersAllowedChanged = "machine.workers_allowed_changed"
	EventMachineWorktreeRootChanged   = "machine.worktree_root_changed"
	EventMachineWorkerCapChanged      = "machine.worker_cap_changed"

	EventProviderLoginStarted  = "provider.login_started"
	EventProviderLoginFinished = "provider.login_finished"

	EventSessionLaunchRequested      = "session.launch_requested"
	EventSessionLaunchStarted        = "session.launch_started"
	EventSessionLaunchFailed         = "session.launch_failed"
	EventSessionDiscovered           = "session.discovered"
	EventSessionProviderSessionBound = "session.provider_session_bound"
	EventSessionUnbound              = "session.unbound"
	EventSessionGenerationStarted    = "session.generation_started"
	EventSessionStateChanged         = "session.state_changed"
	EventSessionActivity             = "session.activity"
	EventSessionStopRequested        = "session.stop_requested"
	EventSessionRoleChanged          = "session.role_changed"
	EventSessionHandleChanged        = "session.handle_changed"
	EventSessionCommandSent          = "session.command_sent"
	EventSessionCompactionQueued     = "session.compaction_queued"
	EventSessionCommandQueued        = "session.command_queued"
	EventSessionCommandReplaced      = "session.command_replaced"
	EventSessionCommandFailed        = "session.command_failed"
	EventSessionCommandTyped         = "session.command_typed"
	EventSessionCommandExpired       = "session.command_expired"
	EventSessionCommandWaiting       = "session.command_waiting"
	EventSessionAnswerSent           = "session.answer_sent"
	EventSessionWorkChanged          = "session.work_changed"
	EventSessionStopped              = "session.stopped"
	EventSessionEnded                = "session.ended"
	EventSessionUpdated              = "session.updated"
	EventSessionWorktreeRemoved      = "session.worktree_removed"
	EventSessionWorktreeKept         = "session.worktree_kept"
	EventSessionProcessExited        = "session.process_exited"
	EventSessionDialogWaiting        = "session.dialog_waiting"

	EventMessageChanged        = "message.changed"
	EventMessageReport         = "message.report"
	EventMessageWaiting        = "message.waiting"
	EventMessageMarkedAnswered = "message.marked_answered"
	EventMessageDismissed      = "message.dismissed"
	EventMessageBroadcastSent  = "message.broadcast_sent"

	EventProjectCreated         = "project.created"
	EventProjectUpdated         = "project.updated"
	EventProjectAutonomyChanged = "project.autonomy_changed"
	EventProjectPaused          = "project.paused"
	EventProjectResumed         = "project.resumed"
	EventProjectWorkersStopped  = "project.workers_stopped"

	EventLaunchQueued   = "launch.queued"
	EventLaunchDequeued = "launch.dequeued"

	EventApprovalRequested = "approval.requested"
	EventApprovalDecided   = "approval.decided"
	EventApprovalExpired   = "approval.expired"
	EventApprovalCanceled  = "approval.canceled"

	EventRequestCreated   = "request.created"
	EventRequestEscalated = "request.escalated"
	EventRequestAnswered  = "request.answered"
	EventRequestExpired   = "request.expired"
	EventRequestCanceled  = "request.canceled"

	EventTerminalOpenRequested  = "terminal.open_requested"
	EventTerminalOpened         = "terminal.opened"
	EventTerminalOpenFailed     = "terminal.open_failed"
	EventTerminalCloseRequested = "terminal.close_requested"
	EventTerminalClosed         = "terminal.closed"

	EventFolderCreated = "folder.created"
	EventFolderUpdated = "folder.updated"
	EventFolderDeleted = "folder.deleted"
	EventRoleCreated   = "role.created"
	EventRoleUpdated   = "role.updated"
	EventRoleDeleted   = "role.deleted"

	EventScheduleCreated = "schedule.created"
	EventScheduleUpdated = "schedule.updated"
	EventSchedulePaused  = "schedule.paused"
	EventScheduleResumed = "schedule.resumed"
	EventScheduleDeleted = "schedule.deleted"
	EventScheduleFired   = "schedule.fired"

	EventConsoleHandsOffChanged = "console.hands_off_changed"
	EventConsoleSettingsChanged = "console.settings_changed"

	EventUsageSubscription = "usage.subscription"
	EventUsageSession      = "usage.session"
	EventUsageWindow       = "usage.window"
	EventUsageMinute       = "usage.minute"
)

// entry makes a catalog entry whose payload is a T.
func entry[T any](eventType string, writer Writer, subject string, actors ...string) EventInfo {
	return EventInfo{Type: eventType, Writer: writer, Actors: actors, Subject: subject, New: func() any { return new(T) }}
}

// catalog lists every event type, with who writes it, its actor and subject kinds and its payload.
// session.updated is not in the data-model table: the spec names it in the worker protocol as the
// row report beside session.ended, and the console applies it without storing it.
var catalog = []EventInfo{
	entry[JoinGrantCreated](EventJoinGrantCreated, WriterConsole, SubjectJoinGrant, ActorOwner),
	entry[NoData](EventJoinGrantRevoked, WriterConsole, SubjectJoinGrant, ActorOwner),

	entry[MachineRegistered](EventMachineRegistered, WriterConsole, SubjectMachine, ActorMachine),
	entry[MachineSessionOpened](EventMachineSessionOpened, WriterConsole, SubjectMachine, ActorMachine),
	entry[MachineReachability](EventMachineReachable, WriterConsole, SubjectMachine, ActorSystem),
	entry[MachineReachability](EventMachineUnreachable, WriterConsole, SubjectMachine, ActorSystem),
	entry[MachineAvailabilityChanged](EventMachineAvailabilityChanged, WriterFact, SubjectMachine, ActorMachine),
	entry[NoData](EventMachineRevoked, WriterConsole, SubjectMachine, ActorOwner),
	entry[MachineWorkersAllowedChanged](EventMachineWorkersAllowedChanged, WriterConsole, SubjectMachine, ActorOwner),
	entry[MachineWorkerCapChanged](EventMachineWorkerCapChanged, WriterConsole, SubjectMachine, ActorOwner),
	entry[MachineWorktreeRootChanged](EventMachineWorktreeRootChanged, WriterConsole, SubjectMachine, ActorOwner),
	entry[ProviderLogin](EventProviderLoginStarted, WriterConsole, SubjectMachine, ActorOwner),
	entry[ProviderLoginFinished](EventProviderLoginFinished, WriterConsole, SubjectMachine, ActorOwner, ActorSystem),

	entry[SessionLaunchRequested](EventSessionLaunchRequested, WriterConsole, SubjectSession, ActorOwner, ActorSession, ActorSystem),
	entry[LaunchStarted](EventSessionLaunchStarted, WriterFact, SubjectSession, ActorMachine),
	entry[LaunchFailed](EventSessionLaunchFailed, WriterFact, SubjectSession, ActorMachine, ActorSystem),
	entry[SessionDiscovered](EventSessionDiscovered, WriterDerived, SubjectSession, ActorMachine),
	entry[ProviderSessionBound](EventSessionProviderSessionBound, WriterFact, SubjectSession, ActorMachine),
	entry[SessionUnbound](EventSessionUnbound, WriterFact, SubjectSession, ActorMachine),
	entry[GenerationStarted](EventSessionGenerationStarted, WriterDerived, SubjectSession, ActorMachine),
	entry[StateChanged](EventSessionStateChanged, WriterDerived, SubjectSession, ActorMachine),
	entry[SessionActivity](EventSessionActivity, WriterDerived, SubjectSession, ActorMachine),
	entry[StopRequested](EventSessionStopRequested, WriterConsole, SubjectSession, ActorOwner, ActorSession),
	entry[SessionRoleChanged](EventSessionRoleChanged, WriterConsole, SubjectSession, ActorOwner, ActorSystem),
	entry[SessionHandleChanged](EventSessionHandleChanged, WriterConsole, SubjectSession, ActorOwner),
	entry[CommandSent](EventSessionCommandSent, WriterConsole, SubjectSession, ActorSession, ActorSystem),
	entry[CompactionQueued](EventSessionCompactionQueued, WriterConsole, SubjectSession, ActorSystem),
	entry[CommandQueued](EventSessionCommandQueued, WriterConsole, SubjectSession, ActorSession),
	entry[CommandReplaced](EventSessionCommandReplaced, WriterConsole, SubjectSession, ActorSession),
	entry[CommandTyped](EventSessionCommandTyped, WriterFact, SubjectSession, ActorMachine),
	entry[CommandFailed](EventSessionCommandFailed, WriterFact, SubjectSession, ActorMachine),
	entry[CommandExpired](EventSessionCommandExpired, WriterConsole, SubjectSession, ActorSystem),
	entry[CommandWaiting](EventSessionCommandWaiting, WriterFact, SubjectSession, ActorMachine),
	entry[AnswerSent](EventSessionAnswerSent, WriterConsole, SubjectSession, ActorSession),
	entry[WorkChanged](EventSessionWorkChanged, WriterConsole, SubjectSession, ActorSession),
	entry[SessionStopped](EventSessionStopped, WriterFact, SubjectSession, ActorMachine),
	entry[SessionEnded](EventSessionEnded, WriterRow, SubjectSession, ActorMachine, ActorSystem),
	entry[SessionRow](EventSessionUpdated, WriterRow, SubjectSession, ActorMachine),
	entry[WorktreeRemoved](EventSessionWorktreeRemoved, WriterFact, SubjectSession, ActorMachine),
	entry[WorktreeKept](EventSessionWorktreeKept, WriterFact, SubjectSession, ActorMachine),
	entry[ProcessExited](EventSessionProcessExited, WriterFact, SubjectSession, ActorMachine),
	entry[DialogWaiting](EventSessionDialogWaiting, WriterFact, SubjectSession, ActorMachine),

	entry[MessageChanged](EventMessageChanged, WriterConsole, SubjectMessage, ActorOwner, ActorMachine, ActorSession, ActorSystem),
	entry[MessageReport](EventMessageReport, WriterFact, SubjectMessage, ActorMachine),
	entry[MessageWaiting](EventMessageWaiting, WriterFact, SubjectMessage, ActorMachine),
	entry[MessageClosed](EventMessageMarkedAnswered, WriterConsole, SubjectMessage, ActorOwner),
	entry[MessageClosed](EventMessageDismissed, WriterConsole, SubjectMessage, ActorOwner),
	entry[BroadcastSent](EventMessageBroadcastSent, WriterConsole, SubjectMessage, ActorOwner),

	entry[ProjectChanges](EventProjectCreated, WriterConsole, SubjectProject, ActorOwner),
	entry[ProjectChanges](EventProjectUpdated, WriterConsole, SubjectProject, ActorOwner),
	entry[ProjectAutonomyChanged](EventProjectAutonomyChanged, WriterConsole, SubjectProject, ActorOwner),
	entry[FolderChanges](EventFolderCreated, WriterConsole, SubjectProject, ActorOwner),
	entry[FolderChanges](EventFolderUpdated, WriterConsole, SubjectProject, ActorOwner),
	entry[FolderChanges](EventFolderDeleted, WriterConsole, SubjectProject, ActorOwner),
	entry[RoleChanges](EventRoleCreated, WriterConsole, SubjectProject, ActorOwner),
	entry[RoleChanges](EventRoleUpdated, WriterConsole, SubjectProject, ActorOwner, ActorSystem),
	entry[RoleChanges](EventRoleDeleted, WriterConsole, SubjectProject, ActorOwner),
	entry[StreamChanges](EventStreamCreated, WriterConsole, SubjectProject, ActorOwner, ActorSystem),
	entry[StreamChanges](EventStreamUpdated, WriterConsole, SubjectProject, ActorOwner, ActorSystem),
	entry[StreamChanges](EventStreamDeleted, WriterConsole, SubjectProject, ActorOwner),
	entry[NoData](EventProjectPaused, WriterConsole, SubjectProject, ActorOwner),
	entry[NoData](EventProjectResumed, WriterConsole, SubjectProject, ActorOwner),
	entry[ProjectWorkersStopped](EventProjectWorkersStopped, WriterConsole, SubjectProject, ActorOwner),

	entry[LaunchQueueEvent](EventLaunchQueued, WriterConsole, SubjectProject, ActorOwner, ActorSession),
	entry[LaunchQueueEvent](EventLaunchDequeued, WriterConsole, SubjectProject, ActorOwner, ActorSession, ActorSystem),

	entry[ApprovalRequested](EventApprovalRequested, WriterConsole, SubjectApproval, ActorSession),
	entry[ApprovalDecided](EventApprovalDecided, WriterConsole, SubjectApproval, ActorOwner),
	entry[ApprovalClosed](EventApprovalExpired, WriterConsole, SubjectApproval, ActorSystem),
	entry[ApprovalClosed](EventApprovalCanceled, WriterConsole, SubjectApproval, ActorSystem),

	entry[RequestCreated](EventRequestCreated, WriterConsole, SubjectRequest, ActorSession),
	entry[RequestEscalated](EventRequestEscalated, WriterConsole, SubjectRequest, ActorSession, ActorSystem),
	entry[RequestAnswered](EventRequestAnswered, WriterConsole, SubjectRequest, ActorOwner, ActorSession),
	entry[RequestExpired](EventRequestExpired, WriterConsole, SubjectRequest, ActorSystem),
	entry[RequestCanceled](EventRequestCanceled, WriterConsole, SubjectRequest, ActorSession, ActorSystem),

	entry[TerminalOpenRequested](EventTerminalOpenRequested, WriterConsole, SubjectTerminal, ActorOwner),
	entry[TerminalOpened](EventTerminalOpened, WriterFact, SubjectTerminal, ActorMachine),
	entry[TerminalOpenFailed](EventTerminalOpenFailed, WriterFact, SubjectTerminal, ActorMachine, ActorSystem),
	entry[TerminalCloseRequested](EventTerminalCloseRequested, WriterConsole, SubjectTerminal, ActorOwner),
	entry[TerminalClosed](EventTerminalClosed, WriterFact, SubjectTerminal, ActorMachine, ActorOwner, ActorSystem),
	// A file delivery's events are about its session, or its machine terminal: Subject is empty, and the console
	// names the subject when it writes terminal.files_requested and SubjectOf when atcd uploads the others.
	entry[TerminalFilesRequested](EventTerminalFilesRequested, WriterConsole, "", ActorOwner),
	entry[TerminalFilesDelivered](EventTerminalFilesDelivered, WriterFact, "", ActorMachine),
	entry[TerminalFilesFailed](EventTerminalFilesFailed, WriterFact, "", ActorMachine),

	entry[ScheduleChanges](EventScheduleCreated, WriterConsole, SubjectSchedule, ActorOwner),
	entry[ScheduleChanges](EventScheduleUpdated, WriterConsole, SubjectSchedule, ActorOwner),
	entry[ScheduleToggled](EventSchedulePaused, WriterConsole, SubjectSchedule, ActorOwner, ActorSystem),
	entry[ScheduleToggled](EventScheduleResumed, WriterConsole, SubjectSchedule, ActorOwner, ActorSystem),
	entry[ScheduleDeleted](EventScheduleDeleted, WriterConsole, SubjectSchedule, ActorOwner),
	entry[ScheduleFired](EventScheduleFired, WriterConsole, SubjectSchedule, ActorSystem, ActorOwner),

	entry[HandsOffChanged](EventConsoleHandsOffChanged, WriterConsole, SubjectConsole, ActorOwner),
	entry[SettingsChanged](EventConsoleSettingsChanged, WriterConsole, SubjectConsole, ActorOwner, ActorSystem),

	entry[UsageSubscription](EventUsageSubscription, WriterFact, SubjectConsole, ActorMachine),
	entry[UsageSession](EventUsageSession, WriterFact, SubjectSession, ActorMachine),
	entry[UsageWindow](EventUsageWindow, WriterFact, SubjectConsole, ActorMachine),
	// usage.minute's subject is a session, or the machine for a dropped marker, so Subject is empty
	// and SubjectOf decides.
	entry[UsageMinute](EventUsageMinute, WriterRollup, "", ActorMachine),
}

var catalogIndex = func() map[string]EventInfo {
	index := make(map[string]EventInfo, len(catalog))
	for _, info := range catalog {
		index[info.Type] = info
	}
	return index
}()
