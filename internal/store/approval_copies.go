package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// approvalCopyReply is the reply a hidden inbox copy of an approval or an owner request keeps.
const approvalCopyReply = "Moved to the Approvals page."

// ApprovalsInInboxNow is the approvals_in_inbox setting as the database holds it, for a write that decides whether an
// approval or an owner request also gets a message in the owner's inbox: the memory copy changes only after a settings
// write commits, and every settings write holds the events lock, so inside a transaction the row cannot change under
// the caller. No stored row is the default, off.
func (q *Queries) ApprovalsInInboxNow(ctx context.Context) (bool, error) {
	raw, err := q.GetSetting(ctx, SettingApprovalsInInbox)
	if errors.Is(err, ErrNotFound) {
		return DefaultSettings(false).ApprovalsInInbox, nil
	}
	if err != nil {
		return false, err
	}
	var on bool
	if err := json.Unmarshal(raw, &on); err != nil {
		return false, fmt.Errorf("store: the stored %s is not true or false: %w", SettingApprovalsInInbox, err)
	}
	return on, nil
}

// openApprovalCopies is the messages of the owner's inbox that still wait on an approval that is pending or an owner
// request that is at the owner: the copies the setting keeps off the inbox.
const openApprovalCopies = `
SELECT m.id FROM messages m
WHERE m.to_lane_id IS NULL AND m.address = 'owner' AND m.from_kind = 'session' AND m.state = 'admitted'
  AND (EXISTS (SELECT 1 FROM approvals a WHERE a.id = m.id AND a.state = 'pending')
    OR EXISTS (SELECT 1 FROM owner_requests r WHERE r.id = m.request_id AND r.state = 'at_owner'))
ORDER BY m.created_at, m.id`

// HideApprovalCopies settles and marks read the messages of the owner's inbox that still wait on an approval or an
// owner request, when the approvals_in_inbox setting is off, so the inbox holds no approval the Approvals page shows
// (owner-requests.md, "Where an approval shows"). A message is moved to replied and read, never deleted; the approval
// or the request is untouched. It returns how many it hid. The console calls it when the setting is turned off and on
// each expiry sweep, which also hides the copies a console upgraded from a release that wrote them still holds. It
// writes nothing, and takes no lock, when no such message exists.
func (q *Queries) HideApprovalCopies(ctx context.Context) (int, error) {
	if on, err := q.ApprovalsInInboxNow(ctx); err != nil || on {
		return 0, err
	}
	found, err := queryAll[idRef](ctx, q.db, openApprovalCopies)
	if err != nil {
		return 0, fmt.Errorf("store: approval copies: %w", err)
	}
	if len(found) == 0 {
		return 0, nil
	}
	hidden := 0
	err = q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		hidden = 0
		on, err := q.ApprovalsInInboxNow(ctx)
		if err != nil || on {
			return err
		}
		rows, err := queryAll[idRef](ctx, q.db, openApprovalCopies)
		if err != nil {
			return fmt.Errorf("store: approval copies: %w", err)
		}
		for _, r := range rows {
			if _, err := q.db.Exec(ctx, "UPDATE messages SET read_at = $2 WHERE id = $1 AND read_at IS NULL", r.ID, q.nowMs()); err != nil {
				return fmt.Errorf("store: hide approval copy: %w", mapErr(err))
			}
			if _, changed, err := q.settleReplied(ctx, r.ID, approvalCopyReply, SystemActor); err != nil {
				return err
			} else if changed {
				hidden++
			}
		}
		return nil
	})
	return hidden, err
}

// MarkApprovalNoticed claims the coordinator’s outcome notice, returning true only to the pass that changed its row.
func (q *Queries) MarkApprovalNoticed(ctx context.Context, id string) (bool, error) {
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		result, err := q.db.Exec(ctx, "UPDATE approvals SET noticed_at = $2 WHERE id = $1 AND noticed_at IS NULL", id, q.nowMs())
		if err != nil {
			return mapErr(err)
		}
		changed = result.RowsAffected() == 1
		return nil
	})
	return changed, err
}
