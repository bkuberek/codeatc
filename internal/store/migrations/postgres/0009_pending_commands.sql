-- A coordinator's slash command that waits for its worker's prompt (coordinators.md, "Commands when idle"): at most
-- one per lane, written when it is queued and deleted when labd types it, it is replaced, or it expires.
CREATE TABLE pending_commands (
  lane_id            TEXT   PRIMARY KEY REFERENCES sessions (lane_id) ON DELETE CASCADE,
  id                 TEXT   NOT NULL UNIQUE,
  generation         INT    NOT NULL,
  command            TEXT   NOT NULL CHECK (command IN ('/compact', '/clear', '/new')),
  text               TEXT   NOT NULL,
  instructions_bytes INT    NOT NULL,
  queued_by_lane_id  TEXT   NOT NULL,
  queued_at          BIGINT NOT NULL,
  expires_at         BIGINT NOT NULL
);
