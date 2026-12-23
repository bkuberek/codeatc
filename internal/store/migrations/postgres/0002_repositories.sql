-- A project spans several repositories (data-model.md, "Projects"). Each existing project gets one repository
-- from its repo_url and default_branch, with the project's slug and, as its ID, the project's own ID; its checkout
-- paths move to that repository, which becomes the project's home repository. Then the project's own columns and
-- project_checkouts go.

CREATE TABLE repositories (
  id             TEXT   PRIMARY KEY,
  project_id     TEXT   NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug           TEXT   NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  name           TEXT   NOT NULL,
  repo_url       TEXT   NOT NULL,
  default_branch TEXT   NOT NULL DEFAULT 'main',
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);

CREATE TABLE repository_checkouts (
  repository_id TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
  machine_id    TEXT NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
  path          TEXT NOT NULL CHECK (path LIKE '/%'),
  PRIMARY KEY (repository_id, machine_id)
);

ALTER TABLE projects ADD COLUMN home_repository_id TEXT REFERENCES repositories (id) ON DELETE SET NULL;

INSERT INTO repositories (id, project_id, slug, name, repo_url, default_branch, created_at, updated_at)
SELECT id, id, slug, slug, repo_url, default_branch, created_at, updated_at FROM projects;

INSERT INTO repository_checkouts (repository_id, machine_id, path)
SELECT project_id, machine_id, path FROM project_checkouts;

UPDATE projects SET home_repository_id = id;

DROP TABLE project_checkouts;
ALTER TABLE projects DROP COLUMN repo_url, DROP COLUMN default_branch;
