CREATE TABLE self_commands (
  lane_id TEXT PRIMARY KEY REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation INT NOT NULL,
  command TEXT NOT NULL CHECK (command IN ('/compact', '/rename')),
  text TEXT NOT NULL,
  instructions_bytes INT NOT NULL,
  requested_at BIGINT NOT NULL,
  actor_kind TEXT NOT NULL,
  actor_id TEXT NOT NULL
);
