CREATE TABLE subscriptions (
 id TEXT PRIMARY KEY, provider TEXT NOT NULL CHECK (provider IN ('claude','codex')),
 name TEXT NOT NULL, plan_type TEXT, created_at BIGINT NOT NULL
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
CREATE TABLE subscription_secrets (id INT PRIMARY KEY CHECK (id = 1), secret TEXT NOT NULL);
ALTER TABLE usage_minute ADD COLUMN subscription_id TEXT REFERENCES subscriptions(id);
ALTER TABLE usage_minute ADD COLUMN subscription_bucket TEXT NOT NULL DEFAULT '';
ALTER TABLE usage_minute DROP CONSTRAINT usage_minute_pkey;
ALTER TABLE usage_minute ADD PRIMARY KEY(machine_id,provider,provider_session_id,model,minute_at,subscription_bucket);
ALTER TABLE session_usage ADD COLUMN subscription_id TEXT REFERENCES subscriptions(id);
ALTER TABLE provider_windows ADD COLUMN subscription_id TEXT REFERENCES subscriptions(id);
CREATE INDEX usage_minute_subscription ON usage_minute(subscription_id, minute_at);
CREATE INDEX provider_windows_subscription ON provider_windows(subscription_id, provider, window_name, observed_at);
CREATE TABLE usage_subscription_daily (
 machine_id TEXT NOT NULL, provider TEXT NOT NULL, day DATE NOT NULL,
 subscription_id TEXT NOT NULL DEFAULT '', project_id TEXT NOT NULL DEFAULT '', lane_id TEXT NOT NULL DEFAULT '',
 from_ms BIGINT NOT NULL, to_ms BIGINT NOT NULL, tokens BIGINT NOT NULL, cost_usd NUMERIC,
 PRIMARY KEY(machine_id, provider, day, subscription_id, project_id, lane_id)
);
