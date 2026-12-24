ALTER TABLE projects ADD COLUMN coordinator_effort TEXT;
ALTER TABLE project_roles ADD COLUMN effort TEXT NOT NULL DEFAULT '';
