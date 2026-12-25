ALTER TABLE sessions ADD COLUMN idle_stop_invalidated_at BIGINT;
ALTER TABLE sessions ADD COLUMN stop_idle_state_at BIGINT;
