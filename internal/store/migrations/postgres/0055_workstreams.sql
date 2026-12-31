-- Slice W1 of proposal 0012 (data-model.md, "Workstreams"): a project's optional workstreams, the session's stream,
-- and the project's stream settings. The table starts empty and stream_id NULL everywhere: a project without streams
-- behaves as before. W1 reads streams_from_tracker and stream_skip; the lead settings are stored for W3 and W4.

CREATE TABLE workstreams (
  id                  TEXT    PRIMARY KEY,
  project_id          TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug                TEXT    NOT NULL,
  name                TEXT    NOT NULL,
  position            INT     NOT NULL,
  scope_kind          TEXT    NOT NULL DEFAULT 'none' CHECK (scope_kind IN ('none', 'tracker_project', 'label')),
  scope_ref           TEXT,
  paths               TEXT[]  NOT NULL DEFAULT '{}',
  notes_root          TEXT,
  notes_path          TEXT,
  max_workers         INT     CHECK (max_workers BETWEEN 0 AND 20),
  lead                TEXT    NOT NULL DEFAULT 'none' CHECK (lead IN ('none', 'standing', 'on_demand')),
  coordinator_lane_id TEXT    REFERENCES sessions (lane_id) ON DELETE SET NULL,
  coordinator_adopted BOOLEAN NOT NULL DEFAULT false,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug),
  CONSTRAINT workstreams_scope_ref_check CHECK ((scope_kind = 'none') = (scope_ref IS NULL)),
  CONSTRAINT workstreams_notes_check CHECK ((notes_root IS NULL) = (notes_path IS NULL))
);

ALTER TABLE sessions ADD COLUMN stream_id TEXT REFERENCES workstreams (id) ON DELETE SET NULL;
CREATE INDEX sessions_stream ON sessions (stream_id) WHERE stream_id IS NOT NULL;

ALTER TABLE projects ADD COLUMN streams_from_tracker   TEXT    NOT NULL DEFAULT 'propose' CHECK (streams_from_tracker IN ('propose', 'create'));
ALTER TABLE projects ADD COLUMN stream_skip            TEXT[]  NOT NULL DEFAULT '{}';
ALTER TABLE projects ADD COLUMN leads_allowed          BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE projects ADD COLUMN lead_depth             INT     NOT NULL DEFAULT 2 CHECK (lead_depth BETWEEN 2 AND 3);
ALTER TABLE projects ADD COLUMN max_leads              INT     NOT NULL DEFAULT 3 CHECK (max_leads BETWEEN 1 AND 12);
ALTER TABLE projects ADD COLUMN max_leads_per_stream   INT     NOT NULL DEFAULT 1 CHECK (max_leads_per_stream BETWEEN 1 AND 4);
ALTER TABLE projects ADD COLUMN standing_leads_allowed BOOLEAN NOT NULL DEFAULT true;
