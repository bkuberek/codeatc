-- Release A6 of proposal 0004 (folders.md, "Data"): a project's folders beside its repositories, each with a path per
-- machine. Both tables start empty. manager_role_id is the hook of a folder's manager role; release A7 creates
-- project_roles and adds its foreign key. Slugs are checked in Go, unique across a project's repositories and folders.

CREATE TABLE folders (
  id              TEXT    PRIMARY KEY,
  project_id      TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug            TEXT    NOT NULL,
  name            TEXT    NOT NULL,
  purpose         TEXT    NOT NULL DEFAULT '',
  description     TEXT    NOT NULL DEFAULT '',
  access          TEXT    NOT NULL DEFAULT 'read' CHECK (access IN ('read', 'write')),
  manager_role_id TEXT,
  attach          TEXT    NOT NULL DEFAULT 'on_request' CHECK (attach IN ('always', 'on_request')),
  git_push        BOOLEAN NOT NULL DEFAULT false,
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);

CREATE TABLE folder_paths (
  folder_id  TEXT NOT NULL REFERENCES folders (id) ON DELETE CASCADE,
  machine_id TEXT NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
  path       TEXT NOT NULL,
  PRIMARY KEY (folder_id, machine_id)
);

-- The write check (folder_write_taken) finds the folders with a path on a machine.
CREATE INDEX folder_paths_machine ON folder_paths (machine_id, path);
