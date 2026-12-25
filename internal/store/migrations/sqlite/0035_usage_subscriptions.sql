CREATE TABLE subscriptions (
 id TEXT PRIMARY KEY, provider TEXT NOT NULL CHECK (provider IN ('claude','codex')),
 name TEXT NOT NULL, plan_type TEXT, created_at INTEGER NOT NULL
);
CREATE TABLE subscription_keys (
 provider TEXT NOT NULL, subscription_key TEXT NOT NULL,
 subscription_id TEXT NOT NULL REFERENCES subscriptions(id),
 PRIMARY KEY(provider, subscription_key)
);
CREATE TABLE machine_subscriptions (
 machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
 provider TEXT NOT NULL CHECK (provider IN ('claude','codex')),
 detected_id TEXT REFERENCES subscriptions(id), override_id TEXT REFERENCES subscriptions(id),
 PRIMARY KEY(machine_id, provider)
);
CREATE TABLE subscription_secrets (id INTEGER PRIMARY KEY CHECK (id = 1), secret TEXT NOT NULL);
CREATE TABLE usage_minute_subscriptions_new (
 subscription_id TEXT REFERENCES subscriptions(id),
 subscription_bucket TEXT NOT NULL DEFAULT '',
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
  CONSTRAINT usage_minute_pkey PRIMARY KEY (machine_id, provider, provider_session_id, model, minute_at, subscription_bucket),
  CONSTRAINT usage_minute_minute_at_check CHECK (((minute_at % 60000) = 0)),
  CONSTRAINT usage_minute_provider_check CHECK (provider IN ('claude', 'codex')),
  CONSTRAINT usage_minute_lane_id_fkey FOREIGN KEY (lane_id) REFERENCES sessions(lane_id) ON DELETE SET NULL
);
INSERT INTO usage_minute_subscriptions_new(machine_id,provider,provider_session_id,model,minute_at,lane_id,generation,project_id,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,cost_usd,active_ms,request_count,error_count,detail) SELECT machine_id,provider,provider_session_id,model,minute_at,lane_id,generation,project_id,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,cost_usd,active_ms,request_count,error_count,detail FROM usage_minute;
DROP TABLE usage_minute;
ALTER TABLE usage_minute_subscriptions_new RENAME TO usage_minute;
CREATE INDEX usage_minute_lane ON usage_minute(lane_id,minute_at) WHERE lane_id IS NOT NULL;
CREATE INDEX usage_minute_machine ON usage_minute(machine_id,minute_at);
CREATE INDEX usage_minute_project ON usage_minute(project_id,minute_at);
CREATE INDEX usage_minute_provider ON usage_minute(provider,minute_at);
ALTER TABLE session_usage ADD COLUMN subscription_id TEXT REFERENCES subscriptions(id);
ALTER TABLE provider_windows ADD COLUMN subscription_id TEXT REFERENCES subscriptions(id);
CREATE INDEX usage_minute_subscription ON usage_minute(subscription_id, minute_at);
CREATE INDEX provider_windows_subscription ON provider_windows(subscription_id, provider, window_name, observed_at);
CREATE TABLE usage_subscription_daily (
 machine_id TEXT NOT NULL, provider TEXT NOT NULL, day TEXT NOT NULL,
 subscription_id TEXT NOT NULL DEFAULT '', project_id TEXT NOT NULL DEFAULT '', lane_id TEXT NOT NULL DEFAULT '',
 from_ms INTEGER NOT NULL, to_ms INTEGER NOT NULL, tokens INTEGER NOT NULL, cost_usd REAL,
 PRIMARY KEY(machine_id, provider, day, subscription_id, project_id, lane_id)
);
