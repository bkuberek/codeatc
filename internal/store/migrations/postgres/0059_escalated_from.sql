-- Proposal 0011, slice E3a, escalation (coordinators.md, "Escalation"): the lane of the failed attempt a launch
-- escalates to a higher tier, set from atc_launch's escalates in the launch transaction; NULL for every other launch
-- and every existing row. A relaunch keeps it. The index serves ON DELETE SET NULL when retention deletes a lane.
ALTER TABLE sessions ADD COLUMN escalated_from_lane_id TEXT REFERENCES sessions (lane_id) ON DELETE SET NULL;
CREATE INDEX sessions_escalated_from ON sessions (escalated_from_lane_id) WHERE escalated_from_lane_id IS NOT NULL;
