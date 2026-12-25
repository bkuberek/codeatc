ALTER TABLE sessions ADD COLUMN parent_lane_id TEXT REFERENCES sessions(lane_id) ON DELETE SET NULL CHECK (parent_lane_id <> lane_id);
CREATE INDEX sessions_parent_lane ON sessions(parent_lane_id) WHERE parent_lane_id IS NOT NULL;
