-- Release F4 (terminal.md, "Files from the browser"; data-model.md, "File deliveries"): Postgres's 0022 in SQLite.
-- ALTER TABLE ADD COLUMN with a REFERENCES clause and no default is allowed, and rewrites no row.

CREATE TABLE file_deliveries (
  id TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  lane_id TEXT,
  generation INTEGER,
  terminal_id TEXT,
  state TEXT NOT NULL,
  code TEXT,
  file_count INTEGER NOT NULL,
  total_bytes INTEGER NOT NULL,
  requested_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  settled_at INTEGER,
  CONSTRAINT file_deliveries_pkey PRIMARY KEY (id),
  CONSTRAINT file_deliveries_state_check CHECK (state IN ('pending', 'delivered', 'failed')),
  CONSTRAINT file_deliveries_code_check CHECK (code IN ('expired', 'fetch_failed', 'no_pane', 'type_failed')),
  CONSTRAINT file_deliveries_file_count_check CHECK (file_count BETWEEN 1 AND 5),
  CONSTRAINT file_deliveries_target_check CHECK ((lane_id IS NULL) <> (terminal_id IS NULL)),
  CONSTRAINT file_deliveries_code_check_state CHECK ((state = 'failed') = (code IS NOT NULL)),
  CONSTRAINT file_deliveries_machine_id_fkey FOREIGN KEY (machine_id) REFERENCES machines(id),
  CONSTRAINT file_deliveries_lane_id_fkey FOREIGN KEY (lane_id) REFERENCES sessions(lane_id) ON DELETE CASCADE,
  CONSTRAINT file_deliveries_terminal_id_fkey FOREIGN KEY (terminal_id) REFERENCES terminals(id) ON DELETE CASCADE
);
CREATE INDEX file_deliveries_pending ON file_deliveries (machine_id) WHERE (state = 'pending');

ALTER TABLE attachments ADD COLUMN delivery_id TEXT REFERENCES file_deliveries (id) ON DELETE CASCADE;
CREATE INDEX attachments_delivery ON attachments (delivery_id) WHERE (delivery_id IS NOT NULL);
