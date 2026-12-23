-- Schedules (schedules.md, "Data"; data-model.md, "Schedules"): the owner's schedules and their runs. A run's
-- (schedule_id, trigger, due_at) is the claim of a slot, so a slot never runs twice; a manual run claims the time the
-- owner asked. A message a schedule sent names it, for the wrapper line its recipient reads.
CREATE TABLE schedules (
  id           TEXT    PRIMARY KEY,
  name         TEXT    NOT NULL UNIQUE,
  cron         TEXT,
  run_at       BIGINT,
  action       JSONB   NOT NULL,
  paused       BOOLEAN NOT NULL DEFAULT false,
  next_run_at  BIGINT,
  last_run_at  BIGINT,
  last_outcome TEXT    CHECK (last_outcome IN ('done', 'skipped', 'failed')),
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  CHECK ((cron IS NULL) <> (run_at IS NULL))
);
CREATE INDEX schedules_next ON schedules (next_run_at) WHERE next_run_at IS NOT NULL;

CREATE TABLE schedule_runs (
  id          TEXT   PRIMARY KEY,
  schedule_id TEXT   NOT NULL REFERENCES schedules (id) ON DELETE CASCADE,
  trigger     TEXT   NOT NULL CHECK (trigger IN ('schedule', 'manual')),
  due_at      BIGINT NOT NULL,
  fired_at    BIGINT NOT NULL,
  outcome     TEXT   NOT NULL CHECK (outcome IN ('done', 'skipped', 'failed')),
  reason      TEXT,
  detail      TEXT,
  lane_id     TEXT,
  launch_id   TEXT,
  message_ids TEXT,
  UNIQUE (schedule_id, trigger, due_at)
);
CREATE INDEX schedule_runs_schedule ON schedule_runs (schedule_id, due_at DESC);
CREATE INDEX schedule_runs_fired    ON schedule_runs (fired_at);

ALTER TABLE messages ADD COLUMN schedule_id TEXT REFERENCES schedules (id) ON DELETE SET NULL;
