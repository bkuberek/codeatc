-- Lab Console schema, version 1: every table in docs/specs/data-model.md, in the order given there.
-- schema_migrations is created by the migration runner before this file runs.

CREATE SEQUENCE desired_rev_seq;

CREATE TABLE machines (
  id                   TEXT    PRIMARY KEY,          -- ULID labd generated at join
  name                 TEXT    NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,31}$'),
  credential_digest    TEXT,                         -- NULL once revoked
  credential_issued_at BIGINT,
  epoch                BIGINT  NOT NULL DEFAULT 0,
  protocol INT, labd_version TEXT, os TEXT, arch TEXT,
  manifest             JSONB   NOT NULL DEFAULT '{}', -- last session-open manifest
  last_report          JSONB,                         -- last heartbeat report
  reported_at BIGINT, last_beat_at BIGINT,
  reachable            BOOLEAN NOT NULL DEFAULT false,
  capacity_available   BOOLEAN NOT NULL DEFAULT false,
  allow_workers        BOOLEAN NOT NULL DEFAULT false, -- you set it; laptops stay false until marked
  desired_rev          BIGINT  NOT NULL DEFAULT 0,
  events_high_water    BIGINT  NOT NULL DEFAULT 0,
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, revoked_at BIGINT
);
CREATE UNIQUE INDEX machines_name_live ON machines (name) WHERE revoked_at IS NULL;

CREATE TABLE join_grants (
  id            TEXT   PRIMARY KEY,
  secret_digest TEXT   NOT NULL,
  machine_name  TEXT   NOT NULL,
  created_by    TEXT   NOT NULL,                     -- owner login
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, revoked_at BIGINT,
  used_by       TEXT   REFERENCES machines (id),
  used_at       BIGINT
);
CREATE INDEX join_grants_open ON join_grants (expires_at) WHERE used_by IS NULL AND revoked_at IS NULL;

CREATE TABLE owner_sessions (
  token_digest TEXT   PRIMARY KEY,
  login        TEXT   NOT NULL,                      -- Tailscale-User-Login at sign-in
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, last_seen_at BIGINT NOT NULL
);

CREATE TABLE projects (
  id                       TEXT    PRIMARY KEY,
  slug                     TEXT    NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  name                     TEXT    NOT NULL,
  repo_url                 TEXT    NOT NULL,
  default_branch           TEXT    NOT NULL DEFAULT 'main',
  beads_database           TEXT,                     -- database name on the Dolt server
  engram_project           TEXT,
  autonomy                 TEXT    NOT NULL DEFAULT 'manual'
                           CHECK (autonomy IN ('manual', 'supervised', 'autonomous')),
  paused                   BOOLEAN NOT NULL DEFAULT false,
  merge_policy             TEXT    NOT NULL DEFAULT 'owner'
                           CHECK (merge_policy IN ('owner', 'coordinator_after_review')),
  coordinator_provider     TEXT    CHECK (coordinator_provider IN ('claude', 'codex')),
  coordinator_model        TEXT,                     -- the coordinator's model; the CLI's default when NULL
  coordinator_machine_id   TEXT    REFERENCES machines (id),
  coordinator_brief        TEXT    NOT NULL DEFAULT '',
  coordinator_lane_id      TEXT,                     -- current coordinator session, if any
  max_workers              INT     NOT NULL DEFAULT 3 CHECK (max_workers BETWEEN 0 AND 20),
  allowed_machine_ids      TEXT[]  NOT NULL DEFAULT '{}',
  subscription_ceiling_pct INT     NOT NULL DEFAULT 80 CHECK (subscription_ceiling_pct BETWEEN 1 AND 100),
  claude_permission_mode   TEXT    NOT NULL DEFAULT 'default',
  codex_permission_mode    TEXT    NOT NULL DEFAULT 'default',
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, archived_at BIGINT
);

CREATE TABLE project_checkouts (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  machine_id TEXT NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
  path       TEXT NOT NULL CHECK (path LIKE '/%'),
  PRIMARY KEY (project_id, machine_id)
);

CREATE TABLE console_settings (
  key        TEXT   PRIMARY KEY,                     -- 'hands_off', 'tested_versions'
  value      JSONB  NOT NULL,
  updated_at BIGINT NOT NULL,
  updated_by TEXT   NOT NULL
);

