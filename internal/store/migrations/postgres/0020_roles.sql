-- Release A7 of proposal 0004 (roles.md, "Data"): a project's roles beside coordinator and worker. The table starts
-- empty. sessions.role loses its CHECK: it holds a built-in or a role's slug, checked in Go when it is written.
-- folders.manager_role_id, which no route set before, gets its foreign key; every row passes it.

CREATE TABLE project_roles (
  id                    TEXT    PRIMARY KEY,
  project_id            TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug                  TEXT    NOT NULL,
  name                  TEXT    NOT NULL,
  description           TEXT    NOT NULL DEFAULT '',
  instructions          TEXT    NOT NULL DEFAULT '',
  lifecycle             TEXT    NOT NULL CHECK (lifecycle IN ('standing', 'on_demand')),
  home_kind             TEXT    NOT NULL CHECK (home_kind IN ('repository', 'folder')),
  home_id               TEXT    NOT NULL,
  mode                  TEXT    NOT NULL DEFAULT 'checkout' CHECK (mode IN ('checkout', 'worktree', 'directory')),
  machine_id            TEXT    REFERENCES machines (id) ON DELETE SET NULL,
  provider              TEXT    NOT NULL DEFAULT 'claude' CHECK (provider IN ('claude', 'codex', 'other')),
  model                 TEXT    NOT NULL DEFAULT '',
  max_sessions          INT     NOT NULL DEFAULT 1 CHECK (max_sessions BETWEEN 1 AND 5),
  coordinator_may_start BOOLEAN NOT NULL DEFAULT true,
  reviews               BOOLEAN NOT NULL DEFAULT false,
  folder_ids            TEXT[]  NOT NULL DEFAULT '{}',
  lane_id               TEXT,
  adopted               BOOLEAN NOT NULL DEFAULT false,
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);

-- One reviewer a project: its approving review satisfies merge_policy.
CREATE UNIQUE INDEX project_roles_reviewer ON project_roles (project_id) WHERE reviews;

ALTER TABLE sessions DROP CONSTRAINT sessions_role_check;

ALTER TABLE folders ADD CONSTRAINT folders_manager_role_id_fkey
  FOREIGN KEY (manager_role_id) REFERENCES project_roles (id) ON DELETE SET NULL;
