-- The SQLite schema at Postgres's 0020: the baseline of the SQLite migrations (data-model.md, Migrations).
-- Types follow data-model.md, Storage: JSONB, TEXT[] and DATE are TEXT; NUMERIC is REAL; regex checks are left
-- to the store. desired_rev_seq is a one-row table; events.rev is an AUTOINCREMENT key.

CREATE TABLE desired_rev_seq (
  value INTEGER NOT NULL
);
INSERT INTO desired_rev_seq (value) VALUES (0);

CREATE TABLE approvals (
  id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  requested_by_lane_id TEXT,
  launch_id TEXT NOT NULL,
  request TEXT NOT NULL,
  state TEXT NOT NULL,
  decided_by TEXT,
  decided_at INTEGER,
  note TEXT,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  resulting_lane_id TEXT,
  CONSTRAINT approvals_pkey PRIMARY KEY (id),
  CONSTRAINT approvals_launch_id_key UNIQUE (launch_id),
  CONSTRAINT approvals_kind_check CHECK (kind IN ('launch', 'relaunch')),
  CONSTRAINT approvals_state_check CHECK (state IN ('pending', 'approved', 'denied', 'expired', 'canceled')),
  CONSTRAINT approvals_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id),
  CONSTRAINT approvals_requested_by_lane_id_fkey FOREIGN KEY (requested_by_lane_id) REFERENCES sessions(lane_id) ON DELETE SET NULL
);

