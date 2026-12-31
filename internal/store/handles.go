package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// ErrHandleTaken refuses a rename to a handle another session holds (409 handle_taken).
var ErrHandleTaken = errors.New("handle taken")

// handleSuffixTries bounds the -2, -3, ... suffixes a derived handle tries before it takes the lane's last six
// characters; a run of a hundred taken suffixes means something else is wrong.
const handleSuffixTries = 1000

// HandleSource is what a new session's handle comes from (terminal.md, "Session handles"): the launch's name when it
// gave one, else the default <prefix>-<role>-<n>.
type HandleSource struct {
	// Name is the name a launch gave; empty takes the default.
	Name string
	// Prefix is the project's slug, or the machine's name for a session with no project, as a handle word
	// (protocol.HandlePrefix). Empty makes the store read it from the session's project and machine.
	Prefix string
	Role   string
}

// assignHandle works out the handle of a session the transaction is creating. A handle derived from a name that
// another session holds takes the smallest free suffix -2, -3, ...; a default handle takes the counter's next value
// (one upsert of handle_counters) and, when that is taken too, the next, at most 100 times, then the lane's last six
// characters. Each candidate is checked under an advisory lock on it held to commit, so two transactions never take
// one handle and neither fails on the unique index.
func (q *Queries) assignHandle(ctx context.Context, laneID, machineID, projectID string, src HandleSource) (string, error) {
	if src.Role == "" {
		src.Role = RoleDriven
	}
	if handle := protocol.HandleFromName(src.Name); handle != "" {
		return q.firstFreeHandle(ctx, handle)
	}
	prefix := src.Prefix
	if prefix == "" {
		var err error
		if prefix, err = q.handlePrefix(ctx, machineID, projectID); err != nil {
			return "", err
		}
	}
	key := protocol.HandleCounterKey(prefix, src.Role)
	for range protocol.MaxHandleCounterTries {
		var n int64
		if err := q.db.QueryRow(ctx, `
INSERT INTO handle_counters (prefix, last_n) VALUES ($1, 1)
ON CONFLICT (prefix) DO UPDATE SET last_n = handle_counters.last_n + 1
RETURNING last_n`, key).Scan(&n); err != nil {
			return "", fmt.Errorf("store: handle counter: %w", mapErr(err))
		}
		handle := protocol.DefaultHandleN(prefix, src.Role, n)
		free, err := q.claimHandle(ctx, handle)
		if err != nil || free {
			return handle, err
		}
	}
	return q.firstFreeHandle(ctx, protocol.DefaultHandle(prefix, src.Role, protocol.LaneSuffix(laneID)))
}

// firstFreeHandle is handle, or its first free suffix.
func (q *Queries) firstFreeHandle(ctx context.Context, handle string) (string, error) {
	candidate := handle
	for k := 2; k <= handleSuffixTries; k++ {
		free, err := q.claimHandle(ctx, candidate)
		if err != nil || free {
			return candidate, err
		}
		candidate = protocol.SuffixedHandle(handle, k)
	}
	return "", fmt.Errorf("store: no free handle after %s: %w", handle, ErrConflict)
}

// claimHandle takes the transaction's advisory lock on a handle and says whether no session holds it. The lock waits
// for a transaction that took the same handle to end, so its row is visible to the check.
func (q *Queries) claimHandle(ctx context.Context, handle string) (bool, error) {
	if err := q.lockXact(ctx, "atc_tower.handle:"+handle, 0); err != nil {
		return false, fmt.Errorf("store: lock handle: %w", mapErr(err))
	}
	var taken bool
	if err := q.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM sessions WHERE handle = $1)", handle).Scan(&taken); err != nil {
		return false, fmt.Errorf("store: check handle: %w", mapErr(err))
	}
	return !taken, nil
}

