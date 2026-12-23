-- Release A5 of proposal 0003 (work.md; data-model.md, "Projects", "Sessions and generations"): the files tracker,
-- the tracker's settings and reading machine, what lab_progress reports, and one summary per project. No row is
-- rewritten: the new columns are nullable or take a constant default, and project_work starts empty.

ALTER TABLE projects
  DROP CONSTRAINT projects_tracker_kind_check,
  ADD CONSTRAINT projects_tracker_kind_check CHECK (tracker_kind IN ('none', 'beads', 'files')),
  ADD COLUMN tracker_config     JSONB NOT NULL DEFAULT '{}',
  ADD COLUMN tracker_machine_id TEXT  REFERENCES machines (id);

ALTER TABLE sessions
  ADD COLUMN work_state TEXT CHECK (work_state IN ('in_progress', 'in_review', 'blocked', 'done')),
  ADD COLUMN work_note  TEXT,
  ADD COLUMN work_at    BIGINT;

-- Written only when a snapshot's summary or the read's error code differs from the stored row (work.md,
-- "Database cost"). The key is the only index.
CREATE TABLE project_work (
  project_id TEXT   PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
  machine_id TEXT,
  summary    JSONB  NOT NULL,
  error_code TEXT,
  changed_at BIGINT NOT NULL
);
