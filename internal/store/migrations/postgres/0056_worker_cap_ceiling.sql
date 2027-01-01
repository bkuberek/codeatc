-- A project's and a stream's max_workers keep only max_workers >= 0 (data-model.md, "Projects"): the ceiling is the
-- project_worker_cap_max runtime setting, which the store checks, not the schema. The constraints keep their names;
-- a stream's NULL (the project's cap alone) stays allowed. No row is rewritten.
ALTER TABLE projects DROP CONSTRAINT projects_max_workers_check;
ALTER TABLE projects ADD CONSTRAINT projects_max_workers_check CHECK (max_workers >= 0);
ALTER TABLE workstreams DROP CONSTRAINT workstreams_max_workers_check;
ALTER TABLE workstreams ADD CONSTRAINT workstreams_max_workers_check CHECK (max_workers >= 0);