CREATE TABLE sessions (
  lane_id              TEXT    PRIMARY KEY,
  machine_id           TEXT    NOT NULL REFERENCES machines (id),
  project_id           TEXT    REFERENCES projects (id),
  provider             TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  kind                 TEXT    NOT NULL CHECK (kind IN ('managed', 'observed')),
  role                 TEXT    NOT NULL CHECK (role IN ('worker', 'coordinator', 'driven')),
  state                TEXT    NOT NULL
                       CHECK (state IN ('pending', 'starting', 'working', 'waiting_for_input', 'idle', 'ended')),
  state_reason         TEXT,
  state_source         TEXT    CHECK (state_source IN ('registry', 'transcript', 'rollout', 'process', 'console')),
  state_at             BIGINT  NOT NULL,                -- discovery's state_since
  generation           INT     NOT NULL DEFAULT 1,
  provider_session_id  TEXT,                         -- current generation's
  launch_id            TEXT    UNIQUE,               -- managed only; reused on retries
  launch_spec JSONB, launch_expires_at BIGINT, approval_id TEXT, -- launch_spec: the desired-state item
  coordinator_lane_id  TEXT    REFERENCES sessions (lane_id),
  terminal_kind        TEXT    CHECK (terminal_kind IN ('tmux', 'ssh', 'ide', 'terminal', 'unknown')), tty TEXT,
  tmux_socket          TEXT,                         -- full socket path, on any socket
  tmux_console         BOOLEAN NOT NULL DEFAULT false, -- true when tmux_socket is the console's own, tmux -L lab-console
  tmux_target          TEXT,                         -- <session>:<window_id>.<pane_id>
  pid                  INT,                          -- discovery's owner_pid
  process_started_at   BIGINT,                       -- discovery's owner_started_at
  client_pid           INT,                          -- Codex TUI attached to the shared daemon
  cwd                  TEXT,
  worktree_path        TEXT,
  worktree_state       TEXT    NOT NULL DEFAULT 'none'
                       CHECK (worktree_state IN ('none', 'present', 'kept', 'removed')),
  branch               TEXT,
  beads_issue          TEXT,
  title                TEXT,                         -- discovery's name
  model TEXT, effort TEXT, cli_version TEXT, entrypoint TEXT,
  subagents            INT     NOT NULL DEFAULT 0,
  messaging            JSONB   NOT NULL DEFAULT '{}', -- socket_path, peer_protocol, peer_features, queue_capable
  warnings             TEXT[]  NOT NULL DEFAULT '{}',
  last_activity_at     BIGINT,
  stop_requested_at BIGINT, stop_requested_by TEXT,
  stop_mode            TEXT    CHECK (stop_mode IN ('graceful', 'kill')),
  started_at BIGINT, ended_at BIGINT,
  end_reason           TEXT    CHECK (end_reason IN ('exited', 'dormant', 'stopped', 'killed', 'launch_failed',
                                                     'launch_expired', 'process_gone', 'machine_revoked')),
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX sessions_live_process ON sessions (machine_id, pid, process_started_at)
  WHERE state <> 'ended' AND pid IS NOT NULL;
CREATE INDEX sessions_machine_state ON sessions (machine_id, state);
CREATE INDEX sessions_project_state ON sessions (project_id, state);
CREATE INDEX sessions_provider_id   ON sessions (provider, provider_session_id);
CREATE INDEX sessions_ended         ON sessions (ended_at) WHERE state = 'ended';

CREATE TABLE session_generations (
  lane_id             TEXT   NOT NULL REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation          INT    NOT NULL,
  provider_session_id TEXT,
  start_reason        TEXT   NOT NULL
                      CHECK (start_reason IN ('initial', 'discovered', 'clear', 'resume', 'relaunch')),
  started_at BIGINT NOT NULL, ended_at BIGINT, end_reason TEXT,
  PRIMARY KEY (lane_id, generation)
);
CREATE INDEX session_generations_provider_id ON session_generations (provider_session_id);

CREATE TABLE messages (
  id            TEXT   PRIMARY KEY,                  -- client-generated ULID; a retry sends once
  envelope      INT    NOT NULL DEFAULT 1,
  address       TEXT   NOT NULL,                     -- as the sender wrote it, for example 'coordinator:ropeshift'
  broadcast_id  TEXT,                                -- shared by the rows of one project: message
  to_lane_id    TEXT   REFERENCES sessions (lane_id) ON DELETE CASCADE, -- NULL for 'owner'
  to_generation INT,
  thread_id     TEXT   NOT NULL,                     -- the first message's ID; replies inherit it
  from_kind     TEXT   NOT NULL CHECK (from_kind IN ('session', 'owner', 'system')),
  from_id       TEXT   NOT NULL,
  sender_seq    BIGINT NOT NULL,                     -- RopeShift's from.seq
  reply_to      TEXT   REFERENCES messages (id) ON DELETE SET NULL,
  kind          TEXT   NOT NULL CHECK (kind IN ('instruction', 'notice', 'answer')),
  body          TEXT   NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 8192),
  created_at BIGINT NOT NULL, stale_at BIGINT NOT NULL, expires_at BIGINT NOT NULL,
  reply_by BIGINT, traceparent TEXT,
  state         TEXT   NOT NULL CHECK (state IN ('queued', 'at_worker', 'handed_off', 'admitted',
                                                  'replied', 'refused', 'expired')),
  reason        TEXT   CHECK (reason IN ('timed_out', 'generation_ended', 'undeliverable', 'channel_unavailable')),
  reply         TEXT,
  delivered_via TEXT   CHECK (delivered_via IN ('codex_queue', 'claude_socket', 'claude_hook', 'tmux_keys')),
  updated_at    BIGINT NOT NULL,
  UNIQUE (from_kind, from_id, sender_seq, to_lane_id)
);
CREATE INDEX messages_loop_guard ON messages (from_id, to_lane_id, created_at);
CREATE INDEX messages_open       ON messages (to_lane_id, state) WHERE state IN ('queued', 'at_worker', 'handed_off');
CREATE INDEX messages_thread     ON messages (thread_id, created_at);
CREATE INDEX messages_inbox      ON messages (created_at) WHERE to_lane_id IS NULL;

