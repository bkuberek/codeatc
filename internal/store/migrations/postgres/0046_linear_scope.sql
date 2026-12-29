ALTER TABLE projects DROP CONSTRAINT projects_tracker_ref_check;
ALTER TABLE projects ADD CONSTRAINT projects_tracker_ref_check CHECK ((tracker_kind = 'none' AND tracker_ref IS NULL) OR tracker_kind = 'linear' OR (tracker_kind <> 'none' AND tracker_ref IS NOT NULL));
