-- When the console told the coordinator how its launch approval ended (owner-requests.md, "Where an approval shows").
-- An approval no longer needs an inbox message, so the message cannot be the mark of a notice still owed: the approval
-- holds it. NULL is a notice still owed. An approval that is decided, expired or canceled and whose inbox message is
-- no longer waiting has been told already.
ALTER TABLE approvals ADD COLUMN noticed_at INTEGER;
UPDATE approvals SET noticed_at = COALESCE(decided_at, expires_at)
WHERE state <> 'pending'
  AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = approvals.id AND m.to_lane_id IS NULL AND m.state = 'admitted');

-- The default-off sweep considers only admitted owner copies from sessions.
CREATE INDEX messages_open_approval_copies ON messages (created_at, id)
WHERE to_lane_id IS NULL AND address = 'owner' AND from_kind = 'session' AND state = 'admitted';
