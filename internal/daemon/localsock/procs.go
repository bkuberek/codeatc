package localsock

import (
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// ErrNoProcess says a process is gone, or never was.
var ErrNoProcess = errors.New("no such process")

// ProcInfo is what the walk needs to know of one process.
type ProcInfo struct {
	PID  int
	PPID int
	// StartedAtMs is when the process started, in UTC epoch milliseconds.
	StartedAtMs int64
	// HasTTY says the process has a controlling terminal.
	HasTTY bool
}

// ProcReader reads one process from the process table. SystemProcs reads the real one.
type ProcReader interface {
	Read(pid int) (ProcInfo, error)
}

// ProcReaderFunc is a ProcReader in a function.
type ProcReaderFunc func(pid int) (ProcInfo, error)

// Read calls the function.
func (f ProcReaderFunc) Read(pid int) (ProcInfo, error) { return f(pid) }

const (
	// DefaultMaxDepth is how many ancestors the walk follows. A real tree is far shallower.
	DefaultMaxDepth = 64
	// DefaultStartTolerance is how far a process's start time may differ between two readers of the process
	// table. macOS prints whole seconds, and Linux counts clock ticks from a boot time in whole seconds, so
	// two honest readings of one process differ by less than this, and a process that reuses a PID differs by
	// far more.
	DefaultStartTolerance = 2 * time.Second
)

// Resolver maps the process at the other end of the socket to who it acts as (messaging.md, "Sending"). It
// walks up the process tree from the peer to the agent process, and finds the session of that process in the
// rows that discovery reports. A caller that descends from no session is the owner only when it runs in an
// interactive shell, which is a process with a controlling terminal; any other process is refused.
//
// An agent cannot choose its identity: a child of an agent has the agent among its ancestors whatever it
// connects through, and a process that escaped its parent (a double fork, a new tmux server) has no
// controlling terminal unless it made one, which is the owner's own power and no escape from the trust model of
// security.md.
type Resolver struct {
	Procs ProcReader
	// Sessions returns the live rows that discovery reports. It is read once per resolution.
	Sessions func() []protocol.SessionRow
	// MaxDepth and StartTolerance default to DefaultMaxDepth and DefaultStartTolerance.
	MaxDepth       int
	StartTolerance time.Duration
}

// Resolve identifies the caller of a connection.
func (r *Resolver) Resolve(peer Peer) localapi.Caller {
	caller := localapi.Caller{PID: peer.PID}
	maxDepth, tolerance := r.MaxDepth, r.StartTolerance
	if maxDepth == 0 {
		maxDepth = DefaultMaxDepth
	}
	if tolerance == 0 {
		tolerance = DefaultStartTolerance
	}
	var rows []protocol.SessionRow
	if r.Sessions != nil {
		rows = r.Sessions()
	}
	own, err := r.Procs.Read(peer.PID)
	if err != nil {
		caller.Kind, caller.Reason = localapi.CallerRefused, "the calling process is gone"
		return caller
	}
	seen := map[int]bool{}
	for info, depth := own, 0; depth < maxDepth && info.PID > 1 && !seen[info.PID]; depth++ {
		seen[info.PID] = true
		if row, ok := sessionOf(rows, info, tolerance); ok {
			caller.Kind, caller.LaneID, caller.Generation = localapi.CallerSession, string(row.LaneID), row.Generation
			caller.Provider, caller.SessionPID = row.Provider, row.PID
			if row.LaneID == "" {
				// The console has not assigned the session its lane yet. It is still a session, and never the owner.
				caller.Reason = "the session has no lane yet"
			}
			return caller
		}
		parent, err := r.Procs.Read(info.PPID)
		if err != nil {
			break
		}
		info = parent
	}
	if own.HasTTY {
		caller.Kind = localapi.CallerOwner
		return caller
	}
	caller.Kind, caller.Reason = localapi.CallerRefused, "the caller is in no known session and has no terminal"
	return caller
}

// sessionOf finds the live row of a process: the same PID, started at the same time within the tolerance.
func sessionOf(rows []protocol.SessionRow, info ProcInfo, tolerance time.Duration) (protocol.SessionRow, bool) {
	for _, row := range rows {
		if row.PID != info.PID || row.State == protocol.StateEnded {
			continue
		}
		diff := time.Duration(row.ProcessStartedAt-info.StartedAtMs) * time.Millisecond
		if diff < 0 {
			diff = -diff
		}
		if diff <= tolerance {
			return row, true
		}
	}
	return protocol.SessionRow{}, false
}
