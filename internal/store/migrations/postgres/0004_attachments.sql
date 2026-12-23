-- Files attached to messages (messaging.md, "Attachments"; data-model.md, "Attachments"). The bytes live in the
-- console's data directory, one file per row named by its ID; the row says what they are. A row with no message is
-- an upload that waits for the send that names it.
CREATE TABLE attachments (
  id               TEXT   PRIMARY KEY,
  message_id       TEXT   REFERENCES messages (id) ON DELETE CASCADE,
  filename         TEXT   NOT NULL CHECK (octet_length(filename) BETWEEN 1 AND 128),
  media_type       TEXT   NOT NULL CHECK (media_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif',
                                                          'image/heic', 'text/plain', 'application/pdf')),
  size_bytes       BIGINT NOT NULL CHECK (size_bytes BETWEEN 1 AND 10485760),
  sha256           TEXT   NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  uploaded_by_kind TEXT   NOT NULL CHECK (uploaded_by_kind IN ('session', 'owner')),
  uploaded_by_id   TEXT   NOT NULL,
  created_at       BIGINT NOT NULL,
  expires_at       BIGINT NOT NULL
);
CREATE INDEX attachments_message ON attachments (message_id);
CREATE INDEX attachments_expiry  ON attachments (expires_at);

-- labd refuses a message whose files it cannot fetch.
ALTER TABLE messages DROP CONSTRAINT messages_reason_check;
ALTER TABLE messages ADD CONSTRAINT messages_reason_check
  CHECK (reason IN ('timed_out', 'generation_ended', 'undeliverable', 'channel_unavailable', 'attachment_unavailable'));

-- When the owner read a message of the inbox; NULL while it is unread. What the inbox held before counts as read.
ALTER TABLE messages ADD COLUMN read_at BIGINT;
UPDATE messages SET read_at = updated_at WHERE to_lane_id IS NULL;
CREATE INDEX messages_unread ON messages (created_at) WHERE to_lane_id IS NULL AND read_at IS NULL;

-- The filters of the inbox and the threads: the messages a session sent or got.
CREATE INDEX messages_from_session ON messages (from_id, created_at) WHERE from_kind = 'session';
CREATE INDEX messages_to_lane      ON messages (to_lane_id, created_at);
