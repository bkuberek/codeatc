-- Session resume (terminal.md, "Resuming a conversation"; coordinators.md): the console's restart of a coordinator
-- may resume its conversation, a Resume here lane names the observed lane it continues, the launch rate counts the
-- generations a launch or relaunch started, and a coordinator's relaunch of a worker waits for the owner as an
-- approval of kind relaunch. These tables are small next to events, so the indexes are built in the migration's
-- transaction.
ALTER TABLE projects ADD COLUMN coordinator_restart_resume BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE sessions ADD COLUMN resumed_from_lane_id TEXT REFERENCES sessions (lane_id) ON DELETE SET NULL;
CREATE INDEX sessions_resumed_from ON sessions (resumed_from_lane_id) WHERE resumed_from_lane_id IS NOT NULL;

CREATE INDEX session_generations_started ON session_generations (started_at)
  WHERE start_reason IN ('initial', 'resume', 'relaunch');

ALTER TABLE approvals
  DROP CONSTRAINT approvals_kind_check,
  ADD CONSTRAINT approvals_kind_check CHECK (kind IN ('launch', 'relaunch'));
