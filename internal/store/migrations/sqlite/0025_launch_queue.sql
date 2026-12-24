CREATE TABLE launch_queue (
  id TEXT PRIMARY KEY NOT NULL,
  launch_id TEXT UNIQUE NOT NULL,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  machine_id TEXT REFERENCES machines(id),
  request TEXT NOT NULL,
  requested_by_kind TEXT NOT NULL CHECK (requested_by_kind IN ('owner', 'session')),
  requested_by_id TEXT NOT NULL,
  approval_id TEXT REFERENCES approvals(id) ON DELETE SET NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'started', 'expired', 'canceled', 'failed')),
  lane_id TEXT REFERENCES sessions(lane_id) ON DELETE SET NULL,
  last_reasons TEXT NOT NULL,
  last_checked_at INTEGER,
  ended_at INTEGER,
  CHECK (expires_at > created_at)
);
CREATE INDEX launch_queue_fifo ON launch_queue (created_at, id) WHERE state = 'queued';
CREATE INDEX launch_queue_machine ON launch_queue (machine_id, created_at, id) WHERE state = 'queued';
CREATE INDEX launch_queue_project ON launch_queue (project_id, created_at, id) WHERE state = 'queued';
