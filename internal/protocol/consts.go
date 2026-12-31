package protocol

import "time"

// Protocol versions. The console accepts [max(server - 1, 1), server]
// (worker-protocol.md, "Open a session and negotiate").
const (
	// Version is the protocol version this build speaks.
	Version = 1
	// OldestVersion is the first protocol version that ever existed.
	OldestVersion = 1
)

// HTTP names shared by both ends.
const (
	// HeaderEpoch carries the session epoch on GET calls and WebSocket upgrades. POST
	// calls carry it in the body as "epoch".
	HeaderEpoch = "Lab-Epoch"
	// SubprotocolRelay is the WebSocket subprotocol of an atcd relay socket.
	SubprotocolRelay = "lab.relay.v1"
	// SubprotocolAttach is the WebSocket subprotocol of a browser attach socket.
	SubprotocolAttach = "lab.attach.v1"
	// MediaJSON is the content type of every request and response body.
	MediaJSON = "application/json"
)

// Limits of the common rules (worker-protocol.md, "Common rules").
const (
	// MaxBodyBytes is the largest request body, 1 MiB. A larger one is refused with 413 too_large.
	MaxBodyBytes = 1 << 20
	// MaxBatchEvents is the most events one upload carries.
	MaxBatchEvents = 500
	// MaxJoinStringBytes is the longest join string.
	MaxJoinStringBytes = 4096
	// MaxDesiredMessages is the most messages one desired-state snapshot holds.
	MaxDesiredMessages = 50
)

// Join token lifetimes in milliseconds (worker-protocol.md, "Join tokens and the join string").
const (
	// DefaultJoinTokenLifetimeMs is one hour, as security.md requires.
	DefaultJoinTokenLifetimeMs = 3_600_000
	// MaxJoinTokenLifetimeMs is 30 days, RopeShift's MaxJoinTokenLifetime.
	MaxJoinTokenLifetimeMs = 2_592_000_000
)

// Timing the console tells atcd at session open, and the defaults it uses.
const (
	// DefaultHeartbeatMs is how often atcd heartbeats.
	DefaultHeartbeatMs = 10_000
	// DefaultSummaryIntervalMs is how often a live relay carries a summary.
	DefaultSummaryIntervalMs = 2_000
	// DefaultPaneIntervalMs is how often a pane relay reads the screen.
	DefaultPaneIntervalMs = 200
	// SnapshotEveryBeats is how many heartbeats pass between two session snapshots.
	SnapshotEveryBeats = 3
)

// Timing of the transport (worker-protocol.md, "Retry, backoff and sleep" and "Watch stream").
const (
	// RequestTimeout bounds every call except the watch stream and relays.
	RequestTimeout = 15 * time.Second
	// WatchKeepalive is how long the console is silent on the watch stream before it writes a comment.
	WatchKeepalive = 15 * time.Second
	// WatchDeadAfter is how long atcd waits for a byte before it treats the watch stream as dead.
	WatchDeadAfter = 45 * time.Second
	// MachineStaleAfter is how old a heartbeat is when the console marks a machine unreachable.
	MachineStaleAfter = 30 * time.Second
	// StaleEpochWindow is the span in which a second stale_epoch stops atcd.
	StaleEpochWindow = 60 * time.Second
	// FailedRegisterLimit and FailedRegisterWindow are the register guess limit: after this many
	// failures within the window, register answers 429 for the window.
	FailedRegisterLimit  = 10
	FailedRegisterWindow = 15 * time.Minute
)

// Relay limits (worker-protocol.md, "On-demand relay WebSocket").
const (
	// RelayOpenWait is how long the console waits for atcd to open a requested relay.
	RelayOpenWait = 10 * time.Second
	// RelayPingEvery is the WebSocket ping interval on both ends.
	RelayPingEvery = 15 * time.Second
	// RelayPongWithin is how long a socket may go without a pong before it closes.
	RelayPongWithin = 30 * time.Second
	// RelayIdleClose is how long a pane or live relay stays open after its last viewer leaves.
	RelayIdleClose = 30 * time.Second
	// MaxRelayMessageBytes is the largest WebSocket message.
	MaxRelayMessageBytes = 1 << 20
	// MaxRelayOutputFrame is the largest frame of terminal output atcd writes.
	MaxRelayOutputFrame = 32 << 10
	// MaxRelaysPerMachine is how many relays a machine holds at once.
	MaxRelaysPerMachine = 16
	// MaxAttachPerSession is how many attach relays one session holds at once.
	MaxAttachPerSession = 4
	// MinTerminalDim and MaxTerminalDim bound the cols and rows of a resize.
	MinTerminalDim = 2
	MaxTerminalDim = 1000
)

// Close codes of the attach and relay sockets (terminal.md, "Attach relay").
const (
	CloseNormal             = 1000
	CloseRelayFailed        = 4000
	CloseSignedOut          = 4401
	CloseSessionEnded       = 4409
	CloseMachineUnreachable = 4504
)

// SubjectConsoleID is the subject ID of events whose subject kind is "console".
const SubjectConsoleID = "console"