CREATE TABLE events (
  rev               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  id                TEXT   NOT NULL UNIQUE,          -- ULID; labd assigns it for uploaded events
  type              TEXT   NOT NULL,
  actor_kind        TEXT   NOT NULL CHECK (actor_kind IN ('owner', 'machine', 'session', 'system')),
  actor_id          TEXT   NOT NULL,
  subject_kind      TEXT   NOT NULL CHECK (subject_kind IN ('machine', 'session', 'project', 'message',
                                                            'approval', 'join_grant', 'console')),
  subject_id        TEXT   NOT NULL,
  data              JSONB  NOT NULL DEFAULT '{}',
  occurred_at BIGINT, recorded_at BIGINT NOT NULL, traceparent TEXT,
  source_machine_id TEXT, source_seq BIGINT,
  UNIQUE (source_machine_id, source_seq)
);
CREATE INDEX events_subject  ON events (subject_kind, subject_id, rev);
CREATE INDEX events_type     ON events (type, rev);
CREATE INDEX events_recorded ON events USING brin (recorded_at);

CREATE FUNCTION events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'events are append-only'; END $$;
CREATE TRIGGER events_no_update BEFORE UPDATE ON events
  FOR EACH ROW EXECUTE FUNCTION events_append_only();

CREATE TABLE session_usage (
  lane_id               TEXT    NOT NULL REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation            INT     NOT NULL,
  taken_at              BIGINT  NOT NULL,
  provider TEXT NOT NULL, machine_id TEXT NOT NULL, project_id TEXT, model TEXT,
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  reasoning_tokens BIGINT NOT NULL DEFAULT 0, context_tokens BIGINT, cost_usd NUMERIC(12, 6),
  source                TEXT    NOT NULL CHECK (source IN ('transcript', 'otel', 'ccusage')),
  PRIMARY KEY (lane_id, generation, taken_at)
);
CREATE INDEX session_usage_project ON session_usage (project_id, taken_at);

