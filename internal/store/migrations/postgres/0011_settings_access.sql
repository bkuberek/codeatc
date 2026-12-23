-- Phase A of proposal 0001 (data-model.md, "Migrations"): settings and access. It takes the homelab out of the
-- schema's defaults without writing any homelab value: no console_settings row is seeded, so no zone, cap or
-- machine. The whole file applies in one transaction.

-- A machine's own cap of workers; NULL takes the default_worker_cap setting.
ALTER TABLE machines ADD COLUMN worker_cap INT CHECK (worker_cap BETWEEN 0 AND 100);

-- A project names its tracker and its memory instead of Beads and Engram columns, and may carry its own template
-- of the coordinator brief.
ALTER TABLE projects
  ADD COLUMN tracker_kind   TEXT NOT NULL DEFAULT 'none' CHECK (tracker_kind IN ('none', 'beads')),
  ADD COLUMN tracker_ref    TEXT,
  ADD COLUMN memory_kind    TEXT NOT NULL DEFAULT 'none' CHECK (memory_kind IN ('none', 'engram')),
  ADD COLUMN memory_ref     TEXT,
  ADD COLUMN brief_template TEXT NOT NULL DEFAULT '';
UPDATE projects SET tracker_kind = 'beads', tracker_ref = btrim(beads_database)
  WHERE btrim(coalesce(beads_database, '')) <> '';
-- Every existing project keeps the Engram project its brief named: its own, or else its slug.
UPDATE projects SET memory_kind = 'engram', memory_ref = coalesce(nullif(btrim(engram_project), ''), slug);
ALTER TABLE projects
  ADD CONSTRAINT projects_tracker_ref_check CHECK ((tracker_kind = 'none') = (tracker_ref IS NULL)),
  ADD CONSTRAINT projects_memory_ref_check  CHECK ((memory_kind = 'none') = (memory_ref IS NULL)),
  DROP COLUMN beads_database,
  DROP COLUMN engram_project;

ALTER TABLE sessions RENAME COLUMN beads_issue TO issue_ref;