CREATE TABLE attachments (
  id TEXT NOT NULL,
  message_id TEXT,
  filename TEXT NOT NULL,
  media_type TEXT NOT NULL,
  size_bytes INTEGER NOT NULL,
  sha256 TEXT NOT NULL,
  uploaded_by_kind TEXT NOT NULL,
  uploaded_by_id TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  request_id TEXT,
  CONSTRAINT attachments_pkey PRIMARY KEY (id),
  CONSTRAINT attachments_filename_check CHECK (((length(CAST(filename AS BLOB)) >= 1) AND (length(CAST(filename AS BLOB)) <= 128))),
  CONSTRAINT attachments_media_type_check CHECK (media_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/heic', 'text/plain', 'application/pdf', 'text/markdown', 'text/html')),
  CONSTRAINT attachments_size_bytes_check CHECK (((size_bytes >= 1) AND (size_bytes <= 10485760))),
  CONSTRAINT attachments_uploaded_by_kind_check CHECK (uploaded_by_kind IN ('session', 'owner')),
  CONSTRAINT attachments_message_id_fkey FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE CASCADE,
  CONSTRAINT attachments_request_id_fkey FOREIGN KEY (request_id) REFERENCES owner_requests(id) ON DELETE CASCADE
);

CREATE TABLE console_settings (
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  updated_by TEXT NOT NULL,
  CONSTRAINT console_settings_pkey PRIMARY KEY (key)
);

CREATE TABLE events (
  rev INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL,
  type TEXT NOT NULL,
  actor_kind TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  subject_kind TEXT NOT NULL,
  subject_id TEXT NOT NULL,
  data TEXT DEFAULT '{}' NOT NULL,
  occurred_at INTEGER,
  recorded_at INTEGER NOT NULL,
  traceparent TEXT,
  source_machine_id TEXT,
  source_seq INTEGER,
  CONSTRAINT events_id_key UNIQUE (id),
  CONSTRAINT events_source_machine_id_source_seq_key UNIQUE (source_machine_id, source_seq),
  CONSTRAINT events_actor_kind_check CHECK (actor_kind IN ('owner', 'machine', 'session', 'system')),
  CONSTRAINT events_subject_kind_check CHECK (subject_kind IN ('machine', 'session', 'project', 'message', 'approval', 'join_grant', 'console', 'terminal', 'schedule', 'request'))
);

CREATE TABLE folder_paths (
  folder_id TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  path TEXT NOT NULL,
  CONSTRAINT folder_paths_pkey PRIMARY KEY (folder_id, machine_id),
  CONSTRAINT folder_paths_folder_id_fkey FOREIGN KEY (folder_id) REFERENCES folders(id) ON DELETE CASCADE,
  CONSTRAINT folder_paths_machine_id_fkey FOREIGN KEY (machine_id) REFERENCES machines(id) ON DELETE CASCADE
);

CREATE TABLE folders (
  id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  purpose TEXT DEFAULT '' NOT NULL,
  description TEXT DEFAULT '' NOT NULL,
  access TEXT DEFAULT 'read' NOT NULL,
  manager_role_id TEXT,
  attach TEXT DEFAULT 'on_request' NOT NULL,
  git_push BOOLEAN DEFAULT FALSE NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT folders_pkey PRIMARY KEY (id),
  CONSTRAINT folders_project_id_slug_key UNIQUE (project_id, slug),
  CONSTRAINT folders_access_check CHECK (access IN ('read', 'write')),
  CONSTRAINT folders_attach_check CHECK (attach IN ('always', 'on_request')),
  CONSTRAINT folders_manager_role_id_fkey FOREIGN KEY (manager_role_id) REFERENCES project_roles(id) ON DELETE SET NULL,
  CONSTRAINT folders_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE TABLE handle_counters (
  prefix TEXT NOT NULL,
  last_n INTEGER NOT NULL,
  CONSTRAINT handle_counters_pkey PRIMARY KEY (prefix)
);

CREATE TABLE join_grants (
  id TEXT NOT NULL,
  secret_digest TEXT NOT NULL,
  machine_name TEXT NOT NULL,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER,
  used_by TEXT,
  used_at INTEGER,
  CONSTRAINT join_grants_pkey PRIMARY KEY (id),
  CONSTRAINT join_grants_used_by_fkey FOREIGN KEY (used_by) REFERENCES machines(id)
);

CREATE TABLE machines (
  id TEXT NOT NULL,
  name TEXT NOT NULL,
  credential_digest TEXT,
  credential_issued_at INTEGER,
  epoch INTEGER DEFAULT 0 NOT NULL,
  protocol INTEGER,
  labd_version TEXT,
  os TEXT,
  arch TEXT,
  manifest TEXT DEFAULT '{}' NOT NULL,
  last_report TEXT,
  reported_at INTEGER,
  last_beat_at INTEGER,
  reachable BOOLEAN DEFAULT FALSE NOT NULL,
  capacity_available BOOLEAN DEFAULT FALSE NOT NULL,
  allow_workers BOOLEAN DEFAULT FALSE NOT NULL,
  desired_rev INTEGER DEFAULT 0 NOT NULL,
  events_high_water INTEGER DEFAULT 0 NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  revoked_at INTEGER,
  worker_cap INTEGER,
  CONSTRAINT machines_pkey PRIMARY KEY (id),
  CONSTRAINT machines_worker_cap_check CHECK (((worker_cap >= 0) AND (worker_cap <= 100)))
);

CREATE TABLE messages (
  id TEXT NOT NULL,
  envelope INTEGER DEFAULT 1 NOT NULL,
  address TEXT NOT NULL,
  broadcast_id TEXT,
  to_lane_id TEXT,
  to_generation INTEGER,
  thread_id TEXT NOT NULL,
  from_kind TEXT NOT NULL,
  from_id TEXT NOT NULL,
  sender_seq INTEGER NOT NULL,
  reply_to TEXT,
  kind TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  stale_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  reply_by INTEGER,
  traceparent TEXT,
  state TEXT NOT NULL,
  reason TEXT,
  reply TEXT,
  delivered_via TEXT,
  updated_at INTEGER NOT NULL,
  read_at INTEGER,
  request_id TEXT,
  schedule_id TEXT,
  CONSTRAINT messages_pkey PRIMARY KEY (id),
  CONSTRAINT messages_from_kind_from_id_sender_seq_to_lane_id_key UNIQUE (from_kind, from_id, sender_seq, to_lane_id),
  CONSTRAINT messages_body_check CHECK (((length(CAST(body AS BLOB)) >= 1) AND (length(CAST(body AS BLOB)) <= 8192))),
  CONSTRAINT messages_delivered_via_check CHECK (delivered_via IN ('codex_queue', 'claude_socket', 'claude_hook', 'tmux_keys')),
  CONSTRAINT messages_from_kind_check CHECK (from_kind IN ('session', 'owner', 'system')),
  CONSTRAINT messages_kind_check CHECK (kind IN ('instruction', 'notice', 'answer')),
  CONSTRAINT messages_reason_check CHECK (reason IN ('timed_out', 'generation_ended', 'undeliverable', 'channel_unavailable', 'attachment_unavailable')),
  CONSTRAINT messages_state_check CHECK (state IN ('queued', 'at_worker', 'handed_off', 'admitted', 'replied', 'refused', 'expired')),
  CONSTRAINT messages_reply_to_fkey FOREIGN KEY (reply_to) REFERENCES messages(id) ON DELETE SET NULL,
  CONSTRAINT messages_schedule_id_fkey FOREIGN KEY (schedule_id) REFERENCES schedules(id) ON DELETE SET NULL,
  CONSTRAINT messages_to_lane_id_fkey FOREIGN KEY (to_lane_id) REFERENCES sessions(lane_id) ON DELETE CASCADE
);

CREATE TABLE owner_requests (
  id TEXT NOT NULL,
  asker_lane_id TEXT NOT NULL,
  asker_generation INTEGER NOT NULL,
  project_id TEXT,
  coordinator_lane_id TEXT,
  kind TEXT NOT NULL,
  question TEXT NOT NULL,
  options TEXT NOT NULL,
  detail TEXT,
  state TEXT NOT NULL,
  escalated_by TEXT,
  escalation_reason TEXT,
  escalation_note TEXT,
  escalated_at INTEGER,
  answer_index INTEGER,
  answer_comment TEXT,
  answered_by TEXT,
  cancel_reason TEXT,
  owner_message_id TEXT,
  attachment_count INTEGER DEFAULT 0 NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  closed_at INTEGER,
  updated_at INTEGER NOT NULL,
  CONSTRAINT owner_requests_pkey PRIMARY KEY (id),
  CONSTRAINT owner_requests_cancel_reason_check CHECK (cancel_reason IN ('asker', 'asker_ended')),
  CONSTRAINT owner_requests_escalation_reason_check CHECK (escalation_reason IN ('coordinator', 'coordinator_ended', 'coordinator_changed', 'undelivered')),
  CONSTRAINT owner_requests_kind_check CHECK (kind IN ('decision', 'approval', 'check')),
  CONSTRAINT owner_requests_state_check CHECK (state IN ('at_coordinator', 'at_owner', 'answered', 'expired', 'canceled')),
  CONSTRAINT owner_requests_asker_lane_id_fkey FOREIGN KEY (asker_lane_id) REFERENCES sessions(lane_id) ON DELETE CASCADE,
  CONSTRAINT owner_requests_coordinator_lane_id_fkey FOREIGN KEY (coordinator_lane_id) REFERENCES sessions(lane_id) ON DELETE SET NULL,
  CONSTRAINT owner_requests_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id)
);

CREATE TABLE owner_sessions (
  token_digest TEXT NOT NULL,
  login TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  CONSTRAINT owner_sessions_pkey PRIMARY KEY (token_digest)
);

CREATE TABLE pending_commands (
  lane_id TEXT NOT NULL,
  id TEXT NOT NULL,
  generation INTEGER NOT NULL,
  command TEXT NOT NULL,
  text TEXT NOT NULL,
  instructions_bytes INTEGER NOT NULL,
  queued_by_lane_id TEXT NOT NULL,
  queued_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  CONSTRAINT pending_commands_pkey PRIMARY KEY (lane_id),
  CONSTRAINT pending_commands_id_key UNIQUE (id),
  CONSTRAINT pending_commands_command_check CHECK (command IN ('/compact', '/clear', '/new')),
  CONSTRAINT pending_commands_lane_id_fkey FOREIGN KEY (lane_id) REFERENCES sessions(lane_id) ON DELETE CASCADE
);

CREATE TABLE project_roles (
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
  CONSTRAINT project_roles_provider_check CHECK (provider IN ('claude', 'codex', 'other')),
  CONSTRAINT project_roles_machine_id_fkey FOREIGN KEY (machine_id) REFERENCES machines(id) ON DELETE SET NULL,
  CONSTRAINT project_roles_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE TABLE project_work (
  project_id TEXT NOT NULL,
  machine_id TEXT,
  summary TEXT NOT NULL,
  error_code TEXT,
  changed_at INTEGER NOT NULL,
  CONSTRAINT project_work_pkey PRIMARY KEY (project_id),
  CONSTRAINT project_work_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE TABLE projects (
  id TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  autonomy TEXT DEFAULT 'manual' NOT NULL,
  paused BOOLEAN DEFAULT FALSE NOT NULL,
  merge_policy TEXT DEFAULT 'owner' NOT NULL,
  coordinator_provider TEXT,
  coordinator_model TEXT,
  coordinator_machine_id TEXT,
  coordinator_brief TEXT DEFAULT '' NOT NULL,
  coordinator_lane_id TEXT,
  max_workers INTEGER DEFAULT 3 NOT NULL,
  allowed_machine_ids TEXT DEFAULT '[]' NOT NULL,
  subscription_ceiling_pct INTEGER DEFAULT 80 NOT NULL,
  claude_permission_mode TEXT DEFAULT 'default' NOT NULL,
  codex_permission_mode TEXT DEFAULT 'default' NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  archived_at INTEGER,
  home_repository_id TEXT,
  coordinator_adopted BOOLEAN DEFAULT FALSE NOT NULL,
  coordinator_prompt TEXT DEFAULT '' NOT NULL,
  worker_prompt TEXT DEFAULT '' NOT NULL,
  launches_per_hour INTEGER DEFAULT 12 NOT NULL,
  color TEXT,
  tracker_kind TEXT DEFAULT 'none' NOT NULL,
  tracker_ref TEXT,
  memory_kind TEXT DEFAULT 'none' NOT NULL,
  memory_ref TEXT,
  brief_template TEXT DEFAULT '' NOT NULL,
  coordinator_restart_resume BOOLEAN DEFAULT FALSE NOT NULL,
  tracker_config TEXT DEFAULT '{}' NOT NULL,
  tracker_machine_id TEXT,
  CONSTRAINT projects_pkey PRIMARY KEY (id),
  CONSTRAINT projects_slug_key UNIQUE (slug),
  CONSTRAINT projects_autonomy_check CHECK (autonomy IN ('manual', 'supervised', 'autonomous')),
  CONSTRAINT projects_coordinator_provider_check CHECK (coordinator_provider IN ('claude', 'codex')),
  CONSTRAINT projects_launches_per_hour_check CHECK ((launches_per_hour >= 0)),
  CONSTRAINT projects_max_workers_check CHECK (((max_workers >= 0) AND (max_workers <= 20))),
  CONSTRAINT projects_memory_kind_check CHECK (memory_kind IN ('none', 'engram')),
  CONSTRAINT projects_memory_ref_check CHECK (((memory_kind = 'none') = (memory_ref IS NULL))),
  CONSTRAINT projects_merge_policy_check CHECK (merge_policy IN ('owner', 'coordinator_after_review')),
  CONSTRAINT projects_subscription_ceiling_pct_check CHECK (((subscription_ceiling_pct >= 1) AND (subscription_ceiling_pct <= 100))),
  CONSTRAINT projects_tracker_kind_check CHECK (tracker_kind IN ('none', 'beads', 'files')),
  CONSTRAINT projects_tracker_ref_check CHECK (((tracker_kind = 'none') = (tracker_ref IS NULL))),
  CONSTRAINT projects_coordinator_machine_id_fkey FOREIGN KEY (coordinator_machine_id) REFERENCES machines(id),
  CONSTRAINT projects_home_repository_id_fkey FOREIGN KEY (home_repository_id) REFERENCES repositories(id) ON DELETE SET NULL,
  CONSTRAINT projects_tracker_machine_id_fkey FOREIGN KEY (tracker_machine_id) REFERENCES machines(id)
);

CREATE TABLE provider_windows (
  provider TEXT NOT NULL,
  window_name TEXT NOT NULL,
  observed_at INTEGER NOT NULL,
  machine_id TEXT NOT NULL,
  used_pct REAL NOT NULL,
  resets_at INTEGER,
  window_minutes INTEGER,
  plan_type TEXT,
  source TEXT NOT NULL,
  CONSTRAINT provider_windows_pkey PRIMARY KEY (provider, window_name, observed_at, machine_id),
  CONSTRAINT provider_windows_provider_check CHECK (provider IN ('claude', 'codex')),
  CONSTRAINT provider_windows_source_check CHECK (source IN ('statusline', 'codex_token_count')),
  CONSTRAINT provider_windows_used_pct_check CHECK (((used_pct >= 0) AND (used_pct <= 100)))
);

CREATE TABLE repositories (
  id TEXT NOT NULL,
  project_id TEXT NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  repo_url TEXT NOT NULL,
  default_branch TEXT DEFAULT 'main' NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT repositories_pkey PRIMARY KEY (id),
  CONSTRAINT repositories_project_id_slug_key UNIQUE (project_id, slug),
  CONSTRAINT repositories_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE TABLE repository_checkouts (
  repository_id TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  path TEXT NOT NULL,
  CONSTRAINT repository_checkouts_pkey PRIMARY KEY (repository_id, machine_id),
  CONSTRAINT repository_checkouts_path_check CHECK ((path LIKE '/%')),
  CONSTRAINT repository_checkouts_machine_id_fkey FOREIGN KEY (machine_id) REFERENCES machines(id) ON DELETE CASCADE,
  CONSTRAINT repository_checkouts_repository_id_fkey FOREIGN KEY (repository_id) REFERENCES repositories(id) ON DELETE CASCADE
);

CREATE TABLE schedule_runs (
  id TEXT NOT NULL,
  schedule_id TEXT NOT NULL,
  trigger TEXT NOT NULL,
  due_at INTEGER NOT NULL,
  fired_at INTEGER NOT NULL,
  outcome TEXT NOT NULL,
  reason TEXT,
  detail TEXT,
  lane_id TEXT,
  launch_id TEXT,
  message_ids TEXT,
  CONSTRAINT schedule_runs_pkey PRIMARY KEY (id),
  CONSTRAINT schedule_runs_schedule_id_trigger_due_at_key UNIQUE (schedule_id, trigger, due_at),
  CONSTRAINT schedule_runs_outcome_check CHECK (outcome IN ('done', 'skipped', 'failed')),
  CONSTRAINT schedule_runs_trigger_check CHECK (trigger IN ('schedule', 'manual')),
  CONSTRAINT schedule_runs_schedule_id_fkey FOREIGN KEY (schedule_id) REFERENCES schedules(id) ON DELETE CASCADE
);

CREATE TABLE schedules (
  id TEXT NOT NULL,
  name TEXT NOT NULL,
  cron TEXT,
  run_at INTEGER,
  action TEXT NOT NULL,
  paused BOOLEAN DEFAULT FALSE NOT NULL,
  next_run_at INTEGER,
  last_run_at INTEGER,
  last_outcome TEXT,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT schedules_pkey PRIMARY KEY (id),
  CONSTRAINT schedules_name_key UNIQUE (name),
  CONSTRAINT schedules_check CHECK (((cron IS NULL) <> (run_at IS NULL))),
  CONSTRAINT schedules_last_outcome_check CHECK (last_outcome IN ('done', 'skipped', 'failed'))
);

CREATE TABLE session_generations (
  lane_id TEXT NOT NULL,
  generation INTEGER NOT NULL,
  provider_session_id TEXT,
  start_reason TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  ended_at INTEGER,
  end_reason TEXT,
  CONSTRAINT session_generations_pkey PRIMARY KEY (lane_id, generation),
  CONSTRAINT session_generations_start_reason_check CHECK (start_reason IN ('initial', 'discovered', 'clear', 'resume', 'relaunch')),
  CONSTRAINT session_generations_lane_id_fkey FOREIGN KEY (lane_id) REFERENCES sessions(lane_id) ON DELETE CASCADE
);

CREATE TABLE session_usage (
  lane_id TEXT NOT NULL,
  generation INTEGER NOT NULL,
  taken_at INTEGER NOT NULL,
  provider TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  project_id TEXT,
  model TEXT,
  input_tokens INTEGER DEFAULT 0 NOT NULL,
  output_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_read_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_creation_tokens INTEGER DEFAULT 0 NOT NULL,
  reasoning_tokens INTEGER DEFAULT 0 NOT NULL,
  context_tokens INTEGER,
  cost_usd REAL,
  source TEXT NOT NULL,
  context_used_tokens INTEGER,
  context_window_tokens INTEGER,
  context_pct REAL,
  CONSTRAINT session_usage_pkey PRIMARY KEY (lane_id, generation, taken_at),
  CONSTRAINT session_usage_context_pct_check CHECK (((context_pct >= 0) AND (context_pct <= 100))),
  CONSTRAINT session_usage_context_window_tokens_check CHECK ((context_window_tokens > 0)),
  CONSTRAINT session_usage_source_check CHECK (source IN ('transcript', 'otel', 'ccusage')),
  CONSTRAINT session_usage_lane_id_fkey FOREIGN KEY (lane_id) REFERENCES sessions(lane_id) ON DELETE CASCADE
);

CREATE TABLE sessions (
  lane_id TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  project_id TEXT,
  provider TEXT NOT NULL,
  kind TEXT NOT NULL,
  role TEXT NOT NULL,
  state TEXT NOT NULL,
  state_reason TEXT,
  state_source TEXT,
  state_at INTEGER NOT NULL,
  generation INTEGER DEFAULT 1 NOT NULL,
  provider_session_id TEXT,
  launch_id TEXT,
  launch_spec TEXT,
  launch_expires_at INTEGER,
  approval_id TEXT,
  coordinator_lane_id TEXT,
  terminal_kind TEXT,
  tty TEXT,
  tmux_socket TEXT,
  tmux_console BOOLEAN DEFAULT FALSE NOT NULL,
  tmux_target TEXT,
  pid INTEGER,
  process_started_at INTEGER,
  client_pid INTEGER,
  cwd TEXT,
  worktree_path TEXT,
  worktree_state TEXT DEFAULT 'none' NOT NULL,
  branch TEXT,
  issue_ref TEXT,
  title TEXT,
  model TEXT,
  effort TEXT,
  cli_version TEXT,
  entrypoint TEXT,
  subagents INTEGER DEFAULT 0 NOT NULL,
  messaging TEXT DEFAULT '{}' NOT NULL,
  warnings TEXT DEFAULT '[]' NOT NULL,
  last_activity_at INTEGER,
  stop_requested_at INTEGER,
  stop_requested_by TEXT,
  stop_mode TEXT,
  started_at INTEGER,
  ended_at INTEGER,
  end_reason TEXT,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  handle TEXT NOT NULL,
  handle_set_at INTEGER NOT NULL,
  resumed_from_lane_id TEXT,
  work_state TEXT,
  work_note TEXT,
  work_at INTEGER,
  CONSTRAINT sessions_pkey PRIMARY KEY (lane_id),
  CONSTRAINT sessions_launch_id_key UNIQUE (launch_id),
  CONSTRAINT sessions_end_reason_check CHECK (end_reason IN ('exited', 'dormant', 'stopped', 'killed', 'launch_failed', 'launch_expired', 'process_gone', 'machine_revoked')),
  CONSTRAINT sessions_kind_check CHECK (kind IN ('managed', 'observed')),
  CONSTRAINT sessions_provider_check CHECK (provider IN ('claude', 'codex')),
  CONSTRAINT sessions_state_check CHECK (state IN ('pending', 'starting', 'working', 'waiting_for_input', 'idle', 'ended')),
  CONSTRAINT sessions_state_source_check CHECK (state_source IN ('registry', 'transcript', 'rollout', 'process', 'console')),
  CONSTRAINT sessions_stop_mode_check CHECK (stop_mode IN ('graceful', 'kill')),
  CONSTRAINT sessions_terminal_kind_check CHECK (terminal_kind IN ('tmux', 'ssh', 'ide', 'terminal', 'unknown')),
  CONSTRAINT sessions_work_state_check CHECK (work_state IN ('in_progress', 'in_review', 'blocked', 'done')),
  CONSTRAINT sessions_worktree_state_check CHECK (worktree_state IN ('none', 'present', 'kept', 'removed')),
  CONSTRAINT sessions_coordinator_lane_id_fkey FOREIGN KEY (coordinator_lane_id) REFERENCES sessions(lane_id),
  CONSTRAINT sessions_machine_id_fkey FOREIGN KEY (machine_id) REFERENCES machines(id),
  CONSTRAINT sessions_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects(id),
  CONSTRAINT sessions_resumed_from_lane_id_fkey FOREIGN KEY (resumed_from_lane_id) REFERENCES sessions(lane_id) ON DELETE SET NULL
);

CREATE TABLE terminals (
  id TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  state TEXT NOT NULL,
  cwd TEXT,
  shell TEXT,
  tmux_target TEXT,
  pid INTEGER,
  process_started_at INTEGER,
  requested_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  opened_at INTEGER,
  close_requested_at INTEGER,
  closed_at INTEGER,
  close_reason TEXT,
  stray BOOLEAN DEFAULT FALSE NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT terminals_pkey PRIMARY KEY (id),
  CONSTRAINT terminals_close_reason_check CHECK (close_reason IN ('closed', 'exited', 'idle', 'open_failed', 'open_expired', 'process_gone', 'machine_revoked')),
  CONSTRAINT terminals_state_check CHECK (state IN ('pending', 'open', 'closed')),
  CONSTRAINT terminals_machine_id_fkey FOREIGN KEY (machine_id) REFERENCES machines(id)
);

CREATE TABLE usage_daily (
  machine_id TEXT NOT NULL,
  provider TEXT NOT NULL,
  day TEXT NOT NULL,
  model TEXT NOT NULL,
  source TEXT NOT NULL,
  input_tokens INTEGER DEFAULT 0 NOT NULL,
  output_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_read_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_creation_tokens INTEGER DEFAULT 0 NOT NULL,
  cost_estimate_usd REAL,
  ccusage_version TEXT,
  updated_at INTEGER NOT NULL,
  CONSTRAINT usage_daily_pkey PRIMARY KEY (machine_id, provider, day, model, source),
  CONSTRAINT usage_daily_check CHECK (((source = 'ccusage') = (ccusage_version IS NOT NULL))),
  CONSTRAINT usage_daily_provider_check CHECK (provider IN ('claude', 'codex')),
  CONSTRAINT usage_daily_source_check CHECK (source IN ('ccusage', 'rollup'))
);

CREATE TABLE usage_daily_project (
  project TEXT NOT NULL,
  day TEXT NOT NULL,
  machine_id TEXT NOT NULL,
  provider TEXT NOT NULL,
  input_tokens INTEGER DEFAULT 0 NOT NULL,
  output_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_read_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_creation_tokens INTEGER DEFAULT 0 NOT NULL,
  cost_usd REAL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT usage_daily_project_pkey PRIMARY KEY (project, day, machine_id, provider),
  CONSTRAINT usage_daily_project_provider_check CHECK (provider IN ('claude', 'codex'))
);

CREATE TABLE usage_minute (
  machine_id TEXT NOT NULL,
  provider TEXT NOT NULL,
  provider_session_id TEXT DEFAULT '' NOT NULL,
  model TEXT DEFAULT 'unknown' NOT NULL,
  minute_at INTEGER NOT NULL,
  lane_id TEXT,
  generation INTEGER,
  project_id TEXT,
  input_tokens INTEGER DEFAULT 0 NOT NULL,
  output_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_read_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_creation_tokens INTEGER DEFAULT 0 NOT NULL,
  reasoning_tokens INTEGER DEFAULT 0 NOT NULL,
  cost_usd REAL,
  active_ms INTEGER DEFAULT 0 NOT NULL,
  request_count INTEGER DEFAULT 0 NOT NULL,
  error_count INTEGER DEFAULT 0 NOT NULL,
  detail TEXT DEFAULT '{}' NOT NULL,
  CONSTRAINT usage_minute_pkey PRIMARY KEY (machine_id, provider, provider_session_id, model, minute_at),
  CONSTRAINT usage_minute_minute_at_check CHECK (((minute_at % 60000) = 0)),
  CONSTRAINT usage_minute_provider_check CHECK (provider IN ('claude', 'codex')),
  CONSTRAINT usage_minute_lane_id_fkey FOREIGN KEY (lane_id) REFERENCES sessions(lane_id) ON DELETE SET NULL
);

CREATE TABLE usage_session (
  machine_id TEXT NOT NULL,
  provider TEXT NOT NULL,
  provider_session_id TEXT NOT NULL,
  first_at INTEGER,
  last_at INTEGER,
  models TEXT DEFAULT '[]' NOT NULL,
  input_tokens INTEGER DEFAULT 0 NOT NULL,
  output_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_read_tokens INTEGER DEFAULT 0 NOT NULL,
  cache_creation_tokens INTEGER DEFAULT 0 NOT NULL,
  cost_estimate_usd REAL,
  ccusage_version TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT usage_session_pkey PRIMARY KEY (machine_id, provider, provider_session_id),
  CONSTRAINT usage_session_provider_check CHECK (provider IN ('claude', 'codex'))
);

CREATE INDEX approvals_pending ON approvals (project_id, created_at) WHERE (state = 'pending');
CREATE INDEX attachments_expiry ON attachments (expires_at);
CREATE INDEX attachments_message ON attachments (message_id);
CREATE INDEX events_recorded ON events (recorded_at);
CREATE INDEX events_subject ON events (subject_kind, subject_id, rev);
CREATE INDEX events_type ON events (type, rev);
CREATE INDEX folder_paths_machine ON folder_paths (machine_id, path);
CREATE INDEX join_grants_open ON join_grants (expires_at) WHERE ((used_by IS NULL) AND (revoked_at IS NULL));
CREATE UNIQUE INDEX machines_name_live ON machines (name) WHERE (revoked_at IS NULL);
CREATE INDEX messages_created ON messages (created_at);
CREATE INDEX messages_from_session ON messages (from_id, created_at) WHERE (from_kind = 'session');
CREATE INDEX messages_inbox ON messages (created_at) WHERE (to_lane_id IS NULL);
CREATE INDEX messages_loop_guard ON messages (from_id, to_lane_id, created_at);
CREATE INDEX messages_open ON messages (to_lane_id, state) WHERE (state IN ('queued', 'at_worker', 'handed_off'));
CREATE INDEX messages_thread ON messages (thread_id, created_at);
CREATE INDEX messages_to_lane ON messages (to_lane_id, created_at);
CREATE INDEX messages_unread ON messages (created_at) WHERE ((to_lane_id IS NULL) AND (read_at IS NULL));
CREATE INDEX owner_requests_asker ON owner_requests (asker_lane_id, created_at);
CREATE INDEX owner_requests_closed ON owner_requests (closed_at) WHERE (closed_at IS NOT NULL);
CREATE INDEX owner_requests_coordinator ON owner_requests (coordinator_lane_id) WHERE (state = 'at_coordinator');
CREATE INDEX owner_requests_open ON owner_requests (expires_at) WHERE (state IN ('at_coordinator', 'at_owner'));
CREATE UNIQUE INDEX project_roles_reviewer ON project_roles (project_id) WHERE reviews;
CREATE INDEX provider_windows_latest ON provider_windows (provider, window_name, observed_at DESC);
CREATE INDEX schedule_runs_fired ON schedule_runs (fired_at);
CREATE INDEX schedule_runs_schedule ON schedule_runs (schedule_id, due_at DESC);
CREATE INDEX schedules_next ON schedules (next_run_at) WHERE (next_run_at IS NOT NULL);
CREATE INDEX session_generations_provider_id ON session_generations (provider_session_id);
CREATE INDEX session_generations_started ON session_generations (started_at) WHERE (start_reason IN ('initial', 'resume', 'relaunch'));
CREATE INDEX session_usage_project ON session_usage (project_id, taken_at);
CREATE INDEX sessions_ended ON sessions (ended_at) WHERE (state = 'ended');
CREATE UNIQUE INDEX sessions_handle ON sessions (handle);
CREATE UNIQUE INDEX sessions_live_process ON sessions (machine_id, pid, process_started_at) WHERE ((state <> 'ended') AND (pid IS NOT NULL));
CREATE INDEX sessions_machine_state ON sessions (machine_id, state);
CREATE INDEX sessions_pending_launch ON sessions (launch_expires_at) WHERE (state = 'pending');
CREATE INDEX sessions_project_state ON sessions (project_id, state);
CREATE INDEX sessions_provider_id ON sessions (provider, provider_session_id);
CREATE INDEX sessions_resumed_from ON sessions (resumed_from_lane_id) WHERE (resumed_from_lane_id IS NOT NULL);
CREATE INDEX terminals_closed ON terminals (closed_at) WHERE (state = 'closed');
CREATE INDEX terminals_machine_live ON terminals (machine_id) WHERE ((state <> 'closed') OR stray);
CREATE INDEX usage_minute_lane ON usage_minute (lane_id, minute_at) WHERE (lane_id IS NOT NULL);
CREATE INDEX usage_minute_machine ON usage_minute (machine_id, minute_at);
CREATE INDEX usage_minute_project ON usage_minute (project_id, minute_at);
CREATE INDEX usage_minute_provider ON usage_minute (provider, minute_at);

CREATE TRIGGER events_no_update BEFORE UPDATE ON events
BEGIN
  SELECT RAISE(ABORT, 'events are append-only');
END;