// handlePrefix reads a new session's prefix: its project's slug, else its machine's name.
func (q *Queries) handlePrefix(ctx context.Context, machineID, projectID string) (string, error) {
	var slug, name *string
	err := q.db.QueryRow(ctx, `SELECT (SELECT slug FROM projects WHERE id = $2), (SELECT name FROM machines WHERE id = $1)`,
		machineID, nullString(projectID)).Scan(&slug, &name)
	if err != nil {
		return "", fmt.Errorf("store: handle prefix: %w", mapErr(err))
	}
	return protocol.HandlePrefix(deref(slug), deref(name)), nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// GetSessionByHandle returns the session that holds a handle, live or ended.
func (q *Queries) GetSessionByHandle(ctx context.Context, handle string) (Session, error) {
	return queryOne[Session](ctx, q.db, "SELECT "+sessionCols+" FROM sessions WHERE handle = $1", handle)
}

// ResolveSession returns the session a caller names where a lane ID is taken: a lane ID (lane:<id>, or a ULID in
// either case) or a handle (handle:<h>, or any other value), one indexed lookup either way. A value that names no
// session, or is neither, is ErrNotFound.
func (q *Queries) ResolveSession(ctx context.Context, ref string) (Session, error) {
	parsed, err := protocol.ParseLaneRef(ref)
	if err != nil {
		return Session{}, fmt.Errorf("store: session %q: %w", ref, ErrNotFound)
	}
	if parsed.LaneID != "" {
		return q.GetSession(ctx, parsed.LaneID)
	}
	return q.GetSessionByHandle(ctx, parsed.Handle)
}

// ResolveLaneID is ResolveSession's lane ID, read from the index alone for a handle and not read for a lane ID.
func (q *Queries) ResolveLaneID(ctx context.Context, ref string) (string, error) {
	parsed, err := protocol.ParseLaneRef(ref)
	if err != nil {
		return "", fmt.Errorf("store: session %q: %w", ref, ErrNotFound)
	}
	if parsed.LaneID != "" {
		return parsed.LaneID, nil
	}
	var laneID string
	err = q.db.QueryRow(ctx, "SELECT lane_id FROM sessions WHERE handle = $1", parsed.Handle).Scan(&laneID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: handle %s: %w", parsed.Handle, ErrNotFound)
	}
	return laneID, mapErr(err)
}

// SessionHandles returns the handle of each lane that exists among laneIDs, in one read by key.
func (q *Queries) SessionHandles(ctx context.Context, laneIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(laneIDs))
	if len(laneIDs) == 0 {
		return out, nil
	}
	rows, err := q.db.Query(ctx, "SELECT lane_id, handle FROM sessions WHERE lane_id = ANY($1)", laneIDs)
	if err != nil {
		return nil, fmt.Errorf("store: session handles: %w", mapErr(err))
	}
	defer rows.Close()
	for rows.Next() {
		var lane, handle string
		if err := rows.Scan(&lane, &handle); err != nil {
			return nil, fmt.Errorf("store: session handles: %w", mapErr(err))
		}
		out[lane] = handle
	}
	return out, mapErr(rows.Err())
}

// SetHandle is the owner's rename of a session's handle, live or ended (terminal.md, "Session handles", Renaming). A
// handle that breaks the rules is ErrInvalid, one another session holds ErrHandleTaken. It writes
// session.handle_changed in the transaction that changes the row, and raises the machine's revision when the session
// is a live managed one, whose tmux session follows. The same handle changes nothing and returns changed false.
func (q *Queries) SetHandle(ctx context.Context, laneID, handle string, by Actor) (Session, bool, error) {
	if err := protocol.ValidHandle(handle); err != nil {
		return Session{}, false, invalid("%s", err)
	}
	var out Session
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockSession(ctx, laneID)
		if err != nil {
			return err
		}
		out = s
		if s.Handle == handle {
			return nil
		}
		free, err := q.claimHandle(ctx, handle)
		if err != nil {
			return err
		}
		if !free {
			return fmt.Errorf("store: handle %s: %w", handle, ErrHandleTaken)
		}
		out, err = queryOne[Session](ctx, q.db,
			// handle_set_at always increases, so two renames in one millisecond are two requests to atcd.
			"UPDATE sessions SET handle = $2, handle_set_at = greatest($3, handle_set_at + 1), updated_at = $3 WHERE lane_id = $1 RETURNING "+sessionCols,
			laneID, handle, q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set handle: %w", err)
		}
		changed = true
		if s.Kind == KindManaged && s.State != StateEnded {
			if _, err := q.bumpDesiredRev(ctx, s.MachineID); err != nil {
				return err
			}
		}
		return q.emit(ctx, by, protocol.EventSessionHandleChanged, Subject{SubjectSession, laneID},
			protocol.SessionHandleChanged{From: s.Handle, To: handle})
	})
	return out, changed, err
}

// ConsoleTmuxSession is a live managed session on the console's tmux socket, as the tmux_renames item needs it.
type ConsoleTmuxSession struct {
	LaneID      string `db:"lane_id"`
	Generation  int    `db:"generation"`
	Handle      string `db:"handle"`
	HandleSetAt int64  `db:"handle_set_at"`
	TmuxTarget  string `db:"tmux_target"`
}

// LiveConsoleTmuxSessions returns a machine's live managed sessions on the console's socket that have a tmux target:
// the rows the tmux_renames item of desired state is computed from (terminal.md, "Session naming", Renames). It reads
// sessions_machine_state, only when a snapshot is built.
func (q *Queries) LiveConsoleTmuxSessions(ctx context.Context, machineID string) ([]ConsoleTmuxSession, error) {
	return queryAll[ConsoleTmuxSession](ctx, q.db, `SELECT lane_id, generation, handle, handle_set_at, tmux_target FROM sessions
		WHERE machine_id = $1 AND state <> 'ended' AND kind = 'managed' AND tmux_console AND tmux_target IS NOT NULL
		ORDER BY created_at, lane_id`, machineID)
}
