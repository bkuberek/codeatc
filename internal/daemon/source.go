package daemon

import (
	"context"
	"log/slog"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// SessionSource is what session discovery implements and atcd runs (session-discovery.md). The daemon owns
// the link to the console, the journal and the local socket; the source owns the knowledge of which sessions
// exist and in what state. They meet in this interface and nowhere else.
//
// A source reports changes as events through Host.Emit, in the forms the data model's event catalog gives them.
// Only the events that atcd uploads are accepted (worker-protocol.md, "Event upload"): the row reports
// session.updated and session.ended, the facts session.provider_session_bound and session.unbound, and the usage
// events. The console derives session.discovered, session.generation_started, session.state_changed and
// session.activity from the row reports, so Emit refuses them with ErrInvalidEvent. The daemon journals each event
// before it uploads it, numbers it, and replays it after a reconnection, so a source never retries and never
// buffers: Emit returning nil means the event is on disk.
//
// A source must be safe for concurrent use, and Snapshot and Summary must answer from memory and never wait: the
// daemon calls them from the link loop at every heartbeat, from the local socket on every request, and from the live
// relay, while Run reports.
type SessionSource interface {
	// Run discovers sessions until ctx ends, and reports what it finds through host. It returns nil when ctx
	// ended, and an error when discovery cannot go on; the daemon logs the error and starts Run again after a
	// pause, because atcd keeps running its sessions whatever discovery does.
	Run(ctx context.Context, host Host) error

	// Snapshot returns one row per live session, which the heartbeat carries as sessions.snapshot every 30
	// seconds. The console ends every lane of this machine that is live in its tables and absent from the
	// snapshot, so Snapshot must answer false until a first complete discovery cycle has finished, and
	// whenever discovery lost sight of the machine (a process table that could not be read, say): an empty,
	// incomplete snapshot would end every session of the machine at the console. The daemon sends no
	// snapshot while Snapshot answers false.
	Snapshot() (rows []protocol.SessionRow, complete bool)

	// Summary returns the live counters of every session, for the `live` relay's summary frame every
	// summary_interval_ms while a browser watches.
	Summary() []protocol.SummarySession

	// AssignLanes takes the lane assignments of an answer of the console, the ones the console made for
	// observed sessions it first saw with no lane_id (worker-protocol.md, "Heartbeat"). The daemon calls it with
	// the valid assignments of every heartbeat answer and every upload answer, and the console repeats an
	// assignment until a row carries it, so a source must take one it already has. The source keeps them for the
	// next start of atcd in lanes.json (session-discovery.md): the console assigns, and the source remembers.
	// It must not wait.
	AssignLanes(assignments []protocol.LaneAssignment)
}

// Host is what the daemon gives a SessionSource (and, later, every other part that reports events).
type Host interface {
	// Emit journals one event. The daemon assigns its sequence number and ID, validates the event as the
	// console will, and refuses one the console would reject (ErrInvalidEvent), so a bug in a source shows
	// at its source.
	Emit(ctx context.Context, event EventSpec) (protocol.Event, error)

	// Projects returns the project registry of the last desired state, which a session's working directory
	// resolves against (metrics.md, "Project resolution").
	Projects() []protocol.ProjectRef

	// SetWarning raises or clears a machine warning of the heartbeat report (protocol.Warn*).
	SetWarning(code string, active bool)
	// SetParseRejects sets the count of records discovery rejected in the last hour.
	SetParseRejects(count int)

	// Logger returns the daemon's logger.
	Logger() *slog.Logger
}

// NoSource is the SessionSource of a daemon that has no discovery: it finds nothing, and says so by never
// reporting a complete snapshot, so the console never takes its silence for sessions that ended.
type NoSource struct{}

var _ SessionSource = NoSource{}

// Run waits for the context.
func (NoSource) Run(ctx context.Context, _ Host) error {
	<-ctx.Done()
	return nil
}

// Snapshot is never complete.
func (NoSource) Snapshot() ([]protocol.SessionRow, bool) { return nil, false }

// Summary is empty.
func (NoSource) Summary() []protocol.SummarySession { return nil }

// AssignLanes drops the assignments: a daemon with no discovery has no observed session to give a lane to.
func (NoSource) AssignLanes([]protocol.LaneAssignment) {}
