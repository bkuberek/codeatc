ALTER TABLE projects ADD COLUMN stop_idle_workers_after_minutes INTEGER NOT NULL DEFAULT 30
  CHECK (stop_idle_workers_after_minutes BETWEEN 0 AND 10080);

CREATE TABLE idle_worker_watches (
  lane_id TEXT PRIMARY KEY REFERENCES sessions(lane_id) ON DELETE CASCADE,
  generation INTEGER NOT NULL,
  coordinator_generation INTEGER NOT NULL,
  state_at BIGINT NOT NULL,
  activity_at BIGINT NOT NULL,
  idle_since BIGINT NOT NULL,
  grace_since BIGINT,
  notice_id TEXT REFERENCES messages(id) ON DELETE SET NULL
);
