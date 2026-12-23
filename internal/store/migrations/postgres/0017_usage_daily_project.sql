-- The rollup's days per project (data-model.md, "Usage snapshots"; metrics.md, "Stats panels"), which usage_daily
-- has no column for. Only the nightly rollup writes it, in the transaction that writes usage_daily. The key leads
-- with project and day, so the stats panel's read of one project's days is a range of it, and no other index exists.
CREATE TABLE usage_daily_project (
  project               TEXT    NOT NULL,             -- usage_minute.project_id: the slug of a registry project
  day                   DATE    NOT NULL,             -- a day of the time_zone setting
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  cost_usd              NUMERIC(12, 6),               -- API-equivalent estimate; NULL when no minute had one
  updated_at            BIGINT  NOT NULL,             -- the rollup run's clock
  PRIMARY KEY (project, day, machine_id, provider)
);
