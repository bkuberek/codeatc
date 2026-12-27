-- A notice of the console to the owner names the session it is about, which decides where the owner's reply goes
-- (messaging.md, "Replies to notices of the console"). An unrequested-end notice already stored names its worker in a
-- fixed form, "Worker <handle> (lane:<id>) on <machine> ended without a stop request", and takes that session.
ALTER TABLE messages ADD COLUMN about_lane_id TEXT REFERENCES sessions (lane_id) ON DELETE SET NULL;
CREATE INDEX messages_about ON messages (about_lane_id) WHERE about_lane_id IS NOT NULL;
UPDATE messages SET about_lane_id = substr(body, strpos(body, '(lane:') + 6, 26)
WHERE from_kind = 'system' AND kind = 'notice' AND to_lane_id IS NULL AND address = 'owner'
  AND body LIKE 'Worker % (lane:%) on % ended without a stop request%'
  AND substr(body, strpos(body, '(lane:') + 32, 5) = ') on '
  AND EXISTS (SELECT 1 FROM sessions s WHERE s.lane_id = substr(messages.body, strpos(messages.body, '(lane:') + 6, 26));

-- Notice routing is explicit, never inferred from its wording. Preserve outstanding grace warnings by their IDs.
ALTER TABLE messages ADD COLUMN notice_kind TEXT NOT NULL DEFAULT '';
UPDATE messages SET notice_kind = 'acknowledgement'
WHERE from_kind = 'system' AND kind = 'notice'
  AND id IN (SELECT notice_id FROM idle_worker_watches WHERE notice_id IS NOT NULL);
