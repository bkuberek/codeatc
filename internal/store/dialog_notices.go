package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// dialogNoticeKey is the key of a session's launch_spec that holds its DialogNotice. The column is JSON, so it needs no
// migration; atcd never reads it, because desired state decodes the spec into a protocol.LaunchItem.
const dialogNoticeKey = "dialog_notice"

// DialogNotice is the console's state of what it told about a dialog one generation of a managed session waits on
// before its first prompt (terminal.md, "First-run dialogs"): the coordinator that launched it is told at once, and the
// owner only once the dialog stays past the grace period, or at once when no coordinator was told.
type DialogNotice struct {
	Generation int    `json:"generation"`
	Dialog     string `json:"dialog"`
	Cause      string `json:"cause"`
	// At is when the console learned of the dialog, in Unix milliseconds.
	At int64 `json:"at"`
	// Coordinator says the coordinator that launched the session was told at At.
	Coordinator bool `json:"coordinator,omitempty"`
	// OwnerSettled says the owner was told, or the dialog went away before the owner had to be.
	OwnerSettled bool `json:"owner_settled,omitempty"`
}

// SessionDialogNotice reads the session's DialogNotice for its current generation.
func SessionDialogNotice(s Session) (DialogNotice, bool) {
	var spec struct {
		Notice *DialogNotice `json:"dialog_notice"`
	}
	if len(s.LaunchSpec) == 0 || json.Unmarshal(s.LaunchSpec, &spec) != nil || spec.Notice == nil ||
		spec.Notice.Generation != s.Generation {
		return DialogNotice{}, false
	}
	return *spec.Notice, true
}

// SetDialogNotice stores the session's DialogNotice in its launch_spec, while the session is still in that generation.
func (q *Queries) SetDialogNotice(ctx context.Context, laneID string, n DialogNotice) error {
	s, err := q.GetSession(ctx, laneID)
	if err != nil {
		return err
	}
	if s.Generation != n.Generation {
		return nil
	}
	spec := map[string]json.RawMessage{}
	if len(s.LaunchSpec) > 0 {
		if err := json.Unmarshal(s.LaunchSpec, &spec); err != nil {
			return fmt.Errorf("store: the launch spec of %s: %w", laneID, err)
		}
	}
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	spec[dialogNoticeKey] = raw
	out, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	_, err = q.exec(ctx, `UPDATE sessions SET launch_spec = $3 WHERE lane_id = $1 AND generation = $2`, laneID, n.Generation, out)
	return err
}

// DialogNoticeSessions are the live managed sessions whose current generation was told about a dialog and whose owner
// is not settled: the sessions the console may still owe the owner a notice about. A settled one is left out in the
// query, so the sweep does not decode it every 5 seconds. The JSON value reads as 1 on SQLite and as 'true' on Postgres.
func (q *Queries) DialogNoticeSessions(ctx context.Context) ([]Session, error) {
	return queryAll[Session](ctx, q.db, `SELECT `+sessionCols+` FROM sessions
WHERE kind = 'managed' AND state <> 'ended' AND dialog_noticed_generation = generation
  AND coalesce(CAST(launch_spec -> 'dialog_notice' ->> 'owner_settled' AS TEXT), '') NOT IN ('1', 'true')
ORDER BY lane_id`)
}
