-- Release F4 (terminal.md, "Files from the browser"; data-model.md, "File deliveries"): the owner's files from the
-- terminal page, whose paths atcd types at a session's or a machine terminal's prompt. The table starts empty.
-- attachments.delivery_id has no default, so adding it changes the catalog only and rewrites no row.

CREATE TABLE file_deliveries (
  id           TEXT   PRIMARY KEY,
  machine_id   TEXT   NOT NULL REFERENCES machines (id),
  lane_id      TEXT   REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation   INT,
  terminal_id  TEXT   REFERENCES terminals (id) ON DELETE CASCADE,
  state        TEXT   NOT NULL CHECK (state IN ('pending', 'delivered', 'failed')),
  code         TEXT   CHECK (code IN ('expired', 'fetch_failed', 'no_pane', 'type_failed')),
  file_count   INT    NOT NULL CHECK (file_count BETWEEN 1 AND 5),
  total_bytes  BIGINT NOT NULL,
  requested_by TEXT   NOT NULL,
  created_at   BIGINT NOT NULL,
  expires_at   BIGINT NOT NULL,
  settled_at   BIGINT,
  CONSTRAINT file_deliveries_target_check CHECK ((lane_id IS NULL) <> (terminal_id IS NULL)),
  CONSTRAINT file_deliveries_code_check_state CHECK ((state = 'failed') = (code IS NOT NULL))
);
CREATE INDEX file_deliveries_pending ON file_deliveries (machine_id) WHERE state = 'pending';

ALTER TABLE attachments ADD COLUMN delivery_id TEXT REFERENCES file_deliveries (id) ON DELETE CASCADE;
CREATE INDEX attachments_delivery ON attachments (delivery_id) WHERE delivery_id IS NOT NULL;
