-- A live observed session whose process an older console adopted from a managed lane it ended while the process
-- ran keeps that launch's role and coordinator, as an adoption does from this release (worker-protocol.md,
-- "Heartbeat"): the kill switches, the idle-worker stop and a coordinator's commands then select it.
UPDATE sessions SET
  role = (SELECT l.role FROM sessions l WHERE l.machine_id = sessions.machine_id AND l.pid = sessions.pid
      AND l.process_started_at = sessions.process_started_at AND l.provider = sessions.provider
      AND l.kind = 'managed' AND l.state = 'ended' AND l.end_reason IN ('process_gone', 'exited')
      AND l.stop_requested_at IS NULL AND l.created_at <= sessions.created_at AND l.lane_id <> sessions.lane_id
      AND (l.role = 'worker' OR (l.coordinator_lane_id IS NOT NULL AND EXISTS (SELECT 1 FROM project_roles r
        WHERE r.project_id = l.project_id AND r.slug = l.role AND r.lifecycle = 'on_demand')))
    ORDER BY l.ended_at DESC, l.lane_id DESC LIMIT 1),
  coordinator_lane_id = (SELECT l.coordinator_lane_id FROM sessions l WHERE l.machine_id = sessions.machine_id AND l.pid = sessions.pid
      AND l.process_started_at = sessions.process_started_at AND l.provider = sessions.provider
      AND l.kind = 'managed' AND l.state = 'ended' AND l.end_reason IN ('process_gone', 'exited')
      AND l.stop_requested_at IS NULL AND l.created_at <= sessions.created_at AND l.lane_id <> sessions.lane_id
      AND (l.role = 'worker' OR (l.coordinator_lane_id IS NOT NULL AND EXISTS (SELECT 1 FROM project_roles r
        WHERE r.project_id = l.project_id AND r.slug = l.role AND r.lifecycle = 'on_demand')))
    ORDER BY l.ended_at DESC, l.lane_id DESC LIMIT 1)
WHERE kind = 'observed' AND role = 'driven' AND state <> 'ended' AND pid IS NOT NULL
  AND EXISTS (SELECT 1 FROM sessions l WHERE l.machine_id = sessions.machine_id AND l.pid = sessions.pid
      AND l.process_started_at = sessions.process_started_at AND l.provider = sessions.provider
      AND l.kind = 'managed' AND l.state = 'ended' AND l.end_reason IN ('process_gone', 'exited')
      AND l.stop_requested_at IS NULL AND l.created_at <= sessions.created_at AND l.lane_id <> sessions.lane_id
      AND (l.role = 'worker' OR (l.coordinator_lane_id IS NOT NULL AND EXISTS (SELECT 1 FROM project_roles r
        WHERE r.project_id = l.project_id AND r.slug = l.role AND r.lifecycle = 'on_demand'))));
