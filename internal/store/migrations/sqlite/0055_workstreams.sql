-- Slice W1 of proposal 0012 (data-model.md, "Workstreams"): a project's optional workstreams, the session's stream,
-- and the project's stream settings. The table starts empty and stream_id NULL everywhere: a project without streams
-- behaves as before. W1 reads streams_from_tracker and stream_skip; the lead settings are stored for W3 and W4.

CREATE TABLE workstreams (
  id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  position INTEGER NOT NULL,
  scope_kind TEXT DEFAULT 'none' NOT NULL,
  scope_ref TEXT,
  paths TEXT DEFAULT '[]' NOT NULL,
  notes_root TEXT,
  notes_path TEXT,
  max_workers INTEGER,
  lead TEXT DEFAULT 'none' NOT NULL,
  coordinator_lane_id TEXT,
  coordinator_adopted BOOLEAN DEFAULT FALSE NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT workstreams_pkey PRIMARY KEY (id),
  CONSTRAINT workstreams_project_id_slug_key UNIQUE (project_id, slug),
  CONSTRAINT workstreams_scope_kind_check CHECK (scope_kind IN ('none', 'tracker_project', 'label')),
  CONSTRAINT workstreams_scope_ref_check CHECK ((scope_kind = 'none') = (scope_ref IS NULL)),
  CONSTRAINT workstreams_notes_check CHECK ((notes_root IS NULL) = (notes_path IS NULL)),
  CONSTRAINT workstreams_max_workers_check CHECK (max_workers BETWEEN 0 AND 20),
  CONSTRAINT workstreams_lead_check CHECK (lead IN ('none', 'standing', 'on_demand')),
  CONSTRAINT workstreams_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE,
  CONSTRAINT workstreams_coordinator_lane_id_fkey FOREIGN KEY (coordinator_lane_id) REFERENCES sessions(lane_id) ON DELETE SET NULL
);

ALTER TABLE sessions ADD COLUMN stream_id TEXT REFERENCES workstreams (id) ON DELETE SET NULL;
CREATE INDEX sessions_stream ON sessions (stream_id) WHERE stream_id IS NOT NULL;

ALTER TABLE projects ADD COLUMN streams_from_tracker TEXT NOT NULL DEFAULT 'propose' CHECK (streams_from_tracker IN ('propose', 'create'));
ALTER TABLE projects ADD COLUMN stream_skip TEXT NOT NULL DEFAULT '[]';
ALTER TABLE projects ADD COLUMN leads_allowed BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE projects ADD COLUMN lead_depth INTEGER NOT NULL DEFAULT 2 CHECK (lead_depth BETWEEN 2 AND 3);
ALTER TABLE projects ADD COLUMN max_leads INTEGER NOT NULL DEFAULT 3 CHECK (max_leads BETWEEN 1 AND 12);
ALTER TABLE projects ADD COLUMN max_leads_per_stream INTEGER NOT NULL DEFAULT 1 CHECK (max_leads_per_stream BETWEEN 1 AND 4);
ALTER TABLE projects ADD COLUMN standing_leads_allowed BOOLEAN NOT NULL DEFAULT TRUE;
