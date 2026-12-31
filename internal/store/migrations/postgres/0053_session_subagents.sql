-- The subagents discovery lists for a session (session-discovery.md, "Subagents"): the row's subagent_list, a JSON
-- array of {id, type, task, started_at, last_activity_at, active}; [] when it has none.
ALTER TABLE sessions ADD COLUMN subagent_list JSONB NOT NULL DEFAULT '[]';