CREATE TABLE provider_windows (
  provider       TEXT          NOT NULL CHECK (provider IN ('claude', 'codex')),
  window_name    TEXT          NOT NULL CHECK (window_name ~ '^[a-z0-9_]{1,32}$'), -- 'five_hour', 'weekly'
  observed_at    BIGINT        NOT NULL,
  machine_id     TEXT          NOT NULL,
  used_pct       NUMERIC(5, 2) NOT NULL CHECK (used_pct BETWEEN 0 AND 100),
  resets_at BIGINT, window_minutes INT, plan_type TEXT,
  source         TEXT          NOT NULL CHECK (source IN ('statusline', 'codex_token_count')),
  PRIMARY KEY (provider, window_name, observed_at, machine_id)
);
CREATE INDEX provider_windows_latest ON provider_windows (provider, window_name, observed_at DESC);

CREATE TABLE usage_minute (
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  provider_session_id   TEXT    NOT NULL DEFAULT '',     -- '' for points that no session ID could label
  model                 TEXT    NOT NULL DEFAULT 'unknown',
  minute_at             BIGINT  NOT NULL CHECK (minute_at % 60000 = 0), -- start of the UTC minute
  lane_id               TEXT    REFERENCES sessions (lane_id) ON DELETE SET NULL, -- NULL when unattributed
  generation            INT,
  project_id            TEXT,
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  reasoning_tokens BIGINT NOT NULL DEFAULT 0,
  cost_usd              NUMERIC(12, 6),                  -- API-equivalent estimate; NULL when unknown
  active_ms             BIGINT  NOT NULL DEFAULT 0,
  request_count         INT     NOT NULL DEFAULT 0,
  error_count           INT     NOT NULL DEFAULT 0,
  detail                JSONB   NOT NULL DEFAULT '{}',   -- provider counters: lines, commits, edit decisions, tool calls, duration sums
  PRIMARY KEY (machine_id, provider, provider_session_id, model, minute_at)
);
CREATE INDEX usage_minute_lane     ON usage_minute (lane_id, minute_at) WHERE lane_id IS NOT NULL;
CREATE INDEX usage_minute_project  ON usage_minute (project_id, minute_at);
CREATE INDEX usage_minute_machine  ON usage_minute (machine_id, minute_at);
CREATE INDEX usage_minute_provider ON usage_minute (provider, minute_at);

CREATE TABLE usage_daily (
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  day                   DATE    NOT NULL,
  model                 TEXT    NOT NULL,
  source                TEXT    NOT NULL CHECK (source IN ('ccusage', 'rollup')),
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  cost_estimate_usd NUMERIC(12, 6), ccusage_version TEXT, updated_at BIGINT NOT NULL,
  PRIMARY KEY (machine_id, provider, day, model, source),
  CHECK ((source = 'ccusage') = (ccusage_version IS NOT NULL))
);

CREATE TABLE usage_session (
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  provider_session_id   TEXT    NOT NULL,
  first_at BIGINT, last_at BIGINT, models TEXT[] NOT NULL DEFAULT '{}',
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  cost_estimate_usd NUMERIC(12, 6), ccusage_version TEXT NOT NULL, updated_at BIGINT NOT NULL,
  PRIMARY KEY (machine_id, provider, provider_session_id)
);

CREATE TABLE approvals (
  id                   TEXT   PRIMARY KEY,
  project_id           TEXT   NOT NULL REFERENCES projects (id),
  kind                 TEXT   NOT NULL CHECK (kind = 'launch'),
  requested_by_lane_id TEXT   REFERENCES sessions (lane_id) ON DELETE SET NULL,
  launch_id            TEXT   NOT NULL UNIQUE,       -- becomes sessions.launch_id on approval
  request              JSONB  NOT NULL,              -- the lab_launch arguments as sent
  state                TEXT   NOT NULL CHECK (state IN ('pending', 'approved', 'denied', 'expired', 'canceled')),
  decided_by TEXT, decided_at BIGINT, note TEXT,
  created_at           BIGINT NOT NULL,
  expires_at           BIGINT NOT NULL,              -- created_at + 2 hours
  resulting_lane_id    TEXT
);
CREATE INDEX approvals_pending ON approvals (project_id, created_at) WHERE state = 'pending';
