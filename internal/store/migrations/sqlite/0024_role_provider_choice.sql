-- sqlite-rebuild: disable foreign keys before the transaction.
CREATE TABLE project_roles_new (
  id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  description TEXT DEFAULT '' NOT NULL,
  instructions TEXT DEFAULT '' NOT NULL,
  lifecycle TEXT NOT NULL,
  home_kind TEXT NOT NULL,
  home_id TEXT NOT NULL,
  mode TEXT DEFAULT 'checkout' NOT NULL,
  machine_id TEXT,
  provider TEXT DEFAULT 'claude' NOT NULL,
  model TEXT DEFAULT '' NOT NULL,
  max_sessions INTEGER DEFAULT 1 NOT NULL,
  coordinator_may_start BOOLEAN DEFAULT TRUE NOT NULL,
  coordinator_chooses BOOLEAN DEFAULT FALSE NOT NULL,
  reviews BOOLEAN DEFAULT FALSE NOT NULL,
  folder_ids TEXT DEFAULT '[]' NOT NULL,
  lane_id TEXT,
  adopted BOOLEAN DEFAULT FALSE NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT project_roles_pkey PRIMARY KEY (id),
  CONSTRAINT project_roles_project_id_slug_key UNIQUE (project_id, slug),
  CONSTRAINT project_roles_home_kind_check CHECK (home_kind IN ('repository', 'folder')),
  CONSTRAINT project_roles_lifecycle_check CHECK (lifecycle IN ('standing', 'on_demand')),
  CONSTRAINT project_roles_max_sessions_check CHECK (((max_sessions >= 1) AND (max_sessions <= 5))),
  CONSTRAINT project_roles_mode_check CHECK (mode IN ('checkout', 'worktree', 'directory')),
  CONSTRAINT project_roles_provider_check CHECK (provider IN ('claude', 'codex', 'other', 'random')),
  CONSTRAINT project_roles_machine_id_fkey FOREIGN KEY (machine_id) REFERENCES machines(id) ON DELETE SET NULL,
  CONSTRAINT project_roles_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE
);
INSERT INTO project_roles_new (id, project_id, slug, name, description, instructions, lifecycle, home_kind, home_id, mode, machine_id, provider, model, max_sessions, coordinator_may_start, reviews, folder_ids, lane_id, adopted, created_at, updated_at) SELECT id, project_id, slug, name, description, instructions, lifecycle, home_kind, home_id, mode, machine_id, provider, model, max_sessions, coordinator_may_start, reviews, folder_ids, lane_id, adopted, created_at, updated_at FROM project_roles;
DROP TABLE project_roles;
ALTER TABLE project_roles_new RENAME TO project_roles;
CREATE UNIQUE INDEX project_roles_reviewer ON project_roles (project_id) WHERE reviews;
