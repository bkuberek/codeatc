package journal

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AppliedItem is one row of the applied-items table: a key as desired state keys it, and what atcd recorded.
type AppliedItem struct {
	Key     string
	Outcome string
	// At is when the outcome was last written, in epoch milliseconds.
	At int64
}

// SetApplied records the outcome of an item, replacing what an earlier call recorded. MarkApplied keeps the
// first outcome, which is what an item that is applied once needs; an item that goes through steps (a message that
// is taken, handed off and admitted) records the newest step with this.
func (j *Journal) SetApplied(ctx context.Context, key, outcome string) error {
	_, err := j.db.ExecContext(ctx, `
INSERT INTO applied (key, outcome, applied_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET outcome = excluded.outcome, applied_at = excluded.applied_at`,
		key, outcome, j.now().UnixMilli())
	if err != nil {
		return fmt.Errorf("record an applied item: %w", err)
	}
	return nil
}

// AppliedWithPrefix lists the applied items whose key starts with a prefix, oldest first.
func (j *Journal) AppliedWithPrefix(ctx context.Context, prefix string) ([]AppliedItem, error) {
	rows, err := j.db.QueryContext(ctx,
		`SELECT key, outcome, applied_at FROM applied WHERE substr(key, 1, ?) = ? ORDER BY applied_at, key`, len(prefix), prefix)
	if err != nil {
		return nil, fmt.Errorf("read applied items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AppliedItem
	for rows.Next() {
		var item AppliedItem
		if err := rows.Scan(&item.Key, &item.Outcome, &item.At); err != nil {
			return nil, fmt.Errorf("read applied items: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// PruneApplied deletes the applied items whose key starts with a prefix and whose outcome was written before a
// time, and returns how many it deleted. An item that desired state still holds is applied again when it comes
// back, so a prefix is pruned only for items whose console state has long been final.
func (j *Journal) PruneApplied(ctx context.Context, prefix string, before time.Time) (int64, error) {
	if strings.TrimSpace(prefix) == "" {
		return 0, fmt.Errorf("prune applied items: a prefix is required")
	}
	res, err := j.db.ExecContext(ctx, `DELETE FROM applied WHERE substr(key, 1, ?) = ? AND applied_at < ?`,
		len(prefix), prefix, before.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("prune applied items: %w", err)
	}
	return res.RowsAffected()
}
