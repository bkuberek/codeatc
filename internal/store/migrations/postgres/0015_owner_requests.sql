-- Owner requests (owner-requests.md, "Data"): a question a session asked, with its options, waiting on a coordinator
-- or the owner until it is answered, expires or is canceled. A message carries, answers or settles a request
-- (request_id, no foreign key: a message outlives its request), and a request owns its files. Markdown and HTML join
-- the types of attachments (messaging.md, "Attachments").
CREATE TABLE owner_requests (
  id                  TEXT   PRIMARY KEY,
  asker_lane_id       TEXT   NOT NULL REFERENCES sessions (lane_id) ON DELETE CASCADE,
  asker_generation    INT    NOT NULL,
  project_id          TEXT   REFERENCES projects (id),
  coordinator_lane_id TEXT   REFERENCES sessions (lane_id) ON DELETE SET NULL,
  kind                TEXT   NOT NULL CHECK (kind IN ('decision', 'approval', 'check')),
  question            TEXT   NOT NULL,
  options             JSONB  NOT NULL,
  detail              TEXT,
  state               TEXT   NOT NULL CHECK (state IN ('at_coordinator', 'at_owner', 'answered', 'expired', 'canceled')),
  escalated_by        TEXT,
  escalation_reason   TEXT   CHECK (escalation_reason IN ('coordinator', 'coordinator_ended', 'coordinator_changed',
                                                          'undelivered')),
  escalation_note     TEXT,
  escalated_at        BIGINT,
  answer_index        INT,
  answer_comment      TEXT,
  answered_by         TEXT,
  cancel_reason       TEXT   CHECK (cancel_reason IN ('asker', 'asker_ended')),
  owner_message_id    TEXT,
  attachment_count    INT    NOT NULL DEFAULT 0,
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, closed_at BIGINT, updated_at BIGINT NOT NULL
);
CREATE INDEX owner_requests_open        ON owner_requests (expires_at) WHERE state IN ('at_coordinator', 'at_owner');
CREATE INDEX owner_requests_asker       ON owner_requests (asker_lane_id, created_at);
CREATE INDEX owner_requests_coordinator ON owner_requests (coordinator_lane_id) WHERE state = 'at_coordinator';
CREATE INDEX owner_requests_closed      ON owner_requests (closed_at) WHERE closed_at IS NOT NULL;

-- No default, so the column changes the catalog only and rewrites no row.
ALTER TABLE messages ADD COLUMN request_id TEXT;

ALTER TABLE attachments ADD COLUMN request_id TEXT REFERENCES owner_requests (id) ON DELETE CASCADE;
ALTER TABLE attachments
  DROP CONSTRAINT attachments_media_type_check,
  ADD CONSTRAINT attachments_media_type_check
    CHECK (media_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/heic', 'text/plain',
                          'application/pdf', 'text/markdown', 'text/html'));
