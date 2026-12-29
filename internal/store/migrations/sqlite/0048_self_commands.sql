CREATE TABLE self_commands (
  lane_id TEXT PRIMARY KEY REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation INTEGER NOT NULL,
  command TEXT NOT NULL CHECK (command IN ('/compact', '/rename')),
  text TEXT NOT NULL,
  instructions_bytes INTEGER NOT NULL,
  requested_at INTEGER NOT NULL,
  actor_kind TEXT NOT NULL,
  actor_id TEXT NOT NULL
);
