ALTER TABLE project_roles ADD COLUMN coordinator_chooses BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE project_roles DROP CONSTRAINT project_roles_provider_check;
ALTER TABLE project_roles ADD CONSTRAINT project_roles_provider_check CHECK (provider IN ('claude', 'codex', 'other', 'random'));
