-- Proposal 0011, slice E2, the quiet coordinator (messaging.md, "Digest"). projects.economy holds the project's economy
-- settings as one JSON object (data-model.md, "Projects"): an absent key is its default, so '{}' behaves as before.
-- Later slices add keys, not columns.
ALTER TABLE projects ADD COLUMN economy JSONB NOT NULL DEFAULT '{}';
-- digest_class: the Digest class of a message the console held for a coordinator instead of delivering it; NULL for
-- every other message. digest_id: the message whose delivery carried it (a waking message, or the console's digest);
-- NULL while it is held. A held message is queued with a class and no digest.
ALTER TABLE messages ADD COLUMN digest_class TEXT;
ALTER TABLE messages ADD COLUMN digest_id TEXT;
CREATE INDEX messages_digest_held ON messages (to_lane_id, created_at) WHERE digest_class IS NOT NULL AND digest_id IS NULL;
CREATE INDEX messages_digest_carrier ON messages (digest_id) WHERE digest_id IS NOT NULL;
