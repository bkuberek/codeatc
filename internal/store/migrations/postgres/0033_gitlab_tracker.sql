ALTER TABLE projects DROP CONSTRAINT projects_tracker_kind_check;
ALTER TABLE projects ADD CONSTRAINT projects_tracker_kind_check CHECK (tracker_kind IN ('none', 'beads', 'files', 'github', 'linear', 'youtrack', 'jira', 'gitlab'));
